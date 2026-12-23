# outbox：只有變更 commit 了，訊息才會存在

[English](README.md)

`outbox` 實作 transactional outbox 模式。訊息和它描述的業務變更，在同一個交易中寫進資料表。之後由 `Worker` 把訊息交給 `Handler`：發布到 NATS JetStream（`JetStreamHandler`），或自己的處理（寄信、呼叫 API）。

這樣就避開了「先 commit 再發布」的兩種失敗：變更已 commit，但 process 在中間掛掉，訊息遺失；以及訊息已發布，變更卻 rollback 了。

```mermaid
sequenceDiagram
    participant S as 服務
    participant DB as MySQL
    participant W as Worker
    participant H as Handler（JetStream）
    S->>DB: BEGIN；UPDATE wallet；INSERT outbox；COMMIT
    loop 每隔 Interval
        W->>DB: BEGIN；SELECT 待處理 ... FOR UPDATE SKIP LOCKED
        W->>H: Handle（依 ID 順序的訊息）
        H-->>W: 處理了 n 筆
        W->>DB: 前 n 筆標為完成；COMMIT
    end
    W->>DB: 刪除超過保留期的已處理訊息
```

## 寫入訊息

```go
store := outbox.NewStore(outbox.DefaultTable, tr) // tr tracing.Propagator

err := db.Transaction(mysql.Session().WithContext(ctx), func(tx *gorm.DB) error {
	if err := tx.Create(&entry).Error; err != nil {
		return err
	}
	payload, _ := json.Marshal(BalanceChanged{ID: entry.ID, PlayerID: p, Balance: b})
	return store.Add(tx, "wallet.balance", payload)
})
```

payload 是 bytes。topic 的生產者與消費者要約定格式（JSON、msgpack、protobuf 等），這是 topic schema 的一部分。

## 交出訊息

```go
worker := outbox.NewWorker(store, outbox.Config{}, mysql.Session,
	outbox.JetStreamHandler(nats, tr, "platform", 0), log)
// 把 worker 加進生命週期的物件清單：它是一個 server
```

`JetStreamHandler(nats, tr, prefix, timeout)` 依序把每則訊息發布到與 topic 同名的 JetStream subject。stream 存下訊息後（也就是在 `timeout` 內收到 PubAck；0 代表 5 秒），才算處理完成。

- 每則訊息帶有 ID `<prefix>-<id>`。crash 後重新發布的訊息（已存下、但還沒標為完成）會在 stream 的去重時間窗內被丟棄。發布到同一個 stream 的每個 outbox 資料表，要用各自的 prefix。
- 沒有 stream 會存的 subject 會發布失敗，訊息會在之後重試。stream 是基礎設施，在服務之外建立（[mq](../mq/README.zh-TW.md#stream-是基礎設施)）。
- 在 trace 中寫入的訊息，會在該 trace 的 producer span `send <topic>` 中發布（透過 `tr`，即 `tracing.Propagator` 與 `tracing.Messaging`），它的 context 放進 NATS header；消費端用 tracing 的 `StartConsume` 延續（[tracing](../tracing/README.zh-TW.md#訊息)）。

自己的 Handler：

```go
mailer := outbox.HandlerFunc(func(ctx context.Context, msgs []*outbox.Message) (int, error) {
	for i, m := range msgs {
		if err := send(ctx, m.Payload); err != nil {
			return i, err // 前 i 筆完成；其餘之後再來
		}
	}
	return len(msgs), nil
})
```

`Handle` 依 ID 順序收到最多 `BatchSize` 則訊息，回傳 `n`：前 `n` 則已處理並標為完成，其餘之後再交一次。錯誤會寫進日誌，但 `n` 仍然有效。

## 投遞保證

- **至少一次。** Handler 回報處理完成之後，訊息才會標為完成；中間 crash 的話會再交一次。消費者要依 payload 裡的 ID 去重。
- **同一個 Worker 依序處理。** Worker 依 ID 順序交出訊息。一則一直失敗的訊息，會擋住同一個 Worker 後面的訊息，直到它成功為止。
- **多個副本。** 待處理的資料列用 `FOR UPDATE SKIP LOCKED` 鎖定，所以每個副本都可以跑 Worker。這時各批次會平行處理，批次之間的順序不保證。
- **鎖的持有時間。** `Handle` 在鎖定訊息的交易中執行，其他副本在這段期間會跳過這些訊息。慢的 Handler（例如每則訊息都要呼叫一次 HTTP）會讓鎖和資料庫連線被佔用那麼久：請給它的 Worker 小一點的 `BatchSize`。

## Scope：服務中處理方式不同的部分

一個服務只有一個 outbox 資料表和一個 `Store`。若某些 topic 需要不同的 Handler，就為每個部分建立 Store 的 `Scope`，列出它的 topic，再用它建立各自的 Worker：

```go
store := outbox.NewStore(outbox.DefaultTable, tr) // tr tracing.Propagator
events := store.Scope("wallet.balance", "round.settled")
mail := store.Scope("mail.send") // Add 會拒絕其他 topic

eventsWorker := outbox.NewWorker(events, cfg, mysql.Session, outbox.JetStreamHandler(nats, tr, "platform", 0), log)
mailWorker := outbox.NewWorker(mail, outbox.Config{BatchSize: 10}, mysql.Session, mailer, log)
```

每個 Worker 只鎖定並處理自己 scope 的 topic，所以慢或失敗的 Handler 只會擋住它自己的 topic。這時不要再用整個 Store 建立 Worker，否則它會把各 scope 的訊息也拿走。

## 資料表

在服務的 migration 中建立，和其他資料表放在同一個交易，並加上 headers 欄位（schema 第 2 版）：

```go
Migrate:  func(tx *gorm.DB) error { return outbox.CreateTable(tx, outbox.DefaultTable) },
Rollback: func(tx *gorm.DB) error { return outbox.DropTable(tx, outbox.DefaultTable) },

Migrate:  func(tx *gorm.DB) error { return outbox.AddHeaders(tx, outbox.DefaultTable) },
Rollback: func(tx *gorm.DB) error { return outbox.DropHeaders(tx, outbox.DefaultTable) },
```

```sql
CREATE TABLE outbox (
  id           BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  topic        VARCHAR(64) NOT NULL,
  payload      MEDIUMBLOB NOT NULL,
  headers      BLOB NULL,              -- AddHeaders，第 2 版
  created_at   DATETIME(3) NOT NULL,
  published_at DATETIME(3) NULL,
  INDEX idx_outbox_published_at (published_at),
  INDEX idx_outbox_topic_published_at (topic, published_at)
);
```

- `CreateTable` 建立的內容永遠不變（schema 第 1 版），所以呼叫它的 migration 不論何時執行，結果都一樣。之後的版本以另外的升級函式提供：`AddHeaders` 是第 2 版。
- `headers` 是寫入這則訊息的那次變更的 trace context，為 JSON 物件（`traceparent` 等），不在 trace 中時為 NULL。`Add` 從交易的 context 取得。沒有這個欄位的資料表（第 1 版）照常運作，只是沒有 trace：`Add` 每個 Store 只會查一次有沒有這個欄位。
- 對小的 payload 來說，`MEDIUMBLOB`（最大 16 MB）的成本不比 `BLOB` 高，還能容納超過 NATS 預設 1 MB 上限的訊息。要在 SQL 中讀取 JSON payload，請用 `CONVERT(payload USING utf8mb4)`。
- 訊息處理完成時就會設定 `published_at`，不論 Handler 實際做了什麼。

## 設定

`outbox.Config`；零值欄位使用預設：

| 欄位 | 預設 | 意義 |
|---|---|---|
| `Interval` | 1 秒 | 多久找一次待處理的訊息。每次會連續處理批次，直到某批不滿或失敗為止 |
| `BatchSize` | 100 | 每次 `Handle` 呼叫、每個交易處理的訊息數 |
| `Retention` | 7 天 | 已處理的訊息超過這個時間就刪除；負值代表保留 |
| `PurgeInterval` | 1 分鐘 | 多久刪除一次過期訊息 |
| `PurgeBatch` | 1000 | 每個 delete 語句刪除的資料列數 |

## API

| 名稱 | 用途 |
|---|---|
| `NewStore(table, tr)`、`Store.Add`、`Store.Scope`、`Store.Table`、`Store.Topics` | 寫入訊息；劃分 scope |
| `Store.LockPending`、`Store.MarkDone`、`Store.Purge` | Worker 做的事，供自己寫迴圈時使用 |
| `NewWorker(store, cfg, db, handler, log)`、`Worker` | 交出訊息的生命週期 server |
| `Worker.ProcessBatch`、`Worker.Drain`、`Worker.Purge` | Worker 的單一步驟，供測試使用 |
| `Handler`、`HandlerFunc`、`JetStreamHandler` | 訊息的處理方式 |
| `Message`、`Config` | 一筆資料列，以及 Worker 的設定 |
| `CreateTable`、`DropTable`、`DefaultTable` | 資料表 |
| `AddHeaders`、`DropHeaders` | schema 第 2 版，以及退回 |
| `Message.TraceCarrier()` | 訊息帶著的 trace，供自己的 Handler 用 `Extract` 取出 |

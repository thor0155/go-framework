# mq：生命週期中的 NATS 與 JetStream

[English](README.md)

`mq` 把 [NATS](https://nats.io) 連線做成生命週期的 component：

- 由 YAML 設定；
- 在第 1 階段連線，早於會發布或訂閱的 component；
- 關閉時 drain，進行中的訊息不會遺失。

它也提供這條連線的 JetStream context，[outbox](../outbox/README.zh-TW.md) 就是透過它發布訊息。

## 設定方式

```go
wire.Build(
	mq.ProvideSet, // 設定、連線、mq.Objects
	...
)

func provideObjects(s *httpserver.HttpServer, dbs db.Objects, mqs mq.Objects) obj.Objects {
	objs := append(obj.Objects{s}, dbs...)
	return append(objs, mqs...)
}
```

連線要等 `Init` 之後才存在，所以要發布訊息的 component 應保留 `mq.NatsMQ`，需要時才取用連線：

```go
func (p *Publisher) Publish(ctx context.Context, subject string, data []byte) error {
	_, err := p.nats.JetStream().Publish(ctx, subject, data)
	return err
}
```

## 設定檔

```yaml
components:
  mq:
    nats:
      active: ${MQ_NATS_ACTIVE:true}
      urls: ${MQ_NATS_URLS:nats://nats:4222}   # 以逗號分隔
      name: ${POD_NAME:my-service}             # 顯示在 server 的連線清單
      username: ${MQ_NATS_USERNAME:}
      password: ${MQ_NATS_PASSWORD:}
      token: ${MQ_NATS_TOKEN:}
      inboxPrefix: ${MQ_NATS_INBOX_PREFIX:}   # 例如 _INBOX_game
      maxReconnects: ${MQ_NATS_MAX_RECONNECTS:-1}   # -1 無限重連，0 不重連
      reconnectWait: 2s
      connectTimeout: 2s
      drainTimeout: 5s
```

| 欄位 | 預設 | 意義 |
|---|---|---|
| `active` | 關閉 | 沒開的話 component 不會註冊，也不會連線 |
| `urls` | — | cluster 的各個 server |
| `name` | 無 | client 的名稱，顯示在 `nats server report connections` |
| `username` + `password`，或 `token` | 無 | server 要求驗證時使用 |
| `inboxPrefix` | `_INBOX` | 回覆送回的 subject 前綴：request、JetStream API 呼叫與 pull consumer 的拉取都用它。每個 NATS 使用者給一個自己的前綴（例如 `_INBOX_game`），並只允許該使用者訂閱 `_INBOX_game.>`，其他使用者就讀不到它的回覆。前綴不放在 `_INBOX.` 底下，仍需要 `_INBOX.>` 的使用者也就涵蓋不到它。回覆怎麼送回、為什麼這樣設計：[inbox.zh-TW.md](inbox.zh-TW.md) |
| `maxReconnects` | `0`：不重連 | 服務應設成 `-1`，無限重連。`0` 會照寫的值使用，因為它本身就是一種選擇 |
| `reconnectWait` | 2 秒 | 兩次重連之間的等待時間 |
| `connectTimeout` | 2 秒 | 啟動時的連線時限；連不上 server 會讓 `Init` 失敗 |
| `drainTimeout` | 5 秒 | 關閉時，讓訂閱處理完手上的訊息、並送出已發布訊息的時間 |

斷線與重連會寫成 warning。非同步的錯誤（例如 slow consumer）會連同 subject 寫入日誌。

## Stream 是基礎設施

服務只負責發布與訂閱，從不建立或修改 JetStream stream。stream 定義在程式之外：Compose 上由 init job 套用 `nats stream add --config` 格式的檔案，Kubernetes 上則是 NACK 的 `Stream` 資源。這樣在滾動更新時，兩個版本的副本不會互相改寫 stream，服務的 NATS 帳號也不需要 stream 的管理權限。

## 跨訊息的 trace

訊息在 header 帶著發布者的 trace（W3C `traceparent`），讓消費端的 span 加入同一條 trace。tracing 的 `Messaging` 為每種 broker 開啟 span（[tracing](../tracing/README.zh-TW.md#訊息)）；本套件提供 NATS 的轉接：`HeaderCarrier` 把 NATS header 當作 carrier，`PublishMessage` 與 `ConsumeMessage` 描述一則訊息。

```go
// c.tracing 是 wire 注入的 tracing.Messaging
func (c *Consumer) handle(msg jetstream.Msg) {
	ctx, span := c.tracing.StartConsume(c.ctx, mq.ConsumeMessage(msg)) // "process <subject>"，發布端的子 span
	defer span.End()
	...
}

nm := nats.NewMsg(subject)
ctx, span := c.tracing.StartPublish(ctx, mq.PublishMessage(subject, nm.Header)) // 把 trace 寫進 header
_, err := js.PublishMsg(ctx, nm)
tracing.End(span, err)
```

`outbox.JetStreamHandler` 就是這樣發布的。

## API

| 名稱 | 用途 |
|---|---|
| `ProvideSet`、`Objects` | wire set，以及交給生命週期的 component |
| `HeaderCarrier`、`PublishMessage`、`ConsumeMessage` | 上面所說跨訊息的 trace |
| `NatsMQ` | `Conn()` 是 `*nats.Conn`；`JetStream()` 是它的 JetStream context（`Init` 之前或未啟用時都是 nil） |
| `NatsConfig`、`NewNatsConfig` | 上面的設定 |
| `Phase` | component 所在的生命週期階段（1） |

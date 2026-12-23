# obj：應用程式生命週期

[English](README.md)

`obj` 負責啟動與停止一個 process 執行的所有東西：資料庫連線、HTTP server、背景 worker、CLI 指令。你交給它一串物件，它依每個物件實作的介面分類，依序初始化並啟動它們，等待訊號，再依序關閉。

## 介面

每個物件都有名稱。生命週期如何處理一個物件，取決於它實作了下列哪些介面；一個物件可以實作多個。

| 介面 | 方法 | 生命週期的處理 |
|---|---|---|
| `Object` | `Name() string` | 下列所有介面都需要；名稱會出現在日誌中 |
| `Component` | `Init() error`、`Active() bool` | 在任何東西啟動前呼叫 `Init`。`Init` 回傳錯誤會讓 `Run` 停止 |
| `Runner` | `Start()` | 在獨立的 goroutine 中呼叫 `Start`。`Start` 可以阻塞 |
| `Closeable` | `Close(ctx) error` | 在關閉流程的最後呼叫 `Close` |
| `Server` | `Runner` + `Closeable` | 像 runner 一樣呼叫 `Start`；關閉時最先呼叫 `Close`，以停止接收新工作 |
| `PendingWork` | `Done() <-chan struct{}` | 關閉時，等到 `Done` 被關閉 |
| `Activity` | `Active() bool` | `Active` 回傳 false 時，完全不註冊這個物件 |
| `Phaseable` | `Phase() int` | 設定物件的階段（預設 0）；見[階段](#階段) |

不符合任何介面的物件會被忽略，並在日誌中留下警告。

框架套件已經實作了這些介面。例如 `db` 的 MySQL、Redis，以及 `db/mongodb` 的 MongoDB，是第 1 階段的 component 與 closeable，`mq` 的 NATS 也一樣；`httpserver.HttpServer` 和 `cmder.Server` 是 server。

## 流程

```mermaid
flowchart TD
    R["Register(objects...)"] --> A{"Active()?"}
    A -- false --> S[略過]
    A -- true --> C["依介面分類"]
    C --> Run["Run()"]
    Run --> I["1. 初始化 component<br/>（階段最大的先）"]
    I --> St["2. 啟動 runner 與 server<br/>（各一個 goroutine）"]
    St --> W["3. 等待 SIGINT / SIGTERM<br/>或 Shutdown(reason)"]
    W --> CS["4. 關閉 server<br/>（階段最小的先）"]
    CS --> PW["5. 等待未完成的工作"]
    PW --> CC["6. 關閉 closeable<br/>（階段最小的先）"]
    CC --> WG["7. 等待每個 Start 返回"]
```

1. **初始化 component。** `Init` 依階段執行，從最大的階段往下。同一階段的 component 同時開始。第一個錯誤會讓 `Run` 停止並回傳該錯誤。
2. **啟動 runner。** 每個 runner 與 server 有自己的 goroutine，`Run` 不會等 `Start` 返回。
3. **等待。** `Run` 會阻塞，直到 process 收到 `SIGINT` 或 `SIGTERM`，或有程式呼叫 `Shutdown(reason)`。只有第一次關閉請求有效。
4. **關閉 server。** server 最先關閉，從最小的階段往上，讓它們在背後的資料庫仍開著時就停止接受新請求。
5. **等待未完成的工作。** `Run` 等到每個已註冊的 `PendingWork` 都關閉了自己的 `Done` channel。
6. **關閉 closeable。** 不是 server 的 closeable（連線、client）最後關閉，從最小的階段往上。
7. **結束。** `Run` 等每個 `Start` goroutine 返回後，回傳 `nil`。

步驟 4 到 6 共用一個逾時：`DefaultShutdownTimeout`（60 秒），可用 `WithShutdownTimeout` 修改。某個步驟超時，`Run` 會回傳包裝了 `context.DeadlineExceeded` 的錯誤。`Close` 本身收到的是 `context.Background()`，所以永遠不返回的 `Close` 不會被中斷，逾時只是讓 `Run` 不再等它。`Close` 回傳的錯誤會被忽略。

`Run` 同一時間只能執行一次。執行期間呼叫 `Register` 會回傳 `ErrAlreadyRunning`。

## 階段

階段數字決定物件群組之間的順序：

- **啟動：** 階段大的先初始化。
- **關閉：** 階段小的先關閉。

所以被依賴的東西，階段要比使用它的程式大。`db` 和 `mq` 使用第 1 階段，預設是 0。因此資料庫會在其他東西啟動前連線，並在使用它們的 server 停止後才關閉。

## 從程式碼關閉

`ShutdownEmitter.Shutdown(reason)` 啟動和訊號相同的關閉流程。把 `*obj.ShutdownEmitter` 注入到決定 process 該結束的物件中。`ShutdownEmitter.ShutdownWithError(reason, err)` 做同樣的事，且關閉完成後 `Run` 會回傳（包裝過的）`err`，所以對 `Run` 的錯誤做 `log.Fatal` 的 `main` 會以 exit code 1 結束。只有第一次請求有效，包括它的錯誤。

`cmder` 就是這樣做的：`migrate up` 之類的指令完成時，它以 `"exit"` 關閉。沒有啟用 read-eval-print loop 時，cobra 回傳的錯誤（未知的指令或 flag、參數錯誤）或指令用 `ctx.Error` 回報的錯誤會成為關閉錯誤，讓 process 以失敗結束，而不是正常退出。

## 未完成的工作

連線關閉前必須完成的工作，例如 queue consumer 處理完目前的批次，請用 `PendingWork`。`WorkState` 是現成的 `Work`：嵌入它，工作完成時呼叫 `Close`。

```go
type consumer struct {
	*obj.WorkState
	stop chan struct{}
}

func (c *consumer) Name() string { return "consumer" }

func (c *consumer) Start() {
	defer c.WorkState.Close() // Done() 被關閉：關閉流程可以繼續
	for {
		select {
		case <-c.stop:
			return
		default:
			// 處理一則訊息
		}
	}
}

func (c *consumer) Close(context.Context) error { close(c.stop); return nil }
```

上面的 consumer 是 server，所以生命週期最先關閉它（步驟 4），這會停止它的迴圈。生命週期接著等待 `Done`（步驟 5），然後才關閉連線（步驟 6）。

## Wire 設定

`obj` 提供兩個 Wire set：

| Set | 建立 | 使用時機 |
|---|---|---|
| `LifecycleWithObjectsWireSet` | 已註冊你提供的 `obj.Objects` 的 `*Lifecycle` | 一般情況 |
| `LifecycleWireSet` | 空的 `*Lifecycle`；由你自己呼叫 `Register` | 物件清單在執行期才建立 |

兩者都需要 `[]obj.LifecycleOption`。使用 `obj.ProvideEmptyLifecycleOptions` 取得預設值，或寫一個 provider 回傳例如 `obj.WithShutdownTimeout(30 * time.Second)`。

每個套件都以自己的具名型別（`db.Objects`、`cmder.Objects` 等）提供物件，讓 Wire 能區分它們。服務再把它們合併成一個 `obj.Objects`：

```go
func provideObjects(servers server.Objects, dbs db.Objects) obj.Objects {
	var results obj.Objects
	results = append(results, servers...)
	results = append(results, dbs...)
	return results
}
```

完整的 `main.go` 和 `wire.go`，見[快速開始](../README.md#getting-started)。

# tracing：一個請求在各服務之間的路徑

[English](README.md)

`tracing` 把服務的 span 送到 OpenTelemetry（OTLP）的接收端，例如 Grafana Tempo。span 是處理一件事的其中一步，例如一個請求、一次呼叫、一條 SQL 或一次發佈，記錄它的開始時間、耗時與結果。同一個請求在各服務留下的 span 共用一個 trace id，合起來就是它的 trace。

span 由框架的 server 與 client 產生：使用它們的服務只要加入 `tracing.ProvideSet` 與設定即可。它們記錄到 OpenTelemetry 的全域物件，由本套件設定。tracing 預設關閉：此時框架完全不裝 OpenTelemetry 的 instrumentation，服務既不記錄 span，也不傳遞 trace context（[預設關閉](#預設關閉)）。

```mermaid
flowchart LR
    subgraph game["game"]
        WS["realtime<br/>SpinRequest"] --> GC["grpcx / httpx<br/>client span"]
        WS --> GDB["MySQL、Redis<br/>client span"]
        WS --> GO["outbox.Add<br/>（保存 trace context）"]
        GO -.->|"稍後"| GP["JetStreamHandler<br/>send &lt;topic&gt;"]
    end
    subgraph platform["platform"]
        PS["grpcserver / httpserver<br/>server span"] --> PDB["MySQL<br/>client span"]
    end
    subgraph admin["admin"]
        AC["mq.StartConsume<br/>process &lt;topic&gt;"]
    end
    GC -->|"traceparent<br/>（gRPC metadata、HTTP header）"| PS
    GP -->|"traceparent<br/>（NATS header）"| AC
    game & platform & admin -->|"OTLP gRPC"| T[("Tempo")]
```

## 設定方式

用 wire 時，加入 `tracing.ProvideSet`，並把它的 `Objects` 交給 lifecycle：

```go
wire.Build(
	tracing.ProvideSet, // *tracing.Tracing、tracing.Objects
	...
)

func provideObjects(..., tr tracing.Objects) obj.Objects { ... append(results, tr...) ... }
```

啟用時，`Init`（phase 2，在資料庫與 queue 之前）設定 tracer provider 與 propagator（W3C Trace Context 與 Baggage），並開啟 tracing（`tracing.Enabled`）；`Close`（在它們之後）把還在緩衝區的 span 送出。

### 預設關閉

未啟用時，生命週期不會初始化這個元件，`tracing.Enabled()` 一直是 false，框架完全略過 OpenTelemetry：

| 位置 | 關閉時 |
|---|---|
| `db` | MySQL 用原本的 driver 開啟，不經過 otelsql；Redis 不掛 redisotel 的 hook |
| `httpserver`、`httpx`、`grpcserver`、`grpcx` | OpenTelemetry 的 middleware、transport 與 stats handler 雖然裝著，但直接跳過，每個請求或呼叫只多一次 atomic 讀取：server 與 client 在生命週期初始化 tracing 之前就建立了，所以改成每次呼叫時判斷 |
| `realtime`、`mq`、`outbox` | 不產生 span；不從 header 與 outbox 資料列讀取或寫入 trace context |

所以沒有接收端的服務不必為 tracing 付出成本；要開啟只需改設定（`active: true`），不用重新編譯。完全沒有建立這個元件的服務，等同未啟用。

## 設定

在 `components.tracing` 下：

```yaml
components:
  tracing:
    active: ${TRACING_ACTIVE:false}
    serviceName: game
    endpoint: ${TRACING_ENDPOINT:tempo.monitoring.svc:4317}
    protocol: ${TRACING_PROTOCOL:grpc}
    insecure: true
    sampleRatio: ${TRACING_SAMPLE_RATIO:1}
```

| 鍵 | 意義 |
|---|---|
| `active` | 啟用 tracing：記錄並送出 span，並傳遞 trace context。預設 false |
| `serviceName` | 每個 span 的 `service.name`；啟用時必填 |
| `serviceVersion`、`environment` | `service.version`、`deployment.environment.name`；未設定時使用 build 的版本與環境名稱（`config.GetBuildVersion`、`config.GetEnvName`，以 `-ldflags` 設定） |
| `protocol` | `grpc`（OTLP/gRPC，接收端的 port 4317）或 `http`（OTLP/HTTP，protobuf，port 4318，路徑 `/v1/traces`）；未設定時為 `grpc` |
| `endpoint` | OTLP 接收端，`host:port`：Tempo，或 collector（[見下方](#tempo-或-collector)）；啟用時必填。exporter 第一次送出時才連線：接收端掛掉只會遺失 span，不會影響請求 |
| `insecure` | 不使用 TLS，限叢集內網路 |
| `sampleRatio` | 新 trace 被記錄的比例，0 到 1；0 或未設定等於 1 |
| `exportTimeout` | 一次匯出的時間上限；未設定為 10s |

環境變數 `OTEL_RESOURCE_ATTRIBUTES` 會加進 resource，例如由 manifest 帶入 pod 名稱：`k8s.pod.name=$(POD_NAME)`。設定中沒有指定的部分，exporter 也會讀取標準的 `OTEL_EXPORTER_OTLP_*` 環境變數，例如接收端要求 API key 時用的 `OTEL_EXPORTER_OTLP_HEADERS`。

### Tempo 或 collector

span 以 OTLP（OpenTelemetry 的標準協定）送出，每種接收端收的都一樣：Tempo、Jaeger、OpenTelemetry Collector（Grafana Alloy 就是其中一種），或廠商的 agent。所以直接送到 Tempo 或經過 collector，差別只在 `endpoint`，服務本身並不知道對面是哪一種。需要同時送到多個後端或不支援 OTLP 的後端、刪除或遮蔽 attribute、在整條 trace 結束後才決定是否保留（tail sampling），或後端掛掉時先排隊，才值得加上 collector。

## 哪裡會產生 span

| 位置 | span | 名稱 | 種類 |
|---|---|---|---|
| `httpserver` | 每個請求，延續呼叫端的 `traceparent` header；probe 與 `/metrics` 除外 | 路由：`GET /api/game/v1/games/:code` | server |
| `grpcserver` | 每次呼叫，延續呼叫端的 trace；health service 除外 | `platform.v1.WalletService/Debit` | server |
| `grpcx.Dial` | 每次呼叫；在 metadata 帶上 trace | 同上 | client |
| `httpx.Client` | 每次呼叫；送出 `traceparent` header | `POST /api/platform/v1/...` | client |
| `realtime` | 以 `Router.Trace` 指名的訊息類型，每則訊息一個 | `realtime SpinRequest` | server |
| `db`（MySQL） | 每條 SQL、交易的開始、commit 與 rollback，使用 gorm `WithContext` 的 context | `sql.stmt.exec`、`sql.stmt.query`（gorm 會 prepare 語句）、`sql.conn.begin_tx`、`sql.tx.commit` 等 | client |
| `db`（Redis） | 每個指令與 pipeline | `get`、`set`、`pipeline …` | client |
| `outbox.JetStreamHandler` | 在 trace 中寫入的訊息，每次發佈一個 | `send <topic>` | producer |
| `mq.StartConsume` | 處理一則 JetStream 訊息，是發佈端 span 的子 span | `process <subject>` | consumer |

span 不記錄任何值：
- MySQL 的 span 只保留帶 `?` 的 SQL，不記參數。
- Redis 的 span 只保留指令名稱，不記 key 與值。
- HTTP 的 span 只保留路由與 URL 路徑，不記 query string 的值與 body。

### 取樣

`Sampler(ratio)` 在 trace 開始的地方決定一次：
- 有 parent 的 span 跟隨 parent 的決定。從其他服務來的 trace 要嘛整條記錄，要嘛整條不記。
- 新 trace 依 `ratio` 記錄。
- 以 client 或 producer span 開頭的新 trace 一律不記錄。這種 span 來自背景工作，例如 outbox worker 輪詢資料表、presence 心跳，會把請求與訊息的 trace 淹沒。

需要追蹤的背景工作，請自己開一個 span（server、consumer 或 internal 種類），並在該 context 中執行。

### 連到 trace 的 log

處理已記錄的 trace 時，框架寫的 log 會帶上 `trace_id`（HTTP 請求 log 另有 `span_id`）：
- `httpserver` 的請求 log；
- `grpcserver` 的呼叫 log、panic log 與內部錯誤 log；
- `realtime` 的 handler 錯誤。

`LogFields(ctx)` 讓應用程式自己的 log 也帶上同樣的欄位：

```go
log.Warn("debit refused", append(tracing.LogFields(ctx), zap.String("user", id))...)
```

在 Grafana 中，Loki 的 derived field 會把 `trace_id` 變成連到 trace 的連結，Tempo 的「這個 span 的 log」則用它查詢 Loki。

## 跨 NATS 的訊息

outbox 在業務交易中寫入訊息，由 worker 稍後在請求之外發佈。trace 跟著資料列一起走：
- `outbox.Store.Add` 把交易 context（`db.WithContext(ctx).Transaction(...)`）的 trace context 存進資料列的 `headers` 欄位。這個欄位屬於 schema 版本 2，由 `outbox.AddHeaders` 加上；沒有這個欄位的資料表照常運作，只是沒有 trace。
- `outbox.JetStreamHandler` 在該 trace 的 producer span 中發佈訊息，並把 context 放進 NATS header（`traceparent`）。
- 消費端用 `mq.StartConsume(ctx, msg)` 開始自己的 span（發佈端的子 span），並在它的 context 中處理訊息：

```go
func (c *Consumer) handle(msg jetstream.Msg) {
	ctx, span := mq.StartConsume(c.ctx, msg)
	defer span.End()
	...
}
```

其他 NATS 訊息可以用 `mq.InjectTrace` 與 `mq.ExtractTrace` 在 header 中傳遞 context。

## 測試

`tracingtest.Recorder()` 在每個測試執行檔中只裝一次 tracer provider，記錄正式環境的 sampler 會保留的 span，開啟 tracing，並回傳 recorder；`tracingtest.Ended(name)` 回傳指定名稱、已結束的 span。只設定一次的原因：各套件的 tracer 會一直使用第一次設定的 provider。`tracingtest.Disabled(t)` 在單一測試中關閉 tracing，用來檢查未追蹤的路徑。

```go
func TestCallCarriesTheTrace(t *testing.T) {
	tracingtest.Recorder()
	...
	spans := tracingtest.Ended("POST /internal/v1/debit")
}
```

## API

| 名稱 | 用途 |
|---|---|
| `ProvideSet` | wire：`ProvideConfig`、`New`、`ProvideObjects` |
| `Config`、`ProvideConfig` | `components.tracing` 的設定 |
| `New(cfg, logger)` | lifecycle 元件 |
| `Tracing.Init`、`Tracing.Close` | 裝上會匯出的 tracer provider；送出最後的 span |
| `Enabled()` | 這個程序是否啟用 tracing；框架的 instrumentation 依它判斷 |
| `Install(tp)`、`SetEnabled(on)` | 裝上 tracer provider 與 propagator 並開啟 tracing（`Init` 做的事）；開啟或關閉 |
| `StatsHandler(h)` | gRPC stats handler，只在 `Enabled` 時交給 h |
| `Sampler(ratio)` | `Init` 使用的 sampler |
| `LogFields(ctx)`、`TraceID(ctx)` | ctx 中已記錄 span 的 `trace_id` 與 `span_id` |
| `TraceIDKey`、`SpanIDKey` | `trace_id`、`span_id` |
| `tracingtest.Recorder`、`tracingtest.Ended`、`tracingtest.Disabled` | 測試中的 span；在單一測試中關閉 tracing |

## 未涵蓋

- 透過 OTLP 送 metrics 與 log：metrics 仍由 Prometheus 處理（`metrics` 套件），log 輸出到 stdout。
- realtime session 的 handshake、送給 session 的訊息，以及節點之間 broker 的訊息。
- MongoDB。

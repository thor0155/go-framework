# metrics：服務呼叫的 Prometheus 指標

[English](README.md)

`metrics` 統計服務處理的呼叫與發出的呼叫，記錄次數與耗時，並提供給 Prometheus 讀取。使用 `grpcserver`、`grpcx` 和 `httpserver` 的服務，只要加入一個物件 `Registry` 就有這些指標，也可以把自己的指標加進去。

它不是每種協定各開一個查詢入口。**記錄**的地方有好幾個，每種呼叫一個，全部記進這個 process 唯一的 `Registry`；**讀取**的入口只有一個：服務 HTTP server 上的 `GET /metrics`，一次回傳 `Registry` 裡的所有指標。

```mermaid
flowchart LR
    subgraph process["一個服務 process"]
        subgraph calls["每次呼叫時"]
            GS["grpcserver<br/>（interceptor）"]
            GC["grpcx.Dial + WithMetrics<br/>（client interceptor）"]
            HS["httpserver<br/>（gin middleware）"]
            APP["應用程式的程式碼<br/>（Factory 建立的指標）"]
        end
        R[("metrics.Registry")]
        H["GET /metrics<br/>（Handler，在 HTTP server 上）"]
        subgraph live["抓取時即時讀取"]
            GO["Go runtime、process<br/>collector"]
            FN["函式型指標、<br/>自己實作的 Collector"]
        end
        GS & GC & HS & APP -->|"累加計數"| R
        H -->|Gather| R
        R -->|"讀取當下的值"| GO & FN
    end
    P["Prometheus"] -->|"每隔幾秒 GET"| H
    G["Grafana"] -->|"PromQL 查詢"| P
```

箭頭由呼叫方指向被呼叫方。counter 和 histogram 在呼叫發生時累加，只有抓取時才被讀出。Go runtime、process、函式型指標和自己實作的 Collector 本身不存資料，是抓取時才去問它們當下的值。

## 設定方式

`Registry` 是每個 process 一個的物件。`metrics.New()` 建立它，裡面已有框架的 collector，以及 Go runtime 與 process 的 collector。它用的是自己的 Prometheus registry，而不是 Prometheus 的全域 default registry，所以測試裡建立兩個 `Registry` 也不會共用或衝突。

使用 wire 時，在各 server 的 set 旁邊加上 `metrics.ProvideSet`：`httpserver.NewGinRouter` 和 `grpcserver.New` 會接收 `*metrics.Registry`（傳 nil 代表關閉指標：不記錄，也沒有 `/metrics`）。

```go
wire.Build(
	metrics.ProvideSet,    // *metrics.Registry
	httpserver.ProvideSet, // 記錄 HTTP 請求，提供 /metrics
	grpcserver.ProvideSet, // 記錄它回應的 gRPC 呼叫
	...
)
```

gRPC client 加上 `grpcx.WithMetrics` 才會記錄它發出的呼叫：

```go
func ProvidePlatformConn(cfg *Config, m *metrics.Registry) (*grpcx.ClientConn, error) {
	return grpcx.Dial("platform", cfg.PlatformAddr, cfg.Timeout,
		grpcx.WithInternalToken(cfg.Token), grpcx.WithMetrics(m))
}
```

| 方法 | 用途 |
|---|---|
| `GRPCServer()` | gRPC server 的指標與 interceptor（`grpcserver` 使用） |
| `GRPCClient()` | gRPC client 的指標與 interceptor（`grpcx.WithMetrics` 使用） |
| `Gin(skip...)` | HTTP middleware（`httpserver` 使用）；一定會略過 `/metrics`，`skip` 可再加上其他路徑，例如 health check |
| `Handler()` | 輸出所有指標的 `net/http` handler（`httpserver` 掛在 `metrics.Path`） |
| `Factory()` | 建立已經註冊好的指標（見[下方](#加入自己的指標)） |
| `Register(...)`、`MustRegister(...)` | 加入 collector |
| `Registerer()` | 給會自己註冊 collector 的函式庫使用 |
| `Gatherer()` | 用跟 Prometheus 相同的方式讀取指標，供測試使用 |

## 在哪裡記錄什麼

| 記錄的地方 | 看到的呼叫 | 指標 |
|---|---|---|
| `grpcserver` | 服務在內部 gRPC API 上回應的每次呼叫 | `grpc_server_*` |
| `grpcx.Dial` 加上 `grpcx.WithMetrics` | 服務呼叫其他服務 gRPC API 的每次呼叫 | `grpc_client_*` |
| `httpserver` | 服務 HTTP API 收到的每個請求 | `http_requests_total`、`http_request_duration_seconds` |
| `metrics.New` | Go runtime 與 process 本身 | `go_*`、`process_*` |

各協定的指標內容並不一樣，不只是名稱不同而已。

### gRPC（伺服器端與用戶端）

來自 [go-grpc-middleware 的 Prometheus provider](https://github.com/grpc-ecosystem/go-grpc-middleware/tree/main/providers/prometheus)。這些是社群通用的名稱，現成的儀表板可以直接使用。用戶端的指標相同，只是 `grpc_server_` 換成 `grpc_client_`。

| 指標 | 類型 | 標籤 | 意義 |
|---|---|---|---|
| `grpc_server_started_total` | counter | `grpc_type`、`grpc_service`、`grpc_method` | 開始的呼叫數 |
| `grpc_server_handled_total` | counter | 同上，加上 `grpc_code` | 結束的呼叫數，依狀態碼（`OK`、`NotFound`、`Internal` 等）區分 |
| `grpc_server_handling_seconds` | histogram | `grpc_type`、`grpc_service`、`grpc_method` | 呼叫從開始到結束的時間 |
| `grpc_server_msg_received_total` | counter | `grpc_type`、`grpc_service`、`grpc_method` | 收到的訊息數（只有 stream 會超過一則） |
| `grpc_server_msg_sent_total` | counter | 同上 | 送出的訊息數 |

- `grpc_type` 是 `unary`、`client_stream`、`server_stream` 或 `bidi_stream` 其中之一。
- `grpc_service` 是完整的服務名稱（例如 `platform.v1.WalletService`），`grpc_method` 是方法名稱（例如 `Debit`）。
- 伺服器端一開始就把每個方法記為 0。這樣在第一次呼叫之前，rate 和告警就已經有資料可以算。
- 伺服器端的 interceptor 在最外層：panic 被 recovery 轉成 `Internal` 後，記錄的也是 `Internal`。
- 用戶端的 interceptor 在最內層：記錄的是伺服器回覆的狀態碼，也就是 `grpcx` 把它轉成錯誤（`Refused` 或結果不明）之前的值。逾時的呼叫記為 `DeadlineExceeded`。
- 呼叫 gRPC health service 也會計入（只有日誌會略過）。gRPC probe 每隔幾秒呼叫一次，會顯示為 `grpc.health.v1.Health`。

### HTTP

| 指標 | 類型 | 標籤 | 意義 |
|---|---|---|---|
| `http_requests_started_total` | counter | `method`、`route` | 開始的請求數 |
| `http_requests_total` | counter | `method`、`route`、`code` | 完成的請求數，依狀態碼（`200`、`404`、`500` 等）區分 |
| `http_request_duration_seconds` | histogram | `method`、`route` | 處理一個請求的時間 |
| `http_request_size_bytes` | histogram | `method`、`route` | 請求 body 的大小（長度未知、以 chunk 傳送的請求不計） |
| `http_response_size_bytes` | histogram | `method`、`route` | 回應 body 的大小 |

- `route` 是 gin 的路由樣式，例如 `/members/:id`。所有會員 ID 都計入同一條 series，不會每個 ID 多出一條。
- 沒有任何路由符合的路徑，route 記為 `unmatched`。GET、HEAD、POST、PUT、PATCH、DELETE、OPTIONS 以外的 method 記為 `OTHER`。所以掃描器亂打路徑或自創 method，都不會讓 series 增加。
- middleware 在最外層：panic 被 recovery 接住的請求記為 `500`。
- WebSocket 升級的請求在進來時算「開始」，連線結束時才算「完成」，所以整段連線期間都算進行中。它的耗時和回應大小不記錄，因為那是整條連線的數字。
- `/metrics` 本身一律不計入：`Gin` 一定會略過它。`httpserver` 另外略過 probe（`/healthz`、`/readyz`、`/livez`），而且兩者都不寫日誌，因為它們每隔幾秒就來一次。

### gRPC 與 HTTP 對照

兩組指標的名稱無法一一對應。回答同一個問題時，各自要看的是：

| 問題 | gRPC | HTTP |
|---|---|---|
| 完成了幾次，結果如何 | `grpc_server_handled_total{grpc_code}` | `http_requests_total{code}` |
| 花了多久 | `grpc_server_handling_seconds`（histogram） | `http_request_duration_seconds`（histogram） |
| 開始了幾次 | `grpc_server_started_total` | `http_requests_started_total` |
| 目前進行中幾個 | `grpc_server_started_total - grpc_server_handled_total` | `http_requests_started_total - http_requests_total`（包含開著的 WebSocket） |
| 來回傳了多少 | `grpc_server_msg_received_total`、`grpc_server_msg_sent_total`：訊息數，只有 stream 會超過一則 | `http_request_size_bytes`、`http_response_size_bytes`：bytes，因為每個請求來回各只有一則訊息 |
| 哪一個呼叫 | `grpc_service` + `grpc_method` | `route` + `method` |
| 結果 | `grpc_code` | `code` |
| unary 或 stream | `grpc_type` | 沒有 |
| 拒絕（呼叫方的錯誤或業務規則） | `InvalidArgument`、`NotFound`、`FailedPrecondition`、`PermissionDenied` 等 | `4xx` |
| 故障（bug 或服務中斷） | `Internal`、`Unknown`、`Unavailable`、`DeadlineExceeded` | `5xx` |

- 「開始」的 counter 在呼叫開始時加一；「完成」的 counter（`grpc_server_handled_total`、`http_requests_total`）在呼叫結束時加一，並帶著狀態碼。依呼叫區分的進行中數量：
  `sum by (method, route) (http_requests_started_total) - sum by (method, route) (http_requests_total)`。
- histogram 本身也會計數：`…_seconds_count` 是計時的呼叫數，`…_seconds_sum` 是總耗時。兩邊的 histogram 都沒有狀態碼標籤，所以要依結果統計時，請看 counter。`http_request_duration_seconds_count` 會比 `http_requests_total` 少，差的就是不計時的 WebSocket 升級。
- 兩邊都在最外層量測：從呼叫進來到回覆為止，包含日誌與 recovery。

### Go runtime 與 process

`metrics.New` 會加入 Prometheus client 的 Go 與 process collector，例如 `go_goroutines`、`go_memstats_*`、`go_gc_duration_seconds`、`process_cpu_seconds_total`、`process_resident_memory_bytes`、`process_open_fds` 等。

## 怎麼讀取

`httpserver` 在服務 HTTP API 的同一個 port 上提供 `/metrics`，格式是 Prometheus 的文字格式：

```text
$ curl -s localhost:8080/metrics | grep -E '^(grpc_server_handled_total|http_requests_total)'
grpc_server_handled_total{grpc_code="OK",grpc_method="Debit",grpc_service="platform.v1.WalletService",grpc_type="unary"} 42
grpc_server_handled_total{grpc_code="FailedPrecondition",grpc_method="Debit",grpc_service="platform.v1.WalletService",grpc_type="unary"} 3
http_requests_total{code="200",method="GET",route="/members/:id"} 17
```

這些數字是 process 啟動以來的累計值。Prometheus 每隔幾秒讀取一次，每秒速率和百分位數由 PromQL 計算。job、pod、namespace 等標籤由 Prometheus 自己加上，所以這裡不帶服務名稱。

`/metrics` 和公開的 API 在同一個 port，不要讓外部的路由轉到它。只轉 API 的路徑即可，例如 slot_demo 的 Gateway 只轉 `/api/...`。

## 查詢範例

```promql
# 每秒 gRPC 呼叫數，依方法區分
sum by (grpc_service, grpc_method) (rate(grpc_server_handled_total[5m]))

# 伺服器端失敗的 gRPC 呼叫比例（只算代表 bug 或服務中斷的狀態碼）
sum(rate(grpc_server_handled_total{grpc_code=~"Internal|Unknown|Unavailable|DeadlineExceeded"}[5m]))
  / sum(rate(grpc_server_handled_total[5m]))

# 某個方法耗時的第 95 百分位數
histogram_quantile(0.95, sum by (le) (rate(grpc_server_handling_seconds_bucket{grpc_method="Debit"}[5m])))

# 每秒 HTTP 5xx 數，依路由區分
sum by (route) (rate(http_requests_total{code=~"5.."}[5m]))
```

`NotFound`、`FailedPrecondition`（例如餘額不足）這類拒絕是正常的回覆，不是故障。錯誤率和告警應該把它們排除。

## 加入自己的指標

不論用哪種方式，最後都是加進 `Registry`，加進去的指標都會出現在同一個 `/metrics`。`prometheus.MustRegister` 不是唯一的方式，而且在這裡**不該用它**：它註冊到 Prometheus 的全域 registry，而這個 `Registry` 不會輸出全域 registry 的內容。

| 方式 | 適用情況 | 範例 |
|---|---|---|
| `Factory()` | 程式在事情發生時更新的 counter、gauge 或 histogram，最常見的情況 | `m.Factory().NewCounterVec(opts, []string{"game"})` |
| `Register(c)` | 在別處建立好的 collector；名稱衝突時回傳錯誤（`prometheus.AlreadyRegisteredError` 帶著先註冊的那個） | `m.Register(prometheus.NewCounter(opts))` |
| `MustRegister(c)` | 同上，但用在啟動時，衝突就是 bug，直接 panic | `m.MustRegister(c)` |
| 函式型指標 | 只在 Prometheus 抓取時才讀取的值，例如佇列長度 | `m.Register(prometheus.NewGaugeFunc(opts, func() float64 { return float64(q.Len()) }))` |
| 自己實作 `prometheus.Collector` | 抓取時從同一個來源讀出好幾個值：實作 `Describe` 和 `Collect` | Prometheus 內建的 `collectors.NewDBStatsCollector(sqlDB, "admin")`，即 `database/sql` 的連線池 |
| `Registerer()` | 會在拿到 `prometheus.Registerer` 時自己註冊 collector 的函式庫 | `somelib.Instrument(client, m.Registerer())` |

以物件導向的方式加入一組指標：寫一個 struct 包住它的 collector，由 `Registry` 建立、交給 wire 提供，並提供以業務用語命名的方法。這樣業務程式碼完全不會碰到 Prometheus：

```go
// BetMetrics 是遊戲自己的指標。
type BetMetrics struct {
	placed *prometheus.CounterVec
	won    *prometheus.CounterVec
}

func NewBetMetrics(m *metrics.Registry) *BetMetrics {
	f := m.Factory()
	return &BetMetrics{
		placed: f.NewCounterVec(prometheus.CounterOpts{Name: "slot_bets_total", Help: "Bets placed, by game."}, []string{"game"}),
		won:    f.NewCounterVec(prometheus.CounterOpts{Name: "slot_wins_total", Help: "Spins that won, by game."}, []string{"game"}),
	}
}

func (b *BetMetrics) Placed(game string) { b.placed.WithLabelValues(game).Inc() }
func (b *BetMetrics) Won(game string)    { b.won.WithLabelValues(game).Inc() }
```

需要記錄下注的 service 在建構函式接收 `*BetMetrics`；測試時傳入 `NewBetMetrics(metrics.New())`，再用 `Gatherer()` 讀取數值。

標籤的值要少：可以是遊戲代碼或狀態，絕不能是玩家 ID、訂單編號或自由文字。每個不同的值都是 Prometheus 要保存的一條 series。

在框架的 server 之外使用：

| 需求 | 做法 |
|---|---|
| 在自己的 mux 上提供指標 | `mux.Handle(metrics.Path, m.Handler())` |
| 統計自己建立的 gin engine | `engine.Use(m.Gin("/healthz"))`：參數是 `/metrics` 以外還要略過的路徑，`/metrics` 一律不計 |
| 統計不是用 `grpcx.Dial` 建立的 gRPC client | `grpc.WithChainUnaryInterceptor(m.GRPCClient().UnaryClientInterceptor())` |
| 統計 client 的 streaming 呼叫 | `grpc.WithChainStreamInterceptor(m.GRPCClient().StreamClientInterceptor())` |

## 沒有涵蓋的部分

- `realtime` 的訊息（WebSocket 和 WebTransport）、NATS、`outbox`，以及資料庫查詢。
- 沒有 HTTP server 的 process，例如 `cmder` 的指令：它記錄的數字沒有地方可以讀取。

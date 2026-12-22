# metrics：服務呼叫的 Prometheus 指標

[English](README.md)

`metrics` 統計服務處理的呼叫與發出的呼叫，記錄次數與耗時，並提供給 Prometheus 讀取。使用 `grpcserver`、`grpcx` 和 `httpserver` 的服務，不用寫任何程式就有這些指標。

它不是每種協定各開一個查詢入口。**記錄**的地方有三個，每種呼叫一個；**讀取**的入口只有一個：服務 HTTP server 上的 `GET /metrics`，一次回傳整個 process 的所有指標。

```mermaid
flowchart LR
    subgraph process["一個服務 process"]
        GS["grpcserver<br/>（interceptor）"] -->|記錄| R[("default registry")]
        GC["grpcx.Dial<br/>（client interceptor）"] -->|記錄| R
        HS["httpserver<br/>（gin middleware）"] -->|記錄| R
        GO["Go runtime、process"] -->|記錄| R
        R --> M["HTTP server 上的<br/>GET /metrics"]
    end
    P["Prometheus"] -->|每隔幾秒抓取| M
    G["Grafana"] -->|PromQL| P
```

## 在哪裡記錄什麼

| 記錄的地方 | 看到的呼叫 | 指標 |
|---|---|---|
| `grpcserver` | 服務在內部 gRPC API 上回應的每次呼叫 | `grpc_server_*` |
| `grpcx.Dial` | 服務呼叫其他服務 gRPC API 的每次呼叫 | `grpc_client_*` |
| `httpserver` | 服務 HTTP API 收到的每個請求 | `http_requests_total`、`http_request_duration_seconds` |
| default registry | Go runtime 與 process 本身 | `go_*`、`process_*` |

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
| `http_requests_total` | counter | `method`、`route`、`code` | 處理的請求數，依狀態碼（`200`、`404`、`500` 等）區分 |
| `http_request_duration_seconds` | histogram | `method`、`route` | 處理一個請求的時間 |

- `route` 是 gin 的路由樣式，例如 `/members/:id`。所有會員 ID 都計入同一條 series，不會每個 ID 多出一條。
- 沒有任何路由符合的路徑，route 記為 `unmatched`。GET、HEAD、POST、PUT、PATCH、DELETE、OPTIONS 以外的 method 記為 `OTHER`。所以掃描器亂打路徑或自創 method，都不會讓 series 增加。
- middleware 在最外層：panic 被 recovery 接住的請求記為 `500`。
- WebSocket 升級的請求會計入次數，但不記錄耗時，因為這個請求會一直持續到連線結束。
- probe（`/healthz`、`/readyz`、`/livez`）和 `/metrics` 本身既不計入，也不寫日誌，因為它們每隔幾秒就來一次。

### Go runtime 與 process

這些是 Prometheus client 的 default registry 自帶的，例如 `go_goroutines`、`go_memstats_*`、`go_gc_duration_seconds`、`process_cpu_seconds_total`、`process_resident_memory_bytes`、`process_open_fds` 等。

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

## 在框架的 server 之外使用

每個 process 只註冊一次 collector，不論建立多少個 server 或 client，所以測試裡建立好幾個也沒問題。

| 需求 | 做法 |
|---|---|
| 在自己的 mux 上提供指標 | `mux.Handle(metrics.Path, metrics.Handler())` |
| 統計自己建立的 gin engine | `engine.Use(metrics.Gin("/healthz"))`，參數是要略過的路徑 |
| 統計不是用 `grpcx.Dial` 建立的 gRPC client | `grpc.WithChainUnaryInterceptor(metrics.GRPCClient().UnaryClientInterceptor())` |
| 自訂指標（例如下注次數） | 用 `prometheus.MustRegister` 註冊，就會出現在同一個 `/metrics` |

## 沒有涵蓋的部分

- `realtime` 的訊息（WebSocket 和 WebTransport）、NATS、`outbox`，以及資料庫查詢。
- 沒有 HTTP server 的 process，例如 `cmder` 的指令：它記錄的數字沒有地方可以讀取。

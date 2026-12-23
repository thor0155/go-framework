# httpserver：生命週期中的 gin HTTP server

[English](README.md)

`httpserver` 以框架的預設建立 gin engine，並包成 `obj.Server`：由生命週期啟動，關閉時優雅地停止。應用程式只需要註冊路由。路由會用到的回應格式、錯誤對應與驗證 middleware 放在 [httpx](../httpx/README.zh-TW.md)。

## 設定方式

```go
wire.Build(
	metrics.ProvideSet,    // *metrics.Registry（nil 代表關閉指標）
	httpserver.ProvideSet, // 設定、gin engine、server
	handler.ProvideSet,    // 提供 RouterRegistries
	...
)
```

應用程式以 `httpserver.RouterRegistries` 提供路由：

```go
type Hello struct{}

func (h *Hello) Register(r *gin.RouterGroup) {
	r.GET("/api/hello/v1/hello", httpx.Handle(h.hello))
}

func ProvideRouterRegistries(h *Hello) httpserver.RouterRegistries {
	return httpserver.RouterRegistries{h}
}
```

最後把 `*httpserver.HttpServer` 加進生命週期的物件清單。

## 設定檔

從 `servers.http-server` 讀取：

```yaml
servers:
  http-server:
    host: ${HTTP_SERVER_HOST:}
    port: ${HTTP_SERVER_PORT:8080}
    cors:
      enabled: ${HTTP_CORS_ENABLED:false}
      allowOrigins: ${HTTP_CORS_ALLOW_ORIGINS:}        # 以逗號分隔
      exposeHeaders: ${HTTP_CORS_EXPOSE_HEADERS:X-Request-Id}
      allowCredentials: ${HTTP_CORS_ALLOW_CREDENTIALS:false}
    trustedProxies: ${HTTP_TRUSTED_PROXIES:}           # 以逗號分隔的 IP／CIDR
```

| 欄位 | 預設 | 意義 |
|---|---|---|
| `host`、`port` | — | server 監聽的位址；host 空白代表所有介面 |
| `cors.enabled` | 關閉 | 加上 CORS middleware。網站與 API 同源時不需要開 |
| `cors.allowOrigins` | 所有來源 | 允許的來源。空白代表全部允許，但瀏覽器不接受「全部允許」搭配 credentials：開啟 `allowCredentials` 時要列出來源 |
| `cors.allowCredentials` | 關閉 | 允許瀏覽器帶 cookie 並讀取回應 |
| `cors.exposeHeaders` | 無 | 前端 script 可以讀取的回應標頭，例如 `X-Request-Id` |
| `trustedProxies` | 無 | 允許設定 `X-Forwarded-For` 的 proxy。空白代表不信任任何 proxy，`c.ClientIP()` 就是 TCP 連線端，無法用標頭偽造；依 IP 限流與稽核的 IP 都靠這點。在 gateway 後面時，列出 gateway 的位址（Kubernetes 上是 pod CIDR） |

server 本身的逾時：讀取請求 10 秒、寫出回應 30 秒、閒置的 keep-alive 連線 120 秒。

## 每個請求經過的 middleware

| 順序 | Middleware | 作用 |
|---|---|---|
| 1 | metrics | 依路由統計次數、耗時與大小（[metrics](../metrics/README.zh-TW.md)）；略過 probe 與 `/metrics`；Registry 是 nil 時不加 |
| 2 | tracing | 以路由命名的 server span，延續呼叫端的 `traceparent` header（[tracing](../tracing/README.zh-TW.md)，啟用時）；略過 probe 與 `/metrics` |
| 3 | recovery | panic 轉成 `500`，server 繼續服務 |
| 4 | 安全標頭 | `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer` |
| 5 | request ID | 沿用請求帶來的 `X-Request-ID`，沒有就產生一個，並放進回應 |
| 6 | 請求日誌 | 每個請求一行（zap）：method、路徑、狀態碼、耗時、client IP、request ID、已記錄 trace 的 `trace_id` 與 `span_id`，以及 handler 用 `c.Error` 加上的錯誤；probe 與 `/metrics` 不寫 |
| 7 | 帶日誌的 recovery | panic 連同 stack 寫入日誌 |
| 8 | CORS | 只在 `cors.enabled` 時加上；允許 `Authorization` 標頭 |
| 9 | 路由 | health 端點、`/metrics`，接著是應用程式的路由 |

## 內建端點

| 路徑 | 回覆 |
|---|---|
| `/healthz`、`/readyz`、`/livez` | `200` 與 `{"status": ...}`，給 Kubernetes 的 probe 使用。只要 process 還能處理 HTTP 就會回覆；不會檢查資料庫或其他服務 |
| `/metrics` | Prometheus 指標，Registry 不是 nil 時才有（[metrics](../metrics/README.zh-TW.md)） |

這些端點和公開 API 共用同一個 port。在 gateway 後面時只轉 API 的路徑（`/api/...`），讓 `/metrics` 留在內部。

## 關閉

`Close` 呼叫 `http.Server.Shutdown`：停止接受新連線，等待進行中的請求完成；生命週期的關閉 context 到期就放棄等待。

## API

| 名稱 | 用途 |
|---|---|
| `ProvideSet` | wire set：設定、`NewGinRouter`、`ConvGinEngineToHandler`、`New` |
| `RouterRegistry`、`RouterRegistries` | 應用程式提供：它的路由 |
| `NewGinRouter(log, cfg, registries, metrics, tracing)` | 帶有上述 middleware 的 gin engine |
| `New(cfg, handler, log)` | 包住任何 `http.Handler` 的 server |
| `HttpServerConfig`、`CORS` | 上面的設定 |

測試時直接建立 engine，用 `httptest` 處理請求，不需要 port：

```go
r := httpserver.NewGinRouter(zaptest.NewLogger(t), &httpserver.HttpServerConfig{}, httpserver.RouterRegistries{h}, nil, nil)
w := httptest.NewRecorder()
r.ServeHTTP(w, httptest.NewRequest("GET", "/api/hello/v1/hello", nil))
```

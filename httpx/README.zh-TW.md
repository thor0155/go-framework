# httpx：gin 上的 HTTP API 慣例

[English](README.md)

`httpx` 規定了框架的 JSON API 在兩端的樣子：

- 統一的回應格式；
- 錯誤碼對應到 status；
- 可以回傳錯誤的 handler 轉接器；
- 驗證與內部 token 的 middleware；
- 參數與分頁；
- Redis 限流；
- `Client`：呼叫其他同格式服務 API 的 client。

engine 由 [httpserver](../httpserver/README.zh-TW.md) 執行；錯誤碼來自 `errorx`。

## 回應格式

| 回應 | Body |
|---|---|
| 成功 | `{"data": ...}` |
| 列表的一頁 | `{"data": [...], "page": {"page": 1, "size": 20, "total": 57}}` |
| 錯誤 | `{"error": {"code": "NotFound", "message": "member not found", "request_id": "..."}}` |

client 依 `error.code` 判斷。`request_id` 是請求的 `X-Request-ID`，可用來在日誌中找到這個請求。

## Handler

`Handle` 把回傳錯誤的 handler 轉成 gin 的 handler。handler 用 `OK`、`Status` 或 `List` 寫出回應，或回傳錯誤，由 `Error` 寫出：

```go
func (h *Members) Register(r *gin.RouterGroup) {
	g := r.Group("/api/admin/v1", httpx.RequireAuth(h.verifier))
	g.GET("/members/:id", httpx.Handle(h.get))
	g.GET("/members", httpx.Handle(h.list))
}

func (h *Members) get(c *gin.Context) error {
	id, err := httpx.PathUint64(c, "id") // 不是數字就回 InvalidRequest
	if err != nil {
		return err
	}
	m, err := h.svc.Get(c.Request.Context(), id)
	if err != nil {
		return err // NotFound → 404，沒有錯誤碼 → 500
	}
	httpx.OK(c, m)
	return nil
}

type listQuery struct {
	httpx.PageQuery        // ?page=1&size=20
	Status string `form:"status" binding:"omitempty,oneof=active banned"`
}

func (h *Members) list(c *gin.Context) error {
	var q listQuery
	if err := httpx.BindQuery(c, &q); err != nil {
		return err // InvalidRequest，"invalid field Status (oneof)"
	}
	q.Normalize() // page >= 1，size 1..100，預設 20
	items, total, err := h.svc.List(c.Request.Context(), q.Status, q.Offset(), q.Size)
	if err != nil {
		return err
	}
	httpx.List(c, items, httpx.Page{Page: q.Page, Size: q.Size, Total: total})
	return nil
}
```

## 錯誤對應 status

`Error(c, err)` 依錯誤碼寫出錯誤格式與對應的 status：

| 錯誤碼 | Status |
|---|---|
| `InvalidRequest`（以及 `binding` 驗證失敗） | 400 |
| `Unauthorized`、`TokenExpired`、`InvalidToken` | 401 |
| `Forbidden` | 403 |
| `NotFound` | 404 |
| `Conflict` | 409 |
| `TooManyRequests` | 429 |
| 應用程式的錯誤碼，經 `RegisterStatus(code, status)` 註冊後 | 註冊的 status |
| 沒有錯誤碼，或錯誤碼沒註冊過 | 500、`Failure`、"internal error"；錯誤連同 stack 寫入請求日誌 |

`RegisterStatus` 只能在 `init` 函式中呼叫：這個 map 沒有並行保護。要自己寫 body 的 handler（例如金流商的回呼），用 `StatusOf(c, err)` 取得 status 與錯誤碼。

## 驗證

| Middleware | 保護的路由 | 拒絕時 |
|---|---|---|
| `RequireAuth(verifier)` | 已登入使用者的路由：`Authorization: Bearer <access token>` 標頭，由 `authx` 驗證 | 401（`Unauthorized`、`TokenExpired`、`InvalidToken`） |
| `RequireInternalToken(token)` | 給其他服務呼叫的 HTTP 路由：`X-Internal-Token` 標頭，以固定時間比對。設定的 token 為空時拒絕所有請求 | 403（`Forbidden`） |

通過 `RequireAuth` 後，`Claims(c)` 是 token 的 claims，`SubjectID(c)` 是數字形式的 subject。自己寫的驗證 middleware 用 `SetClaims` 存入驗證過的 claims。

## 限流

`RateLimiter` 在 Redis 以固定時間窗計數，所有副本共用：

```go
limiter := httpx.NewRateLimiter(rdb.Client, "rl:") // rdb 是 db.RedisDB：每次呼叫時才取用它已連線的 client
login := httpx.Limit{Max: 10, Window: time.Minute}

r.POST("/login", limiter.ByIP("login", login), httpx.Handle(h.login))
r.POST("/me/transfer", httpx.RequireAuth(v), limiter.BySubject("transfer", httpx.Limit{Max: 30, Window: time.Minute}), httpx.Handle(h.transfer))

// 在程式中，以任意 key 計數
if err := limiter.Allow(ctx, "reset-mail", email, httpx.Limit{Max: 3, Window: time.Hour}); err != nil {
	return err // TooManyRequests → 429
}
```

| 方法 | 計數依據 |
|---|---|
| `ByIP(scope, limit)` | client IP（`c.ClientIP()`）：要在 [httpserver](../httpserver/README.zh-TW.md) 設定 `trustedProxies`，否則 client 可以偽造 |
| `BySubject(scope, limit)` | 已登入的 subject；要放在 `RequireAuth` 之後（沒有 claims 就回 401） |
| `Allow(ctx, scope, key, limit)` | 程式自選的任何 key |
| `Scaled(n)` | 共用同一組計數，但每個 `Max` 乘以 `n`，用來在本機與測試中放寬限制 |

- 時間窗從它長度的整數倍開始，所以跨越邊界時，client 最多可以送出兩倍的 `Max`。
- Redis 故障時請求會失敗（500），不會變成不限流地放行。

## Client

`Client` 呼叫使用相同回應格式的其他服務 API：

```go
platform := httpx.NewClient("http://platform:8080/api/platform/v1", 5*time.Second,
	httpx.WithInternalToken(token))

var out Balance
err := platform.Do(ctx, http.MethodPost, "/wallets/debit", DebitRequest{...}, &out)
```

| 回應 | `Do` 的錯誤 | 意義 |
|---|---|---|
| 2xx | nil；`data` 解碼到 `out` | 完成 |
| 4xx | `*httpx.Refused{Status, Code, Message}` | server 沒有執行這次呼叫；重試會得到同樣的回覆 |
| 網路錯誤、逾時、5xx | 包裝過的錯誤 | **結果不明**：呼叫可能已經執行了。請用同一個冪等鍵重試，或查證後補償 |

```go
if r, ok := httpx.AsRefused(err); ok && r.Code == "InsufficientBalance" { ... }
```

Option：`WithInternalToken(token)`、`WithHeader(key, value)`、使用自訂 transport 的 `WithHTTPClient(h)`（它的 `Timeout` 會取代傳給 `NewClient` 的值），以及 `WithTracing(tr)`。回應只讀到一定大小為止。

加上 `WithTracing(tr)`（`tracing.HTTPClientBinder`）時，每次呼叫都是一個名為 `<METHOD> <URL 路徑>` 的 client span，並在 `traceparent` header 送出它的 context，讓 server 的 span 加入呼叫端的 trace（[tracing](../tracing/README.zh-TW.md)）。用 `WithHTTPClient` 傳入的 client 會透過一份做同樣事情的副本使用。

## API

| 名稱 | 用途 |
|---|---|
| `Handle` | 把回傳錯誤的 handler 轉成 `gin.HandlerFunc` |
| `OK`、`Status`、`List`、`Error` | 寫出回應格式 |
| `StatusOf` | 取得錯誤的 status 與錯誤碼，供自己寫 body 時使用 |
| `RegisterStatus` | 把應用程式的錯誤碼對應到 status |
| `Bind`、`BindQuery` | 解碼並驗證 JSON body 或 query |
| `PathUint64` | 數字型的路徑參數 |
| `PageQuery`、`Page` | 分頁：`?page=&size=`、`Normalize`、`Offset` |
| `RequireAuth`、`SetClaims`、`Claims`、`SubjectID` | 已登入使用者 |
| `RequireInternalToken`、`InternalTokenHeader` | 服務之間的 HTTP 路由 |
| `RateLimiter`、`Limit` | 限流 |
| `Client`、`NewClient`、`ClientOption`、`Refused`、`AsRefused` | 呼叫其他服務 |

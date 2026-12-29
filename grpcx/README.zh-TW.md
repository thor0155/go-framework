# grpcx：gRPC 兩端共用的慣例

[English](README.md)

`grpcx` 放的是 gRPC server 和它的 client 必須一致的約定，對應 [httpx](../httpx/README.zh-TW.md) 在 HTTP 上的角色：

- 用 status 雙向傳遞 errorx 錯誤碼；
- client 端區分「拒絕」與「結果不明」；
- 服務之間呼叫用的內部 token；
- `Dial`：套用以上慣例、並隨生命週期關閉的 client 連線。

server 端已由 [grpcserver](../grpcserver/README.zh-TW.md) 裝好；client 端使用 `Dial`。

## 錯誤：從 handler 到呼叫方

```mermaid
flowchart LR
    H["handler 回傳<br/>errorx.Errorf(code, msg)"] --> S["ToStatusError<br/>（server）"]
    S -->|"status + ErrorInfo{Reason: code}"| C["FromStatusError<br/>（client）"]
    C -->|"拒絕"| R["*grpcx.Refused<br/>errorx.GetCode(err) == code"]
    C -->|"結果不明"| U["包裝過的錯誤<br/>（Internal、Unavailable、逾時等）"]
```

server 端由 `ToStatusError` 把錯誤轉成 status：

| handler 回傳 | 呼叫方收到 |
|---|---|
| errorx 錯誤碼有註冊 gRPC 對應的錯誤 | 對應的 status、錯誤訊息，以及放在 `ErrorInfo` detail 裡的 errorx 錯誤碼（domain 為 `errorx`） |
| gRPC status（例如上游呼叫回來的 `*Refused`，直接往上傳） | 同一個 status，原封不動 |
| context 的錯誤，不論是否包裝過（`ctx.Err()`：呼叫的期限已過，或呼叫方已離開） | `DeadlineExceeded` 或 `Canceled`，不寫日誌：server 並沒有出錯 |
| 其他錯誤 | `Internal`、"internal error"；錯誤只寫在 server 的日誌，不會傳出去 |

通用的錯誤碼已經註冊好。應用程式自己的錯誤碼在啟動時註冊一次：

```go
const CodeInsufficientBalance errorx.ErrorCode = "InsufficientBalance"

func init() { grpcx.RegisterCode(CodeInsufficientBalance, codes.FailedPrecondition) }
```

| errorx 錯誤碼 | gRPC status |
|---|---|
| `InvalidRequest` | `InvalidArgument` |
| `Unauthorized`、`TokenExpired`、`InvalidToken` | `Unauthenticated` |
| `Forbidden` | `PermissionDenied` |
| `NotFound` | `NotFound` |
| `Conflict` | `FailedPrecondition` |
| `TooManyRequests` | `ResourceExhausted` |

client 端由 `FromStatusError`（`Dial` 已裝好）分類收到的結果：

| Status | 錯誤 | 意義 |
|---|---|---|
| `InvalidArgument`、`OutOfRange`、`Unauthenticated`、`PermissionDenied`、`NotFound`、`AlreadyExists`、`FailedPrecondition`、`Aborted`、`ResourceExhausted`、`Unimplemented` | `*grpcx.Refused` | server 沒有執行這次呼叫。`errorx.GetCode(err)` 是 server 的 errorx 錯誤碼；沒有的話，由 status 推導 |
| 其他（`Internal`、`Unknown`、`Unavailable`、`DeadlineExceeded`、`Canceled` 等） | 加上方法名稱包裝的 status | **結果不明**：呼叫可能已經執行了。請用同一個冪等鍵重試，或查證後補償 |

```go
_, err := wallets.Debit(ctx, req)
if r, ok := grpcx.AsRefused(err); ok {
	// 沒有執行：r.Status、r.ErrorCode、r.Message
	if errorx.GetCode(err) == CodeInsufficientBalance { ... }
} else if err != nil {
	// 結果不明：冪等重試或對帳
}
```

`*Refused` 本身也是 gRPC status，所以 server 直接回傳它時，上游的拒絕會以同樣的錯誤碼傳給自己的呼叫方。

## 內部 token

服務之間的呼叫都帶同一個共用密鑰，放在 metadata 的 `authorization: Bearer <token>`。

```go
// server（grpcserver.Interceptors）
grpcx.InternalTokenUnaryServerInterceptor(token)
grpcx.InternalTokenStreamServerInterceptor(token)

// client
grpcx.Dial("platform", addr, timeout, grpcx.WithInternalToken(token))
```

- token 以固定時間比對。缺少或錯誤時回覆 `PermissionDenied`（"forbidden"）。
- 設定的 token 是空字串時，所有呼叫都會被拒絕，所以忘了設定密鑰時是安全地全擋。
- health 與 reflection service 不需要 token，因為 probe 和工具會呼叫它們。
- token 以明文傳送：gRPC port 只能留在叢集內部。

## Dial

```go
cc, err := grpcx.Dial("platform", "dns:///platform:9090", 5*time.Second,
	grpcx.WithInternalToken(token), grpcx.WithMetrics(m))
wallets := walletv1.NewWalletServiceClient(cc)
```

`Dial(name, target, timeout, opts...)` 回傳 `*grpcx.ClientConn`。它內嵌 `*grpc.ClientConn`，也是名為 `grpc-client-<name>` 的 `obj.Closeable`：加進生命週期的物件清單，關閉時就會一起關閉。第一次呼叫之前不會建立連線。

| 內建 | 作用 |
|---|---|
| 明文 | 不使用 TLS：只能在叢集內部使用 |
| Round robin | target 用 `dns:///`（搭配 headless Service）時，呼叫會分散到所有位址 |
| `TimeoutUnaryClientInterceptor(timeout)` | 沒有 deadline 的 unary 呼叫套用 `timeout`；已有 deadline 的維持原本的 |
| `ErrorUnaryClientInterceptor()` | 即上面的 `FromStatusError` |
| Tracing | 在 opts 加上 tracing 的 `GRPCDialOption()` 時：每次呼叫一個 client span，它的 context 經由 metadata 傳到 server（[tracing](../tracing/README.zh-TW.md)） |

傳給 `Dial` 的 option 排在這些之後，是額外加上去的：

| Option | 作用 |
|---|---|
| `WithInternalToken(token)` | 每次呼叫都帶上內部 token |
| `WithMetrics(m)` | 在 [metrics](../metrics/README.zh-TW.md) 的 Registry 統計 unary 呼叫，記錄 server 回覆的原始狀態碼 |
| 任何 `grpc.DialOption` | 例如測試裡用的 `grpc.WithContextDialer` |

## API

| 名稱 | 端 | 用途 |
|---|---|---|
| `ToStatusError(err)` | server | 錯誤轉 status；內部錯誤時 `ok` 為 false |
| `RegisterCode(code, status)` | server | 把應用程式的 errorx 錯誤碼對應到 status |
| `ErrorUnaryServerInterceptor`、`ErrorStreamServerInterceptor` | server | 每次呼叫都套用 `ToStatusError`，並記錄內部錯誤 |
| `InternalTokenUnaryServerInterceptor`、`InternalTokenStreamServerInterceptor` | server | 要求內部 token |
| `FromStatusError(method, err)` | client | status 轉成 `*Refused` 或結果不明 |
| `Refused`、`AsRefused(err)` | client | 拒絕的錯誤型別，以及從錯誤中取出它的方法 |
| `Dial`、`ClientConn` | client | 連線 |
| `WithInternalToken`、`WithMetrics` | client | Dial 的 option |
| `TimeoutUnaryClientInterceptor`、`ErrorUnaryClientInterceptor` | client | Dial 用的 interceptor，供自己建立的連線使用 |
| `AuthorizationKey`、`ErrorDomain` | 兩端 | metadata 的 key 與 `ErrorInfo` 的 domain |

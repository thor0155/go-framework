# errorx：在錯誤上附加錯誤碼

[English](README.md)

`errorx` 在錯誤上附加一個字串錯誤碼。業務程式碼回傳帶錯誤碼的錯誤，完全不用管傳輸層。[httpx](../httpx/README.zh-TW.md) 把錯誤碼對應到 HTTP status，[grpcx](../grpcx/README.zh-TW.md) 對應到 gRPC status。client 依錯誤碼判斷，絕不依訊息內容判斷。

## 建立錯誤

```go
// 通用的錯誤，直接使用
return errorx.NotFoundError

// 錯誤碼加上 client 可以看的訊息
return errorx.Errorf(errorx.ErrorCodeConflict, "email already registered")

// 在別處來的錯誤上加錯誤碼，原本的錯誤（與 stack）保留給日誌
return errorx.WithCode(err, errorx.ErrorCodeNotFound)
```

應用程式自己的錯誤碼就是一般的常數。在啟動時為每種傳輸層各對應一次 status：

```go
const CodeInsufficientBalance errorx.ErrorCode = "InsufficientBalance"

func init() {
	httpx.RegisterStatus(CodeInsufficientBalance, http.StatusConflict)
	grpcx.RegisterCode(CodeInsufficientBalance, codes.FailedPrecondition)
}
```

## 讀取錯誤碼

`errorx.GetCode(err)` 會在層層包裝的錯誤中找出錯誤碼（`errors.As`）。沒有錯誤碼的錯誤視為 `Failure`，傳輸層會當成內部錯誤處理：client 收到 500 或 `Internal` 與 "internal error"，真正的錯誤只寫進日誌。

```go
if errorx.GetCode(err) == CodeInsufficientBalance { ... }
```

## 通用錯誤碼

| 錯誤碼 | 變數 | HTTP | gRPC |
|---|---|---|---|
| `Failure` | `FailureError` | 500 | `Internal` |
| `InvalidRequest` | `InvalidRequestError` | 400 | `InvalidArgument` |
| `Unauthorized` | `UnauthorizedError` | 401 | `Unauthenticated` |
| `TokenExpired` | `TokenExpiredError` | 401 | `Unauthenticated` |
| `InvalidToken` | `InvalidTokenError` | 401 | `Unauthenticated` |
| `Forbidden` | `ForbiddenError` | 403 | `PermissionDenied` |
| `NotFound` | `NotFoundError` | 404 | `NotFound` |
| `Conflict` | `ConflictError` | 409 | `FailedPrecondition` |
| `TooManyRequests` | `TooManyRequestsError` | 429 | `ResourceExhausted` |

## 訊息會被看到

帶錯誤碼的錯誤，訊息會傳給 client。請以 client 為對象撰寫：說明哪裡出錯，絕不能放查詢語句、密鑰或內部細節。若細節只想留在日誌，用 `WithCode` 包裝時要注意：client 看到的是被包裝錯誤的訊息，所以要先給它一個 client 可以看的訊息；或者改用 `Errorf`，細節自己寫進日誌。

## API

| 名稱 | 用途 |
|---|---|
| `ErrorCode` | 錯誤碼：一個字串 |
| `CodeError` | 有 `Code()` 的錯誤 |
| `Errorf(code, msg)` | 建立帶錯誤碼與 client 可看訊息的新錯誤 |
| `NewCodeError(code, msg)` | 同上，用於套件層級的錯誤變數 |
| `WithCode(err, code)` | 在既有錯誤上加錯誤碼 |
| `GetCode(err)` | 錯誤鏈中的錯誤碼，沒有就是 `Failure` |

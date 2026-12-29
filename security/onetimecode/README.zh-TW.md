# onetimecode：寄到某個位址的一次性驗證碼

[English](README.md)

`security/onetimecode` 保存程式寄出的一次性驗證碼，用來證明某人能收到某個位址的信：例如建立帳號時驗證 Email，或忘記密碼時重設。它不是第二因素：能讀那個信箱的人就拿得到驗證碼。第二因素請用 `security` 的 TOTP。

```go
codes := onetimecode.NewRedisStore(rdb.Client, "auth:",
	onetimecode.WithTTL(10*time.Minute), onetimecode.WithInvalidError(apierr.InvalidOTPError))

// 寄送：冷卻期間不寄任何東西，最後寄出的驗證碼仍然有效
if ok, err := codes.TakeCooldown(ctx, "register", email); err != nil || !ok {
	return err
}
code, err := codes.Issue(ctx, "register", email)
// ... 寄出 code

// 驗證
if err := codes.Verify(ctx, "register", email, input); err != nil {
	return err // 驗證失敗的錯誤，或 Redis 的錯誤
}
```

## 驗證碼的特性

- **隨機產生**：`security.RandomDigits`，預設 6 位數，來自 `crypto/rand`。
- **只存雜湊**：Redis 保存的是用途、對象與驗證碼一起算出的 SHA-256。讀得到 Redis 也拿不到驗證碼；一種用途（`register`）或一個對象的驗證碼，也不能拿去用在另一種用途（`reset`）或另一個位址。
- **計算嘗試次數**：每次檢查都算一次，不論對錯；而且在比對之前就先計數，整段在同一個 Lua script 裡完成，所以並發請求也無法試超過上限。超過上限驗證碼就刪除，要重新申請。6 位數加上 5 次嘗試，猜中的機率是二十萬分之一。
- **一次只有一個**：`Issue` 會取代同一用途與對象的上一個驗證碼，嘗試次數也重新計算。
- **只能用一次**：`Verify` 比對成功就刪除。`Check` 不刪，讓呼叫端在用掉驗證碼之前還能做其他檢查（例如帳號的密碼），之後再呼叫 `Consume`。
- **會過期**：預設 `Issue` 後 10 分鐘。

## 重寄冷卻

`TakeCooldown` 是帶過期時間的 `SET NX`（預設 1 分鐘）：每段冷卻時間只回傳一次 true。請在 `Issue` 之前呼叫。冷卻期間重寄不會寄出任何東西，已寄出的驗證碼也保持有效，所以連按兩次重寄的玩家，手上的信不會變成無效的驗證碼。它也限制了一個位址能收到多少信；每個 IP 的請求次數請另外限制（`httpx.RateLimiter`）。

## Key

每個 key 都以 store 的前綴開頭，所以只能存取自己前綴的 Redis 使用者也能使用：

| Key | 型別 | 內容 | 過期 |
|---|---|---|---|
| `<prefix>verify:<purpose>:<subject>` | hash | `h`：雜湊，`n`：嘗試次數 | `WithTTL` |
| `<prefix>verify_cd:<purpose>:<subject>` | string | 冷卻 | `WithCooldown` |

Lua script 會宣告驗證碼的 key，所以使用者需要它的讀寫權限。

## 選項

| 選項 | 預設 | |
|---|---|---|
| `WithTTL(d)` | 10 分鐘 | 驗證碼的有效時間 |
| `WithCooldown(d)` | 1 分鐘 | `TakeCooldown` 拒絕再次寄送的時間 |
| `WithMaxAttempts(n)` | 5 | 一個驗證碼允許的檢查次數，不論對錯 |
| `WithDigits(n)` | 6 | 驗證碼的位數 |
| `WithInvalidError(err)` | `ErrInvalidCode` | `Check` 與 `Verify` 驗證失敗時回傳的錯誤，例如程式自己的 API 錯誤 |

驗證碼錯誤與根本沒有驗證碼（從未寄出、過期、用過、嘗試次數用完），`Check` 與 `Verify` 回傳同一個錯誤，所以回應不會透露這個位址是否曾經收到驗證碼。

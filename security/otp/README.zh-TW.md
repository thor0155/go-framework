# otp：一次性密碼

[English](README.md)

`security/otp` 處理兩種一次性密碼：

- **TOTP**（RFC 6238），用作第二因素：驗證器 App 以它和 server 共用的密鑰加上時間算出驗證碼，不傳送任何東西。
- **寄送的驗證碼**（`Store`）：寄到某個位址的驗證碼，用來證明某人能收到那個位址的信，例如建立帳號時驗證 Email，或忘記密碼時重設。能讀那個信箱的人就拿得到驗證碼，所以它只證明信箱，不是第二因素。

兩種驗證碼的型別都是 `Code`（`type Code = string`）：使用者輸入的那串數字。

## TOTP

演算法由 [pquerna/otp](https://github.com/pquerna/otp) 實作；這個套件固定驗證器 App 預期的參數（HMAC-SHA1、6 位數、每 30 秒一步），並回傳驗證碼比對到的時間步，這是套件本身沒有提供的。

```go
secret, err := otp.NewTOTPSecret()                        // 160 bit 隨機值，base32
uri, err := otp.TOTPURI("Slot Demo", email, secret)       // otpauth://，用來產生 QR code
step, ok := otp.VerifyTOTP(secret, input, time.Now())     // 目前這一步，或前後各一步
```

| 函式 | |
|---|---|
| `NewTOTPSecret()` | 160 bit 的隨機密鑰，base32、不補等號：RFC 4226 建議的長度。存起來之前先加密（`security.SecretBox`） |
| `TOTPURI(issuer, account, secret)` | App 匯入用的 `otpauth://totp/` URI，通常顯示成 QR code。issuer 或帳號是空的，或密鑰不是 base32 時回傳錯誤 |
| `TOTPCode(secret, step)` | 某個時間步的驗證碼（測試用它產生驗證碼） |
| `TOTPStep(t)` | `t` 的時間步：Unix 秒數 / 30 |
| `VerifyTOTP(secret, code, now)` | `code` 是否為目前這一步，或前後各一步的驗證碼（時鐘會有誤差），以及是哪一步。以固定時間比較 |

**重放。** 一個驗證碼在它的 30 秒內有效，加上容許的誤差最多 90 秒。看到它被輸入的人，在這段時間內可以再用一次。請為每個使用者記錄 `VerifyTOTP` 回傳的時間步（例如一個 90 秒後過期的 Redis key），拒絕已經用過的時間步的驗證碼。

**嘗試次數。** 6 位數猜中的機率是百萬分之一，三個時間步就是百萬分之三。請在比對之前限制每個使用者的嘗試次數，和寄送的驗證碼一樣。

## 寄送的驗證碼

```go
codes := otp.NewRedisStore(rdb.Client, "auth:",
	otp.WithTTL(10*time.Minute), otp.WithInvalidError(apierr.InvalidOTPError))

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

### 驗證碼的特性

- **隨機產生**：`security.RandomDigits`，預設 6 位數，來自 `crypto/rand`。
- **只存雜湊**：Redis 保存的是用途、對象與驗證碼一起算出的 SHA-256。讀得到 Redis 也拿不到驗證碼；一種用途（`register`）或一個對象的驗證碼，也不能拿去用在另一種用途（`reset`）或另一個位址。
- **計算嘗試次數**：每次檢查都算一次，不論對錯；而且在比對之前就先計數，整段在同一個 Lua script 裡完成，所以並發請求也無法試超過上限。超過上限驗證碼就刪除，要重新申請。6 位數加上 5 次嘗試，猜中的機率是二十萬分之一。
- **一次只有一個**：`Issue` 會取代同一用途與對象的上一個驗證碼，嘗試次數也重新計算。
- **只能用一次**：`Verify` 比對成功就刪除。`Check` 不刪，讓呼叫端在用掉驗證碼之前還能做其他檢查（例如帳號的密碼），之後再呼叫 `Consume`。
- **會過期**：預設 `Issue` 後 10 分鐘。

### 重寄冷卻

`TakeCooldown` 是帶過期時間的 `SET NX`（預設 1 分鐘）：每段冷卻時間只回傳一次 true。請在 `Issue` 之前呼叫。冷卻期間重寄不會寄出任何東西，已寄出的驗證碼也保持有效，所以連按兩次重寄的玩家，手上的信不會變成無效的驗證碼。它也限制了一個位址能收到多少信；每個 IP 的請求次數請另外限制（`httpx.RateLimiter`）。

### Key

每個 key 都以 store 的前綴開頭，所以只能存取自己前綴的 Redis 使用者也能使用：

| Key | 型別 | 內容 | 過期 |
|---|---|---|---|
| `<prefix>verify:<purpose>:<subject>` | hash | `h`：雜湊，`n`：嘗試次數 | `WithTTL` |
| `<prefix>verify_cd:<purpose>:<subject>` | string | 冷卻 | `WithCooldown` |

Lua script 會宣告驗證碼的 key，所以使用者需要它的讀寫權限。

### 選項

| 選項 | 預設 | |
|---|---|---|
| `WithTTL(d)` | 10 分鐘 | 驗證碼的有效時間 |
| `WithCooldown(d)` | 1 分鐘 | `TakeCooldown` 拒絕再次寄送的時間 |
| `WithMaxAttempts(n)` | 5 | 一個驗證碼允許的檢查次數，不論對錯 |
| `WithDigits(n)` | 6 | 驗證碼的位數 |
| `WithInvalidError(err)` | `ErrInvalidCode` | `Check` 與 `Verify` 驗證失敗時回傳的錯誤，例如程式自己的 API 錯誤 |

驗證碼錯誤與根本沒有驗證碼（從未寄出、過期、用過、嘗試次數用完），`Check` 與 `Verify` 回傳同一個錯誤，所以回應不會透露這個位址是否曾經收到驗證碼。

# security：憑證相關的基本元件

[English](README.md)

`security` 提供各服務共用的憑證基本元件：

- 密碼雜湊；
- 給驗證器 App 使用的 TOTP；
- 靜態加密小型密鑰；
- 隨機 token 與驗證碼；
- 從檔案讀取密鑰。

它們是對知名演算法的輕薄包裝，並預先做好選擇，讓每個服務的做法一致。

## 密碼

```go
if !security.ValidatePasswordPolicy(pw) { // 8 到 128 個字元，含字母與數字
	return errorx.Errorf(CodeWeakPassword, "...")
}
hash, err := security.HashPassword(pw)
// $argon2id$v=19$m=19456,t=2,p=1$<salt>$<key>

ok, err := security.VerifyPassword(user.PasswordHash, pw)
```

- 雜湊使用 Argon2id，參數採 OWASP 的基準：19 MiB 記憶體、2 次迭代、1 條 lane，加上隨機 salt。以 PHC 格式儲存，格式中會記錄參數。
- `VerifyPassword` 使用雜湊中記錄的參數，所以日後提高參數也不會讓舊雜湊失效。比對以固定時間進行。無法解析的雜湊回傳 `ErrMalformedHash`。
- 成本刻意設在中等：每次登入都會在 server 上耗用這麼多記憶體，大量登入時才不會耗盡資源。
- 帳號不存在時，請呼叫 `BurnPasswordCheck(pw)`。它會花掉一次驗證的時間，讓回應時間無法透露哪些 email 有註冊。

## TOTP

```go
secret, _ := security.NewTOTPSecret()                      // 160 位元隨機值，base32
uri := security.TOTPURI("Slot Demo", user.Email, secret)   // otpauth://...，以 QR code 顯示

step, ok := security.VerifyTOTP(secret, code, time.Now())
if ok && step > user.LastTOTPStep { // 拒絕重複使用同一個驗證碼
	user.LastTOTPStep = step
}
```

- 依 RFC 6238，參數與驗證器 App 預期的一致：HMAC-SHA1、6 位數、每 30 秒一個 step。
- `VerifyTOTP` 接受 `now` 所在的 step 與前後各一個 step，容許 30 秒的時鐘誤差。它會回傳符合的 step。請記錄下來，並拒絕 step 不晚於記錄值的驗證碼，這樣每個驗證碼只能用一次。
- `TOTPCode(secret, step)` 與 `TOTPStep(t)` 可以計算驗證碼，供測試使用。
- secret 要以 `SecretBox` 加密後再儲存。

## 加密小型密鑰

```go
box, err := security.NewSecretBoxFromFile("/secrets/totp.key") // 32 bytes 的 base64
sealed, err := box.Seal([]byte(secret))                       // 儲存這個值
plain, err := box.Open(sealed)
```

`SecretBox` 使用 AES-256-GCM。加密後的值是隨機 nonce 加上密文與驗證 tag，所以內容被竄改時 `Open` 會失敗。用於 TOTP seed、金流商的簽章密鑰等；密碼不適用，密碼要做雜湊。用 `openssl rand -base64 32` 產生金鑰。

## 隨機值

| 函式 | 產生 | 用途 |
|---|---|---|
| `RandomToken(n)` | `n` bytes 的隨機值，URL-safe base64、不補 `=` | session 與 refresh token、信件中的連結 |
| `RandomDigits(n)` | 均勻分布的 `n` 位數字驗證碼 | 以信件寄送的驗證碼 |
| `RandomBytes(n)` | `n` bytes 的隨機值 | 金鑰、salt |
| `SHA256(parts...)` | 各段串接後的 SHA-256 | 只儲存 token 的摘要，不存 token 本身 |

全部來自 `crypto/rand`。

## 從檔案讀取密鑰

```go
token, err := security.ReadSecretFile("/secrets/internal_token")
```

密鑰以檔案掛載（Docker secrets、Kubernetes Secret），不以環境變數傳遞。`ReadSecretFile` 會去掉前後空白，並把空檔案視為錯誤，所以缺少密鑰時不會被當成空字串放行。

## API

| 名稱 | 用途 |
|---|---|
| `HashPassword`、`MustHashPassword`、`VerifyPassword`、`BurnPasswordCheck`、`ValidatePasswordPolicy`、`ErrMalformedHash`、`PasswordMinLen`、`PasswordMaxLen` | 密碼 |
| `NewTOTPSecret`、`TOTPURI`、`VerifyTOTP`、`TOTPCode`、`TOTPStep`、`TOTPDigits`、`TOTPPeriod` | TOTP |
| `SecretBox`、`NewSecretBox`、`NewSecretBoxFromFile` | 靜態加密 |
| `RandomToken`、`RandomDigits`、`RandomBytes`、`SHA256` | 隨機值與摘要 |
| `ReadSecretFile` | 從檔案讀取密鑰 |

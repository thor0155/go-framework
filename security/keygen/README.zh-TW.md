# keygen：以檔案存放的機密

[English](README.md)

`security/keygen` 產生程式要從檔案讀取的機密：金鑰對、隨機金鑰與 token、TOTP 金鑰、NATS 密碼與 NKEY。每個 `Apply` 方法**只在檔案還不存在時才建立**。程式每次啟動都可以把它需要的整組機密套用一次（例如開發環境的設定 task）；之後新增一個機密，也只會多出它那一個檔案。已經存在的檔案，例如已經加密了資料的金鑰，永遠不會被取代。

```go
g, err := keygen.NewFileGenerator(".secrets", keygen.WithLog(os.Stdout))
if err != nil {
	return err
}
for _, apply := range []func() error{
	func() error { return g.ApplyEd25519Pair("auth-jwt") },
	func() error { return g.ApplyRandomSecret("totp.key", 32) },
	func() error { return g.ApplyTOTPSecret("admin-bootstrap.totp") },
	func() error { return g.ApplyNATSPassword("nats-game.password") },
	func() error { return g.ApplyNATSUserNKey("nats-nack") },
} {
	if err := apply(); err != nil {
		return err
	}
}
```

## 方法

| 方法 | 檔案 | 內容 |
|---|---|---|
| `ApplyEd25519Pair(name)` | `name.key`、`name.pub` | Ed25519 金鑰對：私鑰為 PKCS #8 PEM，公鑰為 PKIX PEM（`authx` 簽發與驗證 JWT 用的就是它） |
| `ApplyRandomSecret(name, size)` | `name` | `size` 個隨機位元組（至少 16），base64 編碼並帶換行：例如 `security.SecretBox` 用的 AES-256 金鑰（32），或服務之間共用的 token |
| `ApplyTOTPSecret(name)` | `name` | TOTP 金鑰，以驗證器 app 接受的 base32 表示，帶換行 |
| `ApplyNATSPassword(name)` | `name` | 24 個隨機位元組的 hex，**不帶**換行：NATS server 的設定與服務都從環境變數整個讀進來 |
| `ApplyNATSUserNKey(name)` | `name.nkey`、`name.pub` | NATS 使用者 NKEY：client 登入用的 seed，以及 server 用來認得這個使用者的公鑰（不帶換行） |

金鑰對只要少了其中一個檔案，兩個都會重新產生：只剩一半的金鑰對沒有用處。

讀回這些檔案用 `security.ReadSecretFile`，它會去掉結尾的換行。

## 選項

- `WithLog(w)`：把建立的每個檔案名稱寫到 `w`（預設不寫），讓設定 task 顯示新增了什麼。
- `WithFileMode(mode)`：檔案的權限，預設 0644。掛進容器的檔案若容器的使用者不是 root，就必須讓它讀得到；0600 則只有擁有者能讀。目錄不存在時以 0755 建立，讓這樣的使用者能進入。

## 它不是什麼

這些是單一機器上的檔案，用於開發環境，以及新環境的第一組值。需要共用、輪替或稽核的機密，應該放在 secret store（Infisical、Vault、雲端的 secret manager）。程式仍可以先用 `keygen` 在暫存目錄產生新環境的第一組值，再放進 store。

`Generator` 介面讓程式可以有多種實作：檔案，或程式自己寫到其他地方的實作。

# authx：可撤銷的 access token

[English](README.md)

`authx` 負責簽發與驗證 access token。token 是以 Ed25519 簽章的 JWT，並帶有一個 token 版本號。

- 負責登入的服務持有私鑰，簽發 token。
- 其他服務只用公鑰驗證，不需要呼叫簽發端。
- 把某個 subject 的版本號加一，就能一次撤銷它所有尚未過期的 token，用於停權或修改密碼。

```mermaid
flowchart LR
    A["auth 服務<br/>Issuer（私鑰）"] -->|"access token<br/>sub、aud、exp、tv"| B["瀏覽器"]
    B -->|"Authorization: Bearer"| S["任何服務<br/>Verifier（公鑰）"]
    S -->|"sub 目前的版本？"| R[("Redis<br/>TokenVersionStore")]
    A -->|"停權、改密碼：<br/>SetVersion(sub, tv+1)"| R
```

## 簽發

```go
key, err := authx.LoadPrivateKey("/secrets/jwt_private.pem") // PKCS#8 PEM
issuer := authx.NewIssuer(key, "slot-demo-auth", "player", 15*time.Minute)

token, expiresAt, err := issuer.Issue("42", user.TokenVersion)
```

`Issue(subject, version)` 簽出的 token 包含以下 claim：

- `sub`：subject；
- `iss`、`aud`：issuer 設定的名稱；
- `iat`、`exp`：現在時間，以及現在加上 TTL；
- `jti`：token 的隨機 ID；
- `tv`：版本號。

TTL 應該設短，因為版本號沒變的話，token 會一直有效到過期為止。refresh token 由應用程式自行處理。

## 驗證

```go
pub, err := authx.LoadPublicKey("/secrets/jwt_public.pem") // PKIX PEM
versions := authx.NewRedisVersionStore(rdb.Client, "auth:tv:")
verifier := authx.NewVerifier(pub, "slot-demo-auth", "player", versions)

claims, err := verifier.Verify(ctx, raw)
id, err := claims.SubjectID() // 數字形式的 subject
```

在 gin 路由中，`httpx.RequireAuth(verifier)` 會做這件事並存入 claims（[httpx](../httpx/README.zh-TW.md)）。

`Verify` 依序檢查：

| 檢查 | 失敗時 |
|---|---|
| 簽章，只接受 EdDSA 演算法（宣稱 `none` 或 HMAC 的 token 一律拒絕） | `InvalidToken` |
| issuer，以及剛好一個 audience | `InvalidToken` |
| 過期時間，token 一定要有 | `TokenExpired` |
| `tv` 等於 store 中該 subject 目前的版本 | `InvalidToken` |

- store 裡沒有版本的 subject 一律拒絕。如果 Redis 被清空，所有人都要重新登入：這個檢查是安全地全擋。
- store 回傳的錯誤（例如 Redis 掛了）會原樣回傳，所以請求會失敗，而不是被放行。
- 一個 `Verifier` 只接受一個 audience。玩家與管理員使用不同的 audience（和金鑰），所以玩家的 token 永遠打不開後台。

## 撤銷

```go
// 停權或修改密碼時
user.TokenVersion++
save(user)
versions.SetVersion(ctx, "42", user.TokenVersion)
```

`SetVersion` 絕不會調低已存的版本：它在 Redis script 中執行，只有新值比較大時才寫入。所以和停權同時發生的登入，無法讓舊版本復活。版本號也要存一份在資料庫，並在簽發 token 時寫入 Redis，這樣 Redis 被清空後還能補回來。

`TokenVersionStore` 是一個介面。`RedisVersionStore` 把每個版本存在 `<prefix><subject>`，例如玩家的 `auth:tv:42`、管理員的 `admin:tv:7`。它每次呼叫時才取用 Redis client，因為 Redis 要到生命週期的 `Init` 才會連線。

## API

| 名稱 | 用途 |
|---|---|
| `NewIssuer(key, issuer, audience, ttl)`、`Issue`、`TTL` | 簽發 token |
| `NewVerifier(key, issuer, audience, versions)`、`Verify` | 驗證 token |
| `Claims`、`SubjectID` | claim：標準欄位與 `tv` |
| `TokenVersionStore`、`RedisVersionStore`、`NewRedisVersionStore` | 目前的版本 |
| `LoadPrivateKey`、`LoadPublicKey` | 從 PEM 檔讀取 Ed25519 金鑰（私鑰 PKCS#8、公鑰 PKIX） |

產生金鑰對：`openssl genpkey -algorithm ed25519 -out jwt_private.pem`，以及 `openssl pkey -in jwt_private.pem -pubout -out jwt_public.pem`。

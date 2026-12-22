# authx: access tokens that can be revoked

[繁體中文](README.zh-TW.md)

`authx` issues and verifies access tokens. They are JWTs signed with Ed25519 and carry a token version.

- The service that signs people in holds the private key and issues tokens.
- Every other service verifies tokens with the public key alone, so no call to the issuer is needed.
- Bumping a subject's version revokes all of its outstanding tokens at once, for a ban or a password change.

```mermaid
flowchart LR
    A["auth service<br/>Issuer (private key)"] -->|"access token<br/>sub, aud, exp, tv"| B["browser"]
    B -->|"Authorization: Bearer"| S["any service<br/>Verifier (public key)"]
    S -->|"current version of sub?"| R[("Redis<br/>TokenVersionStore")]
    A -->|"ban, password change:<br/>SetVersion(sub, tv+1)"| R
```

## Issuing

```go
key, err := authx.LoadPrivateKey("/secrets/jwt_private.pem") // PKCS#8 PEM
issuer := authx.NewIssuer(key, "slot-demo-auth", "player", 15*time.Minute)

token, expiresAt, err := issuer.Issue("42", user.TokenVersion)
```

`Issue(subject, version)` signs a token with these claims:

- `sub`: the subject;
- `iss` and `aud`: the issuer's names;
- `iat` and `exp`: now, and now plus the TTL;
- `jti`: a random ID of the token;
- `tv`: the version.

The TTL should be short, since a token stays valid until it expires unless its version changes. Refresh tokens are the application's own business.

## Verifying

```go
pub, err := authx.LoadPublicKey("/secrets/jwt_public.pem") // PKIX PEM
versions := authx.NewRedisVersionStore(rdb.Client, "auth:tv:")
verifier := authx.NewVerifier(pub, "slot-demo-auth", "player", versions)

claims, err := verifier.Verify(ctx, raw)
id, err := claims.SubjectID() // the subject as a number
```

In a gin route, `httpx.RequireAuth(verifier)` does this and stores the claims ([httpx](../httpx/README.md)).

`Verify` checks these things in this order:

| Check | Failure |
|---|---|
| The signature, with the algorithm EdDSA only (a token claiming `none` or HMAC is refused) | `InvalidToken` |
| The issuer, and exactly one audience | `InvalidToken` |
| The expiry, which a token must have | `TokenExpired` |
| `tv` equals the subject's current version in the store | `InvalidToken` |

- A subject with no version in the store is refused. If Redis is flushed, everyone signs in again: the check fails closed.
- An error from the store (Redis down) is returned as it is, so the request fails rather than going through.
- One `Verifier` accepts one audience. Players and admins use different audiences (and keys), so a player's token never opens the back office.

## Revoking

```go
// on a ban or a password change
user.TokenVersion++
save(user)
versions.SetVersion(ctx, "42", user.TokenVersion)
```

`SetVersion` never lowers a stored version: it runs in a Redis script that sets the value only when it is greater. A sign-in that races a ban therefore cannot bring an old version back. Keep the version in the database as well, and set it in Redis when a token is issued, so that a flushed Redis is filled again.

`TokenVersionStore` is an interface. `RedisVersionStore` keeps each version under `<prefix><subject>`, such as `auth:tv:42` for players and `admin:tv:7` for admins. It looks the Redis client up on each call, because Redis connects only during the lifecycle's `Init`.

## API

| Name | Use |
|---|---|
| `NewIssuer(key, issuer, audience, ttl)`, `Issue`, `TTL` | Issue tokens |
| `NewVerifier(key, issuer, audience, versions)`, `Verify` | Verify tokens |
| `Claims`, `SubjectID` | The claims: the registered ones and `tv` |
| `TokenVersionStore`, `RedisVersionStore`, `NewRedisVersionStore` | Current versions |
| `LoadPrivateKey`, `LoadPublicKey` | Ed25519 keys from PEM files (PKCS#8 private, PKIX public) |

Generate a key pair with `openssl genpkey -algorithm ed25519 -out jwt_private.pem` and `openssl pkey -in jwt_private.pem -pubout -out jwt_public.pem`.

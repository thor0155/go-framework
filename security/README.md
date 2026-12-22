# security: credential primitives

[繁體中文](README.zh-TW.md)

`security` holds the building blocks that the services share for credentials:

- password hashing;
- TOTP for authenticator apps;
- encryption of small secrets at rest;
- random tokens and codes;
- secrets read from files.

They are thin and opinionated wrappers over well-known algorithms, so every service makes the same choices.

## Passwords

```go
if !security.ValidatePasswordPolicy(pw) { // 8..128 characters, a letter and a digit
	return errorx.Errorf(CodeWeakPassword, "...")
}
hash, err := security.HashPassword(pw)
// $argon2id$v=19$m=19456,t=2,p=1$<salt>$<key>

ok, err := security.VerifyPassword(user.PasswordHash, pw)
```

- The hash is Argon2id with OWASP's baseline: 19 MiB of memory, 2 iterations, 1 lane, and a random salt. It is stored in the PHC format, which records its parameters.
- `VerifyPassword` uses the parameters stored in the hash, so they can be raised later without breaking old hashes. It compares in constant time. A hash it cannot parse is `ErrMalformedHash`.
- The cost is moderate on purpose: every login costs this much memory on the server, so a burst of logins must not exhaust it.
- When the account does not exist, call `BurnPasswordCheck(pw)`. It spends the time of one verification, so the response time does not tell which emails are registered.

## TOTP

```go
secret, _ := security.NewTOTPSecret()                      // 160 random bits, base32
uri := security.TOTPURI("Slot Demo", user.Email, secret)   // otpauth://..., shown as a QR code

step, ok := security.VerifyTOTP(secret, code, time.Now())
if ok && step > user.LastTOTPStep { // reject a replay of the same code
	user.LastTOTPStep = step
}
```

- RFC 6238 with the parameters authenticator apps expect: HMAC-SHA1, 6 digits, 30-second steps.
- `VerifyTOTP` accepts the step of `now` and the one on each side, which allows for 30 seconds of clock drift. It returns the step that matched. Record it, and refuse a code whose step is not later than the recorded one: a code then works only once.
- `TOTPCode(secret, step)` and `TOTPStep(t)` compute codes, for tests.
- Keep secrets encrypted at rest, with `SecretBox`.

## Encrypting small secrets

```go
box, err := security.NewSecretBoxFromFile("/secrets/totp.key") // base64 of 32 bytes
sealed, err := box.Seal([]byte(secret))                       // store this
plain, err := box.Open(sealed)
```

`SecretBox` is AES-256-GCM. A sealed value is the random nonce followed by the ciphertext and its tag, so tampering makes `Open` fail. Use it for TOTP seeds, providers' signing secrets and the like, not for passwords, which are hashed. Generate a key with `openssl rand -base64 32`.

## Random values

| Function | Gives | For |
|---|---|---|
| `RandomToken(n)` | `n` random bytes, URL-safe base64 without padding | Session and refresh tokens, links in mails |
| `RandomDigits(n)` | A uniformly random numeric code of `n` digits | Codes sent by mail |
| `RandomBytes(n)` | `n` random bytes | Keys, salts |
| `SHA256(parts...)` | The SHA-256 of the parts joined | Storing a token's digest instead of the token |

All come from `crypto/rand`.

## Secrets from files

```go
token, err := security.ReadSecretFile("/secrets/internal_token")
```

Secrets are mounted as files (Docker secrets, Kubernetes Secrets), not passed as environment variables. `ReadSecretFile` trims whitespace and treats an empty file as an error, so a missing secret cannot pass as an empty string.

## API

| Name | Use |
|---|---|
| `HashPassword`, `MustHashPassword`, `VerifyPassword`, `BurnPasswordCheck`, `ValidatePasswordPolicy`, `ErrMalformedHash`, `PasswordMinLen`, `PasswordMaxLen` | Passwords |
| `NewTOTPSecret`, `TOTPURI`, `VerifyTOTP`, `TOTPCode`, `TOTPStep`, `TOTPDigits`, `TOTPPeriod` | TOTP |
| `SecretBox`, `NewSecretBox`, `NewSecretBoxFromFile` | Encryption at rest |
| `RandomToken`, `RandomDigits`, `RandomBytes`, `SHA256` | Random values and digests |
| `ReadSecretFile` | Secrets from files |

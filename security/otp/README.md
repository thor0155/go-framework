# otp: one-time passwords

[繁體中文](README.zh-TW.md)

`security/otp` holds one-time passwords of two kinds:

- **TOTP** (RFC 6238), a second factor: an authenticator app derives a code from a secret it shares with the server and the time, and nothing is sent.
- **Codes that are sent** (`Store`): a code mailed to prove that someone holds an address, to verify an email when an account is made or to reset a forgotten password. Whoever reads the mailbox has the code, so it proves the mailbox and is no second factor.

A code, of either kind, is a `Code` (`type Code = string`): digits as a person types them.

## TOTP

The algorithm is [pquerna/otp](https://github.com/pquerna/otp)'s; this package fixes the parameters authenticator apps expect (HMAC-SHA1, 6 digits, 30-second steps) and returns the step a code matched, which the library does not.

```go
secret, err := otp.NewTOTPSecret()                        // 160 random bits, base32
uri, err := otp.TOTPURI("Slot Demo", email, secret)       // otpauth://, for a QR code
step, ok := otp.VerifyTOTP(secret, input, time.Now())     // the current step, or one before or after
```

| Function | |
|---|---|
| `NewTOTPSecret()` | A random 160-bit secret, base32 without padding: the size RFC 4226 recommends. Seal it before storing it (`security.SecretBox`) |
| `TOTPURI(issuer, account, secret)` | The `otpauth://totp/` URI an app imports, usually as a QR code. An error for an empty issuer or account, or a secret that is not base32 |
| `TOTPCode(secret, step)` | The code of a time step (tests make codes with it) |
| `TOTPStep(t)` | The time step of `t`: Unix seconds / 30 |
| `VerifyTOTP(secret, code, now)` | Whether `code` is the code of the current step, or of one before or after (clocks drift), and which. Compared in constant time |

**Replays.** A code stays valid for its 30 seconds and, with the drift allowed, up to 90. Whoever sees it typed can use it again within that time. Record the step `VerifyTOTP` returns per user (a Redis key that expires after 90 seconds, say) and refuse a code of a step already used.

**Attempts.** 6 digits are guessed one time in a million; three steps make that three. Limit the attempts per user before checking, as for the codes that are sent.

## Codes that are sent

```go
codes := otp.NewRedisStore(rdb.Client, "auth:",
	otp.WithTTL(10*time.Minute), otp.WithInvalidError(apierr.InvalidOTPError))

// sending: within the cooldown nothing is sent, and the code sent last stays valid
if ok, err := codes.TakeCooldown(ctx, "register", email); err != nil || !ok {
	return err
}
code, err := codes.Issue(ctx, "register", email)
// ... mail the code

// checking
if err := codes.Verify(ctx, "register", email, input); err != nil {
	return err // the invalid error, or Redis's
}
```

### What a code is

- **Random**, `security.RandomDigits`: 6 digits by default, from `crypto/rand`.
- **Stored as a hash.** Redis keeps the SHA-256 of purpose, subject and code, so reading Redis gives no code, and a code of one purpose (`register`) or subject never passes for another (`reset`, another address).
- **Counted attempts.** Every check counts, right or wrong, and the count rises before the comparison, in one Lua script, so concurrent requests cannot try more than the limit. Past the limit the code is deleted: the player asks for a new one. 6 digits and 5 attempts give a guess one chance in 200,000.
- **One at a time.** `Issue` replaces the previous code of the purpose and subject, and its count starts again.
- **Single use.** `Verify` deletes a code that matches. `Check` leaves it, for a caller that has more to check before it uses the code up (the password of the account, say): then `Consume`.
- **Expiring**, 10 minutes after `Issue` by default.

### The cooldown

`TakeCooldown` is a `SET NX` with an expiry (1 minute by default): it answers true once per cooldown. Call it before `Issue`. A resend within the cooldown then sends nothing and keeps the code already sent, so a player who presses resend twice is not left with a mail whose code no longer works. It also limits the mails one address can be sent; limit the requests per IP elsewhere (`httpx.RateLimiter`).

### Keys

Every key starts with the store's prefix, so a Redis user allowed only its own prefix can use it:

| Key | Type | Contents | Expiry |
|---|---|---|---|
| `<prefix>verify:<purpose>:<subject>` | hash | `h`: the hash, `n`: the attempts | `WithTTL` |
| `<prefix>verify_cd:<purpose>:<subject>` | string | the cooldown | `WithCooldown` |

The Lua script declares the code's key, so the user needs read and write on it.

### Options

| Option | Default | |
|---|---|---|
| `WithTTL(d)` | 10 minutes | how long a code is valid |
| `WithCooldown(d)` | 1 minute | how long `TakeCooldown` refuses another send |
| `WithMaxAttempts(n)` | 5 | checks a code allows, right or wrong |
| `WithDigits(n)` | 6 | the length of a code |
| `WithInvalidError(err)` | `ErrInvalidCode` | what `Check` and `Verify` return for a code that does not pass, such as the program's own API error |

`Check` and `Verify` give the same error for a wrong code and for none at all (never issued, expired, used, attempts used up), so a reply does not tell whether a code was ever sent to the address.

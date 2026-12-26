# keygen: secrets as files

[繁體中文](README.zh-TW.md)

`security/keygen` creates the secrets a program reads from files: key pairs, random keys and tokens, TOTP secrets, NATS passwords and NKEYs. Each `Apply` method **creates its file only when it is not there yet**. A program can apply the whole set it needs every time it starts (a development setup task, say), and adding a secret later only adds its file. A file that exists, perhaps a key that encrypts data already, is never replaced.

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

## Methods

| Method | Files | Contents |
|---|---|---|
| `ApplyEd25519Pair(name)` | `name.key`, `name.pub` | An Ed25519 key pair: the private key as PKCS #8 PEM, the public key as PKIX PEM (what `authx` signs and checks JWTs with) |
| `ApplyRandomSecret(name, size)` | `name` | `size` random bytes (16 at least), base64 with a line end: an AES-256 key for `security.SecretBox` (32), a token services share |
| `ApplyTOTPSecret(name)` | `name` | A TOTP secret, base32 as an authenticator app takes it, with a line end |
| `ApplyNATSPassword(name)` | `name` | 24 random bytes as hex, **without** a line end: a NATS server's config and a service read it from an environment variable whole |
| `ApplyNATSUserNKey(name)` | `name.nkey`, `name.pub` | A NATS user NKEY: the seed the client signs in with, and the public key (without a line end) the server knows the user by |

For a pair, either file missing makes both again: half a pair is useless.

`security.ReadSecretFile` reads such a file back, trimming the line end.

## Options

- `WithLog(w)`: names each file it creates on `w` (nothing by default), so a setup task shows what is new.
- `WithFileMode(mode)`: the files' mode, 0644 by default. Files mounted into a container whose user is not root must be readable to it; 0600 keeps them to their owner. The directory is made 0755 when missing, so that such a user can enter it.

## What it is not

These are files on one machine, for development setups and the first values of a new environment. Where secrets are shared, rotated or audited, a secret store holds them (Infisical, Vault, a cloud's secret manager). A program can still make a new environment's first values with `keygen` in a scratch directory, then put them in the store.

The `Generator` interface lets a program hold several implementations: files, or one of its own that writes elsewhere.

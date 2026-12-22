# logger: a zap logger from configuration

[繁體中文](README.zh-TW.md)

`logger` builds the process's [zap](https://github.com/uber-go/zap) logger from the `log` section of the configuration. Every framework package logs through it, under a name of its own (`http`, `grpc`, …).

```go
func GenLogger(helper config.ConfigHelper) (*zap.Logger, error) {
	wire.Build(logger.ProvideSet)
	return nil, nil
}
```

```yaml
log:
  level: ${LOG_LEVEL:info}   # debug, info, warn, error
```

| Key | Default | Meaning |
|---|---|---|
| `level` | `info` | The lowest level written. Any other value than the four fails startup |

The logger is zap's production configuration: one JSON object per line on standard error, with the time, level, caller and stack traces for errors. A log collector such as Loki can read it as it is.

## API

| Name | Use |
|---|---|
| `ProvideSet` | Wire set: `ProvideLogConfig` and `New` |
| `New(cfg)` | The logger |
| `LogConfig`, `ProvideLogConfig` | The configuration above |

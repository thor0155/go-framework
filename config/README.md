# config: YAML configuration and build information

[繁體中文](README.zh-TW.md)

`config` loads a service's YAML configuration with [viper](https://github.com/spf13/viper). Values can come from environment variables, with defaults written in the file. It also holds the build information (name, version, commit) that the build sets at link time.

## Loading

```go
helper, err := config.NewConfigHelper("./configs", "server", "local")
```

This reads `configs/server.yaml`, then merges `configs/server.local.yaml` over it if that file exists. The first file must exist, and the later ones are optional. Each package reads its own part:

```go
var cfg httpserver.HttpServerConfig
err := helper.UnmarshalKey("servers.http-server", &cfg)
```

`ConfigHelper` is the interface the framework's `Provide...Config` functions take. Wire gets it from `main` (see the [main README](../README.md)).

## Environment variables in values

```yaml
servers:
  http-server:
    port: ${HTTP_SERVER_PORT:8080}       # the variable, or 8080
    host: ${HTTP_SERVER_HOST}            # the variable, or empty
    trustedProxies: ${HTTP_TRUSTED_PROXIES:10.0.0.0/8,172.16.0.0/12}
```

| Rule | Example |
|---|---|
| `${NAME:default}` is replaced by the variable `NAME`, or `default` when it is unset **or empty** | `${PORT:8080}` with `PORT=` gives `8080` |
| `${NAME}` without a default gives an empty value when unset | |
| Only a value that is a placeholder from start to end is replaced, not one inside other text | `http://${HOST}:80` stays as written |
| A comma-separated string fills a list | `a,b,c` into `[]string{"a","b","c"}` |
| A duration string fills a `time.Duration` | `300s`, `1m30s` |

An empty variable falls back to the default, so a key that has a non-empty default cannot be set to empty through its variable. Leave such keys without a default, or set them in the YAML file.

## Build information

The build sets these with `-ldflags -X`:

```bash
go build -ldflags "\
  -X 'github.com/thor0155/go-framework/config.appName=my-service' \
  -X 'github.com/thor0155/go-framework/config.envName=production' \
  -X 'github.com/thor0155/go-framework/config.buildVersion=v1.2.3' \
  -X 'github.com/thor0155/go-framework/config.buildCommit=$(git rev-parse HEAD)' \
  -X 'github.com/thor0155/go-framework/config.buildTime=$(date -u +%FT%TZ)'" ./cmd/server
```

| Variable | Read with | Default |
|---|---|---|
| `appName` | `GetAppName()` | `app` |
| `envName` | `GetEnvName()` | `local` (`local`, `test`, `stage`, `production`) |
| `buildVersion` | `GetBuildVersion()` | `development` |
| `buildTime`, `buildCommit`, `buildBranch` | `GetBuildTime()`, `GetBuildCommit()`, `GetBuildBranch()` | empty |

`PrintAppInfo(logger)` logs them at startup.

`IsDebugging()` is true while `buildVersion` is still `development`, which is the case for a binary built without `-ldflags`. Among other things, `db` then logs every MySQL query. Release builds should set the version.

## API

| Name | Use |
|---|---|
| `NewConfigHelper(dir, major, minors...)`, `ConfigHelper` | Load the files and read parts of them |
| `Load(dir, names...)`, `NewConfigNames` | The same, as a `*viper.Viper` |
| `ParseEnvViperDecodeHook`, `CommonViperDecoder` | The `${...}`, list and duration decoding, for a viper of your own |
| `GetAppName`, `GetEnvName`, `GetBuildVersion`, `GetBuildTime`, `GetBuildCommit`, `GetBuildBranch`, `PrintAppInfo` | Build information |
| `IsDebugging` | A development build |

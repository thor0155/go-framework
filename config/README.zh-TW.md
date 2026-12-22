# config：YAML 設定與建置資訊

[English](README.md)

`config` 用 [viper](https://github.com/spf13/viper) 載入服務的 YAML 設定。值可以來自環境變數，預設值直接寫在檔案裡。它也保存建置時於連結階段設定的建置資訊（名稱、版本、commit）。

## 載入

```go
helper, err := config.NewConfigHelper("./configs", "server", "local")
```

這會讀取 `configs/server.yaml`，再把 `configs/server.local.yaml`（如果存在）合併上去。第一個檔案一定要存在，後面的可有可無。每個套件讀取自己的那一段：

```go
var cfg httpserver.HttpServerConfig
err := helper.UnmarshalKey("servers.http-server", &cfg)
```

框架的 `Provide...Config` 函式接收的就是 `ConfigHelper` 這個介面，wire 從 `main` 取得它（見[主 README](../README.md)）。

## 值裡的環境變數

```yaml
servers:
  http-server:
    port: ${HTTP_SERVER_PORT:8080}       # 環境變數，或 8080
    host: ${HTTP_SERVER_HOST}            # 環境變數，或空值
    trustedProxies: ${HTTP_TRUSTED_PROXIES:10.0.0.0/8,172.16.0.0/12}
```

| 規則 | 範例 |
|---|---|
| `${NAME:default}` 換成環境變數 `NAME`；沒設定**或是空字串**時用 `default` | `PORT=` 時，`${PORT:8080}` 得到 `8080` |
| 沒有預設的 `${NAME}`，沒設定時是空值 | |
| 只有整個值從頭到尾都是 placeholder 才會替換，夾在其他文字中的不會 | `http://${HOST}:80` 維持原樣 |
| 以逗號分隔的字串可以填入 list | `a,b,c` 變成 `[]string{"a","b","c"}` |
| 時間長度字串可以填入 `time.Duration` | `300s`、`1m30s` |

環境變數是空字串時會改用預設，所以有非空預設值的欄位，無法透過環境變數設成空值。這類欄位請不要給預設值，或直接在 YAML 檔裡設定。

## 建置資訊

建置時用 `-ldflags -X` 設定：

```bash
go build -ldflags "\
  -X 'github.com/thor0155/go-framework/config.appName=my-service' \
  -X 'github.com/thor0155/go-framework/config.envName=production' \
  -X 'github.com/thor0155/go-framework/config.buildVersion=v1.2.3' \
  -X 'github.com/thor0155/go-framework/config.buildCommit=$(git rev-parse HEAD)' \
  -X 'github.com/thor0155/go-framework/config.buildTime=$(date -u +%FT%TZ)'" ./cmd/server
```

| 變數 | 讀取方式 | 預設 |
|---|---|---|
| `appName` | `GetAppName()` | `app` |
| `envName` | `GetEnvName()` | `local`（`local`、`test`、`stage`、`production`） |
| `buildVersion` | `GetBuildVersion()` | `development` |
| `buildTime`、`buildCommit`、`buildBranch` | `GetBuildTime()`、`GetBuildCommit()`、`GetBuildBranch()` | 空值 |

`PrintAppInfo(logger)` 會在啟動時把它們寫進日誌。

`buildVersion` 還是 `development` 時，`IsDebugging()` 為 true；沒有用 `-ldflags` 建置的執行檔就是這種情況。這時 `db` 等套件會進入除錯模式，例如記錄每個 MySQL 查詢。正式版的建置要設定版本。

## API

| 名稱 | 用途 |
|---|---|
| `NewConfigHelper(dir, major, minors...)`、`ConfigHelper` | 載入檔案並讀取其中的段落 |
| `Load(dir, names...)`、`NewConfigNames` | 同上，回傳 `*viper.Viper` |
| `ParseEnvViperDecodeHook`、`CommonViperDecoder` | `${...}`、list 與時間長度的解碼，供自己的 viper 使用 |
| `GetAppName`、`GetEnvName`、`GetBuildVersion`、`GetBuildTime`、`GetBuildCommit`、`GetBuildBranch`、`PrintAppInfo` | 建置資訊 |
| `IsDebugging` | 是否為開發版建置 |

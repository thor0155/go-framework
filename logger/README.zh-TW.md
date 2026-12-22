# logger：依設定建立 zap logger

[English](README.md)

`logger` 依設定檔的 `log` 段落，建立整個 process 共用的 [zap](https://github.com/uber-go/zap) logger。框架的每個套件都透過它寫日誌，並各自加上名稱（`http`、`grpc` 等）。

```go
func GenLogger(helper config.ConfigHelper) (*zap.Logger, error) {
	wire.Build(logger.ProvideSet)
	return nil, nil
}
```

```yaml
log:
  level: ${LOG_LEVEL:info}   # debug、info、warn、error
```

| 欄位 | 預設 | 意義 |
|---|---|---|
| `level` | `info` | 寫入的最低等級。這四個以外的值會讓啟動失敗 |

logger 使用 zap 的 production 設定：輸出到 standard error，每行一個 JSON 物件，包含時間、等級、呼叫位置，錯誤還會附上 stack trace。Loki 等日誌收集器可以直接讀取。

## API

| 名稱 | 用途 |
|---|---|
| `ProvideSet` | wire set：`ProvideLogConfig` 與 `New` |
| `New(cfg)` | logger |
| `LogConfig`、`ProvideLogConfig` | 上面的設定 |

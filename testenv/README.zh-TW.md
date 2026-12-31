# testenv：整合測試用的 MySQL、PostgreSQL、Redis 與 NATS

[English](README.md)

`testenv` 啟動整合測試需要的容器：MySQL、PostgreSQL、Redis，以及開啟 JetStream 的 NATS。每個容器在一個測試執行檔中只啟動一次，而且要等到第一個測試要求時才啟動。容器來自 [testcontainers](https://golang.testcontainers.org) 的模組，會等到 server 就緒為止。

```go
var mysql = testenv.MySQL{Init: migrate} // 零值：mysql:8.4，空的資料庫 "test"
var rdb testenv.Redis

func TestMain(m *testing.M) {
	code := m.Run()
	mysql.Stop()
	rdb.Stop()
	os.Exit(code)
}

func TestDebit(t *testing.T) {
	db := mysql.DB(t)      // 第一次使用時啟動容器
	client := rdb.Client(t)
	...
}

func migrate(db *gorm.DB) error { // 只執行一次，在任何測試取得連線之前
	return gormigrate.New(db, gormigrate.DefaultOptions, migration.GetGormMigrations()).Migrate()
}
```

| 型別 | 提供 | 預設 image | 說明 |
|---|---|---|---|
| `MySQL` | `DB(t)`：以 root 連到資料庫 `test` 的 `*gorm.DB` | `mysql:8.4` | `Init` 會在新資料庫上執行一次（例如 migration）；出錯會讓測試失敗 |
| `Postgres` | `DB(t)`：以 superuser `postgres` 連到資料庫 `test` 的 `*gorm.DB` | `postgres:17-alpine` | `Init` 與 MySQL 相同；`Image` 可以用帶有擴充套件的 image，例如 `pgvector/pgvector:pg17` |
| `Redis` | `Client(t)`：`redis.UniversalClient` | `redis:7-alpine` | |
| `NATS` | `URL(t)`：`nats://host:port` | `nats:2-alpine` | 開啟 JetStream，資料存在容器的記憶體中，容器移除就消失 |

設定 `Image` 可以改用其他 image。連線與 client 會在測試結束時關閉。在 `TestMain` 呼叫 `Stop()` 會移除容器。

## 注意事項

- **跳過，而不是失敗。** 要求容器的測試，在 `-short` 模式或沒有 Docker 時會被跳過。`go test -short ./...` 只跑單元測試。
- **共用。** 同一個測試執行檔的所有測試共用相同的容器。需要乾淨資料表的測試要自己清除，或使用專屬的資料列（例如隨機的 email）。
- **啟動可能很慢。** 容器最多可以花 `testenv.StartupTimeout`（3 分鐘）就緒。模組本身只等 60 秒，但在 Docker Desktop 上，多個測試執行檔同時啟動容器時，全新的 MySQL 可能超過這個時間。
- **只用真的容器。** 啟動容器需要本機或 CI 上有 Docker，不做任何 mock。

## API

| 名稱 | 用途 |
|---|---|
| `MySQL`、`DB`、`Stop` | MySQL 資料庫 |
| `Postgres`、`DB`、`Stop` | PostgreSQL 資料庫 |
| `Redis`、`Client`、`Stop` | Redis server |
| `NATS`、`URL`、`Stop` | 開啟 JetStream 的 NATS server |
| `MySQLImage`、`PostgresImage`、`RedisImage`、`NATSImage` | 預設 image |
| `StartupTimeout` | 容器就緒的時限 |

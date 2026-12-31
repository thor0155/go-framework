# db：生命週期中的 MySQL、PostgreSQL、Redis 與 MongoDB

[English](README.md)

`db` 把資料庫連線做成生命週期的 component：

- MySQL（透過 gorm），以及 Redis（single、sentinel 或 cluster）；
- PostgreSQL（透過 gorm）在獨立的套件 [`db/postgres`](#postgresql)，MongoDB 在 [`db/mongodb`](#mongodb)，沒用到的程式就不必編譯它們的 driver；
- 各自由 YAML 設定，在第 1 階段、任何 server 啟動前建立連線，關閉時一併關閉。

它也提供 `Transaction`（遇到 deadlock 時重跑 MySQL 或 PostgreSQL 交易），以及把連線放進 `context.Context` 的輔助函式。

## 設定方式

```go
wire.Build(
	db.ProvideSet,      // MySQL 與 Redis 的設定與連線，以及 db.Objects
	tracing.ProvideSet, // MySQL 與 Redis 需要 tracing 的 binder；永遠不追蹤的程式用 tracing.DisabledSet
	...
	provideObjects,
)

func provideObjects(s *httpserver.HttpServer, dbs db.Objects) obj.Objects {
	return append(obj.Objects{s}, dbs...)
}
```

`db.ProvideSet` 一律建立兩種連線。設定中沒有 `active` 的不會註冊到生命週期，所以不會連線。service 只要取用自己需要的：

```go
func NewMembers(mysql db.MysqlDB, rdb db.RedisDB) *Members { ... }

func (m *Members) Get(ctx context.Context, id uint64) (*Member, error) {
	var mem Member
	err := m.mysql.Session().WithContext(ctx).Take(&mem, id).Error
	...
}
```

連線要等 `Init` 之後才存在，所以請保留 `MysqlDB` 或 `RedisDB`，在需要時才呼叫 `Client()` 或 `Session()`，不要在建構函式裡呼叫。同樣的原因，`httpx.NewRateLimiter` 接收的是 `rdb.Client` 這個函式。

## 設定檔

```yaml
components:
  db:
    mysql:
      active: ${DB_MYSQL_ACTIVE:true}
      host: ${DB_MYSQL_HOST:mysql}
      port: ${DB_MYSQL_PORT:3306}
      user: ${DB_MYSQL_USER:app}
      password: ${DB_MYSQL_PASSWORD:}
      dbname: ${DB_MYSQL_DBNAME:app_db}
      charset: utf8mb4
      parseTime: true            # DATETIME 轉成 time.Time
      loc: UTC
      maxOpenConns: 16
      maxIdleConns: 4
      connMaxLifetime: 300s
      connMaxIdleTime: 60s
      timeout: 5s                # 建立連線
      readTimeout: 10s
      writeTimeout: 10s
      debug: false               # 記錄每個查詢
    redis:
      active: ${DB_REDIS_ACTIVE:true}
      mode: single               # single / sentinel / cluster
      endpoints: [redis:6379]    # sentinel：各個 sentinel；cluster：各個節點
      masterName: mymaster       # 只有 sentinel 使用
      username: ""
      password: ""
      db: 0
      maxRetries: 3
      poolSize: 20
      minIdleConns: 5
      poolTimeout: 30s
    postgres:                    # 由 db/postgres 讀取
      active: ${DB_POSTGRES_ACTIVE:true}
      host: ${DB_POSTGRES_HOST:postgres}
      port: ${DB_POSTGRES_PORT:5432}
      user: ${DB_POSTGRES_USER:app}
      password: ${DB_POSTGRES_PASSWORD:}
      dbname: ${DB_POSTGRES_DBNAME:app_db}
      sslMode: prefer            # disable / allow / prefer / require / verify-ca / verify-full
      timeZone: UTC              # session 的時區，也是 timestamptz 轉成 time.Time 的時區
      maxOpenConns: 16
      maxIdleConns: 4
      connMaxLifetime: 300s
      connMaxIdleTime: 60s
      connectTimeout: 5s
      statementTimeout: 30s      # 空白：使用 server 自己的設定
      debug: false
    mongodb:                     # 由 db/mongodb 讀取
      active: false
      hosts: [mongo:27017]
      dbname: app_db
      replicaSet: ""
      readPreference: primary
      writeConcern: majority
```

| 資料庫 | 欄位空白時的預設 |
|---|---|
| MySQL | user `root`、host `localhost`、port `3306`、資料庫 `test`、charset `utf8mb4`；逾時：連線 5 秒、讀寫 10 秒。其餘欄位維持零值：沒有密碼、沒有連線池上限、連線沒有存活時間限制、`parseTime` 關閉、使用 driver 的時區（UTC） |
| PostgreSQL | user 與資料庫 `postgres`、host `localhost`、port `5432`、`sslMode` `prefer`、`timeZone` `UTC`、連線逾時 5 秒。其餘欄位維持零值：沒有連線池上限、連線沒有存活時間限制、使用 server 的語句逾時。沒設密碼時，pgx 會像 libpq 一樣讀取 `PGPASSWORD` 與 `~/.pgpass` |
| Redis | mode `single`；其他零值都採用 go-redis 自己的預設 |

## 連線與關閉

| 資料庫 | `Init`（第 1 階段） | 關閉時 |
|---|---|---|
| MySQL | 以 prepared statement 模式開啟 gorm 並 ping；`debug`（或 process 處於 debug 模式）會記錄每個查詢。密碼絕不寫入日誌 | —（連線池隨 process 結束） |
| PostgreSQL | 以 pgx 開啟 gorm 並 ping；`debug` 與 MySQL 相同。密碼絕不寫入日誌 | 關閉連線池 |
| Redis | 依 mode 連線並送出 `PING`；回覆不是 `PONG` 就啟動失敗 | 關閉 client 的連線（絕不送 `SHUTDOWN`，那會讓 Redis server 停止） |
| MongoDB | 連線並 ping primary | 中斷連線 |

連不上的資料庫會讓 `Init` 失敗，生命週期會在任何 server 開始接流量之前停止。

**Trace**：MySQL、PostgreSQL 與 Redis 會在使用時的 context 所屬的 trace 中記錄 client span（[tracing](../tracing/README.zh-TW.md)，啟用時）：gorm 請用 `WithContext(ctx)` 帶入請求的 context，Redis 指令則傳入它們的 `ctx`。
- MySQL：每條 SQL、交易的開始、commit 與 rollback，記錄原本的 SQL（值以 `?` 表示，絕不記錄值本身）；開啟連線、prepare statement 與讀取資料列不記錄。透過 gorm 底下的 [otelsql](https://github.com/XSAM/otelsql)。
- PostgreSQL：與 MySQL 相同，值以 `$1` 表示。
- Redis：每個指令與 pipeline，只記錄名稱，絕不記錄 key 與值。透過 [redisotel](https://github.com/redis/go-redis/tree/master/extra/redisotel)。
- 不在任何 trace 中的工作（例如 worker 輪詢資料表）不會開始新的 trace（見 [tracing](../tracing/README.zh-TW.md#取樣) 的 sampler）。

## 會重試的交易

InnoDB 遇到 deadlock 時會 rollback 其中一個交易，MySQL 手冊要求應用程式重試它。負載高時，即使每個交易都依合理順序鎖定，仍然會發生。PostgreSQL 遇到 deadlock，以及在較嚴格的隔離層級發生 serialization failure 時也一樣。`db.Transaction` 負責兩者的重試：

```go
err := db.Transaction(mysql.Session().WithContext(ctx), func(tx *gorm.DB) error {
	if err := tx.Create(&entry).Error; err != nil {
		return err
	}
	return tx.Model(&wallet).Update("balance", gorm.Expr("balance + ?", amount)).Error
})
```

- 它像 `gorm.DB.Transaction` 一樣在交易中執行 `fn`。交易因 MySQL 的 deadlock（1213）或等鎖逾時（1205），或 PostgreSQL 的 deadlock（40P01）或 serialization failure（40001）失敗時，會把整個交易重跑一次（`db.Retryable(err)` 用來判斷這些錯誤）。
- 預設總共執行 3 次（`db.TxAttempts(n)`）。第一次重試前等 10 ms（`db.TxBackoff(d)`），之後每次等待是前一次的 1.5 倍，並加上隨機抖動。context 結束時會提早停止等待。
- **`fn` 可能執行不只一次。** 在它回傳之前，不能對交易以外產生任何影響：不送訊息，也不改共用狀態。這類動作要寫進資料庫（[outbox](../outbox/README.zh-TW.md)），或在 `Transaction` 回傳之後才做。
- 如果已經在交易中，`fn` 只會在 savepoint 中執行一次。只有最外層的交易能重跑，所以錯誤會往上交給它。

## 把連線放進 context

```go
ctx = db.WithGorm(ctx, mysql.Session())
...
tx := db.GetGorm(ctx) // 已綁定 ctx
```

`WithGorm`、`WithRedis` 把連線存進 context，對應的 `Get...` 函式再把它取出來。`db.NewContext(parent)` 以方法提供同樣的功能：`WithGorm(...)` 會把 gorm session 綁定到這個 context，`GetGorm()` 取回它。

## PostgreSQL

PostgreSQL 在 `db/postgres` 套件：gorm 加上 [pgx](https://github.com/jackc/pgx)。`db` 套件不 import 它，所以沒用到 PostgreSQL 的程式不會編譯它的 driver。用到的程式再加上它的 set：

```go
wire.Build(
	db.ProvideSet,       // 給 Redis 用；Redis 與 MySQL 都不用時可以省略
	postgres.ProvideSet, // components.db.postgres、連線，以及 postgres.Objects
	tracing.ProvideSet,  // 它需要 tracing.SQLBinder
	...
)
```

| 名稱 | 用途 |
|---|---|
| `postgres.DB` | `Client()` 與 `Session()`，與 `MysqlDB` 相同 |
| `postgres.New`、`postgres.Config`、`postgres.NewConfig` | component 與它的設定 |
| `postgres.ProvideSet`、`postgres.Objects` | wire set，以及交給生命週期的 component |

- `db.Transaction`、`db.WithGorm` 與 `migrator` 命令使用它的 `*gorm.DB`，方式與 MySQL 相同（`migrator.GormProducerFunc` 就是 `postgresDB.Client`）。
- pgx 會自己 prepare 並快取語句，所以沒有開啟 gorm 的 `PrepareStmt`。
- `outbox` 只支援 MySQL。
- 測試用的容器是 [`testenv.Postgres`](../testenv/README.zh-TW.md)。

## MongoDB

MongoDB 在 `db/mongodb` 套件。`db` 套件不 import 它，所以只用 MySQL 與 Redis 的程式不會編譯 MongoDB 的 driver（約 50 個套件）。用到 MongoDB 的程式再加上它的 set：

```go
wire.Build(
	db.ProvideSet,
	mongodb.ProvideSet, // components.db.mongodb、連線，以及 mongodb.Objects
	...
)
```

| 名稱 | 用途 |
|---|---|
| `mongodb.DB` | `Client()`、`Database()`（設定的 `dbname`） |
| `mongodb.New`、`mongodb.Config`、`mongodb.NewConfig` | component 與它的設定 |
| `mongodb.ProvideSet`、`mongodb.Objects` | wire set，以及交給生命週期的 component |
| `mongodb.WithClient`、`mongodb.ClientFrom` | 把 client 放進 context（沒有時 `ClientFrom` 回傳 nil） |
| `mongodbtest.New` | 給測試用：在 `Init` 時以容器啟動的 `mongodb.DB`（testcontainers，`mongo:8`），資料庫為 `test`，`Close` 時停止 |

只有測試會 import `db/mongodb/mongodbtest`：它會編譯 testcontainers 與 Docker client，正式程式的執行檔不需要這些。MongoDB 的 migration 在 `migrator/mongomigrator` 套件。

## API

| 名稱 | 用途 |
|---|---|
| `ProvideSet`、`Objects` | wire set，以及交給生命週期的兩個 component（MySQL、Redis） |
| `MysqlDB` | `Client()` 是共用的 `*gorm.DB`；`Session()` 是在它上面開的新 session，不帶先前呼叫的條件 |
| `RedisDB` | `Client()` 是 `redis.UniversalClient`（single、sentinel 或 cluster） |
| `MySQLConfig`、`RedisConfig` | 上面的設定 |
| `Transaction`、`TxAttempts`、`TxBackoff`、`Retryable` | 會重試的交易 |
| `WithGorm`、`GetGorm`、`WithRedis`、`GetRedis`、`Context` | 把連線放進 context |
| `DatabasePhase` | 各資料庫（含 PostgreSQL 與 MongoDB）所在的生命週期階段（1） |

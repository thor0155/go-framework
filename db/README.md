# db: MySQL, Redis and MongoDB in the lifecycle

[繁體中文](README.zh-TW.md)

`db` makes the database connections lifecycle components:

- MySQL through gorm, and Redis (single, sentinel or cluster);
- MongoDB, in its own package [`db/mongodb`](#mongodb), so that a program without it does not build its driver;
- each configured from YAML, connected in phase 1 before any server starts, and closed at shutdown.

It also holds `Transaction`, which runs a MySQL transaction again after a deadlock, and helpers that carry connections in a `context.Context`.

## Setup

```go
wire.Build(
	db.ProvideSet,      // MySQL's and Redis's configs and connections, and db.Objects
	tracing.ProvideSet, // MySQL and Redis take tracing's binders; tracing.DisabledSet for a program that never traces
	...
	provideObjects,
)

func provideObjects(s *httpserver.HttpServer, dbs db.Objects) obj.Objects {
	return append(obj.Objects{s}, dbs...)
}
```

`db.ProvideSet` always builds all three. One that is not `active` in the configuration is not registered with the lifecycle, so it never connects. A service needs the ones it uses:

```go
func NewMembers(mysql db.MysqlDB, rdb db.RedisDB) *Members { ... }

func (m *Members) Get(ctx context.Context, id uint64) (*Member, error) {
	var mem Member
	err := m.mysql.Session().WithContext(ctx).Take(&mem, id).Error
	...
}
```

The connection exists only after `Init`, so keep the `MysqlDB` or `RedisDB` and call `Client()` or `Session()` when needed, not in a constructor. For the same reason `httpx.NewRateLimiter` takes `rdb.Client`, a function.

## Configuration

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
      parseTime: true            # DATETIME into time.Time
      loc: UTC
      maxOpenConns: 16
      maxIdleConns: 4
      connMaxLifetime: 300s
      connMaxIdleTime: 60s
      timeout: 5s                # to connect
      readTimeout: 10s
      writeTimeout: 10s
      debug: false               # log every query
    redis:
      active: ${DB_REDIS_ACTIVE:true}
      mode: single               # single / sentinel / cluster
      endpoints: [redis:6379]    # sentinel: the sentinels; cluster: the nodes
      masterName: mymaster       # sentinel only
      username: ""
      password: ""
      db: 0
      maxRetries: 3
      poolSize: 20
      minIdleConns: 5
      poolTimeout: 30s
    mongodb:                     # read by db/mongodb
      active: false
      hosts: [mongo:27017]
      dbname: app_db
      replicaSet: ""
      readPreference: primary
      writeConcern: majority
```

| Store | Defaults for empty fields |
|---|---|
| MySQL | user `root`, host `localhost`, port `3306`, database `test`, charset `utf8mb4`, timeouts 5 s to connect and 10 s to read and write. Everything else keeps its zero value: no password, no pool limits, no connection lifetime, `parseTime` off, the driver's location (UTC) |
| Redis | mode `single`; every other zero is go-redis's own default |

## Connecting and closing

| Store | `Init` (phase 1) | At shutdown |
|---|---|---|
| MySQL | Opens gorm with prepared statements and pings; `debug` (or the process in debug mode) logs every query. The password is never logged | — (the pool closes with the process) |
| Redis | Connects in its mode and sends `PING`; anything but `PONG` fails startup | Closes the client's connections (never `SHUTDOWN`, which would stop the server) |
| MongoDB | Connects and pings the primary | Disconnects |

A store that cannot be reached fails `Init`, and the lifecycle stops before any server takes traffic.

**Traces.** MySQL and Redis record client spans in the trace of the context they are used in ([tracing](../tracing/README.md), when it is on): give gorm the request's context with `WithContext(ctx)`, and Redis commands their `ctx`.
- MySQL: each statement, transaction begin, commit and rollback, with the SQL as written (`?` for the values, never the values); none for opening connections, preparing statements or reading rows. Through [otelsql](https://github.com/XSAM/otelsql), under gorm.
- Redis: each command and pipeline, by name only, never its keys or values. Through [redisotel](https://github.com/redis/go-redis/tree/master/extra/redisotel).
- Work outside any trace, such as a worker polling a table, starts no trace (see the sampler in [tracing](../tracing/README.md#sampling)).

## Transactions that retry

InnoDB resolves a deadlock by rolling back one of the transactions, and the MySQL manual asks applications to retry it. Under load, this happens even when every transaction locks in a sound order. `db.Transaction` does that retry:

```go
err := db.Transaction(mysql.Session().WithContext(ctx), func(tx *gorm.DB) error {
	if err := tx.Create(&entry).Error; err != nil {
		return err
	}
	return tx.Model(&wallet).Update("balance", gorm.Expr("balance + ?", amount)).Error
})
```

- It runs `fn` in a transaction, like `gorm.DB.Transaction`. When the transaction fails with a deadlock (1213) or a lock wait timeout (1205), it runs the whole transaction again (`db.Retryable(err)` tells these errors apart).
- By default it makes 3 attempts in all (`db.TxAttempts(n)`). It waits 10 ms before the first retry (`db.TxBackoff(d)`), and each later wait is 1.5 times longer, with jitter. The wait ends early when the context is done.
- **`fn` may run more than once.** Before it returns, it must have no effect outside the transaction: send no messages and change no shared state. Write such effects to the database (an [outbox](../outbox/README.md)), or do them after `Transaction` returns.
- Inside a transaction already, `fn` runs once, in a savepoint. Only the outermost transaction can run again, so the error goes up to it.

## Connections in a context

```go
ctx = db.WithGorm(ctx, mysql.Session())
...
tx := db.GetGorm(ctx) // bound to ctx
```

`WithGorm` and `WithRedis` store a connection in a context, and the matching `Get...` functions read it back. `db.NewContext(parent)` does the same with methods: `WithGorm(...)` binds the gorm session to the context, and `GetGorm()` returns it.

## MongoDB

MongoDB is package `db/mongodb`. Package `db` does not import it, so a program that uses only MySQL and Redis does not build the MongoDB driver (about 50 packages). A program with MongoDB adds its set:

```go
wire.Build(
	db.ProvideSet,
	mongodb.ProvideSet, // components.db.mongodb, the connection, and mongodb.Objects
	...
)
```

| Name | Use |
|---|---|
| `mongodb.DB` | `Client()`, `Database()` (the configured `dbname`) |
| `mongodb.New`, `mongodb.Config`, `mongodb.NewConfig` | The component and its configuration |
| `mongodb.ProvideSet`, `mongodb.Objects` | Wire set, and the component for the lifecycle |
| `mongodb.WithClient`, `mongodb.ClientFrom` | The client in a context (`ClientFrom` answers nil when there is none) |
| `mongodbtest.New` | For tests: a `mongodb.DB` in a container (testcontainers, `mongo:8`), started in `Init`, with the database `test`, stopped by `Close` |

Only tests import `db/mongodb/mongodbtest`: it builds testcontainers and the Docker client, which a program's binary does not need. The migrations of MongoDB are package `migrator/mongomigrator`.

## API

| Name | Use |
|---|---|
| `ProvideSet`, `Objects` | Wire set, and the two components (MySQL, Redis) for the lifecycle |
| `MysqlDB` | `Client()` the shared `*gorm.DB`; `Session()` a new session on it, without the conditions of earlier calls |
| `RedisDB` | `Client()` a `redis.UniversalClient` (single, sentinel or cluster) |
| `MySQLConfig`, `RedisConfig` | The configuration above |
| `Transaction`, `TxAttempts`, `TxBackoff`, `Retryable` | Transactions that retry |
| `WithGorm`, `GetGorm`, `WithRedis`, `GetRedis`, `Context` | Connections in a context |
| `DatabasePhase` | The lifecycle phase of the stores, MongoDB's included (1) |

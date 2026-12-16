# go-framework

Building blocks for Go backend services: an application lifecycle, configuration, data stores, an HTTP server and conventions, authentication, security primitives and a realtime messaging framework. Packages are wired together with [Wire](https://github.com/google/wire).

```bash
go get github.com/thor0155/go-framework@latest
```

Requires Go 1.27.5+.

## Packages

| Package | Purpose |
|---|---|
| `obj` | Application lifecycle: components, runners, servers and closeables, started and stopped in phase order ([README](obj/README.md)) |
| `config` | YAML configuration (viper) with `${ENV:default}` placeholders; build information set with `-ldflags` |
| `logger` | zap logger from configuration |
| `cmder` | cobra subcommands run as a lifecycle server |
| `migrator` | `migrate` subcommand for gormigrate (MySQL) and MongoDB migrations |
| `db` | MySQL (gorm), MongoDB and Redis connections as lifecycle components |
| `mq` | NATS connection and its JetStream context as a lifecycle component |
| `outbox` | Transactional outbox: write byte payloads in the business transaction, hand them to a Handler (JetStream, deduplicated by message ID, or your own) at least once; Store scopes give parts of a service their own topics and Worker; handled rows are purged |
| `httpserver` | gin engine as a lifecycle server: CORS, trusted proxies, route registration, health endpoints |
| `httpx` | HTTP conventions: response envelope, error code to status mapping, handler adapter, bearer and internal-token middleware, path parameters, Redis rate limiting (per IP or per subject), and a client for other services' envelope APIs |
| `errorx` | Error codes attached to errors |
| `authx` | Ed25519-signed JWT access tokens with a revocable token version |
| `security` | Password hashing, TOTP, secret encryption, random tokens, secret files |
| `realtime` | Transport-agnostic realtime messaging: WebSocket or WebTransport, NATS / Redis / local broker, presence ([README](realtime/README.md)) |
| `ticker` | Run a function periodically as a lifecycle server |
| `coroutine` | Run handlers over items phase by phase, concurrently within a phase |
| `testenv` | For tests: MySQL, Redis and NATS (JetStream) containers (the testcontainers modules) started once per test binary on first use, with an optional image and a one-time database Init such as migrations; skipped in `-short` mode or without Docker |
| `utils/...` | Small helpers: `cachetime`, `gormtool`, `mongotool`, `nettool`, `slicetool` |

## Getting started

A service built on go-framework is a set of Wire providers plus a short `main`. This example is an HTTP service backed by MySQL:

```
my-service/
├── cmd/server/
│   ├── main.go         # loads config and logger, builds and runs the lifecycle
│   └── wire.go         # Wire injectors (wire_gen.go is generated from it)
├── configs/
│   ├── server.yaml         # base configuration
│   └── server.local.yaml   # merged on top when the environment is "local"
└── internal/handler/
    └── hello.go
```

### main.go

```go
package main

import (
	"github.com/thor0155/go-framework/config"
	"go.uber.org/zap"
)

func main() {
	// Reads configs/server.yaml, then merges configs/server.<env>.yaml on top.
	// The environment name is set at build time (see Build information).
	configHelper, err := config.NewConfigHelper("./configs", "server", config.GetEnvName())
	if err != nil {
		panic(err)
	}

	log, err := GenLogger(configHelper)
	if err != nil {
		panic(err)
	}
	defer log.Sync()

	config.PrintAppInfo(log) // app name, environment, version, commit

	lifecycle, err := GenLifecycle(log, configHelper)
	if err != nil {
		log.Error("gen lifecycle", zap.Error(err))
		return
	}

	// Blocks until SIGINT/SIGTERM, then shuts everything down in order.
	if err := lifecycle.Run(); err != nil {
		log.Fatal("lifecycle stopped with error", zap.Error(err))
	}
}
```

The logger is built on its own, before the lifecycle, so that errors raised while the lifecycle is wired can still be logged.

### wire.go

```go
//go:build wireinject

package main

import (
	"my-service/internal/handler"

	"github.com/google/wire"
	"github.com/thor0155/go-framework/config"
	"github.com/thor0155/go-framework/db"
	"github.com/thor0155/go-framework/httpserver"
	"github.com/thor0155/go-framework/logger"
	"github.com/thor0155/go-framework/obj"
	"go.uber.org/zap"
)

func GenLogger(configHelper config.ConfigHelper) (*zap.Logger, error) {
	wire.Build(logger.ProvideSet)
	return nil, nil
}

func GenLifecycle(log *zap.Logger, configHelper config.ConfigHelper) (*obj.Lifecycle, error) {
	wire.Build(
		db.ProvideSet,         // MySQL, MongoDB, Redis: components in phase 1
		httpserver.ProvideSet, // gin engine and HTTP server
		handler.ProvideSet,    // the service's routes
		obj.LifecycleWithObjectsWireSet,
		obj.ProvideEmptyLifecycleOptions,
		provideObjects,
	)
	return nil, nil
}

// provideObjects lists everything the lifecycle runs.
func provideObjects(s *httpserver.HttpServer, dbs db.Objects) obj.Objects {
	return append(obj.Objects{s}, dbs...)
}
```

Run `wire ./cmd/server` to generate `wire_gen.go`.

### Routes

`httpserver` collects every `httpserver.RouterRegistry` provided as `httpserver.RouterRegistries`:

```go
package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/wire"
	"github.com/thor0155/go-framework/db"
	"github.com/thor0155/go-framework/httpserver"
)

var ProvideSet = wire.NewSet(NewHello, ProvideRouterRegistries)

type Hello struct{ mysql db.MysqlDB }

func NewHello(mysql db.MysqlDB) *Hello { return &Hello{mysql: mysql} }

func (h *Hello) Register(r *gin.RouterGroup) {
	r.GET("/hello", func(c *gin.Context) {
		var now string
		// Session is called per request: the connection opens later, in Init.
		if err := h.mysql.Session().WithContext(c).Raw("SELECT NOW()").Scan(&now).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"hello": "world", "db_time": now})
	})
}

func ProvideRouterRegistries(h *Hello) httpserver.RouterRegistries {
	return httpserver.RouterRegistries{h}
}
```

`db.MysqlDB` comes from `db.ProvideSet`. Wire builds every object before the lifecycle runs, and the MySQL connection only opens in `Init`. So keep the `db.MysqlDB` and call `Session()` when a request arrives; a `*gorm.DB` taken in a constructor would be nil. Every server also answers `/healthz`, `/readyz` and `/livez`.

For a transaction that concurrent requests can contend on, use `db.Transaction` in place of `gorm.DB.Transaction`: it runs the whole transaction again when MySQL rolls it back for a deadlock (1213) or a lock wait timeout (1205), three tries in all by default, waiting with exponential backoff and jitter ([cenkalti/backoff](https://github.com/cenkalti/backoff)) in between. The function may run more than once, so it must have no effect outside the transaction; inside a transaction already, it runs once and the error goes up to the outermost one.

```go
err := db.Transaction(h.mysql.Session().WithContext(ctx), func(tx *gorm.DB) error {
	// lock, read, write
	return nil
})
```

### configs/server.yaml

```yaml
log:
  level: ${LOG_LEVEL:info}

components:
  db:
    mysql:
      active: true
      host: ${DB_MYSQL_HOST:localhost}
      port: ${DB_MYSQL_PORT:3306}
      user: ${DB_MYSQL_USER:app}
      password: ${DB_MYSQL_PASSWORD:}
      dbname: ${DB_MYSQL_DBNAME:app_db}
      parseTime: true # scan DATETIME columns into time.Time
      loc: UTC
    mongodb:
      active: false
    redis:
      active: false

servers:
  http-server:
    port: ${HTTP_SERVER_PORT:8080}
```

`${NAME:default}` reads an environment variable and falls back to the default. Stores with `active: false` are not registered with the lifecycle.

For the order in which objects start and stop, and how to write your own components, runners and servers, see the [obj README](obj/README.md).

## Build information

`config` reads the application name, environment and build details from variables set at link time:

```bash
go build -ldflags "-X 'github.com/thor0155/go-framework/config.appName=my-service' \
  -X 'github.com/thor0155/go-framework/config.buildVersion=v1.2.3'" ./cmd/server
```

## Developing

```bash
task check     # gofmt, go vet, go test (what CI runs)
```

Tests that need MySQL, Redis or NATS start a container with `testenv` on first use, so they need Docker; `go test -short ./...` skips them. Tests assert with testify (`require` and `assert`) rather than helpers of their own.

To work on the framework and a service together, point the service's `go.work` at a local checkout:

```
use (
    .
    ../go-framework
)
```

## Versioning

Releases follow [semantic versioning](https://semver.org/) with git tags (`v0.x.y`). Until `v1.0.0`, a minor version may contain breaking changes; release notes on GitHub say what changed and how to upgrade.

## License

[MIT](LICENSE)

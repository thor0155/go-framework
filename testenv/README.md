# testenv: MySQL, PostgreSQL, Redis and NATS for integration tests

[繁體中文](README.zh-TW.md)

`testenv` starts the containers that integration tests need: MySQL, PostgreSQL, Redis, and NATS with JetStream. Each container starts once per test binary, and only when a test first asks for it. The containers come from the [testcontainers](https://golang.testcontainers.org) modules, which wait until the server is ready.

```go
var mysql = testenv.MySQL{Init: migrate} // zero value: mysql:8.4, empty database "test"
var rdb testenv.Redis

func TestMain(m *testing.M) {
	code := m.Run()
	mysql.Stop()
	rdb.Stop()
	os.Exit(code)
}

func TestDebit(t *testing.T) {
	db := mysql.DB(t)      // starts the container on first use
	client := rdb.Client(t)
	...
}

func migrate(db *gorm.DB) error { // runs once, before any test gets a connection
	return gormigrate.New(db, gormigrate.DefaultOptions, migration.GetGormMigrations()).Migrate()
}
```

| Type | Gives | Default image | Notes |
|---|---|---|---|
| `MySQL` | `DB(t)`: a `*gorm.DB` on the database `test`, as root | `mysql:8.4` | `Init` runs once on the new database (migrations, say); an error fails the tests |
| `Postgres` | `DB(t)`: a `*gorm.DB` on the database `test`, as the superuser `postgres` | `postgres:17-alpine` | `Init` as MySQL's; `Image` may be one with extensions, such as `pgvector/pgvector:pg17` |
| `Redis` | `Client(t)`: a `redis.UniversalClient` | `redis:7-alpine` | |
| `NATS` | `URL(t)`: `nats://host:port` | `nats:2-alpine` | JetStream on, in the container's memory: gone with it |

Set `Image` to use another image. Connections and clients close when the test ends. `Stop()`, from `TestMain`, removes the container.

## What to know

- **Skipped, not failed.** A test that asks for a container is skipped in `-short` mode and when Docker is unavailable. `go test -short ./...` runs the unit tests alone.
- **Shared.** Every test of the binary shares the same containers. A test that needs a clean table clears it itself, or uses rows of its own (a random email, say).
- **Slow start.** A container may take `testenv.StartupTimeout` (3 minutes) to get ready. The modules wait 60 seconds, which a fresh MySQL can exceed on Docker Desktop while several test binaries start their containers at once.
- **Containers only.** Starting a container needs Docker on the machine or in CI. Nothing is mocked.

## API

| Name | Use |
|---|---|
| `MySQL`, `DB`, `Stop` | A MySQL database |
| `Postgres`, `DB`, `Stop` | A PostgreSQL database |
| `Redis`, `Client`, `Stop` | A Redis server |
| `NATS`, `URL`, `Stop` | A NATS server with JetStream |
| `MySQLImage`, `PostgresImage`, `RedisImage`, `NATSImage` | The default images |
| `StartupTimeout` | How long a container may take to get ready |

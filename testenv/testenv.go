// Package testenv starts the MySQL, PostgreSQL, Redis and NATS containers that
// integration tests need, once per test binary and only when a test asks for
// one. The containers come from the testcontainers modules (mysql,
// postgres, redis, nats), which wait until the server is ready. Tests that ask are skipped in
// -short mode and when Docker is unavailable.
//
//	var mysql = testenv.MySQL{Init: migrate} // zero value: mysql:8.4, empty database
//
//	func TestMain(m *testing.M) { code := m.Run(); mysql.Stop(); os.Exit(code) }
//
//	func TestX(t *testing.T) { db := mysql.DB(t); ... }
//
// The containers are shared by every test of the binary: tests that need a
// clean table must clear it themselves.
package testenv

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
	"github.com/testcontainers/testcontainers-go/wait"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Default images.
const (
	MySQLImage    = "mysql:8.4"
	PostgresImage = "postgres:17-alpine"
	RedisImage    = "redis:7-alpine"
	NATSImage     = "nats:2-alpine"
)

// StartupTimeout is how long a container may take to get ready. The modules
// wait 60 seconds, which a fresh MySQL can exceed on Docker Desktop while
// several test binaries start theirs at once.
var StartupTimeout = 3 * time.Minute

// startupTimeout gives the module's wait strategy StartupTimeout. The
// modules set a wait.ForAll with a 60-second deadline; another strategy is
// left as it is.
func startupTimeout() testcontainers.CustomizeRequestOption {
	return func(req *testcontainers.GenericContainerRequest) error {
		if ms, ok := req.WaitingFor.(*wait.MultiStrategy); ok {
			ms.WithDeadline(StartupTimeout)
		}
		return nil
	}
}

// env is a container started on first use and shared by the tests.
type env struct {
	once sync.Once
	c    testcontainers.Container
	addr string // how to reach it: a DSN or a URL
	err  error  // it did not start or get ready: tests fail
}

// start runs the container once, with run returning it and its address, and
// returns the address. It skips the test in -short mode and when Docker is
// unavailable.
func (e *env) start(t *testing.T, run func(ctx context.Context) (testcontainers.Container, string, error)) string {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test skipped in -short mode")
	}
	testcontainers.SkipIfProviderIsNotHealthy(t)
	e.once.Do(func() { e.c, e.addr, e.err = run(context.Background()) })
	if e.err != nil {
		t.Fatal(e.err)
	}
	return e.addr
}

func (e *env) stop() {
	if e.c != nil {
		_ = e.c.Terminate(context.Background())
	}
}

func image(set, def string) string {
	if set == "" {
		return def
	}
	return set
}

// MySQL is a lazily started MySQL container with an empty database named
// "test", reached as root.
type MySQL struct {
	// Image is the container image; empty means MySQLImage.
	Image string
	// Init, when set, runs once on the new database before any test gets a
	// connection, to migrate it for example. An error fails the tests.
	Init func(db *gorm.DB) error

	env
}

// DB returns a connection to the database, starting the container on first
// use. The connection is closed when the test ends.
func (m *MySQL) DB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := m.start(t, func(ctx context.Context) (testcontainers.Container, string, error) {
		c, err := tcmysql.Run(ctx, image(m.Image, MySQLImage), startupTimeout(),
			tcmysql.WithUsername("root"), tcmysql.WithPassword("test"), tcmysql.WithDatabase("test"))
		if err != nil {
			return c, "", err
		}
		dsn, err := c.ConnectionString(ctx, "parseTime=true", "loc=UTC", "charset=utf8mb4")
		if err != nil || m.Init == nil {
			return c, dsn, err
		}
		db, err := open(mysql.Open(dsn))
		if err != nil {
			return c, "", err
		}
		defer closeDB(db)
		return c, dsn, m.Init(db)
	})
	db, err := open(mysql.Open(dsn))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDB(db) })
	return db
}

func open(dialector gorm.Dialector) (*gorm.DB, error) {
	return gorm.Open(dialector, &gorm.Config{Logger: logger.Discard})
}

func closeDB(db *gorm.DB) {
	if sql, err := db.DB(); err == nil {
		_ = sql.Close()
	}
}

// Stop removes the container, if one was started. Call it from TestMain.
func (m *MySQL) Stop() { m.stop() }

// Postgres is a lazily started PostgreSQL container with an empty database
// named "test", reached as the superuser "postgres".
type Postgres struct {
	// Image is the container image; empty means PostgresImage. An image with
	// extensions, such as pgvector/pgvector:pg17, works too.
	Image string
	// Init, when set, runs once on the new database before any test gets a
	// connection, to migrate it for example. An error fails the tests.
	Init func(db *gorm.DB) error

	env
}

// DB returns a connection to the database, starting the container on first
// use. The connection is closed when the test ends.
func (p *Postgres) DB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := p.start(t, func(ctx context.Context) (testcontainers.Container, string, error) {
		c, err := tcpostgres.Run(ctx, image(p.Image, PostgresImage),
			tcpostgres.WithUsername("postgres"), tcpostgres.WithPassword("test"), tcpostgres.WithDatabase("test"),
			// The module does not wait. The image starts the server twice: once
			// to create the database, then for good.
			testcontainers.WithWaitStrategy(
				wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
				wait.ForListeningPort("5432/tcp")),
			startupTimeout())
		if err != nil {
			return c, "", err
		}
		dsn, err := c.ConnectionString(ctx, "sslmode=disable", "timezone=UTC")
		if err != nil || p.Init == nil {
			return c, dsn, err
		}
		db, err := open(postgres.Open(dsn))
		if err != nil {
			return c, "", err
		}
		defer closeDB(db)
		return c, dsn, p.Init(db)
	})
	db, err := open(postgres.Open(dsn))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDB(db) })
	return db
}

// Stop removes the container, if one was started. Call it from TestMain.
func (p *Postgres) Stop() { p.stop() }

// Redis is a lazily started Redis container.
type Redis struct {
	// Image is the container image; empty means RedisImage.
	Image string

	env
}

// Client returns a client of the server, starting the container on first use.
// The client is closed when the test ends.
func (r *Redis) Client(t *testing.T) redis.UniversalClient {
	t.Helper()
	url := r.start(t, func(ctx context.Context) (testcontainers.Container, string, error) {
		c, err := tcredis.Run(ctx, image(r.Image, RedisImage), startupTimeout())
		if err != nil {
			return c, "", err
		}
		url, err := c.ConnectionString(ctx)
		return c, url, err
	})
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	c := redis.NewClient(opts)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// Stop removes the container, if one was started. Call it from TestMain.
func (r *Redis) Stop() { r.stop() }

// NATS is a lazily started NATS server with JetStream enabled (in the
// container's memory-backed filesystem; it is gone with the container).
type NATS struct {
	// Image is the container image; empty means NATSImage.
	Image string

	env
}

// URL returns the server's URL, nats://host:port, starting the container on
// first use.
func (n *NATS) URL(t *testing.T) string {
	t.Helper()
	return n.start(t, func(ctx context.Context) (testcontainers.Container, string, error) {
		c, err := tcnats.Run(ctx, image(n.Image, NATSImage), startupTimeout()) // the module enables JetStream (-js)
		if err != nil {
			return c, "", err
		}
		url, err := c.ConnectionString(ctx)
		return c, url, err
	})
}

// Stop removes the container, if one was started. Call it from TestMain.
func (n *NATS) Stop() { n.stop() }

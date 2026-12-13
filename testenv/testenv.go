// Package testenv starts the MySQL and Redis containers that integration
// tests need (testcontainers), once per test binary and only when a test asks
// for one. Tests that ask are skipped in -short mode and when Docker is
// unavailable.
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
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Default images.
const (
	MySQLImage = "mysql:8.4"
	RedisImage = "redis:7-alpine"
	NATSImage  = "nats:2-alpine"
)

type env struct {
	once sync.Once
	c    testcontainers.Container
	err  error // the container did not start: tests skip
	fail error // it started but did not get ready: tests fail
}

func (e *env) start(t *testing.T, req testcontainers.ContainerRequest, ready func(endpoint string) error) string {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test skipped in -short mode")
	}
	e.once.Do(func() {
		ctx := context.Background()
		e.c, e.err = testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{ContainerRequest: req, Started: true})
		if e.err != nil {
			return
		}
		ep, err := e.c.Endpoint(ctx, "")
		if err == nil {
			err = ready(ep)
		}
		e.fail = err
	})
	if e.err != nil {
		t.Skipf("docker unavailable: %v", e.err)
	}
	if e.fail != nil {
		t.Fatalf("%s: %v", req.Image, e.fail)
	}
	ep, err := e.c.Endpoint(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	return ep
}

func (e *env) stop() {
	if e.c != nil {
		_ = e.c.Terminate(context.Background())
	}
}

// retry calls f until it succeeds or d passes.
func retry(d time.Duration, f func() error) error {
	deadline := time.Now().Add(d)
	for {
		err := f()
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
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

// mysqlDSN is the data source name of the database at endpoint.
func mysqlDSN(endpoint string) string {
	return fmt.Sprintf("root:test@tcp(%s)/test?parseTime=true&loc=UTC&charset=utf8mb4", endpoint)
}

// DB returns a connection to the database, starting the container on first
// use. The connection is closed when the test ends.
func (m *MySQL) DB(t *testing.T) *gorm.DB {
	t.Helper()
	image := m.Image
	if image == "" {
		image = MySQLImage
	}
	ep := m.start(t, testcontainers.ContainerRequest{
		Image:        image,
		ExposedPorts: []string{"3306/tcp"},
		Env:          map[string]string{"MYSQL_ROOT_PASSWORD": "test", "MYSQL_DATABASE": "test"},
		WaitingFor:   wait.ForListeningPort("3306/tcp").WithStartupTimeout(3 * time.Minute),
	}, func(ep string) error {
		// the port opens before MySQL accepts logins (init runs a temporary server)
		db, err := open(ep)
		if err != nil {
			return err
		}
		sql, _ := db.DB()
		defer sql.Close()
		if err := retry(time.Minute, sql.Ping); err != nil {
			return err
		}
		if m.Init != nil {
			return m.Init(db)
		}
		return nil
	})
	db, err := open(ep)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sql, err := db.DB(); err == nil {
			_ = sql.Close()
		}
	})
	return db
}

func open(endpoint string) (*gorm.DB, error) {
	return gorm.Open(mysql.Open(mysqlDSN(endpoint)), &gorm.Config{Logger: logger.Discard})
}

// Stop removes the container, if one was started. Call it from TestMain.
func (m *MySQL) Stop() { m.stop() }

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
	image := r.Image
	if image == "" {
		image = RedisImage
	}
	ep := r.start(t, testcontainers.ContainerRequest{
		Image:        image,
		ExposedPorts: []string{"6379/tcp"},
		WaitingFor:   wait.ForListeningPort("6379/tcp"),
	}, func(ep string) error {
		c := redis.NewClient(&redis.Options{Addr: ep})
		defer c.Close()
		return retry(30*time.Second, func() error { return c.Ping(context.Background()).Err() })
	})
	c := redis.NewClient(&redis.Options{Addr: ep})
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
	image := n.Image
	if image == "" {
		image = NATSImage
	}
	ep := n.start(t, testcontainers.ContainerRequest{
		Image:        image,
		Cmd:          []string{"-js"},
		ExposedPorts: []string{"4222/tcp"},
		WaitingFor:   wait.ForLog("Server is ready"),
	}, func(ep string) error {
		return retry(30*time.Second, func() error {
			c, err := nats.Connect("nats://" + ep)
			if err == nil {
				c.Close()
			}
			return err
		})
	})
	return "nats://" + ep
}

// Stop removes the container, if one was started. Call it from TestMain.
func (n *NATS) Stop() { n.stop() }

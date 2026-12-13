package testenv

import (
	"context"
	"os"
	"sync/atomic"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"gorm.io/gorm"
)

var (
	inits    atomic.Int32
	mysqlEnv = MySQL{Init: func(db *gorm.DB) error {
		inits.Add(1)
		return db.Exec("CREATE TABLE seeded (id INT PRIMARY KEY)").Error
	}}
	redisEnv Redis
	natsEnv  NATS
)

func TestMain(m *testing.M) {
	code := m.Run()
	mysqlEnv.Stop()
	redisEnv.Stop()
	natsEnv.Stop()
	os.Exit(code)
}

func TestMySQLInitRunsOnce(t *testing.T) {
	for range 2 {
		db := mysqlEnv.DB(t)
		var n int64
		if err := db.Table("seeded").Count(&n).Error; err != nil {
			t.Fatal(err)
		}
	}
	if got := inits.Load(); got != 1 {
		t.Fatalf("Init ran %d times, want 1", got)
	}
}

func TestMySQLDefaultImage(t *testing.T) {
	db := mysqlEnv.DB(t)
	var version string
	if err := db.Raw("SELECT VERSION()").Scan(&version).Error; err != nil {
		t.Fatal(err)
	}
	if len(version) < 3 || version[:3] != "8.4" {
		t.Fatalf("version %q, want 8.4", version)
	}
}

func TestRedisClient(t *testing.T) {
	c := redisEnv.Client(t)
	if err := c.Set(context.Background(), "k", "v", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if v := redisEnv.Client(t).Get(context.Background(), "k").Val(); v != "v" {
		t.Fatalf("got %q, want v", v)
	}
}

func TestNATSJetStream(t *testing.T) {
	nc, err := nats.Connect(natsEnv.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := js.AccountInfo(context.Background()); err != nil {
		t.Fatalf("jetstream not enabled: %v", err)
	}
}

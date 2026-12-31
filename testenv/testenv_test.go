package testenv

import (
	"context"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"gorm.io/gorm"
)

var (
	inits    atomic.Int32
	mysqlEnv = MySQL{Init: func(db *gorm.DB) error {
		inits.Add(1)
		return db.Exec("CREATE TABLE seeded (id INT PRIMARY KEY)").Error
	}}
	pgInits     atomic.Int32
	postgresEnv = Postgres{Init: func(db *gorm.DB) error {
		pgInits.Add(1)
		return db.Exec("CREATE TABLE seeded (id INT PRIMARY KEY)").Error
	}}
	redisEnv Redis
	natsEnv  NATS
)

func TestMain(m *testing.M) {
	code := m.Run()
	mysqlEnv.Stop()
	postgresEnv.Stop()
	redisEnv.Stop()
	natsEnv.Stop()
	os.Exit(code)
}

func TestMySQLInitRunsOnce(t *testing.T) {
	for range 2 {
		var n int64
		require.NoError(t, mysqlEnv.DB(t).Table("seeded").Count(&n).Error)
	}
	assert.EqualValues(t, 1, inits.Load(), "Init runs once")
}

func TestMySQLDefaultImage(t *testing.T) {
	var version string
	require.NoError(t, mysqlEnv.DB(t).Raw("SELECT VERSION()").Scan(&version).Error)
	assert.Regexp(t, `^8\.4`, version)
}

func TestPostgresInitRunsOnce(t *testing.T) {
	for range 2 {
		var n int64
		require.NoError(t, postgresEnv.DB(t).Table("seeded").Count(&n).Error)
	}
	assert.EqualValues(t, 1, pgInits.Load(), "Init runs once")
}

func TestPostgresDefaultImage(t *testing.T) {
	var version string
	require.NoError(t, postgresEnv.DB(t).Raw("SHOW server_version").Scan(&version).Error)
	assert.Regexp(t, `^17\.`, version)
}

func TestRedisClient(t *testing.T) {
	ctx := context.Background()
	require.NoError(t, redisEnv.Client(t).Set(ctx, "k", "v", 0).Err())
	assert.Equal(t, "v", redisEnv.Client(t).Get(ctx, "k").Val())
}

func TestNATSJetStream(t *testing.T) {
	nc, err := nats.Connect(natsEnv.URL(t))
	require.NoError(t, err)
	defer nc.Close()
	js, err := jetstream.New(nc)
	require.NoError(t, err)
	_, err = js.AccountInfo(context.Background())
	assert.NoError(t, err, "JetStream is enabled")
}

// silent is a container whose logs never say it is ready.
type silent struct{ wait.StrategyTarget }

func (silent) Logs(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

func (silent) State(context.Context) (*container.State, error) {
	return &container.State{Running: true}, nil
}

// The modules' 60-second wait becomes StartupTimeout.
func TestStartupTimeout(t *testing.T) {
	defer func(d time.Duration) { StartupTimeout = d }(StartupTimeout)
	StartupTimeout = 200 * time.Millisecond
	req := &testcontainers.GenericContainerRequest{}
	require.NoError(t, testcontainers.WithWaitStrategy(wait.ForLog("ready")).Customize(req))
	require.NoError(t, startupTimeout().Customize(req))

	start := time.Now()
	err := req.WaitingFor.WaitUntilReady(context.Background(), silent{})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 10*time.Second, "waited StartupTimeout, not 60 seconds")
}

package realtime

import (
	"os"
	"testing"

	"github.com/thor0155/go-framework/testenv"
)

// The Redis and NATS servers of the integration tests, shared by the tests
// of the package (testenv).
var (
	redisEnv testenv.Redis
	natsEnv  testenv.NATS
)

func TestMain(m *testing.M) {
	code := m.Run()
	redisEnv.Stop()
	natsEnv.Stop()
	os.Exit(code)
}

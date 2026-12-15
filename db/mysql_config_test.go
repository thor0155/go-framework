package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMySQLConfigApplyDefaults(t *testing.T) {
	cfg := MySQLConfig{Host: "mysql", Port: 3307, Timeout: "1s"}
	cfg.ApplyDefaults()

	// Set fields are kept.
	assert.Equal(t, "mysql", cfg.Host)
	assert.Equal(t, 3307, cfg.Port)
	assert.Equal(t, "1s", cfg.Timeout)
	// Fields left out get their defaults.
	assert.Equal(t, defaultMysqlUserName, cfg.User)
	assert.Equal(t, defaultMysqlDatabase, cfg.DBName)
	assert.Equal(t, defaultMysqlCharset, cfg.Charset)
	assert.Equal(t, defaultMysqlReadTimeout, cfg.ReadTimeout)
	assert.Equal(t, defaultMysqlWriteTimeout, cfg.WriteTimeout)
}

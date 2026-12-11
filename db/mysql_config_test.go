package db

import "testing"

func TestMySQLConfigApplyDefaults(t *testing.T) {
	cfg := MySQLConfig{Host: "mysql", Port: 3307, Timeout: "1s"}
	cfg.ApplyDefaults()

	// Set fields are kept.
	if cfg.Host != "mysql" || cfg.Port != 3307 || cfg.Timeout != "1s" {
		t.Errorf("set fields changed: host %q, port %d, timeout %q", cfg.Host, cfg.Port, cfg.Timeout)
	}
	// Fields left out get their defaults.
	if cfg.User != defaultMysqlUserName || cfg.DBName != defaultMysqlDatabase || cfg.Charset != defaultMysqlCharset {
		t.Errorf("user %q, dbname %q, charset %q: want defaults", cfg.User, cfg.DBName, cfg.Charset)
	}
	if cfg.ReadTimeout != defaultMysqlReadTimeout || cfg.WriteTimeout != defaultMysqlWriteTimeout {
		t.Errorf("readTimeout %q, writeTimeout %q: want defaults", cfg.ReadTimeout, cfg.WriteTimeout)
	}
}

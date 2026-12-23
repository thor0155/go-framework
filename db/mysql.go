package db

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/XSAM/otelsql"
	"github.com/cockroachdb/errors"
	"github.com/thor0155/go-framework/config"
	"github.com/thor0155/go-framework/obj"
	"github.com/thor0155/go-framework/tracing"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

const DSN_FORMAT = "%s:%s@tcp(%s:%d)/%s?charset=%s&parseTime=%t&loc=%s&timeout=%s&readTimeout=%s&writeTimeout=%s"

type MysqlDB interface {
	obj.Component
	obj.Phaseable
	Client() *gorm.DB
	Session() *gorm.DB
}

type mysqlDB struct {
	logger *zap.Logger
	client *gorm.DB
	conn   *sql.DB
	cfg    *MySQLConfig
	name   string
}

func (s *mysqlDB) Active() bool {
	return s.cfg.Active
}

func (m *mysqlDB) Phase() int {
	return DatabasePhase
}

func (s *mysqlDB) Init() (err error) {
	cfg := s.cfg
	var maxLifeTime, maxIdleTime time.Duration
	if cfg.ConnMaxLifetime != "" {
		if maxLifeTime, err = time.ParseDuration(cfg.ConnMaxLifetime); err != nil {
			return errors.WithStack(err)
		}
	}
	if cfg.ConnMaxIdleTime != "" {
		if maxIdleTime, err = time.ParseDuration(cfg.ConnMaxIdleTime); err != nil {
			return errors.WithStack(err)
		}
	}
	maxIdleConns, maxOpenConns := cfg.MaxIdleConns, cfg.MaxOpenConns
	username, password := cfg.User, cfg.Password

	dsn := fmt.Sprintf(DSN_FORMAT,
		username, password, cfg.Host, cfg.Port, cfg.DBName, cfg.Charset, cfg.ParseTime, cfg.Loc, cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout)
	// never log the password
	s.logger.Sugar().Debugf("dsn: %s", strings.Replace(dsn, ":"+password+"@", ":***@", 1))

	// refer https://github.com/go-sql-driver/mysql#dsn-data-source-name for details
	sqlDB, err := openSQL(dsn)
	if err != nil {
		return errors.WithStack(err)
	}
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB}), &gorm.Config{
		// SkipDefaultTransaction: true,
		PrepareStmt: true,
	})
	if err != nil {
		_ = sqlDB.Close()
		return errors.WithStack(err)
	}
	if config.IsDebugging() || s.cfg.Debug {
		db = db.Debug()
	}
	raw, err := db.DB()
	if err != nil {
		err = errors.WithStack(err)
		return
	}
	raw.SetConnMaxLifetime(maxLifeTime)
	s.logger.Sugar().Debugf("maxLifeTime: %v", maxLifeTime)
	raw.SetConnMaxIdleTime(maxIdleTime)
	s.logger.Sugar().Debugf("maxIdleTime: %v", maxIdleTime)
	raw.SetMaxIdleConns(maxIdleConns)
	s.logger.Sugar().Debugf("maxIdleConns: %d", maxIdleConns)
	if maxOpenConns > 0 {
		raw.SetMaxOpenConns(maxOpenConns)
		s.logger.Sugar().Debugf("maxOpenConns: %d", maxOpenConns)
	}
	s.client = db
	return
}

// create a new session mode
func (s *mysqlDB) Session() *gorm.DB {
	return s.client.Session(&gorm.Session{NewDB: true})
}

func (s *mysqlDB) Client() *gorm.DB {
	return s.client
}

func (s *mysqlDB) Name() string {
	return s.name
}

// new mysql db
func NewMysqlDB(cfg *MySQLConfig, logger *zap.Logger) MysqlDB {
	name := "mysql"
	svc := &mysqlDB{
		cfg:    cfg,
		name:   name,
		logger: logger.Named(name),
	}
	return svc
}

// openSQL opens the database, traced when the process traces (package
// tracing, initialized before the databases): each statement, transaction
// begin, commit and rollback is then a client span in the trace of the
// context it runs in (gorm's WithContext), the SQL recorded with ? for the
// values, never the values. Opening connections, preparing statements and
// reading rows get none. Untraced, it is the plain driver, with no cost.
func openSQL(dsn string) (*sql.DB, error) {
	if !tracing.Enabled() {
		return sql.Open("mysql", dsn)
	}
	return otelsql.Open("mysql", dsn,
		otelsql.WithAttributes(semconv.DBSystemNameMySQL),
		otelsql.WithSpanOptions(otelsql.SpanOptions{
			OmitConnResetSession: true, OmitConnPrepare: true, OmitRows: true, OmitConnectorConnect: true,
		}))
}

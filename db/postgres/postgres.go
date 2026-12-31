package postgres

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/thor0155/go-framework/config"
	"github.com/thor0155/go-framework/db"
	"github.com/thor0155/go-framework/obj"
	"github.com/thor0155/go-framework/tracing"
	"go.uber.org/zap"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// DB is the PostgreSQL component: a gorm connection pool opened on Init.
type DB interface {
	obj.Component
	obj.Closeable
	obj.Phaseable
	Client() *gorm.DB
	Session() *gorm.DB
}

type postgresDB struct {
	logger  *zap.Logger
	client  *gorm.DB
	cfg     *Config
	tracing tracing.SQLBinder
	name    string
}

// Active implements [DB].
func (p *postgresDB) Active() bool { return p.cfg.Active }

// Phase implements [DB].
func (p *postgresDB) Phase() int { return db.DatabasePhase }

// Name implements [DB].
func (p *postgresDB) Name() string { return p.name }

// Client is the shared connection.
func (p *postgresDB) Client() *gorm.DB { return p.client }

// Session is a new session on the connection, without the conditions of
// earlier calls.
func (p *postgresDB) Session() *gorm.DB {
	return p.client.Session(&gorm.Session{NewDB: true})
}

// connConfig is cfg as pgx takes it, and the location of its time zone.
func connConfig(cfg *Config) (*pgx.ConnConfig, *time.Location, error) {
	loc, err := time.LoadLocation(cfg.TimeZone)
	if err != nil {
		return nil, nil, errors.WithStack(err)
	}
	// a URL, so that no value needs escaping by hand
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(cfg.User, cfg.Password),
		Host:     net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		Path:     "/" + cfg.DBName,
		RawQuery: url.Values{"sslmode": {cfg.SSLMode}}.Encode(),
	}
	cc, err := pgx.ParseConfig(u.String()) // its error does not show the password
	if err != nil {
		return nil, nil, errors.WithStack(err)
	}
	cc.ConnectTimeout = cfg.ConnectTimeout
	cc.RuntimeParams["timezone"] = cfg.TimeZone
	if cfg.StatementTimeout > 0 {
		cc.RuntimeParams["statement_timeout"] = strconv.FormatInt(max(cfg.StatementTimeout.Milliseconds(), 1), 10)
	}
	return cc, loc, nil
}

// Init implements [DB].
func (p *postgresDB) Init() error {
	cfg := p.cfg
	cc, loc, err := connConfig(cfg)
	if err != nil {
		return err
	}
	// never log the password
	p.logger.Debug("connect", zap.String("host", cfg.Host), zap.Int("port", cfg.Port),
		zap.String("user", cfg.User), zap.String("dbname", cfg.DBName), zap.String("sslMode", cfg.SSLMode))

	sqlDB := p.tracing.OpenSQL(stdlib.GetConnector(*cc, stdlib.OptionAfterConnect(func(_ context.Context, c *pgx.Conn) error {
		// pgx scans timestamptz in the process's local zone unless told
		c.TypeMap().RegisterType(&pgtype.Type{
			Name: "timestamptz", OID: pgtype.TimestamptzOID, Codec: &pgtype.TimestamptzCodec{ScanLocation: loc},
		})
		return nil
	})), "postgresql")
	sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	sqlDB.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)
	sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	if cfg.MaxOpenConns > 0 {
		sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	}

	// No PrepareStmt: pgx prepares and caches statements on each connection,
	// and drops the ones a schema change made stale. Open pings.
	client, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	if err != nil {
		_ = sqlDB.Close()
		return errors.WithStack(err)
	}
	if config.IsDebugging() || cfg.Debug {
		client = client.Debug()
	}
	p.client = client
	return nil
}

// Close implements [DB].
func (p *postgresDB) Close(context.Context) error {
	if p.client == nil {
		return nil
	}
	sqlDB, err := p.client.DB()
	if err != nil {
		return errors.WithStack(err)
	}
	return errors.WithStack(sqlDB.Close())
}

// New is the component of cfg (components.db.postgres); it connects on Init,
// through tr (package tracing): traced when tracing is active, the plain
// driver otherwise. nil means tracing.Disabled.
func New(cfg *Config, tr tracing.SQLBinder, logger *zap.Logger) DB {
	if tr == nil {
		tr = tracing.Disabled()
	}
	name := "postgres"
	return &postgresDB{
		cfg:     cfg,
		tracing: tr,
		name:    name,
		logger:  logger.Named(name),
	}
}

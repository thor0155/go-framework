package outbox

import (
	"context"
	"time"

	"github.com/thor0155/go-framework/ticker"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// Config tunes a Worker; zero fields take the defaults.
type Config struct {
	Table         string        // DefaultTable
	Interval      time.Duration // 1s: how often pending messages are looked for
	BatchSize     int           // 100: messages per Handle call and transaction
	Retention     time.Duration // 7 days: handled messages are deleted after this; < 0 keeps them
	PurgeInterval time.Duration // 1 minute: how often expired messages are deleted
	PurgeBatch    int           // 1000: rows per delete statement
}

func (c Config) withDefaults() Config {
	if c.Interval <= 0 {
		c.Interval = time.Second
	}
	if c.BatchSize <= 0 {
		c.BatchSize = 100
	}
	if c.Retention == 0 {
		c.Retention = 7 * 24 * time.Hour
	}
	if c.PurgeInterval <= 0 {
		c.PurgeInterval = time.Minute
	}
	if c.PurgeBatch <= 0 {
		c.PurgeBatch = 1000
	}
	return c
}

// Worker hands pending messages to a Handler in ID order and deletes handled
// ones after the retention. It is a lifecycle server (obj.Server): Start
// blocks until Close.
type Worker struct {
	*ticker.Loop
	cfg       Config
	store     *Store
	db        func() *gorm.DB
	handler   Handler
	logger    *zap.Logger
	lastPurge time.Time
}

// NewWorker processes the outbox table of db with h. Pass a MysqlDB's Session
// method as db, and for NATS NATSHandler(NATS(nats), 0) as h.
func NewWorker(cfg Config, db func() *gorm.DB, h Handler, logger *zap.Logger) *Worker {
	cfg = cfg.withDefaults()
	w := &Worker{cfg: cfg, store: NewStore(cfg.Table), db: db, handler: h, logger: logger.Named("outbox")}
	w.Loop = ticker.New("outbox-worker", cfg.Interval, w.tick)
	return w
}

func (w *Worker) tick(ctx context.Context) {
	w.Drain(ctx)
	if w.cfg.Retention > 0 && time.Since(w.lastPurge) >= w.cfg.PurgeInterval {
		w.lastPurge = time.Now()
		if _, err := w.Purge(ctx); err != nil {
			w.logger.Warn("purge outbox", zap.Error(err))
		}
	}
}

// Drain processes batches until one comes back short or fails; the Worker
// calls it every Interval. Errors are logged.
func (w *Worker) Drain(ctx context.Context) {
	for ctx.Err() == nil {
		n, err := w.ProcessBatch(ctx)
		if err != nil {
			w.logger.Warn("process outbox", zap.Error(err))
		}
		if err != nil || n < w.cfg.BatchSize {
			return
		}
	}
}

// ProcessBatch hands up to BatchSize pending messages to the Handler in one
// transaction and returns how many were marked done. The error is the
// Handler's (also when it handled some) or the database's.
func (w *Worker) ProcessBatch(ctx context.Context) (int, error) {
	done := 0
	var handleErr error
	err := w.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		list, err := w.store.LockPending(tx, w.cfg.BatchSize)
		if err != nil || len(list) == 0 {
			return err
		}
		n, herr := w.handler.Handle(ctx, list)
		handleErr = herr
		n = min(max(n, 0), len(list))
		if n == 0 {
			return nil
		}
		ids := make([]uint64, n)
		for i, m := range list[:n] {
			ids[i] = m.ID
		}
		if err := w.store.MarkDone(tx, ids, time.Now()); err != nil {
			return err
		}
		done = n
		return nil
	})
	if err != nil {
		return 0, err
	}
	return done, handleErr
}

// Purge deletes messages handled more than Retention ago, PurgeBatch rows per
// statement, and returns how many it deleted. With Retention < 0 it deletes
// nothing.
func (w *Worker) Purge(ctx context.Context) (int, error) {
	if w.cfg.Retention < 0 {
		return 0, nil
	}
	before := time.Now().Add(-w.cfg.Retention)
	total := 0
	for ctx.Err() == nil {
		n, err := w.store.Purge(w.db().WithContext(ctx), before, w.cfg.PurgeBatch)
		total += n
		if err != nil || n < w.cfg.PurgeBatch {
			return total, err
		}
	}
	return total, ctx.Err()
}

package outbox

import (
	"context"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/thor0155/go-framework/mq"
	"github.com/thor0155/go-framework/ticker"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// Publisher sends messages; *nats.Conn is one.
type Publisher interface {
	Publish(subject string, data []byte) error
	// FlushTimeout returns once the server has everything published so far.
	FlushTimeout(timeout time.Duration) error
}

// NATS returns the connection of m as a Publisher, or nil before m connected.
func NATS(m mq.NatsMQ) func() Publisher {
	return func() Publisher {
		if c := m.Conn(); c != nil {
			return c
		}
		return nil
	}
}

// Config tunes a Worker; zero fields take the defaults.
type Config struct {
	Table        string        // DefaultTable
	Interval     time.Duration // 1s: how often the table is polled
	BatchSize    int           // 100: messages per transaction
	FlushTimeout time.Duration // 2s: wait for NATS to confirm a batch
}

func (c Config) withDefaults() Config {
	if c.Interval <= 0 {
		c.Interval = time.Second
	}
	if c.BatchSize <= 0 {
		c.BatchSize = 100
	}
	if c.FlushTimeout <= 0 {
		c.FlushTimeout = 2 * time.Second
	}
	return c
}

// Worker polls the outbox and publishes pending messages in ID order. It is a
// lifecycle server (obj.Server): Start blocks until Close.
type Worker struct {
	*ticker.Loop
	cfg    Config
	store  *Store
	db     func() *gorm.DB
	pub    func() Publisher
	logger *zap.Logger
}

// NewWorker publishes the messages db's outbox table holds through pub. Pass
// a MysqlDB's Session method as db and NATS(nats) as pub.
func NewWorker(cfg Config, db func() *gorm.DB, pub func() Publisher, logger *zap.Logger) *Worker {
	cfg = cfg.withDefaults()
	w := &Worker{cfg: cfg, store: NewStore(cfg.Table), db: db, pub: pub, logger: logger.Named("outbox")}
	w.Loop = ticker.New("outbox-worker", cfg.Interval, w.Drain)
	return w
}

// Drain publishes batches until one comes back short or fails; the Worker
// calls it every Interval. Errors are logged.
func (w *Worker) Drain(ctx context.Context) {
	for ctx.Err() == nil {
		n, err := w.PublishBatch(ctx)
		if err != nil {
			w.logger.Warn("publish outbox", zap.Error(err))
		}
		if err != nil || n < w.cfg.BatchSize {
			return
		}
	}
}

// PublishBatch publishes up to BatchSize pending messages in one transaction
// and returns how many were marked published. When a publish fails, the ones
// sent before it are kept and the rest wait for the next batch.
func (w *Worker) PublishBatch(ctx context.Context) (int, error) {
	n := 0
	err := w.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		list, err := w.store.LockPending(tx, w.cfg.BatchSize)
		if err != nil || len(list) == 0 {
			return err
		}
		pub := w.pub()
		if pub == nil {
			return errors.New("outbox: publisher not connected")
		}
		ids := make([]uint64, 0, len(list))
		var pubErr error
		for _, m := range list {
			if pubErr = pub.Publish(m.Topic, []byte(m.Payload)); pubErr != nil {
				break
			}
			ids = append(ids, m.ID)
		}
		if len(ids) == 0 {
			return errors.Wrap(pubErr, "outbox: publish")
		}
		// mark only what the server confirmed
		if err := pub.FlushTimeout(w.cfg.FlushTimeout); err != nil {
			return errors.Wrap(err, "outbox: flush")
		}
		if err := w.store.MarkPublished(tx, ids, time.Now()); err != nil {
			return err
		}
		n = len(ids)
		if pubErr != nil {
			w.logger.Warn("publish outbox message; the rest retry next batch", zap.Error(pubErr))
		}
		return nil
	})
	return n, err
}

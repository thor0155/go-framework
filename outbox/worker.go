package outbox

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/thor0155/go-framework/ticker"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// Config tunes a Worker; zero fields take the defaults.
type Config struct {
	Interval      time.Duration // 1s: how often a route looks for pending messages (Route.Interval overrides)
	BatchSize     int           // 100: messages per Handle call and transaction (Route.BatchSize overrides)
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

// Route sends the messages of some topics to a Handler. Without Topics it
// takes every topic no other route lists; a Worker has at most one such
// route. Messages of a topic no route takes stay pending.
type Route struct {
	Topics    []string
	Handler   Handler
	BatchSize int           // Config.BatchSize when 0
	Interval  time.Duration // Config.Interval when 0
}

// route is a Route with its resolved settings and loop.
type route struct {
	name      string
	topics    Topics
	handler   Handler
	batchSize int
	loop      *ticker.Loop
	w         *Worker
}

// Worker runs every Route in its own loop and deletes handled messages after
// the retention. It is a lifecycle server (obj.Server): Start blocks until
// Close.
type Worker struct {
	cfg    Config
	store  *Store
	db     func() *gorm.DB
	logger *zap.Logger
	routes []*route
	purge  *ticker.Loop
}

// NewWorker processes the outbox table of store with routes. Pass a MysqlDB's
// Session method as db. For NATS only:
//
//	outbox.NewWorker(store, cfg, mysql.Session, logger,
//		outbox.Route{Handler: outbox.NATSHandler(outbox.NATS(nats), 0)})
func NewWorker(store *Store, cfg Config, db func() *gorm.DB, logger *zap.Logger, routes ...Route) (*Worker, error) {
	if store == nil || db == nil {
		return nil, errors.New("outbox: NewWorker needs a store and a db")
	}
	if len(routes) == 0 {
		return nil, errors.New("outbox: NewWorker needs a route")
	}
	cfg = cfg.withDefaults()
	w := &Worker{cfg: cfg, store: store, db: db, logger: logger.Named("outbox")}

	var listed []string
	seen := map[string]bool{}
	catchAll := -1
	for i, r := range routes {
		if r.Handler == nil {
			return nil, errors.Newf("outbox: route %d has no handler", i)
		}
		if len(r.Topics) == 0 {
			if catchAll >= 0 {
				return nil, errors.New("outbox: more than one route without topics")
			}
			catchAll = i
		}
		for _, t := range r.Topics {
			if seen[t] {
				return nil, errors.Newf("outbox: topic %q is in more than one route", t)
			}
			seen[t] = true
			listed = append(listed, t)
		}
	}
	for i, r := range routes {
		rt := &route{handler: r.Handler, batchSize: cfg.BatchSize, w: w}
		if r.BatchSize > 0 {
			rt.batchSize = r.BatchSize
		}
		interval := cfg.Interval
		if r.Interval > 0 {
			interval = r.Interval
		}
		if i == catchAll {
			rt.topics, rt.name = Topics{Names: listed, Except: true}, "*"
		} else {
			rt.topics, rt.name = Topics{Names: r.Topics}, strings.Join(r.Topics, ",")
		}
		rt.loop = ticker.New("outbox-route["+rt.name+"]", interval, rt.drain)
		w.routes = append(w.routes, rt)
	}
	w.purge = ticker.New("outbox-purge", cfg.PurgeInterval, func(ctx context.Context) {
		if _, err := w.Purge(ctx); err != nil {
			w.logger.Warn("purge outbox", zap.Error(err))
		}
	})
	return w, nil
}

func (w *Worker) Name() string { return "outbox-worker" }

// Start runs the routes and the purge until Close.
func (w *Worker) Start() {
	var wg sync.WaitGroup
	for _, l := range w.loops() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.Start()
		}()
	}
	wg.Wait()
}

// Close stops every loop and waits for running batches to finish.
func (w *Worker) Close(ctx context.Context) error {
	var first error
	for _, l := range w.loops() {
		if err := l.Close(ctx); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (w *Worker) loops() []*ticker.Loop {
	loops := []*ticker.Loop{w.purge}
	for _, r := range w.routes {
		loops = append(loops, r.loop)
	}
	return loops
}

// Drain processes every route until each has no full batch left; the routes'
// loops call the same per route every Interval. Errors are logged.
func (w *Worker) Drain(ctx context.Context) {
	for _, r := range w.routes {
		r.drain(ctx)
	}
}

func (r *route) drain(ctx context.Context) {
	for ctx.Err() == nil {
		n, err := r.processBatch(ctx)
		if err != nil {
			r.w.logger.Warn("process outbox", zap.String("route", r.name), zap.Error(err))
		}
		if err != nil || n < r.batchSize {
			return
		}
	}
}

// processBatch hands up to batchSize pending messages to the Handler in one
// transaction and returns how many were marked done. The error is the
// Handler's (also when it handled some) or the database's.
func (r *route) processBatch(ctx context.Context) (int, error) {
	done := 0
	var handleErr error
	err := r.w.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		list, err := r.w.store.LockPending(tx, r.topics, r.batchSize)
		if err != nil || len(list) == 0 {
			return err
		}
		n, herr := r.handler.Handle(ctx, list)
		handleErr = herr
		n = min(max(n, 0), len(list))
		if n == 0 {
			return nil
		}
		ids := make([]uint64, n)
		for i, m := range list[:n] {
			ids[i] = m.ID
		}
		if err := r.w.store.MarkDone(tx, ids, time.Now()); err != nil {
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

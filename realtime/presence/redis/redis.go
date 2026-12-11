// Package redis implements presence.Presence on Redis.
//
// Layout (prefix defaults to "rt"):
//
//	{prefix}:presence:node:{node}      string, TTL — node liveness, refreshed by heartbeat
//	{prefix}:presence:group:{group}      hash   sessionID -> msgpack(Member)
//	{prefix}:presence:user:{identity}  hash   sessionID -> msgpack(Member)
//
// Entries of crashed nodes are filtered out on read (their node key expired)
// and lazily deleted. A graceful Close removes this node's entries directly.
package redis

import (
	"context"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	goredis "github.com/redis/go-redis/v9"
	"github.com/thor0155/go-framework/realtime/presence"
	"github.com/vmihailenco/msgpack/v5"
	"go.uber.org/zap"
)

const Name = "redis"

type Config struct {
	Prefix    string
	TTL       time.Duration
	Heartbeat time.Duration
}

type ClientProvider = func() goredis.UniversalClient

type Presence struct {
	cfg      Config
	provider ClientProvider
	logger   *zap.Logger

	client    goredis.UniversalClient
	nodeID    string
	readOnly  bool // opened with Open: no heartbeat, nothing to clean up
	stop      chan struct{}
	wg        sync.WaitGroup
	closeOnce sync.Once

	mu    sync.Mutex
	owned map[string]map[string]struct{} // hash key -> session ids written by this node
}

var _ presence.Presence = (*Presence)(nil)

func New(cfg Config, provider ClientProvider, logger *zap.Logger) *Presence {
	if cfg.Prefix == "" {
		cfg.Prefix = "rt"
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 30 * time.Second
	}
	if cfg.Heartbeat <= 0 || cfg.Heartbeat >= cfg.TTL {
		cfg.Heartbeat = cfg.TTL / 3
	}
	return &Presence{
		cfg:      cfg,
		provider: provider,
		logger:   logger.Named("presence-redis"),
		stop:     make(chan struct{}),
		owned:    make(map[string]map[string]struct{}),
	}
}

func (p *Presence) Name() string { return Name }

func (p *Presence) Start(ctx context.Context, nodeID string) error {
	p.client = p.provider()
	if p.client == nil {
		return errors.New("presence redis: client is nil (is components.db.redis active?)")
	}
	p.nodeID = nodeID
	if err := p.beat(ctx); err != nil {
		return err
	}
	p.wg.Add(1)
	go p.heartbeatLoop()
	return nil
}

// Open connects for reads only: no heartbeat and no node key, so this process
// never appears as a node. Close then releases nothing in Redis.
func (p *Presence) Open(context.Context) error {
	p.client = p.provider()
	if p.client == nil {
		return errors.New("presence redis: client is nil (is components.db.redis active?)")
	}
	p.readOnly = true
	return nil
}

func (p *Presence) heartbeatLoop() {
	defer p.wg.Done()
	t := time.NewTicker(p.cfg.Heartbeat)
	defer t.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(context.Background(), p.cfg.Heartbeat)
			if err := p.beat(ctx); err != nil {
				p.logger.Warn("heartbeat failed", zap.Error(err))
			}
			cancel()
		}
	}
}

func (p *Presence) beat(ctx context.Context) error {
	return errors.WithStack(p.client.Set(ctx, p.nodeKey(p.nodeID), 1, p.cfg.TTL).Err())
}

func (p *Presence) JoinGroup(ctx context.Context, group string, m presence.Member) error {
	return p.put(ctx, p.groupKey(group), m)
}

func (p *Presence) LeaveGroup(ctx context.Context, group string, sessionID string) error {
	return p.del(ctx, p.groupKey(group), sessionID)
}

func (p *Presence) GroupMembers(ctx context.Context, group string) ([]presence.Member, error) {
	return p.list(ctx, p.groupKey(group))
}

func (p *Presence) Bind(ctx context.Context, m presence.Member) error {
	return p.put(ctx, p.userKey(m.Identity), m)
}

func (p *Presence) Unbind(ctx context.Context, identity string, sessionID string) error {
	return p.del(ctx, p.userKey(identity), sessionID)
}

func (p *Presence) Sessions(ctx context.Context, identity string) ([]presence.Member, error) {
	return p.list(ctx, p.userKey(identity))
}

// Close is idempotent.
func (p *Presence) Close(ctx context.Context) error {
	var err error
	p.closeOnce.Do(func() { err = p.close(ctx) })
	return err
}

func (p *Presence) close(ctx context.Context) error {
	if p.client == nil || p.readOnly {
		return nil
	}
	close(p.stop)
	p.wg.Wait()

	p.mu.Lock()
	owned := p.owned
	p.owned = make(map[string]map[string]struct{})
	p.mu.Unlock()

	pipe := p.client.Pipeline()
	for key, sids := range owned {
		fields := make([]string, 0, len(sids))
		for sid := range sids {
			fields = append(fields, sid)
		}
		if len(fields) > 0 {
			pipe.HDel(ctx, key, fields...)
		}
	}
	pipe.Del(ctx, p.nodeKey(p.nodeID))
	_, err := pipe.Exec(ctx)
	return errors.WithStack(err)
}

func (p *Presence) put(ctx context.Context, key string, m presence.Member) error {
	if m.Node == "" {
		m.Node = p.nodeID
	}
	b, err := msgpack.Marshal(&m)
	if err != nil {
		return errors.WithStack(err)
	}
	if err := p.client.HSet(ctx, key, m.SessionID, b).Err(); err != nil {
		return errors.WithStack(err)
	}
	p.mu.Lock()
	set, ok := p.owned[key]
	if !ok {
		set = make(map[string]struct{})
		p.owned[key] = set
	}
	set[m.SessionID] = struct{}{}
	p.mu.Unlock()
	return nil
}

func (p *Presence) del(ctx context.Context, key, sessionID string) error {
	p.mu.Lock()
	if set, ok := p.owned[key]; ok {
		delete(set, sessionID)
		if len(set) == 0 {
			delete(p.owned, key)
		}
	}
	p.mu.Unlock()
	return errors.WithStack(p.client.HDel(ctx, key, sessionID).Err())
}

func (p *Presence) list(ctx context.Context, key string) ([]presence.Member, error) {
	raw, err := p.client.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if len(raw) == 0 {
		return nil, nil
	}

	members := make([]presence.Member, 0, len(raw))
	nodes := make(map[string]struct{})
	for sid, v := range raw {
		var m presence.Member
		if err := msgpack.Unmarshal([]byte(v), &m); err != nil {
			p.logger.Warn("drop malformed presence entry", zap.String("key", key), zap.String("session", sid))
			continue
		}
		members = append(members, m)
		nodes[m.Node] = struct{}{}
	}

	alive, err := p.aliveNodes(ctx, nodes)
	if err != nil {
		return nil, err
	}

	out := members[:0]
	var dead []string
	for _, m := range members {
		if _, ok := alive[m.Node]; ok {
			out = append(out, m)
		} else {
			dead = append(dead, m.SessionID)
		}
	}
	if len(dead) > 0 {
		if err := p.client.HDel(ctx, key, dead...).Err(); err != nil {
			p.logger.Warn("cleanup dead presence entries", zap.String("key", key), zap.Error(err))
		}
	}
	return out, nil
}

// aliveNodes checks node liveness with a pipeline (works on Redis Cluster,
// where a multi-key MGET across slots would fail).
func (p *Presence) aliveNodes(ctx context.Context, nodes map[string]struct{}) (map[string]struct{}, error) {
	alive := make(map[string]struct{}, len(nodes))
	if _, ok := nodes[p.nodeID]; ok {
		alive[p.nodeID] = struct{}{}
		delete(nodes, p.nodeID)
	}
	if len(nodes) == 0 {
		return alive, nil
	}
	pipe := p.client.Pipeline()
	cmds := make(map[string]*goredis.IntCmd, len(nodes))
	for n := range nodes {
		cmds[n] = pipe.Exists(ctx, p.nodeKey(n))
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, goredis.Nil) {
		return nil, errors.WithStack(err)
	}
	for n, c := range cmds {
		if c.Val() > 0 {
			alive[n] = struct{}{}
		}
	}
	return alive, nil
}

func (p *Presence) nodeKey(node string) string   { return p.cfg.Prefix + ":presence:node:" + node }
func (p *Presence) groupKey(group string) string { return p.cfg.Prefix + ":presence:group:" + group }
func (p *Presence) userKey(id string) string     { return p.cfg.Prefix + ":presence:user:" + id }

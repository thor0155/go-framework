package realtime

import (
	"github.com/cockroachdb/errors"
	"github.com/google/wire"
	"github.com/nats-io/nats.go"
	goredis "github.com/redis/go-redis/v9"
	"github.com/thor0155/go-framework/db"
	"github.com/thor0155/go-framework/mq"
	"github.com/thor0155/go-framework/obj"
	"github.com/thor0155/go-framework/realtime/broker"
	localbroker "github.com/thor0155/go-framework/realtime/broker/local"
	natsbroker "github.com/thor0155/go-framework/realtime/broker/nats"
	redisbroker "github.com/thor0155/go-framework/realtime/broker/redis"
	"github.com/thor0155/go-framework/realtime/presence"
	localpresence "github.com/thor0155/go-framework/realtime/presence/local"
	redispresence "github.com/thor0155/go-framework/realtime/presence/redis"
	"github.com/thor0155/go-framework/realtime/transport"
	"github.com/thor0155/go-framework/realtime/transport/websocket"
	"github.com/thor0155/go-framework/realtime/transport/webtransport"
	"github.com/thor0155/go-framework/tracing"
	"go.uber.org/zap"
)

// Objects are the realtime objects the host registers with its lifecycle
// (obj.Lifecycle). Hosts take them as a whole, so they never need to know
// what realtime runs internally.
type Objects obj.Objects

// storeCore provides the broker and presence on their connections.
var storeCore = wire.NewSet(
	ProvideConfig,
	ProvideConnections,
	ProvideBroker,
	ProvidePresence,
)

// ServerSet is for a realtime node: it provides the Server and the Hub. The
// Hub is also bound as Client, Messenger and Directory, so code in the same
// process can depend on the narrowest interface it needs.
var ServerSet = wire.NewSet(
	storeCore,
	NewClusterHub,
	wire.Bind(new(Hub), new(*ClusterHub)),
	wire.Bind(new(Client), new(*ClusterHub)),
	wire.Bind(new(Messenger), new(*ClusterHub)),
	wire.Bind(new(Directory), new(*ClusterHub)),
	ProvideTransport,
	NewServer,
	ProvideServerObjects,
)

// ClientSet is for processes that host no connections (an admin server, a
// worker): it provides a Client, also bound as Messenger and Directory. It
// needs cluster drivers (nats/redis); local drivers fail at startup.
var ClientSet = wire.NewSet(
	storeCore,
	ProvideClient,
	wire.Bind(new(Client), new(*ClusterClient)),
	wire.Bind(new(Messenger), new(*ClusterClient)),
	wire.Bind(new(Directory), new(*ClusterClient)),
	ProvideClientObjects,
)

// ProvideClientObjects returns the client and the dedicated connections.
func ProvideClientObjects(c *ClusterClient, conns *Connections) Objects {
	return append(Objects{c}, conns.dedicated...)
}

// ProvideServerObjects returns the server, the hub and the dedicated connections.
//
// The lifecycle orders them by phase: connections (phase 1) initialise before
// the hub (phase 0), and on shutdown the server closes first, then the hub,
// then the connections.
func ProvideServerObjects(s *Server, hub *ClusterHub, conns *Connections) Objects {
	return append(Objects{s, hub}, conns.dedicated...)
}

// Connections are the NATS and Redis connections the broker and presence use.
// Each is the shared component, or a dedicated one created from an active
// override block (servers.realtime.broker.nats / .redis, presence.redis).
// Dedicated connections are lifecycle objects (see ProvideServerObjects), so
// the lifecycle opens and drains them like the shared ones.
type Connections struct {
	brokerNats    mq.NatsMQ
	brokerRedis   db.RedisDB
	presenceRedis db.RedisDB
	dedicated     obj.Objects
}

// ProvideConnections picks the connection for each store. Only the override
// blocks of the selected drivers are considered; a dedicated Redis is bound
// to tr (package tracing), as the shared one is.
func ProvideConnections(cfg *Config, redisDB db.RedisDB, natsMQ mq.NatsMQ, tr tracing.RedisBinder, logger *zap.Logger) *Connections {
	c := &Connections{brokerNats: natsMQ, brokerRedis: redisDB, presenceRedis: redisDB}
	switch cfg.Broker.Driver {
	case DriverNats:
		if o := cfg.Broker.Nats; o.Active {
			const name = "realtime-broker-nats"
			c.brokerNats = &namedNats{mq.NewNatsMQ(&o, logger.Named(name)), name}
			c.dedicated = append(c.dedicated, c.brokerNats)
		}
	case DriverRedis:
		if o := cfg.Broker.Redis; o.Active {
			const name = "realtime-broker-redis"
			c.brokerRedis = &namedRedis{db.NewRedisDB(&o, tr, logger.Named(name)), name}
			c.dedicated = append(c.dedicated, c.brokerRedis)
		}
	}
	if cfg.Presence.Driver == DriverRedis {
		if o := cfg.Presence.Redis; o.Active {
			const name = "realtime-presence-redis"
			c.presenceRedis = &namedRedis{db.NewRedisDB(&o, tr, logger.Named(name)), name}
			c.dedicated = append(c.dedicated, c.presenceRedis)
		}
	}
	return c
}

// namedNats and namedRedis rename a dedicated connection, so lifecycle logs
// tell it apart from the shared component.
type namedNats struct {
	mq.NatsMQ
	name string
}

func (n *namedNats) Name() string { return n.name }

type namedRedis struct {
	db.RedisDB
	name string
}

func (r *namedRedis) Name() string { return r.name }

// ProvideTransport selects the single configured transport. Add a case here
// to support a new transport.
func ProvideTransport(cfg *Config, logger *zap.Logger) (transport.Transport, error) {
	switch cfg.Transport {
	case webtransport.Name:
		return webtransport.New(cfg.WebTransport, logger)
	case websocket.Name:
		return websocket.New(cfg.WebSocket, logger)
	default:
		return nil, errors.Wrapf(errUnsupported, "transport %q", cfg.Transport)
	}
}

// ProvideBroker selects the broker, on the connection chosen by ProvideConnections.
func ProvideBroker(cfg *Config, conns *Connections, logger *zap.Logger) (broker.Broker, error) {
	switch cfg.Broker.Driver {
	case DriverLocal:
		return localbroker.New(), nil
	case DriverRedis:
		return redisbroker.New(redisClient(conns.brokerRedis), logger), nil
	case DriverNats:
		return natsbroker.New(natsConn(conns.brokerNats), logger), nil
	default:
		return nil, errors.Wrapf(errUnsupported, "broker %q", cfg.Broker.Driver)
	}
}

// ProvidePresence selects the presence store, on the connection chosen by
// ProvideConnections.
func ProvidePresence(cfg *Config, conns *Connections, logger *zap.Logger) (presence.Presence, error) {
	switch cfg.Presence.Driver {
	case DriverLocal:
		return localpresence.New(), nil
	case DriverRedis:
		pcfg := redispresence.Config{
			Prefix:    cfg.Presence.Prefix,
			TTL:       cfg.Presence.TTL,
			Heartbeat: cfg.Presence.Heartbeat,
		}
		return redispresence.New(pcfg, redisClient(conns.presenceRedis), logger), nil
	default:
		return nil, errors.Wrapf(errUnsupported, "presence %q", cfg.Presence.Driver)
	}
}

// redisClient defers client lookup: the client exists only after the redis
// component's Init, which runs before the hub's Init.
func redisClient(r db.RedisDB) func() goredis.UniversalClient {
	return func() goredis.UniversalClient {
		if !r.Active() {
			return nil
		}
		return r.Client()
	}
}

func natsConn(n mq.NatsMQ) func() *nats.Conn {
	return func() *nats.Conn {
		if !n.Active() {
			return nil
		}
		return n.Conn()
	}
}

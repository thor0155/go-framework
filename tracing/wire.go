package tracing

import (
	"github.com/google/wire"
	"github.com/thor0155/go-framework/obj"
)

// Objects are the lifecycle objects of tracing.
type Objects obj.Objects

// ProvideSet provides the configuration, the Tracing, each interface of
// interfaces.go bound to it, and its lifecycle Objects.
var ProvideSet = wire.NewSet(
	ProvideConfig,
	New,
	wire.Bind(new(Provider), new(*Tracing)),
	wire.Bind(new(Tracers), new(*Tracing)),
	wire.Bind(new(Propagator), new(*Tracing)),
	wire.Bind(new(Messaging), new(*Tracing)),
	wire.Bind(new(MySQLBinder), new(*Tracing)),
	wire.Bind(new(RedisBinder), new(*Tracing)),
	wire.Bind(new(HTTPServerBinder), new(*Tracing)),
	wire.Bind(new(HTTPClientBinder), new(*Tracing)),
	wire.Bind(new(GRPCServerBinder), new(*Tracing)),
	wire.Bind(new(GRPCClientBinder), new(*Tracing)),
	ProvideObjects,
)

// DisabledSet binds every interface of interfaces.go to an inactive Tracing
// (Disabled), for a program that never traces, such as a migration command
// built on db.ProvideSet: no configuration read, nothing for the lifecycle.
var DisabledSet = wire.NewSet(
	Disabled,
	wire.Bind(new(Provider), new(*Tracing)),
	wire.Bind(new(Tracers), new(*Tracing)),
	wire.Bind(new(Propagator), new(*Tracing)),
	wire.Bind(new(Messaging), new(*Tracing)),
	wire.Bind(new(MySQLBinder), new(*Tracing)),
	wire.Bind(new(RedisBinder), new(*Tracing)),
	wire.Bind(new(HTTPServerBinder), new(*Tracing)),
	wire.Bind(new(HTTPClientBinder), new(*Tracing)),
	wire.Bind(new(GRPCServerBinder), new(*Tracing)),
	wire.Bind(new(GRPCClientBinder), new(*Tracing)),
)

// ProvideObjects returns the Tracing, for the lifecycle.
func ProvideObjects(t *Tracing) Objects { return Objects{t} }

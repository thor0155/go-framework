package realtime

import (
	"context"
	"slices"
	"sync"
)

// Handler handles one message. Handlers registered together form a chain;
// middleware calls ctx.Next() to run the rest of it.
type Handler = func(Context) error

// DisconnectHandler runs after a session's connection ended, before the
// session is removed from the hub (its groups are still joined). It is not a
// Handler: a disconnect is an event, not a message, and the connection can no
// longer be replied to. reason tells why the session ended.
type DisconnectHandler = func(ctx context.Context, hub Hub, s Session, reason DisconnectReason) error

// Router maps message types to handler chains.
//
// Stream messages are routed by message type: a route registered on a stream
// router (Router.Stream) wins for messages arriving on that stream, otherwise
// the global route (Router.OnStream) handles it, whatever the stream.
// Datagrams have their own routes (Router.OnDatagram).
//
// Messages of one stream are handled sequentially; messages of different
// streams, and datagrams, of the same session may be handled concurrently.
type Router struct {
	mu             sync.RWMutex
	onConnected    []Handler
	onDisconnected []DisconnectHandler
	routes         map[MessageType][]Handler
	streams        map[StreamID]*StreamRouter
	datagrams      map[MessageType][]Handler
	traced         map[MessageType]string
}

// HandlerRegistrar registers handlers on a router.
type HandlerRegistrar interface {
	Register(r *Router)
}

type HandlerRegistrars = []HandlerRegistrar

func NewRouter() *Router {
	return &Router{
		routes:    make(map[MessageType][]Handler),
		streams:   make(map[StreamID]*StreamRouter),
		datagrams: make(map[MessageType][]Handler),
		traced:    make(map[MessageType]string),
	}
}

// Trace gives every message of type t that arrives, on a stream or as a
// datagram, a span named "realtime " + name (package tracing): the handlers
// get its context, so the calls they make join the trace. Only the types
// named here are traced: pings and other frequent messages would bury the
// traces worth looking at. The handshake (OnConnected) is never traced.
func (r *Router) Trace(t MessageType, name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.traced[t] = "realtime " + name
}

// spanName is the span name of type t, false when t is not traced.
func (r *Router) spanName(t MessageType) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n, ok := r.traced[t]
	return n, ok
}

// OnConnected handles the first message on the primary stream (the handshake).
// Returning a Terminate error rejects the session.
func (r *Router) OnConnected(handlers ...Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onConnected = append(r.onConnected, handlers...)
}

// OnDisconnected registers handlers run when a session ends, in order. Every
// handler runs even if an earlier one fails; errors are logged. They also run
// for a rejected handshake, with DisconnectRejected.
func (r *Router) OnDisconnected(handlers ...DisconnectHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onDisconnected = append(r.onDisconnected, handlers...)
}

// OnStream routes a reliable message type arriving on any stream. Prefer it
// over stream-specific routes: single-stream transports (WebSocket) only ever
// receive on PrimaryStream.
func (r *Router) OnStream(t MessageType, handlers ...Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.routes[t] = append(r.routes[t], handlers...)
}

// OnDatagram routes an unreliable datagram message type. It is only reached on
// sessions with CapDatagram.
func (r *Router) OnDatagram(t MessageType, handlers ...Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.datagrams[t] = append(r.datagrams[t], handlers...)
}

// Stream returns the router of one logical stream, creating it on first use.
func (r *Router) Stream(id StreamID) *StreamRouter {
	r.mu.Lock()
	defer r.mu.Unlock()
	sr, ok := r.streams[id]
	if !ok {
		sr = &StreamRouter{parent: r, id: id, routes: make(map[MessageType][]Handler)}
		r.streams[id] = sr
	}
	return sr
}

// StreamRouter holds the routes and middleware of one logical stream.
// Its state is guarded by the parent router's lock.
type StreamRouter struct {
	parent     *Router
	id         StreamID
	middleware []Handler
	routes     map[MessageType][]Handler
}

func (sr *StreamRouter) ID() StreamID { return sr.id }

// Use adds middleware run before every routed message arriving on this stream,
// including messages handled by global routes.
func (sr *StreamRouter) Use(middleware ...Handler) {
	sr.parent.mu.Lock()
	defer sr.parent.mu.Unlock()
	sr.middleware = append(sr.middleware, middleware...)
}

// OnStream routes a message type arriving on this stream only. It takes
// precedence over the global route of the same type.
func (sr *StreamRouter) OnStream(t MessageType, handlers ...Handler) {
	sr.parent.mu.Lock()
	defer sr.parent.mu.Unlock()
	sr.routes[t] = append(sr.routes[t], handlers...)
}

func (r *Router) connectedChain() []Handler {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.onConnected
}

func (r *Router) disconnectedHandlers() []DisconnectHandler {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.onDisconnected
}

// streamChain resolves the chain of a message type arriving on stream id:
// stream middleware + (stream route, else global route).
func (r *Router) streamChain(id StreamID, t MessageType) ([]Handler, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	sr := r.streams[id]
	var h []Handler
	ok := false
	if sr != nil {
		h, ok = sr.routes[t]
	}
	if !ok {
		h, ok = r.routes[t]
	}
	if !ok {
		return nil, false
	}
	if sr != nil && len(sr.middleware) > 0 {
		return slices.Concat(sr.middleware, h), true
	}
	return h, true
}

func (r *Router) datagramChain(t MessageType) ([]Handler, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.datagrams[t]
	return h, ok
}

# realtime

[繁體中文](README.zh-TW.md)

`realtime` is a transport-agnostic realtime messaging framework for multi-node deployments. A client connects over WebTransport or WebSocket. Business handlers receive messages through a router and talk back through a `Session`. Any process can reach any client in the cluster: a realtime node through its `Hub`, and a process that hosts no connections (an admin server, a worker) through a `Client`.

It replaces the former `internal/server/wts`, whose hub and rooms lived in the memory of a single pod. With more than one replica, a message published on pod A never reached users connected to pod B. Here, cross-node delivery goes through a **broker** (NATS in this project) and membership is shared through **presence** (Redis).

## Contents

1. [Architecture](#architecture)
2. [Package layout](#package-layout)
3. [Core concepts](#core-concepts)
4. [Connection lifecycle](#connection-lifecycle)
5. [Routing](#routing)
6. [Sending messages](#sending-messages)
7. [Datagrams](#datagrams)
8. [Cluster: broker and presence](#cluster-broker-and-presence)
9. [Wire protocol](#wire-protocol)
10. [Configuration](#configuration)
11. [Wiring and lifecycle](#wiring-and-lifecycle)
12. [Limits and caveats](#limits-and-caveats)
13. [Extending](#extending)
14. [Testing](#testing)

## Architecture

```
        clients (browser / app)
           │  WebTransport (QUIC/UDP)  or  WebSocket (TCP)
           ▼
┌──────────────────────── pod A ────────────────────────┐   ┌──── pod B ────┐
│  transport ──► Server ──► Router ──► business handler │   │     ...       │
│                  │                       │            │   │               │
│                  ▼                       ▼            │   │               │
│               Session ◄──────────────── Hub ──────────┼───┼── Hub         │
└──────────────────────────────────────────┬────────────┘   └──────┬────────┘
                                           │                       │
                     ┌─────────────────────┴───────────────────────┴───┐
                     │ broker   (local | redis | nats)  cross-node pub/sub│
                     │ presence (local | redis)  who is online / in group │
                     └────────────────────────────────────────────────────┘
```

- **Server** accepts connections from the configured transport, creates a `Session` per connection, and feeds incoming messages to the `Router`.
- **Hub** is the cluster-wide entry point for sending: to a session, a user, a group or everyone. It publishes through the broker. Every node subscribes only to the subjects its local sessions need, and delivers matching messages to them.
- **Presence** answers cluster-wide questions such as "who is in this group?" and "is this user online?".

## Package layout

```
realtime/
├── transport/            transport contract: Conn, MessageStream, frame/datagram/control codecs
│   ├── webtransport/     WebTransport (quic-go/webtransport-go): multi-stream + datagram
│   └── websocket/        WebSocket (coder/websocket): primary stream only
├── broker/               cross-node pub/sub contract + shared subscription registry
│   ├── local/            in-process (single node, tests)
│   ├── redis/            Redis Pub/Sub
│   └── nats/             NATS core
├── presence/             online / group membership contract
│   ├── local/            in-memory (single node, tests)
│   └── redis/            Redis hashes + node liveness keys
├── session.go stream.go  Session, Stream
├── router.go context.go  Router, StreamRouter, Context
├── client.go            Messenger / Directory / Client interfaces, ClusterClient
├── hub.go envelope.go    Hub / ClusterHub, broker envelope and subjects
├── server.go             Server (obj.Server)
├── config.go wire.go     config (servers.realtime) and google/wire providers
└── types.go              shared types, capabilities, errors, send options
```

`transport` is a leaf package and never imports `realtime`, so a new transport can be added without import cycles.

## Core concepts

| Concept | What it is |
|---|---|
| **Transport** | A network protocol behind one interface. Exactly one is active per service (`servers.realtime.transport`). |
| **Session** | One client connection. Business data is attached with `Set` and `Get`. |
| **Identity** | The user behind a session, set with `Session.BindIdentity`. It is used by `SendToUser`, `IsOnline` and presence. One identity may have several sessions. |
| **Stream** | A reliable, ordered logical channel inside a session. **Stream 0 (`PrimaryStream`)** always exists; closing it closes the session. Other stream IDs are only available with `CapMultiStream`. |
| **Datagram** | An unreliable, unordered message on the same connection as the streams. It is only available with `CapDatagram`. |
| **Group** | A named set of sessions spanning all nodes (the business layer calls it a "room"). Joined and left through the Hub. |
| **Capability** | What the session's transport supports, queried with `Session.Supports(cap)`. |

Capabilities by transport:

| | `CapMultiStream` | `CapDatagram` |
|---|---|---|
| WebTransport | yes | yes (always: same session as the streams) |
| WebSocket | no (stream 0 only) | no |

## Connection lifecycle

```
connect
  └─ Hub.attach            session is indexed locally and subscribed to its own subject
  └─ handshake             first message on stream 0 → OnConnected chain
        │                  timeout or Terminate error → close with CloseIllegal
  ├─ accept loop           client-opened streams (CapMultiStream)
  ├─ datagram read loop    incoming datagrams (CapDatagram)
  └─ stream 0 read loop    until the connection ends
disconnect
  └─ OnDisconnected        groups are still joined here (e.g. notify the room); gets the DisconnectReason
  └─ Hub.detach            leave groups, unbind identity, drop from presence
  └─ close + wait          drain send queues (bounded by close-timeout)
```

`Server.Close` (graceful shutdown) closes every local session with `CloseMaintenance` first, so disconnect handlers still run while the hub, broker and database are up.

### Disconnect handlers

```go
r.OnDisconnected(h.leave, h.audit) // run in order; every one runs even if an earlier one fails

func (h *GameHandler) leave(ctx context.Context, hub realtime.Hub, s realtime.Session, reason realtime.DisconnectReason) error {
    if reason.Cause == realtime.DisconnectKicked {
        return nil // e.g. no "left the room" broadcast for a kicked player
    }
    // ...
}
```

A disconnect handler is not a `Handler`. A disconnect is an event, not a message: there is no type or payload, and the connection can no longer be replied to. It receives only what is meaningful: the hub, the session, and why it ended.

| `reason.Cause` | When |
|---|---|
| `DisconnectRemote` | The client closed the connection or it was lost. `reason.Err` holds the read error, nil for an orderly close. |
| `DisconnectClosed` | The application called `Session.Close` / `CloseWithCode`. |
| `DisconnectKicked` | `Hub.Kick`, from any node. `reason.Message` is the kick reason. |
| `DisconnectTerminated` | A handler returned `realtime.Terminate(err)`. |
| `DisconnectRejected` | The handshake failed or timed out. Disconnect handlers run for rejected sessions too. |
| `DisconnectShutdown` | `Server.Close` (graceful shutdown). |

The first cause wins: a kicked session reports `DisconnectKicked`, even though its connection then closes. `reason.Code` and `reason.Message` are what the server sent with the close. They are unset for `DisconnectRemote`.

## Routing

```go
func (h *GameHandler) Register(r *realtime.Router) {
    r.OnConnected(middleware.RealtimeErrorReply, h.handshake) // first message on stream 0
    r.OnDisconnected(h.leave)

    r.OnStream(protocol.ReqJoinMatch, h.join)  // reliable, any stream
    r.OnDatagram(protocol.ReqInput, h.input)   // unreliable datagram

    events := r.Stream(protocol.StreamGameEvents) // routes for one stream only
    events.Use(h.requireInMatch)                  // middleware for that stream
    events.OnStream(protocol.ReqUseItem, h.useItem)
}
```

Implement `realtime.HandlerRegistrar` and provide it through `realtime.HandlerRegistrars` (see `internal/handler/wire.go`).

**Resolution of a stream message** (type `t` on stream `n`):

1. If `r.Stream(n)` has a route for `t`, use it.
2. Otherwise use the global route `r.OnStream(t)`.
3. If either matched, the middleware of `r.Stream(n)` (`Use`) runs in front of it. Middleware alone is not a route.
4. If nothing matched, a warning is logged and the message is ignored.

Prefer global routes. A single-stream transport (WebSocket) only ever receives on stream 0, so a route bound to stream 3 would never fire there. Use `r.Stream(n)` only when a stream has a dedicated purpose, or when the same type must behave differently per stream. The arrival stream is always available as `ctx.StreamID()`.

**Datagram routes** (`OnDatagram`) are separate from stream routes: a datagram never matches an `OnStream` route, and the reverse holds too. Unknown datagram types are dropped and logged only at debug level, so a flood cannot fill the logs.

**Handler chain.** Handlers registered together form a chain. Middleware calls `ctx.Next()` to run the rest of the chain, and `ctx.Abort()` to stop the remaining handlers. A returned error is logged. A `realtime.Terminate(err)` error closes the session instead.

**Concurrency.** Messages of one stream are handled sequentially. Different streams of the same session, and its datagrams, are handled concurrently.

**Tracing.** `r.Trace(t, name)` gives every message of type `t` a server span named `realtime <name>` ([tracing](../tracing/README.md), when it is on). Its handlers run in the span's context, so the calls and statements they make join the trace, and a handler error marks the span failed. Only the types named are traced: pings and other frequent messages would bury the traces worth looking at. The handshake is never traced.

```go
r.Trace(protocol.TypeSpinRequest, "SpinRequest")
```

**Context** (`realtime.Context` is also a `context.Context`, cancelled when the session closes):

| Method | Description |
|---|---|
| `Session()`, `Hub()` | The current session and the hub |
| `Type()`, `Payload()` | The incoming message |
| `StreamID()`, `IsDatagram()` | How it arrived |
| `Reply(t, p)` | Async reply the same way it arrived: same stream, or as a datagram |
| `ReplySync(t, p)` | Same as `Reply`, bypassing the send queue |
| `Next()`, `Abort()`, `Errors()` | Chain control |

## Sending messages

### From a session (this node)

| Method | Semantics |
|---|---|
| `Send(t, p)` | Queue on stream 0. Fails fast with `ErrSendQueueFull` instead of blocking. |
| `SendSync(t, p)` | Write on stream 0 immediately. |
| `SendOn(id, t, p)` | Queue on stream `id`. Fails with `ErrStreamUnsupported` without `CapMultiStream`, or `ErrStreamNotFound` if the stream is not open. |
| `OpenStream(ctx, id)` / `Stream(id)` | Open a server-initiated stream, or get an open stream. |
| `SendDatagram(t, p)` | Queue an unreliable datagram (see [Datagrams](#datagrams)). |
| `Close(reason)` / `CloseWithCode(code, reason)` | Drain queues, then close. |

### From anywhere: Hub and Client (cluster-wide)

The cluster-wide API is split by role, so each piece of code depends only on what it can actually use:

```go
type Messenger interface { SendToSession; SendToUser; PublishGroup; BroadcastAll; Kick } // through the broker
type Directory interface { GroupMembers; GroupCount; IsOnline; UserSessions }          // read-only presence
type Client    interface { Messenger; Directory }                                       // any process
type Hub       interface { Client; NodeID; JoinGroup; LeaveGroup; LocalSession; LocalSessions } // realtime node only
```

| Process | Wire set | Gets | Implementation |
|---|---|---|---|
| Realtime node | `realtime.ServerSet` | `Hub`, also bound as `Client`, `Messenger`, `Directory` | `*ClusterHub` |
| Admin server, worker | `realtime.ClientSet` | `Client`, `Messenger`, `Directory` | `*ClusterClient` |

Depend on the narrowest interface. A service that only reads presence takes a `Directory`; it then works unchanged in both kinds of process.

```go
client.SendToSession(ctx, sessionID, t, payload)
client.SendToUser(ctx, userID, t, payload)                    // every session of the user
client.PublishGroup(ctx, "room-1", t, payload, realtime.WithExclude(senderSessionID))
client.BroadcastAll(ctx, t, payload)
client.Kick(ctx, sessionID, "reason")
client.GroupMembers(ctx, "room-1") / client.GroupCount(...)   // cluster-wide, from presence
client.IsOnline(ctx, userID) / client.UserSessions(...)

// Hub only: the sessions this node hosts
hub.JoinGroup(ctx, "room-1", session) / hub.LeaveGroup(...)
hub.LocalSession(id) / hub.LocalSessions(filter)
```

`ClusterClient` hosts no sessions, so it does less than a hub on startup:

- It subscribes to nothing. The hub subscribes to the broadcast subject and to its sessions' subjects.
- It opens presence read-only, with no heartbeat and no node entry, so the process never appears as a realtime node.
- It requires cluster drivers. With a `local` broker or presence, startup fails with `ErrClusterDriverRequired`, because a separate process cannot reach the server's memory.

Send options:

- `WithStream(id, fallback)` delivers on stream `id`. If the receiving session does not have that stream (a WebSocket session, or the stream is not open), `FallbackPrimary` delivers on stream 0 instead and `FallbackDrop` discards the message.
- `WithExclude(sessionIDs...)` skips the given sessions, for example the sender.

**Delivery guarantee: at most once.** Send methods return once the message is published to the broker. A node that is down, or a session whose queue is full, simply misses it. There is no persistence or replay. Keep anything that must not be lost (chat history, results) in the database, and let clients re-fetch it.

### Example: one connection per user

The framework allows any number of sessions per identity. To allow only one, use the "latest login wins" policy: when a user logs in, kick their other sessions, wherever they are in the cluster.

```go
func (h *AuthHandler) login(ctx context.Context, hub realtime.Hub, s realtime.Session, userID string) error {
    // 1. Kick first, while s is not bound yet.
    others, err := hub.UserSessions(ctx, userID)
    if err != nil {
        return err
    }
    for _, m := range others {
        if m.SessionID == s.ID() {
            continue
        }
        if err := hub.Kick(ctx, m.SessionID, "logged in from another connection"); err != nil {
            return err
        }
    }
    // 2. Then bind and join.
    if err := s.BindIdentity(ctx, userID); err != nil {
        return err
    }
    return hub.JoinGroup(ctx, room, s)
}
```


**Why kick the old session instead of refusing the new one.** When a connection is lost, the server does not notice at once: the old session stays registered until its read fails, and if its node crashed, its presence entry stays until the node's liveness key expires. If a second login were refused, a user who reconnects after a network drop would be locked out by their own dead session. Kicking the old one makes a reconnect always work.

What to get right:

- **The kicked client must not reconnect on its own.** Otherwise it logs in again, kicks the new session, which reconnects and kicks it back, and the two tabs take turns forever. `Kick` closes with `CloseNormal` and sends a [close notice](#close-notice), so the client can tell "kicked" from "connection lost". The client must treat `CloseNormal` (and `CloseIllegal`) as final and show the reason instead of retrying.
- **Kick before `BindIdentity`.** Then the new session is not in `UserSessions` yet. Skipping `s.ID()` as well keeps it safe if the order changes.
- **The old session's leave arrives late.** `Kick` returns as soon as the kick is published. The old session runs its `OnDisconnected` handlers on its own node, usually after the new session has joined. A "left the room" broadcast for the old session then reaches clients that already show the new one. Clients must identify members by session ID, not by user ID, or the leave removes the new session from their member list. Do not skip the leave broadcast on `DisconnectKicked` either: other clients would keep the old session in their list.
- **A kick is at most once.** If the old session's node is down, nothing receives the kick and nothing happens: the dead node's entries disappear when its liveness key expires. Until then, `UserSessions` and `GroupCount` still count the old session.
- **Concurrent logins can both survive.** Two logins at the same moment may each read `UserSessions` before the other binds, so neither kicks the other. If you need a strict guarantee, serialize kick-and-bind per user, for example with a Redis lock keyed by the identity.
- **The identity must be verified.** The kick runs for whatever identity the login names. If clients choose their own ID without authentication, anyone can kick anyone.

## Datagrams

WebTransport datagrams travel on **the same connection** as the streams: same session, same TLS handshake, same port. A session can mix both freely.

```go
// reliable: match start, chat, results
s.Send(protocol.RespMatchStart, payload)

// unreliable: inputs, position snapshots
r.OnDatagram(protocol.ReqInput, func(ctx realtime.Context) error {
    applyInput(ctx.Session(), ctx.Payload())
    return nil
})
s.SendDatagram(protocol.RespSnapshot, snapshot)
```

Browser side, on the same `WebTransport` object:

```js
const writer = wt.datagrams.writable.getWriter();
writer.write(new Uint8Array([type, ...payload]));     // 1-byte type + payload
for await (const d of wt.datagrams.readable) { const type = d[0]; /* d.subarray(1) */ }
```

**Semantics:**

| Stream | Datagram |
|---|---|
| Reliable and ordered | May be lost, reordered or duplicated |
| Any size, framed | One message per QUIC packet: at most `transport.MaxDatagramPayload` (1024) bytes |
| Back-pressure through the send queue | Queue full: `ErrSendQueueFull` and the datagram is dropped |

**Rules of thumb:**

- Put a sequence number or tick in each datagram and drop stale ones. Prefer full snapshots, or deltas with periodic full snapshots, so a lost packet heals by itself.
- Streams and datagrams have no ordering between them. A snapshot datagram may arrive before the "match started" stream message, so ignore datagrams that arrive before the matching state.
- Streams and datagrams share one congestion window. A large transfer on a stream will cause datagram loss and latency, so keep bulk transfers off game connections.
- The payload limit is the constant `transport.MaxDatagramPayload` (1024 bytes), not a setting. The internet only guarantees a 1200-byte UDP payload, and about 1150 bytes remain after the QUIC and WebTransport overhead, so 1024 fits on every path. `SendDatagram` checks the limit before queueing, so `ErrDatagramTooLarge` reaches the caller. QUIC's own limit depends on the path and would only surface in the background writer.
- Datagrams that are malformed or exceed the limit are dropped silently on receive. Sending above the limit returns `ErrDatagramTooLarge`.
- Without `CapDatagram` (WebSocket, or the switch is off), `SendDatagram` returns `ErrDatagramUnsupported`. Check `s.Supports(realtime.CapDatagram)` and fall back to `Send` if the game must also run over WebSocket.
- **Datagrams are node-local.** The Hub does not relay datagrams through the broker, because high-frequency game ticks through NATS would defeat their purpose. Use `hub.LocalSession` or `hub.LocalSessions` and route the players of one match to the same pod (see [Limits and caveats](#limits-and-caveats)).

## Cluster: broker and presence

### Broker

The broker only moves bytes between nodes, with at-most-once delivery and exact-match subjects:

| Subject | Subscribed by a node while it hosts… |
|---|---|
| `{prefix}.all` | always |
| `{prefix}.group.<base64url(group)>` | at least one local member of the group |
| `{prefix}.user.<base64url(identity)>` | at least one local session of the identity |
| `{prefix}.session.<base64url(id)>` | that session |

Subscriptions are reference-counted per group, user and session. Messages are msgpack **envelopes** carrying the operation (deliver or kick), type, stream, fallback, exclude list and payload.

| Driver | Use |
|---|---|
| `local` | Single node or tests. This is the code default. |
| `redis` | Redis Pub/Sub on one shared connection |
| `nats` | NATS core, one subscription per subject. **This project uses it.** |

**The `redis` driver under Redis ACL.** `Subscribe` returns once the server has answered the SUBSCRIBE. A channel that the user's ACL refuses (`NOPERM`) returns an error, so it never becomes a subscription that receives nothing. go-redis's `Channel` would drop that reply, so the broker reads the connection itself. A re-subscription that the server refuses after a reconnect, for example when a permission was taken away meanwhile, is logged as an error. The user needs the `@pubsub` commands and the broker's channels, which are its subjects: `&<prefix>.*`, for example `&slot-game.*` with `broker.prefix: slot-game`. Presence uses keys, `~<prefix>:presence:*`.

### Presence

| Key (Redis) | Content |
|---|---|
| `{prefix}:presence:node:{node}` | Node liveness: a string with a TTL, refreshed by heartbeat |
| `{prefix}:presence:group:{group}` | Hash of sessionID to member |
| `{prefix}:presence:user:{identity}` | Hash of sessionID to member |

- Entries of a node whose liveness key expired (a crashed pod) are filtered out on read and deleted lazily.
- A graceful shutdown removes the node's entries immediately.
- The node ID is `node-id` (or `POD_NAME`, or the hostname) plus a random 8-character suffix, so a restarted pod never inherits the entries of its previous incarnation.

| Driver | Use |
|---|---|
| `local` | Single node or tests. This is the code default. |
| `redis` | Shared across nodes. **This project uses it.** NATS core has no storage, so it cannot back presence. |

## Wire protocol

### Stream frame (both transports)

```
 0      2       3      4       5                9
 +------+-------+------+-------+----------------+---------------+
 |magic | ver   | type | flags | length (u32 BE)| payload ...   |
 |0x5754|       |      |       |                |               |
 +------+-------+------+-------+----------------+---------------+
```

The header is 9 bytes. `length` is limited by `max-message-size` (default 1 MiB); a larger frame closes the connection, which prevents memory-exhaustion attacks.

### WebTransport mapping

- **Stream 0** is the first bidirectional stream the client opens. It carries frames directly with no prefix, which keeps existing clients compatible.
- **Other streams** begin with a 2-byte big-endian logical stream ID, followed by frames. This applies to streams opened by either side. The ID must arrive within `accept-timeout`.
- **Datagram:** `[type:1][payload]`. A datagram is self-delimiting, so it carries no magic, version or length.
- **Close code:** the WebTransport session error code equals the `CloseCode`.

### Additional streams: examples

Either side can open a stream. Both directions use bidirectional streams, and both send the 2-byte ID first. Streams need `CapMultiStream`, so a WebSocket session has only stream 0. Each session holds at most `max-streams` streams (default 8, stream 0 included), and an ID cannot be opened twice.

The browser snippets use this frame helper (9-byte header, see [Stream frame](#stream-frame-both-transports)):

```js
function encodeFrame(type, payload = new Uint8Array()) {
  const buf = new Uint8Array(9 + payload.length);
  const view = new DataView(buf.buffer);
  view.setUint16(0, 0x5754); // magic
  buf[2] = 1;                // version
  buf[3] = type;
  buf[4] = 0;                // flags
  view.setUint32(5, payload.length);
  buf.set(payload, 9);
  return buf;
}
```

#### Scenario 1: the client opens a stream

Use this when the client starts a separate flow, such as uploading or a heavy query, that must not hold up stream 0.

Browser:

```js
const STREAM_UPLOAD = 2;

const stream = await wt.createBidirectionalStream();
const writer = stream.writable.getWriter();
await writer.write(new Uint8Array([STREAM_UPLOAD >> 8, STREAM_UPLOAD & 0xff])); // ID prefix, once
await writer.write(encodeFrame(REQ_UPLOAD_CHUNK, chunk));                        // then frames
// replies come back on stream.readable, as frames without a prefix
```

Server: the accept loop reads the ID and registers the stream, and the router then handles its messages.

```go
const StreamUpload realtime.StreamID = 2

func (h *UploadHandler) Register(r *realtime.Router) {
    up := r.Stream(StreamUpload)
    up.OnStream(protocol.ReqUploadChunk, h.chunk)
}

func (h *UploadHandler) chunk(ctx realtime.Context) error {
    // ... store ctx.Payload()
    return ctx.Reply(protocol.RespUploadAck, nil) // Reply answers on the arrival stream (2)
}
```

The stream ends when the client closes it, and the server releases it.

#### Scenario 2: the server opens a stream

Use this when the server pushes one kind of message, such as notifications, on its own stream.

Server: open the stream on the session (for example after login), then send on it directly or through the hub.

```go
const StreamNotify realtime.StreamID = 3

if s.Supports(realtime.CapMultiStream) {
    st, err := s.OpenStream(ctx, StreamNotify) // writes the ID prefix
    if err != nil {
        return err
    }
    _ = st.Send(protocol.RespNotify, data)
}

// From anywhere, on any node: sessions without stream 3 (WebSocket, or not
// opened yet) get it on stream 0 instead.
hub.SendToUser(ctx, userID, protocol.RespNotify, data,
    realtime.WithStream(StreamNotify, realtime.FallbackPrimary))
```

Browser: accept incoming streams, read the 2-byte ID, then read frames from the rest of the stream.

```js
async function acceptStreams(wt) {
  const incoming = wt.incomingBidirectionalStreams.getReader();
  for (;;) {
    const { value: stream, done } = await incoming.read();
    if (done) return;
    void handleStream(stream);
  }
}

async function handleStream(stream) {
  const reader = stream.readable.getReader();
  let buf = new Uint8Array();
  while (buf.length < 2) {                     // the prefix may arrive split
    const { value, done } = await reader.read();
    if (done) return;
    buf = concat(buf, value);
  }
  const id = (buf[0] << 8) | buf[1];
  // buf.subarray(2) and everything read after it are frames of stream `id`
  // (e.g. id 3: notifications)
}
```

The client can also write on a server-opened stream, so it is bidirectional too.

#### Which to choose

- **Client-driven flows** (upload, a query) are opened by the client.
- **Server pushes** work either way. The simpler option is often to let the client open an agreed stream after login (scenario 1 with stream 3) and push with `WithStream(3, ...)`. The client then only needs the open path, not an accept loop.
- **Always plan for a fallback.** A WebSocket session has only stream 0, so send pushes with `FallbackPrimary`, and make the client handle those message types on stream 0 as well.

### WebSocket mapping

- One binary WebSocket message is one frame, on stream 0 only.
- **Close code:** `4000 + CloseCode`. The private range keeps it clear of protocol codes.

### Close codes

| Code | Name | Used when |
|---|---|---|
| 0 | `CloseNormal` | Normal close, kick |
| 1 | `CloseMaintenance` | Server shutting down, hub unavailable |
| 2 | `CloseIllegal` | Handshake rejected or timed out, `Terminate` from a handler |

### Close notice

Before the server closes a session it writes one last frame on stream 0: a control frame with `flags = 0x08` (`FlagControl`), `type = 1` (`ControlClose`) and the payload `[code u32 BE][reason UTF-8]`. The reason is at most 256 bytes. It is sent for every close the server starts (kick, `Close`, `Terminate`, rejected handshake, shutdown), but not when the client already went away.

The transport close code alone is not enough. When webtransport-go closes a session it sends STOP_SENDING ahead of the close capsule, and Chrome then rejects `WebTransport.closed` with "Connection lost" and no code. A client that reconnects on errors would then undo a kick or retry a refused login. The notice travels in-band on the stream, so it arrives intact.

- **Client:** on a close notice, keep its code and reason, then close the connection yourself. Decide whether to reconnect from that code, not from what the browser reports for the session.
- **Server:** after the notice it waits for the client to close, up to `close-timeout`, then closes with the same code. A client that ignores the notice therefore still gets the transport close.
- Control frames from the client are ignored. Control types are separate from application message types, so the full `type` range stays available to handlers.

## Configuration

Key `servers.realtime` (see `configs/server.yaml`; every value can be overridden through the `REALTIME_*` environment variables):

**Defaults.** Each config struct fills its own zero fields in `ApplyDefaults()`, and a parent calls it on every nested config: `Config` → transports, `Session`, `Broker` → `Nats` / `Redis` overrides, `Presence` → `Redis` override. `ProvideConfig` runs it once after decoding. It is idempotent, and explicit values always win. A config built or modified by hand should call `cfg.ApplyDefaults()` afterwards.

```yaml
servers:
  realtime:
    transport: webtransport          # webtransport | websocket (exactly one)
    node-id: ${POD_NAME:}            # empty: hostname; a random suffix is always added
    webtransport:
      host: ""
      port: 8443
      path: /webtransport
      cert-file: /certs/tls.crt
      key-file: /certs/tls.key
      use-self-cert: false           # generate a self-signed cert (dev, with cert-hash pinning)
      max-incoming-streams: 16       # QUIC-level limit on client-opened streams
      accept-timeout: 10s            # wait for stream 0 / stream id prefix
      max-message-size: 1048576      # max frame payload (bytes)
    websocket:
      port: 8081                     # its own HTTP server, separate from http-server
      path: /ws
      allowed-origins: ["*"]
      max-message-size: 1048576
    session:
      send-queue-size: 128           # per stream
      datagram-queue-size: 64        # per session
      max-streams: 8                 # including stream 0
      handshake-timeout: 10s
      close-timeout: 3s              # drain budget on close
    broker:
      driver: nats                   # code default: local
      prefix: rt
      nats:  { active: false, ... }  # optional dedicated connection, see below
      redis: { active: false, ... }
    presence:
      driver: redis                  # code default: local
      prefix: rt
      ttl: 30s
      heartbeat: 10s
      redis: { active: false, ... }
```

### Connections: shared by default, dedicated on demand

By default the broker and presence reuse the process-wide connections: `components.mq.nats` (`internal/frameworks/mq`) and `components.db.redis`. One connection per process is the recommended NATS and Redis practice, and those components already handle the lifecycle and draining.

To isolate realtime traffic, for example on a separate NATS or Redis cluster or with other credentials, set an override block to `active: true`:

| Block | Overrides | Used when |
|---|---|---|
| `broker.nats` | `components.mq.nats` | `broker.driver: nats` |
| `broker.redis` | `components.db.redis` | `broker.driver: redis` |
| `presence.redis` | `components.db.redis` | `presence.driver: redis` |

```yaml
servers:
  realtime:
    broker:
      driver: nats
      nats:
        active: true
        urls: nats://realtime-nats:4222
        token: ${REALTIME_BROKER_NATS_TOKEN:}
        maxReconnects: -1
        # ... every field of components.mq.nats
```

- **Same schema.** An override block has exactly the same fields as the component it overrides (`mq.NatsConfig` or `db.RedisConfig`), so every setting is overridable: credentials, reconnect and timeout options, pool sizes, and the Redis mode.
- **Whole-block replacement, no merging.** When `active: true`, the block alone describes the connection, and unset fields fall back to the driver defaults, not to the shared component. Merging would leak shared credentials to another cluster, and zero values such as `maxReconnects: 0` or `db: 0` could not be told apart from "unset". The shipped `server.yaml` fills every field with the same defaults as the shared blocks.
- **Lifecycle.** A dedicated connection is a lifecycle object, included in `realtime.Objects` (see [Wiring and lifecycle](#wiring-and-lifecycle)). The lifecycle opens it before the hub and drains it after the hub, exactly like the shared component. A connection failure fails startup. Lifecycle logs name it `realtime-broker-nats`, `realtime-broker-redis` or `realtime-presence-redis`.
- **Environment variables:** `REALTIME_BROKER_NATS_*`, `REALTIME_BROKER_REDIS_*` and `REALTIME_PRESENCE_REDIS_*`, mirroring `MQ_NATS_*` and `DB_REDIS_*`.
- If both `broker.redis` and `presence.redis` are active, each opens its own client, even with identical settings.

## Wiring and lifecycle

```go
realtime.ServerSet  // realtime node: *Server, *ClusterHub (Hub, Client, Messenger, Directory), Objects
realtime.ClientSet  // other processes: *ClusterClient (Client, Messenger, Directory), Objects
```

Both sets provide `realtime.Objects`: everything realtime needs registered with the lifecycle (the server, the hub or client, and any dedicated connections). The host takes it as a whole and never lists realtime internals:

```go
func ProvideServerObjects(s1 *https.HttpServer, rt realtime.Objects) Objects {
    return append(Objects{s1}, rt...)
}
```

- `*ClusterHub` and `*ClusterClient` are `obj.Component` (phase 0) and `obj.Closeable`. It initialises after the database, MQ and dedicated connections (phase 1) and closes before them.
- `*Server` is an `obj.Server`. On shutdown, servers close first, so sessions close while the hub and its dependencies are still up. The hub closes after that.

## Limits and caveats

- **Large payloads.** Frames are buffered whole in memory and capped at 1 MiB, and NATS caps messages at about 1 MB by default. Do not send files over realtime. Upload them through HTTP to object storage and push only a reference such as `{fileId, url}`. If streaming is unavoidable, chunk it in the application on a dedicated stream.
- **Delivery is at-most-once.** See [Sending messages](#sending-messages).
- **WebTransport on Kubernetes** needs UDP end to end, and most Ingress controllers do not proxy QUIC. Expose it with a UDP `Service` (LoadBalancer or NodePort, `externalTrafficPolicy: Local` to keep client IPs). For games that rely on node-local datagrams, route a match's players to one pod (sticky routing, or a dedicated game-server allocator such as Agones).
- **Browser support for WebTransport** varies. Keep the WebSocket transport available as a fallback deployment if you must reach every browser.
- **Renaming subjects or keys** (for example changing `prefix`) makes old and new pods invisible to each other during a rolling update.

## Extending

- **New transport.** Implement `transport.Transport`, whose connections implement `transport.Conn` and optionally `MultiStreamConn` and `DatagramConn`. Capabilities are detected from these interfaces. Add a case to `ProvideTransport` and a config block.
- **New broker.** Implement `broker.Broker` with exact-match subjects and at-most-once delivery; `broker.Registry` handles local fan-out. Add it to `ProvideBroker`.
- **New presence store.** Implement `presence.Presence`, including dead-node filtering and cleanup on `Close`. Add it to `ProvidePresence`.

## Testing

```bash
go test -race ./internal/frameworks/realtime/...          # unit + integration
go test -race -short ./internal/frameworks/realtime/...   # skip container tests
```

| Test file | Covers |
|---|---|
| `realtime_test.go` | An in-memory fake transport: handshake, routing, stream routes, datagrams, multi-node delivery, kick, fallback, shutdown, config |
| `client_test.go` | `ClusterClient`: delivery to a node's sessions, presence queries, read-only Redis presence, rejection of local drivers |
| `override_test.go` | Connection overrides and the lifecycle objects |
| `transport_integration_test.go` | Real WebTransport (streams and datagrams) and WebSocket, end to end |
| `redis_integration_test.go`, `nats_integration_test.go` | Real Redis and NATS through testcontainers. These are skipped when Docker is unavailable. |

# obj: application lifecycle

[繁體中文](README.zh-TW.md)

`obj` starts and stops everything a process runs: database connections, HTTP servers, background workers, CLI commands. You hand it a list of objects. It sorts each one by the interfaces it implements, initializes and starts them in order, waits for a signal, then shuts them down in order.

## Interfaces

Every object has a name. What the lifecycle does with an object depends on which of these interfaces it implements, and one object can implement several.

| Interface | Methods | What the lifecycle does |
|---|---|---|
| `Object` | `Name() string` | Required by every interface below; the name appears in log lines |
| `Component` | `Init() error`, `Active() bool` | Calls `Init` before anything starts. An error from `Init` stops `Run` |
| `Runner` | `Start()` | Calls `Start` in its own goroutine. `Start` may block |
| `Closeable` | `Close(ctx) error` | Calls `Close` at the end of shutdown |
| `Server` | `Runner` + `Closeable` | Calls `Start` like a runner; calls `Close` first during shutdown, to stop taking new work |
| `PendingWork` | `Done() <-chan struct{}` | During shutdown, waits until `Done` is closed |
| `Activity` | `Active() bool` | If `Active` returns false, the object is not registered at all |
| `Phaseable` | `Phase() int` | Sets the object's phase (default 0); see [Phases](#phases) |

An object that matches none of them is ignored, with a warning in the log.

Framework packages already implement these. For example, `db` MySQL and Redis, and `db/mongodb` MongoDB, are components and closeables in phase 1, `mq` NATS is the same, and `httpserver.HttpServer` and `cmder.Server` are servers.

## Flow

```mermaid
flowchart TD
    R["Register(objects...)"] --> A{"Active()?"}
    A -- false --> S[skipped]
    A -- true --> C["sorted by interface"]
    C --> Run["Run()"]
    Run --> I["1. Init components<br/>(highest phase first)"]
    I --> St["2. Start runners and servers<br/>(one goroutine each)"]
    St --> W["3. Wait for SIGINT / SIGTERM<br/>or Shutdown(reason)"]
    W --> CS["4. Close servers<br/>(lowest phase first)"]
    CS --> PW["5. Wait for pending work"]
    PW --> CC["6. Close closeables<br/>(lowest phase first)"]
    CC --> WG["7. Wait for every Start to return"]
```

1. **Init components.** `Init` runs phase by phase, from the highest phase down. Within a phase, components start at the same time. The first error stops `Run` and is returned.
2. **Start runners.** Each runner and server gets its own goroutine, and `Run` does not wait for `Start` to return.
3. **Wait.** `Run` blocks until the process receives `SIGINT` or `SIGTERM`, or until something calls `Shutdown(reason)`. Only the first shutdown request counts.
4. **Close servers.** Servers close first, from the lowest phase up, so they stop accepting new requests while the databases behind them are still open.
5. **Wait for pending work.** `Run` waits until every registered `PendingWork` has closed its `Done` channel.
6. **Close closeables.** Closeables that are not servers (connections, clients) close last, from the lowest phase up.
7. **Finish.** `Run` waits for every `Start` goroutine to return, then returns `nil`.

Steps 4 to 6 share one timeout, `DefaultShutdownTimeout` (60s), which you can change with `WithShutdownTimeout`. If a step runs out of time, `Run` returns an error that wraps `context.DeadlineExceeded`. `Close` itself receives `context.Background()`, so a `Close` that never returns is not cut short. The timeout only stops `Run` from waiting for it. Errors returned by `Close` are ignored.

`Run` can only run once at a time. `Register` fails with `ErrAlreadyRunning` while it is running.

## Phases

The phase number controls the order between groups of objects:

- **Startup:** higher phases initialize first.
- **Shutdown:** lower phases close first.

So a dependency gets a higher phase than the code that uses it. `db` and `mq` use phase 1, and the default is 0. Databases therefore connect before anything else starts, and close after the servers that use them have stopped.

## Shutting down from code

`ShutdownEmitter.Shutdown(reason)` starts the same shutdown as a signal. Inject `*obj.ShutdownEmitter` into the object that decides the process is finished. `ShutdownEmitter.ShutdownWithError(reason, err)` does the same, and `Run` returns `err` (wrapped) once the shutdown completes, so a `main` that `log.Fatal`s the error of `Run` exits with code 1. Only the first request counts, its error included.

`cmder` does this: when a command such as `migrate up` finishes, it shuts down with `"exit"`. Without the read-eval-print loop, an error cobra returns (an unknown command or flag, wrong arguments) or one the command reported with `ctx.Error` becomes the shutdown error, so the process fails instead of exiting cleanly.

## Pending work

Use `PendingWork` for work that has to finish before connections close, such as a queue consumer finishing its current batch. `WorkState` is a ready-made `Work`: embed it and call `Close` when the work is done.

```go
type consumer struct {
	*obj.WorkState
	stop chan struct{}
}

func (c *consumer) Name() string { return "consumer" }

func (c *consumer) Start() {
	defer c.WorkState.Close() // Done() is closed: shutdown may continue
	for {
		select {
		case <-c.stop:
			return
		default:
			// handle one message
		}
	}
}

func (c *consumer) Close(context.Context) error { close(c.stop); return nil }
```

The consumer above is a server, so the lifecycle closes it first (step 4). That stops its loop. The lifecycle then waits for `Done` (step 5) before it closes the connections (step 6).

## Wiring

`obj` provides two Wire sets:

| Set | Builds | Use when |
|---|---|---|
| `LifecycleWithObjectsWireSet` | `*Lifecycle` with an `obj.Objects` you provide already registered | Usual case |
| `LifecycleWireSet` | An empty `*Lifecycle`; you call `Register` yourself | You build the object list at runtime |

Both need `[]obj.LifecycleOption`. Use `obj.ProvideEmptyLifecycleOptions` for the defaults, or write a provider that returns, for example, `obj.WithShutdownTimeout(30 * time.Second)`.

Each package exposes its objects as its own named type (`db.Objects`, `cmder.Objects`, and so on), so Wire can tell them apart. The service then joins them into one `obj.Objects`:

```go
func provideObjects(servers server.Objects, dbs db.Objects) obj.Objects {
	var results obj.Objects
	results = append(results, servers...)
	results = append(results, dbs...)
	return results
}
```

For a complete `main.go` and `wire.go`, see [Getting started](../README.md#getting-started).

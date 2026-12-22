# ticker: a function run periodically in the lifecycle

[繁體中文](README.zh-TW.md)

`ticker` runs a function every interval as a lifecycle server (`obj.Server`). It suits a background job of a service, such as resettling stuck rounds, expiring requests or purging old rows. [outbox](../outbox/README.md)'s Worker is built on it.

```go
loop := ticker.New("resettle", 30*time.Second, func(ctx context.Context) {
	if err := svc.ResettlePending(ctx); err != nil {
		log.Error("resettle", zap.Error(err))
	}
})
// add loop to the lifecycle's objects
```

- The first run is one interval after `Start`, not at once.
- Runs never overlap. A run that takes longer than the interval delays the next one, and the ticks missed meanwhile are dropped.
- `ctx` is cancelled at `Close`. A long run should watch it, through the database calls it makes with that context, for example.
- `Close` stops the loop and waits for the run in progress to finish. When the lifecycle's shutdown context ends first, it stops waiting.
- An error is the function's own business. Log it: the loop goes on at the next tick.
- With several replicas, every replica runs the function. Make it safe to run concurrently, for instance by locking rows with `FOR UPDATE SKIP LOCKED`.

## API

| Name | Use |
|---|---|
| `New(name, interval, tick)` | The loop; `name` is its name in the lifecycle's log |
| `Loop` | `Start`, `Close`, `Name`: an `obj.Server` |

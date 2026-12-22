# coroutine: a handler over items, phase by phase

[繁體中文](README.zh-TW.md)

`coroutine` runs a handler over items grouped by phase. Phases run one after another, in ascending or descending order. The items of a phase run concurrently on a worker pool. The lifecycle ([obj](../obj/README.md)) uses it descending to initialize components (highest phase first) and ascending to close servers and connections.

```go
init, err := coroutine.NewSequenceCoroutine(func(c obj.Component) error {
	return c.Init()
}) // ascending by default

init.Add(1, mysql)   // phase 1: connect first
init.Add(1, redis)   // with mysql, concurrently
init.Add(2, cache)   // then phase 2, once phase 1 is done

if err := init.Invoke(ctx); err != nil { ... }
```

```mermaid
flowchart LR
    subgraph p1["phase 1 (concurrent)"]
        A[mysql] ~~~ B[redis]
    end
    subgraph p2["phase 2"]
        C[cache]
    end
    p1 --> p2
```

- `Invoke` runs phase by phase. Within a phase, items run concurrently on a pool of up to `coroutine.MaxProcessors` goroutines (the number of CPUs).
- The first error stops it: `Invoke` returns the error at once, and the later phases do not run. Items of the failing phase that had already started finish on their own. A context that ends stops it the same way, with the context's error.
- The option `coroutine.SetSortDirection(coroutine.SortDirectionDesc)`, passed to `NewSequenceCoroutine`, runs the phases from highest to lowest.
- `AddByPhaseFunc(item, phaseOf)` takes the phase from the item, such as an object's `Phase()`.
- A `SequenceCoroutine` runs once at a time (`ErrAlreadyRunning`). `Clear()` empties it for reuse.

## API

| Name | Use |
|---|---|
| `NewSequenceCoroutine(handler, opts...)`, `SequenceCoroutine` | The runner |
| `Add(phase, item)`, `AddByPhaseFunc(item, phaseOf)`, `Clear()` | Its items |
| `Invoke(ctx)` | Run every phase |
| `SetSortDirection`, `SortDirectionAsc`, `SortDirectionDesc` | The order of the phases |
| `HandlerFunc`, `PhaseOfFunc`, `Optional` | Function types |
| `MaxProcessors`, `ErrAlreadyRunning` | The pool size, and the error of a second `Invoke` |

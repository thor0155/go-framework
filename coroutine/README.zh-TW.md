# coroutine：依階段對一組項目執行 handler

[English](README.md)

`coroutine` 對依階段分組的項目執行同一個 handler。各階段依遞增或遞減順序一個接一個執行；同一階段的項目在 worker pool 上並行執行。生命週期（[obj](../obj/README.md)）以遞減順序用它初始化 component（階段最大的先），以遞增順序用它關閉 server 與連線。

```go
init, err := coroutine.NewSequenceCoroutine(func(c obj.Component) error {
	return c.Init()
}) // 預設遞增

init.Add(1, mysql)   // 第 1 階段：最先連線
init.Add(1, redis)   // 和 mysql 並行
init.Add(2, cache)   // 第 1 階段全部完成後，才執行第 2 階段

if err := init.Invoke(ctx); err != nil { ... }
```

```mermaid
flowchart LR
    subgraph p1["第 1 階段（並行）"]
        A[mysql] ~~~ B[redis]
    end
    subgraph p2["第 2 階段"]
        C[cache]
    end
    p1 --> p2
```

- `Invoke` 一個階段接一個階段執行。同一階段內，項目在最多 `coroutine.MaxProcessors`（CPU 數量）個 goroutine 的 pool 上並行執行。
- 遇到第一個錯誤就停止：`Invoke` 立刻回傳這個錯誤，之後的階段不會執行。出錯的那個階段中已經開始的項目，會自己執行完。context 結束時也會以同樣方式停止，並回傳 context 的錯誤。
- 傳給 `NewSequenceCoroutine` 的選項 `coroutine.SetSortDirection(coroutine.SortDirectionDesc)` 讓階段由大到小執行。
- `AddByPhaseFunc(item, phaseOf)` 從項目本身取得階段，例如物件的 `Phase()`。
- 一個 `SequenceCoroutine` 同一時間只能執行一次（否則回傳 `ErrAlreadyRunning`）。`Clear()` 會清空項目，以便重複使用。

## API

| 名稱 | 用途 |
|---|---|
| `NewSequenceCoroutine(handler, opts...)`、`SequenceCoroutine` | 執行器 |
| `Add(phase, item)`、`AddByPhaseFunc(item, phaseOf)`、`Clear()` | 它的項目 |
| `Invoke(ctx)` | 執行所有階段 |
| `SetSortDirection`、`SortDirectionAsc`、`SortDirectionDesc` | 階段的順序 |
| `HandlerFunc`、`PhaseOfFunc`、`Optional` | 函式型別 |
| `MaxProcessors`、`ErrAlreadyRunning` | pool 的大小，以及重複呼叫 `Invoke` 時的錯誤 |

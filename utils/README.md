# utils: small helpers

[繁體中文](README.zh-TW.md)

Helpers too small for a package of their own, grouped by what they work on.

| Package | What it has |
|---|---|
| `utils` | `ObjectToZapFields`, `IsZero` |
| `utils/cachetime` | Durations with jitter |
| `utils/gormtool` | gorm query scopes, row locks, `Take`, bulk statements |
| `utils/mongotool` | A sort builder and operator names for the MongoDB driver |
| `utils/nettool` | Telling a normal disconnect from a failure |
| `utils/slicetool` | De-duplicating slices |

## utils

`ObjectToZapFields(cfg)` turns the non-zero fields of a struct (or a pointer to one) into zap fields, named by their `mapstructure` tag. The servers use it to log their configuration at startup:

```go
log.Info("server configured", utils.ObjectToZapFields(cfg)...)
```

It logs every non-zero field, secrets included. Never pass it a struct that holds a password, a token or a key. `IsZero(v)` is the zero test it uses.

## utils/cachetime

```go
ttl := cachetime.WithJitter(30*time.Minute, 5*time.Minute) // 25 to 35 minutes
ttl = cachetime.WithJitterRatio(30*time.Minute, 0.2)        // ±20%
```

Spread cache expirations, so that entries written together do not expire together and send a burst of misses to the database. `WithJitterRatio` keeps the spread in step when the base changes.

## utils/gormtool

Scopes that build a query from optional filters, so a list handler needs no `if` per filter:

```go
var status, from, to any // nil: no filter
if req.Status != "" {
	status = req.Status
}
q := mysql.Session().WithContext(ctx).Model(&Member{}).Scopes(
	gormtool.IfEqual("status", status),
	gormtool.IfInRange("created_at", from, to), // one end alone gives >= or <=
)
```

The `If*` scopes test the value against an untyped `nil`. A nil pointer is not one: `IfEqual("status", (*int)(nil))` is applied, as `status = NULL`. Pass `nil` itself, or a variable of type `any`, to leave a filter out.

| Scope | Condition |
|---|---|
| `Equal`, `In`, `GreaterThan`, `GEqThan`, `LessThan`, `LEqThan` | `=`, `IN`, `>`, `>=`, `<`, `<=` |
| `InRange(col, start, end)`, `Clamp(col, min, max)` | `BETWEEN` (ends included); `>` and `<` (ends excluded) |
| `IfEqual`, `IfIn`, `IfGreaterThan`, … `IfInRange`, `IfClamp` | The same, left out when the value is `nil`; with one end `nil`, a range keeps the other end |
| `Join`, `LeftJoin`, `RightJoin` | Joins |

| Other | Use |
|---|---|
| `Take[T](q)` | The first row, or `(nil, nil)` when none matches, instead of `ErrRecordNotFound` |
| `LockForUpdate`, `InsertIgnore` | Clauses: `q.Clauses(gormtool.LockForUpdate)` for `SELECT ... FOR UPDATE` |
| `InsertSelect`, `CreateTempTable`, `Truncate` | Bulk statements, for jobs and reports |
| `BatchSize` | 1000, a batch size for `CreateInBatches` and the like |

## utils/mongotool

`NewSortBuilder().Add("created_at", mongotool.DESC).Build()` builds a `bson.D` sort, in the order the keys were added. Operator constants such as `OperatorEq` (`$eq`) spell the query operators.

## utils/nettool

`IsExpectedDisconnect(err)` reports whether a network error is a normal end of a connection: a cancelled context, EOF, a closed connection, and the like. A WebSocket or stream server uses it to log only real failures.

## utils/slicetool

| Function | Gives |
|---|---|
| `Unique(xs)` | The distinct values, in first-seen order |
| `UniqueBy(xs, key)` | The items with distinct keys, the first of each |
| `MapUnique(xs, fn)` | The distinct results of `fn` |

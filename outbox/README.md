# outbox: messages that exist if and only if their change committed

[繁體中文](README.zh-TW.md)

`outbox` is a transactional outbox. A message is written to a table in the same transaction as the business change it describes. A `Worker` then hands it to a `Handler`: one that publishes to NATS JetStream (`JetStreamHandler`), or any processing of your own (sending mail, calling an API).

This removes the two failures of "commit, then publish": a change that committed but whose message was lost when the process died in between, and a message published for a change that then rolled back.

```mermaid
sequenceDiagram
    participant S as service
    participant DB as MySQL
    participant W as Worker
    participant H as Handler (JetStream)
    S->>DB: BEGIN; UPDATE wallet; INSERT outbox; COMMIT
    loop every Interval
        W->>DB: BEGIN; SELECT pending ... FOR UPDATE SKIP LOCKED
        W->>H: Handle(messages in ID order)
        H-->>W: n handled
        W->>DB: mark the first n done; COMMIT
    end
    W->>DB: delete messages handled before the retention
```

## Writing a message

```go
store := outbox.NewStore(outbox.DefaultTable, tr) // tr tracing.Propagator

err := db.Transaction(mysql.Session().WithContext(ctx), func(tx *gorm.DB) error {
	if err := tx.Create(&entry).Error; err != nil {
		return err
	}
	payload, _ := json.Marshal(BalanceChanged{ID: entry.ID, PlayerID: p, Balance: b})
	return store.Add(tx, "wallet.balance", payload)
})
```

The payload is bytes. A topic's producer and consumers agree on its format (JSON, msgpack, protobuf…) as part of the topic's schema.

## Handing messages over

```go
worker := outbox.NewWorker(store, outbox.Config{}, mysql.Session,
	outbox.JetStreamHandler(nats, tr, "platform", 0), log)
// add worker to the lifecycle's objects: it is a server
```

`JetStreamHandler(nats, tr, prefix, timeout)` publishes each message to the JetStream subject named by its topic, in order. It counts a message handled once the stream has stored it, which means its PubAck arrived within `timeout` (0 means 5 s).

- Each message carries the ID `<prefix>-<id>`. A message published again after a crash (stored, but not yet marked done) is dropped by the stream within its duplicate window. Give each outbox table that publishes to the same stream a prefix of its own.
- A subject that no stream stores fails, and the message is retried on later runs. Streams are infrastructure: they are created outside the service ([mq](../mq/README.md#streams-are-infrastructure)).
- A message written in a trace is published in a producer span of that trace, `send <topic>`, started through `tr` (a `tracing.Propagator` and `tracing.Messaging`), whose context goes in the NATS header; the consumer continues it with tracing's `StartConsume` ([tracing](../tracing/README.md#messages)).

A Handler of your own:

```go
mailer := outbox.HandlerFunc(func(ctx context.Context, msgs []*outbox.Message) (int, error) {
	for i, m := range msgs {
		if err := send(ctx, m.Payload); err != nil {
			return i, err // the first i are done; the rest come again
		}
	}
	return len(msgs), nil
})
```

`Handle` gets up to `BatchSize` messages in ID order and returns `n`: the first `n` were handled and are marked done, and the rest are handed over again later. An error is logged, and `n` still counts.

## Delivery

- **At least once.** A message is marked done only after its Handler reported it handled, so a crash in between hands it over again. Consumers deduplicate by an ID in the payload.
- **In order, per Worker.** A Worker hands its messages over in ID order. One that keeps failing holds back the Worker's later messages until it succeeds.
- **Several replicas.** Pending rows are locked with `FOR UPDATE SKIP LOCKED`, so a Worker can run on every replica. Their batches then run in parallel, and the order across batches is not kept.
- **Held locks.** `Handle` runs inside the transaction that locks the messages, so other replicas skip them meanwhile. A slow Handler (an HTTP call per message) holds the locks and a database connection for that long: give its Worker a small `BatchSize`.

## Scopes: parts of a service that handle messages differently

A service has one outbox table and one `Store`. When some topics need another Handler, give each part a `Scope` of the Store, naming its topics, and build a Worker of its own from it:

```go
store := outbox.NewStore(outbox.DefaultTable, tr) // tr tracing.Propagator
events := store.Scope("wallet.balance", "round.settled")
mail := store.Scope("mail.send") // Add refuses other topics

eventsWorker := outbox.NewWorker(events, cfg, mysql.Session, outbox.JetStreamHandler(nats, tr, "platform", 0), log)
mailWorker := outbox.NewWorker(mail, outbox.Config{BatchSize: 10}, mysql.Session, mailer, log)
```

Each Worker locks and handles only its scope's topics, so a slow or failing Handler holds back only its own topics. Do not also build a Worker from the whole Store, because it would take the scopes' messages too.

## The table

Create it from a migration of the service, in the transaction of its other tables, and add the headers column (schema version 2):

```go
Migrate:  func(tx *gorm.DB) error { return outbox.CreateTable(tx, outbox.DefaultTable) },
Rollback: func(tx *gorm.DB) error { return outbox.DropTable(tx, outbox.DefaultTable) },

Migrate:  func(tx *gorm.DB) error { return outbox.AddHeaders(tx, outbox.DefaultTable) },
Rollback: func(tx *gorm.DB) error { return outbox.DropHeaders(tx, outbox.DefaultTable) },
```

```sql
CREATE TABLE outbox (
  id           BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  topic        VARCHAR(64) NOT NULL,
  payload      MEDIUMBLOB NOT NULL,
  headers      BLOB NULL,              -- AddHeaders, version 2
  created_at   DATETIME(3) NOT NULL,
  published_at DATETIME(3) NULL,
  INDEX idx_outbox_published_at (published_at),
  INDEX idx_outbox_topic_published_at (topic, published_at)
);
```

- What `CreateTable` creates never changes (schema version 1), so a migration that calls it gives the same table whenever it runs. Later versions come as separate functions that upgrade the table: `AddHeaders` is version 2.
- `headers` is the trace context of the change that wrote the message, a JSON object (`traceparent`, …), NULL outside a trace. `Add` takes it from the transaction's context. A table without the column (version 1) keeps working, without traces: `Add` looks for the column once per Store.
- `MEDIUMBLOB` (up to 16 MB) costs no more than `BLOB` for small payloads, and leaves room above NATS's default 1 MB limit. To read a JSON payload in SQL, use `CONVERT(payload USING utf8mb4)`.
- `published_at` is set when the message was handled, whatever the Handler did with it.

## Configuration

`outbox.Config`; zero fields take the defaults:

| Field | Default | Meaning |
|---|---|---|
| `Interval` | 1 s | How often pending messages are looked for. Each run drains batches until one comes back short or fails |
| `BatchSize` | 100 | Messages per `Handle` call and per transaction |
| `Retention` | 7 days | Handled messages are deleted after this; a negative value keeps them |
| `PurgeInterval` | 1 minute | How often expired messages are deleted |
| `PurgeBatch` | 1000 | Rows per delete statement |

## API

| Name | Use |
|---|---|
| `NewStore(table, tr)`, `Store.Add`, `Store.Scope`, `Store.Table`, `Store.Topics` | Write messages; scope them |
| `Store.LockPending`, `Store.MarkDone`, `Store.Purge` | What the Worker does, for a loop of your own |
| `NewWorker(store, cfg, db, handler, log)`, `Worker` | The lifecycle server that hands messages over |
| `Worker.ProcessBatch`, `Worker.Drain`, `Worker.Purge` | One step of the Worker, for tests |
| `Handler`, `HandlerFunc`, `JetStreamHandler` | What happens to the messages |
| `Message`, `Config` | A row, and the Worker's settings |
| `CreateTable`, `DropTable`, `DefaultTable` | The table |
| `AddHeaders`, `DropHeaders` | Schema version 2, and back |
| `Message.TraceCarrier()` | The trace the message carries, for a Handler of your own to `Extract` |

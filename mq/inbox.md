# NATS inboxes: design and flows

English | [繁體中文](inbox.zh-TW.md)

How NATS gets a reply back to whoever asked, how JetStream uses the same mechanism, and why `inboxPrefix` ([README](README.md#configuration)) exists and how to pair it with the server's permissions.

Written against nats.go v1.56 and nats-server 2.x; the traces in §10 are real output.

## Contents

1. [In short](#1-in-short)
2. [Terms](#2-terms)
3. [Request and reply: core NATS inboxes](#3-request-and-reply-core-nats-inboxes)
4. [How the client hands a reply to the right call](#4-how-the-client-hands-a-reply-to-the-right-call)
5. [JetStream uses inboxes too](#5-jetstream-uses-inboxes-too)
6. [The whole journey of one event](#6-the-whole-journey-of-one-event)
7. [Permissions: who needs what](#7-permissions-who-needs-what)
8. [Why inboxPrefix](#8-why-inboxprefix)
9. [Following the code](#9-following-the-code)
10. [See it yourself](#10-see-it-yourself)
11. [Common misreadings](#11-common-misreadings)

---

## 1. In short

- NATS has publish and subscribe, and no reply channel. To ask and get an answer, the asker puts a **return address** (reply-to) on the request and subscribes to it first. That address is the **inbox**, by default `_INBOX.<random>`.
- Reply-to is a **field** of the protocol line, not a header. The answerer needs to know nothing in advance: it publishes the answer to the address the request carries.
- JetStream has no reply channel of its own. **Publish acknowledgements, API answers and the messages a pull consumer fetches** are all sent by the JetStream server to the asker's inbox.
- Every request has its own reply-to, but nats.go **subscribes once** to a shared entry for ordinary requests and tells replies apart by their last token.
- The server decides who may subscribe to what by subject alone. When every user may subscribe to `_INBOX.>`, anyone can read anyone's replies, the JetStream messages others pull included. `inboxPrefix` puts each user's replies under a prefix of its own (`_INBOX_game`, say), so the server can allow it `_INBOX_game.>` alone.

## 2. Terms

| Term | Meaning |
|---|---|
| subject | A message's address, such as `game.round.settled`. Split by `.` into tokens |
| `*`, `>` | Wildcards: `*` matches one token, `>` all the tokens after it, last only |
| reply-to | The protocol line's field saying "send the answer here"; `nats.Msg.Reply` in Go |
| inbox | A subject replies come back on; by convention it starts with `_INBOX` |
| header | A message's extra fields (`nats.Msg.Header`), such as `traceparent` or `Nats-Msg-Id`; unrelated to reply-to |
| sid | Subscription id. The client numbers its subscriptions; the server sends it with each message, and the client hands the message to that subscription |
| shared entry (response mux) | The single wildcard subscription nats.go makes for ordinary requests, shared by all of them |
| token | Under the shared entry, each request's own last subject token |
| `respMap` | nats.go's internal map: token → the channel a call waits on |
| ack | What a consumer sends JetStream once it has handled a message, published to `$JS.ACK.…` |

## 3. Request and reply: core NATS inboxes

### 3.1 The protocol lines

Client and server talk in lines of text. These are the ones inboxes involve:

```
SUB  <subject> <sid>                                     client → server: subscribe
PUB  <subject> [reply-to] <size>                          client → server: publish, no headers
HPUB <subject> [reply-to] <header size> <total size>       client → server: publish with headers
MSG  <subject> <sid> [reply-to] <size>                    server → client: a message for one of your subscriptions
HMSG <subject> <sid> [reply-to] <header size> <total size> the same, with headers
```

Reply-to sits on the line, apart from the headers and the body:

```
HPUB game.round.settled _INBOX_game.Ab12Cd.x7 62 190\r\n         ← the line: subject, reply-to, sizes
NATS/1.0\r\nNats-Msg-Id: game-1234\r\ntraceparent: 00-…\r\n\r\n   ← headers
{"roundId":"…"}\r\n                                                ← body
```

### 3.2 Four steps

```
 asker                          NATS server                      answerer
   │ ① SUB _INBOX.abc 1            │                               │
   │──────────────────────────────▶│                               │
   │ ② PUB svc.echo _INBOX.abc 2   │                               │
   │──────────────────────────────▶│ MSG svc.echo 9 _INBOX.abc 2   │
   │                               │──────────────────────────────▶│ ③ reads msg.Reply,
   │                               │       PUB _INBOX.abc 2        │   publishes the answer
   │       MSG _INBOX.abc 1 2      │◀──────────────────────────────│
   │◀──────────────────────────────│                               │
   │ ④ sid 1 → the waiting call    │                               │
```

1. The asker subscribes to a random inbox;
2. it sends the request with that inbox as reply-to;
3. the server hands the request, reply-to included, to the answerer, which publishes the answer to reply-to;
4. the answer reaches the asker's subscription.

The answerer's code:

```go
nc.Subscribe("svc.echo", func(m *nats.Msg) {
    // m.Reply is the asker's return address, "_INBOX.abc" say
    m.Respond(answer) // nc.Publish(m.Reply, answer)
})
```

**Each request carries its own return address; nothing is agreed in advance.** The answerer has no inbox settings at all.

### 3.3 Why inbox names are random

Everyone subscribed to `_INBOX.abc` gets the answers sent there; a random name keeps others from guessing it. A wildcard makes guessing unnecessary: a subscriber to `_INBOX.>` gets every inbox's answers (§8).

## 4. How the client hands a reply to the right call

### 4.1 First: the sid finds the subscription

Every `MSG` from the server carries a sid. nats.go finds the subscription by it and calls that subscription's handler; **it does not match subjects**.

### 4.2 Then, for ordinary requests: the shared entry and a token

A SUB before each request and an UNSUB after would cost two lines each time. nats.go shares one entry instead (`createNewRequestAndSend`):

```
At the connection's first request:
  prefix = <inboxPrefix>.<nuid>.          _INBOX_game.Ab12Cd., say
  SUB _INBOX_game.Ab12Cd.* 1              ← the only subscription, for the connection's life

For each request:
  token = 8 random characters             x7, say
  respMap["x7"] = a new channel
  PUB <subject> _INBOX_game.Ab12Cd.x7 …
  the caller waits on the channel for the reply or its timeout

When the reply reaches _INBOX_game.Ab12Cd.x7 (respHandler):
  sid 1 → the shared entry → last token "x7" → respMap["x7"]'s channel
  delete respMap["x7"] (one reply per request)
  send the reply on the channel; the caller wakes
```

When no reply comes in time, the caller deletes its `respMap` entry itself and returns a timeout.

`nats.UseOldRequestStyle()` goes back to one SUB per request. go-framework does not use it; the `nats` CLI's `req` does (§10.2).

### 4.3 The three parts of an inbox name

Taking `_INBOX_game.Ab12Cd.x7` (`Ab12Cd` is 22 characters in fact):

| Part | Chosen by | When |
|---|---|---|
| `_INBOX_game` | the configuration's `inboxPrefix`; `_INBOX` when unset | at deployment |
| `Ab12Cd` | nats.go, a random `nuid` | once per connection, at its first request; differs per pod and per restart |
| `x7` | nats.go, at random | once per request |

The server's permission says `_INBOX_game.>`, which covers whatever the random parts turn out to be.

## 5. JetStream uses inboxes too

JetStream is built on core NATS, and **the answerer is the JetStream server itself**. It does to each request what the answerer in §3 does: reads reply-to and publishes the answer there.

| What the asker does | The request | JetStream's answer | Sent to |
|---|---|---|---|
| `js.Publish`, `js.PublishMsg` | `HPUB game.round.settled <inbox>` | `{"stream":"GAME","seq":1234}` | the shared entry |
| `PublishAsync` | the same | the same | another shared entry, `<prefix>.<nuid>.*` |
| The JetStream API: create a stream or a consumer, read their info | `PUB $JS.API.CONSUMER.CREATE.… <inbox>` | the API's JSON answer | the shared entry |
| A pull consumer's fetch | `PUB $JS.API.CONSUMER.MSG.NEXT.<stream>.<consumer> <inbox>` | **the messages themselves**, maybe many | that pull's own inbox |

### 5.1 A publish is a request

A synchronous `js.PublishMsg` waits for JetStream to confirm it stored the message, so underneath it is `conn.RequestMsgWithContext`. go-framework's outbox publishes this way ([outbox/handler.go](../outbox/handler.go)).

### 5.2 A pull consumer's fetch

A pull request's reply-to is not the shared entry but an inbox of the pull's own:

```
SUB _INBOX_admin.Qw34Er 2
PUB $JS.API.CONSUMER.MSG.NEXT.PLATFORM.dashboard _INBOX_admin.Qw34Er
    {"batch":500,"expires":30000000000,…}
```

JetStream **keeps the pull request**: "500 messages, to `_INBOX_admin.Qw34Er`, for 30 seconds". Matching messages go there until the batch is used up or the request expires:

```
HMSG platform.round.closed 2 $JS.ACK.PLATFORM.dashboard.1.314.313.<time>.0 …
```

- The subject is the message's **own**, not the inbox. nats.go hands it on by sid `2`, so `msg.Subject()` is `platform.round.closed`;
- reply-to is the **ack address** JetStream made, which `msg.Ack()` publishes to. It holds, in order, the stream, the consumer, the delivery count, the stream sequence, the consumer sequence, the time and the number pending, so JetStream knows which message is acknowledged;
- headers come through as published; `traceparent` joins the consumer to the publisher's trace.

The same inbox also gets JetStream's status messages (heartbeats, "no messages", the request expired). They have no body, only a status header, and nats.go handles them without calling your handler.

| Way | When its inbox is made |
|---|---|
| `Consume`, `Messages` | once at the start, used for the whole consumption; nats.go sends the next MSG.NEXT before the batch runs out. A new one only when it stops or is restarted |
| `Fetch` | one per call, unsubscribed when it is done |

A service with three consumers, each in `Consume`, has three such inboxes; however many, they all start with the connection's prefix.

## 6. The whole journey of one event

Platform publishes `platform.round.closed` and admin's consumer handles it. These are **two unrelated request and replies**:

```
First: platform ⇄ JetStream
  platform:  HPUB platform.round.closed _INBOX_platform.Mn90Pq.x7 …
  JetStream: stores it in the PLATFORM stream (subject, headers, body; not reply-to)
  JetStream: PUB _INBOX_platform.Mn90Pq.x7  {"stream":"PLATFORM","seq":314}
  platform's js.PublishMsg returns → the outbox marks the row published

    (any time may pass; admin need not even be running)

Then: admin ⇄ JetStream
  admin:     PUB $JS.API.CONSUMER.MSG.NEXT.PLATFORM.dashboard _INBOX_admin.Qw34Er …
  JetStream: HMSG platform.round.closed 2 $JS.ACK.PLATFORM.dashboard.1.314.313.… …
  admin, once done: PUB $JS.ACK.PLATFORM.dashboard.1.314.313.…  +ACK
```

What follows:

- `_INBOX_platform.Mn90Pq.x7` carries one "stored", then has no use. **The consumer never sees it and cannot reply to the publisher.**
- The publisher waits for JetStream's acknowledgement, never for a consumer. That is the point of JetStream: consumers may be late, many, and get messages again.
- When you need the other side's result at once, use core NATS request and reply (§3), or gRPC or HTTP, not JetStream.

## 7. Permissions: who needs what

An answer **is always a publish**; what differs is whether the publisher needs a permission for it.

| Role | Needs | Why |
|---|---|---|
| The asker | **subscribe** to its own inbox, such as `_INBOX_game.>` | Without it not even its own replies arrive, and each request times out |
| JetStream answering | nothing | The server's own replies come from no user connection, so user permissions do not apply |
| A service answering | publish to the asker's inbox, usually `allow_responses: true` | Which allows a reply to the reply-to of a request just received, and no other publish to inboxes |
| A consumer's ack | **publish** to `$JS.ACK.<stream>.<consumer>.>` | The ack is the consumer's own publish. Without it the ack is refused, and the message comes again after `AckWait` |

A service that only talks to JetStream needs no permission to publish to any inbox. Broken into, it still cannot pose as JetStream and forge another user's replies.

## 8. Why inboxPrefix

### 8.1 The problem: a shared `_INBOX.>`

The default prefix is `_INBOX`. For every user to get its replies, each must be allowed `subscribe: _INBOX.>`. And the server's rule is: **every subscription matching a subject gets a copy**.

Say game is broken into:

```
SUB _INBOX.> 1
→ platform's publish acknowledgements
→ every platform.round.closed admin pulls (player, bet, win)
→ the answers to an operator tool's JetStream API calls
```

It cannot forge a reply (no permission to publish to inboxes), but it **can read** them.

### 8.2 The fix: a prefix per user

The client (the configuration; go-framework makes it `nats.CustomInboxPrefix`):

```yaml
components:
  mq:
    nats:
      username: game
      inboxPrefix: _INBOX_game
```

The server (nats.conf):

```
{ user: game,  permissions: { publish: ["game.>"],  subscribe: ["_INBOX_game.>"] } }
{ user: admin, permissions: { publish: [...],       subscribe: ["_INBOX_admin.>"] } }
```

nats.go's shared entry (§4.2), `PublishAsync`'s entry and a pull consumer's fetches (§5.2) all use the connection's prefix, so this one setting covers every reply. Game is now refused both `_INBOX_admin.>` and `_INBOX.>` (§10.3).

### 8.3 Why `_INBOX_game` and not `_INBOX.game`

While any user still needs `_INBOX.>` (a tool or operator that cannot set a prefix), `_INBOX.game` falls inside what that user may read, and the gap only moves. `_INBOX_game` differs from `_INBOX` in its first token, so `_INBOX.>` never matches it.

nats.go refuses a prefix with `*` or `>` in it or ending in `.`, and `Init` fails.

### 8.4 When you add a user

1. `inboxPrefix: _INBOX_<user>` in its configuration;
2. `_INBOX_<user>.>` in its subscribe permissions on the server;
3. if it consumes, `$JS.ACK.<stream>.<consumer>.>` and the `$JS.API.…` subjects it uses in its publish permissions.

When the two sides do not match, the client gets an asynchronous `Permissions Violation for Subscription to "<inbox>"` (go-framework logs it as an error) and every request after it times out; the server logs `Subscription Violation - Subject "<inbox>"`.

## 9. Following the code

An outbox publish, from the top down:

| Where | What it does |
|---|---|
| [`mq/nats.go`](nats.go) `Init` | adds `nats.CustomInboxPrefix` when `inboxPrefix` is set, kept in `nc.Opts.InboxPrefix` |
| [`outbox/handler.go`](../outbox/handler.go) | builds `nats.Msg{Subject, Data, Header}`, writes `traceparent`, calls `js.PublishMsg(…, WithMsgID(…))`. No reply-to here |
| nats.go `jetstream/publish.go` `PublishMsg` | calls `js.conn.RequestMsgWithContext(ctx, m)` |
| nats.go `context.go` `requestWithContext` | calls `createNewRequestAndSend`, then waits on the channel or for `ctx` |
| nats.go `nats.go` `createNewRequestAndSend` | `newRespInbox()` makes `<prefix>.<nuid>.<token>`; registers `respMap[token]`; subscribes to `<prefix>.<nuid>.*` the first time; `publish(subj, respInbox, …)` |
| nats.go `nats.go` `publish` | writes `HPUB <subj> <reply> <header size> <total size>` to the connection's buffer |
| nats.go `nats.go` `respHandler` | on a reply: `respToken(m.Subject)` gives the token, the channel is taken out of `respMap` and deleted, the reply sent on it |
| nats.go `jetstream/pull.go` `Consume` and the others | `conn.NewInbox()` makes `<prefix>.<nuid>`, subscribes to it, then sends MSG.NEXT |
| nats.go `jetstream/jetstream.go` `New` | takes `replyPrefix` from `nc.Opts.InboxPrefix`, for `PublishAsync` |

[`mq/nats_integration_test.go`](nats_integration_test.go) checks that with `_INBOX_test`, the replies to creating a stream, publishing, creating a consumer and fetching all come back on `_INBOX_test.>`, and none on `_INBOX.>`.

## 10. See it yourself

Needs Docker. In Git Bash, put `MSYS_NO_PATHCONV=1` before the commands so paths are not rewritten.

### 10.1 A NATS server that prints the protocol

```sh
docker network create nats-lab
docker run -d --name nats-lab --network nats-lab nats:2-alpine -js -V   # -V: trace every protocol line
docker run --rm -it --network nats-lab natsio/nats-box                  # a shell with the nats CLI
```

### 10.2 In nats-box

```sh
S="-s nats://nats-lab:4222 --inbox-prefix _INBOX_lab"
nats $S stream add DEMO --subjects "demo.>" --storage memory --defaults
nats $S req demo.hello '{"n":1}'                 # a request to a stream's subject is a publish: {"stream":"DEMO","seq":1}
nats $S consumer add DEMO reader --pull --filter "demo.>" --ack explicit --deliver all --defaults
nats $S consumer next DEMO reader --count 1 --ack
```

The protocol, from another terminal:

```sh
docker logs nats-lab 2>&1 | grep -E '\[(SUB|PUB|HPUB|MSG|HMSG) ' | grep -v '\$SYS'
```

Real output, cut down (`<<-` came from the client, `->>` went from the server):

```
Creating the stream: the shared entry is subscribed once, each request takes a token
<<- [SUB _INBOX.q9shpvViwRxSkKNIGqUuLl.*  1]
<<- [PUB $JS.API.INFO _INBOX.q9shpvViwRxSkKNIGqUuLl.MQdDvX8C 0]
->> [MSG _INBOX.q9shpvViwRxSkKNIGqUuLl.MQdDvX8C 1 373]
<<- [PUB $JS.API.STREAM.CREATE.DEMO _INBOX.q9shpvViwRxSkKNIGqUuLl.jMgiuLMo 394]
->> [MSG _INBOX.q9shpvViwRxSkKNIGqUuLl.jMgiuLMo 1 823]

nats req: the CLI's old style, one SUB per request; the prefix is _INBOX_lab now
<<- [SUB _INBOX_lab.OIDhID8OLRBicLnN8hLm6o.u2RpiDck  1]
<<- [PUB demo.hello _INBOX_lab.OIDhID8OLRBicLnN8hLm6o.u2RpiDck 7]
->> [MSG _INBOX_lab.OIDhID8OLRBicLnN8hLm6o.u2RpiDck 1 25]          ← the 25-byte publish acknowledgement

consumer next: the pull's own inbox; the message comes on its own subject, reply-to is the ack address
<<- [SUB _INBOX_lab.HV6suNjaUc4e8QRGMg5mgM.7G9331Eb  2]
<<- [PUB $JS.API.CONSUMER.MSG.NEXT.DEMO.reader _INBOX_lab.HV6suNjaUc4e8QRGMg5mgM.7G9331Eb 32]
->> [MSG demo.hello 2 $JS.ACK.DEMO.reader.1.1.1.1798187241342085039.1 7]
<<- [PUB $JS.ACK.DEMO.reader.1.1.1.1798187241342085039.1 4]          ← +ACK
```

Next to requests such as `$JS.API.CONSUMER.CREATE.DEMO.reader.demo.>` you will also see `JETSTREAM - <<- [SUB …]`: the server's own subscriptions, no user's.

The `nats` CLI here stands in for any client. In a service on go-framework, `/connz?subs=1` on the server's monitoring port (8222) lists what each connection subscribes to: one `<prefix>.<nuid>.*` once it has published, plus one `<prefix>.<nuid>` per running `Consume`.

### 10.3 Permissions

A server with users:

```sh
docker rm -f nats-lab
docker run -d --name nats-lab --network nats-lab --entrypoint sh nats:2-alpine -c '
cat > /tmp/lab.conf <<EOF
jetstream: {}
authorization {
  users: [
    { user: game,  password: g, permissions: { publish: ["game.>"],  subscribe: ["_INBOX_game.>"] } }
    { user: admin, password: a, permissions: { publish: ["admin.>"], subscribe: ["_INBOX_admin.>"] } }
  ]
}
EOF
exec nats-server -c /tmp/lab.conf'
```

In nats-box:

```sh
nats -s nats://game:g@nats-lab:4222 sub "_INBOX_admin.>"     # Permissions Violation: admin's replies stay unread
nats -s nats://game:g@nats-lab:4222 sub "_INBOX.>"           # Permissions Violation
nats -s nats://game:g@nats-lab:4222 --timeout 2s req game.x hi
    # no prefix: not even its own inbox may be subscribed to
    # Permissions Violation for Subscription to "_INBOX.oQr2yvWG0JMsVc3bep7bhT.0kk4ba8J"
nats -s nats://game:g@nats-lab:4222 --inbox-prefix _INBOX_game sub "_INBOX_game.>"   # allowed
```

The server's log:

```
"$G/user:game" - Subscription Violation - Subject "_INBOX_admin.>", SID 1
```

### 10.4 Clean up

```sh
docker rm -f nats-lab && docker network rm nats-lab
```

## 11. Common misreadings

**Reply-to is a header?**
No: a field of the protocol line (§3.1). Headers carry things such as `traceparent` and `Nats-Msg-Id`.

**A new inbox for every request handled?**
Not for ordinary requests: the shared entry is subscribed once per connection, and each request makes a token in memory (§4.2). A `Consume` uses one inbox for its whole run; only `Fetch` makes one per call (§5.2).

**Publishing to three subjects makes three inboxes?**
No. Inboxes follow the connection, not the subject: the three publishes share the entry, each with its own token. Only several `Consume`s make several inboxes.

**The `Ab12Cd` after the prefix is configured?**
No. Only the prefix comes from the configuration; the rest nats.go makes at run time (§4.3). The answerer configures nothing either.

**The consumer gets the publisher's inbox from the message and replies to it?**
No. JetStream does not store reply-to. The reply-to a consumer gets is `$JS.ACK.…`, for the ack, not a way back to the publisher (§6).

**Inboxes exist because JetStream cannot do request and reply?**
Inboxes are core NATS's; JetStream is a user of them: publish acknowledgements, the API and pulls are all request and reply between the asker and the JetStream server. What JetStream does not do is make publisher and consumer a request and reply (§6).

**The answerer does not publish?**
It does: an answer is a publish to reply-to. When JetStream answers, its publish needs no user permission (§7).

**How does a received message reach the code for its subject?**
nats.go first hands it to the right subscription by sid. An ordinary reply then finds its waiting call by token; a consumer's message goes straight to that consumer's handler, where `msg.Subject()` is the message's own subject to branch on, or use one consumer per subject. A consumer's `FilterSubject` already has the server send only the subjects it matches.

# realtime

[English](README.md)

`realtime` 是一套與傳輸協定無關、支援多節點部署的即時通訊框架。

- 用戶端可以透過 WebTransport 或 WebSocket 連線。
- 業務 handler 經由 Router 收到訊息，再透過 `Session` 回應。
- 叢集中任何程序都能把訊息送給任一個用戶端：realtime 節點透過它的 `Hub`，沒有承載連線的程序（例如管理平台、worker）則透過 `Client`。

這套框架取代了原本的 `internal/server/wts`。舊版的 hub 和 room 都存在單一 pod 的記憶體裡，replica 超過 1 個時，在 pod A 發布的訊息到不了連在 pod B 的使用者。現在跨節點的投遞改走 **broker**（本專案使用 NATS），成員資訊則透過 **presence** 共享（Redis）。

## 目錄

1. [架構](#架構)
2. [套件結構](#套件結構)
3. [核心概念](#核心概念)
4. [連線生命週期](#連線生命週期)
5. [路由](#路由)
6. [送出訊息](#送出訊息)
7. [Datagram](#datagram)
8. [叢集：broker 與 presence](#叢集broker-與-presence)
9. [線路協定](#線路協定)
10. [設定](#設定)
11. [Wire 注入與生命週期](#wire-注入與生命週期)
12. [限制與注意事項](#限制與注意事項)
13. [擴充](#擴充)
14. [測試](#測試)

## 架構

```
        用戶端 (瀏覽器 / App)
           │  WebTransport (QUIC/UDP)  或  WebSocket (TCP)
           ▼
┌──────────────────────── pod A ────────────────────────┐   ┌──── pod B ────┐
│  transport ──► Server ──► Router ──► 業務 handler      │   │     ...       │
│                  │                       │            │   │               │
│                  ▼                       ▼            │   │               │
│               Session ◄──────────────── Hub ──────────┼───┼── Hub         │
└──────────────────────────────────────────┬────────────┘   └──────┬────────┘
                                           │                       │
                     ┌─────────────────────┴───────────────────────┴───┐
                     │ broker   (local | redis | nats)  跨節點 pub/sub   │
                     │ presence (local | redis)  誰在線上 / 在哪個 group │
                     └────────────────────────────────────────────────────┘
```

- **Server** 從設定的 transport 接受連線，為每條連線建立一個 `Session`，並把收到的訊息交給 `Router`。
- **Hub** 是叢集範圍的送訊入口，可以送給單一 session、某個使用者、某個 group 或所有人。訊息透過 broker 發布。每個節點只訂閱自己本機 session 需要的 subject，再把符合的訊息投遞給它們。
- **Presence** 回答叢集範圍的問題，例如「這個 group 有誰」、「這個使用者在不在線上」。

## 套件結構

```
realtime/
├── transport/            傳輸協定介面：Conn、MessageStream、frame/datagram/控制幀編解碼
│   ├── webtransport/     WebTransport (quic-go/webtransport-go)：多 stream + datagram
│   └── websocket/        WebSocket (coder/websocket)：只有 primary stream
├── broker/               跨節點 pub/sub 介面 + 共用的訂閱 registry
│   ├── local/            單程序內（單節點、測試用）
│   ├── redis/            Redis Pub/Sub
│   └── nats/             NATS core
├── presence/             在線狀態 / group 成員介面
│   ├── local/            記憶體（單節點、測試用）
│   └── redis/            Redis hash + 節點存活 key
├── session.go stream.go  Session、Stream
├── router.go context.go  Router、StreamRouter、Context
├── client.go            Messenger / Directory / Client 介面、ClusterClient
├── hub.go envelope.go    Hub / ClusterHub、broker envelope 與 subject
├── server.go             Server (obj.Server)
├── config.go wire.go     設定 (servers.realtime) 與 google/wire provider
└── types.go              共用型別、capability、錯誤、送訊選項
```

`transport` 是葉節點套件，絕不 import `realtime`，所以新增 transport 時不會產生循環引用。

## 核心概念

| 概念 | 說明 |
|---|---|
| **Transport** | 包在同一個介面後面的網路協定。每個服務只會啟用一種（`servers.realtime.transport`）。 |
| **Session** | 一條用戶端連線。業務資料用 `Set` 和 `Get` 掛上去。 |
| **Identity** | session 背後的使用者，用 `Session.BindIdentity` 設定。`SendToUser`、`IsOnline` 和 presence 都靠它。一個 identity 可以有多個 session。 |
| **Stream** | session 內可靠、有序的邏輯通道。**Stream 0（`PrimaryStream`）一定存在**，關閉它就等於關閉整個 session。其他 stream ID 需要 `CapMultiStream` 才能用。 |
| **Datagram** | 和 stream 共用同一條連線、不可靠也不保證順序的訊息。需要 `CapDatagram` 才能用。 |
| **Group** | 跨所有節點的具名 session 集合（業務層叫它「room」），透過 Hub 加入或離開。 |
| **Capability** | session 底下的 transport 支援哪些功能，用 `Session.Supports(cap)` 查詢。 |

各 transport 的 capability：

| | `CapMultiStream` | `CapDatagram` |
|---|---|---|
| WebTransport | 有 | 有（一律提供，與 stream 共用同一個 session） |
| WebSocket | 無（只有 stream 0） | 無 |

## 連線生命週期

```
連線
  └─ Hub.attach            在本機建立 session 索引，並訂閱它自己的 subject
  └─ handshake             stream 0 的第一則訊息 → OnConnected chain
        │                  逾時或回傳 Terminate 錯誤 → 以 CloseIllegal 關閉
  ├─ accept loop           接收用戶端開啟的 stream（CapMultiStream）
  ├─ datagram read loop    接收 datagram（CapDatagram）
  └─ stream 0 read loop    一直讀到連線結束
斷線
  └─ OnDisconnected        此時 group 還沒退出（例如可以通知房間）；會拿到 DisconnectReason
  └─ Hub.detach            退出 group、解除 identity、從 presence 移除
  └─ close + wait          送出佇列中剩下的訊息（上限為 close-timeout）
```

`Server.Close`（優雅關機）會先用 `CloseMaintenance` 關閉所有本機 session。這樣 disconnect handler 執行時，hub、broker 和資料庫都還在。

### 斷線處理

```go
r.OnDisconnected(h.leave, h.audit) // 依序執行；前一個失敗，後面的還是會執行

func (h *GameHandler) leave(ctx context.Context, hub realtime.Hub, s realtime.Session, reason realtime.DisconnectReason) error {
    if reason.Cause == realtime.DisconnectKicked {
        return nil // 例如：被踢的玩家不廣播「離開房間」
    }
    // ...
}
```

斷線處理不是 `Handler`。斷線是事件，不是訊息：沒有 type 和 payload，連線也已經無法回覆。所以它只拿到有意義的東西：hub、session，以及斷線原因。

| `reason.Cause` | 發生時機 |
|---|---|
| `DisconnectRemote` | 用戶端關閉連線，或連線中斷。`reason.Err` 是讀取時的錯誤，正常關閉時為 nil。 |
| `DisconnectClosed` | 應用程式呼叫了 `Session.Close` / `CloseWithCode`。 |
| `DisconnectKicked` | `Hub.Kick`，可以從任何節點發出。`reason.Message` 是 kick 的原因。 |
| `DisconnectTerminated` | handler 回傳了 `realtime.Terminate(err)`。 |
| `DisconnectRejected` | 握手失敗或逾時。被拒絕的 session 也會執行斷線處理。 |
| `DisconnectShutdown` | `Server.Close`（優雅關機）。 |

以第一個原因為準：被 kick 的 session 回報的是 `DisconnectKicked`，即使之後連線也跟著關閉。`reason.Code` 和 `reason.Message` 是伺服器關閉時送出的 close code 和原因；`DisconnectRemote` 時沒有值。

## 路由

```go
func (h *GameHandler) Register(r *realtime.Router) {
    r.OnConnected(middleware.RealtimeErrorReply, h.handshake) // stream 0 的第一則訊息
    r.OnDisconnected(h.leave)

    r.OnStream(protocol.ReqJoinMatch, h.join)  // 可靠訊息，不限 stream
    r.OnDatagram(protocol.ReqInput, h.input)   // 不可靠的 datagram

    events := r.Stream(protocol.StreamGameEvents) // 只作用於某條 stream 的路由
    events.Use(h.requireInMatch)                  // 該 stream 專屬的 middleware
    events.OnStream(protocol.ReqUseItem, h.useItem)
}
```

實作 `realtime.HandlerRegistrar`，再透過 `realtime.HandlerRegistrars` 提供給框架（參考 `internal/handler/wire.go`）。

**stream 訊息的路由規則**（在 stream `n` 上收到 type `t`）：

1. `r.Stream(n)` 有 `t` 的路由就用它。
2. 沒有的話，用全域路由 `r.OnStream(t)`。
3. 只要上面任一條有命中，`r.Stream(n)` 的 middleware（`Use`）會接在前面執行。只有 middleware 不算有路由。
4. 都沒有命中時，記一筆 warning，然後忽略這則訊息。

建議優先使用全域路由。單一 stream 的 transport（WebSocket）只會從 stream 0 收到訊息，綁在 stream 3 的路由在那裡永遠不會觸發。只有在某條 stream 有專屬用途，或同一個 type 在不同 stream 需要不同行為時，才用 `r.Stream(n)`。訊息從哪條 stream 進來，隨時可以用 `ctx.StreamID()` 取得。

**Datagram 路由**（`OnDatagram`）和 stream 路由完全分開：datagram 不會命中 `OnStream` 的路由，反過來也一樣。未知的 datagram type 會直接丟棄，只記 debug log，避免大量封包灌爆 log。

**Handler chain**：一起註冊的 handler 會組成一條 chain。

- middleware 呼叫 `ctx.Next()` 執行後面的 handler，呼叫 `ctx.Abort()` 停止執行剩下的 handler。
- handler 回傳一般錯誤時只會記 log；回傳 `realtime.Terminate(err)` 則會關閉 session。

**併發**：同一條 stream 的訊息依序處理；同一個 session 的不同 stream 以及 datagram 之間可能併發處理。

**Tracing**：`r.Trace(t, name)` 讓 type `t` 的每則訊息有一個名為 `realtime <name>` 的 server span（[tracing](../tracing/README.zh-TW.md)，啟用時）。handler 在這個 span 的 context 中執行，所以它們發出的呼叫與 SQL 都會加入這條 trace；handler 回傳錯誤時，span 會標為失敗。只有指名的 type 會被追蹤：ping 這類頻繁的訊息會把值得看的 trace 淹沒。handshake 一律不追蹤。

```go
r.Trace(protocol.TypeSpinRequest, "SpinRequest")
```

**Context**：`realtime.Context` 本身也是 `context.Context`，session 關閉時會被 cancel。

| 方法 | 說明 |
|---|---|
| `Session()`、`Hub()` | 目前的 session 與 hub |
| `Type()`、`Payload()` | 收到的訊息 |
| `StreamID()`、`IsDatagram()` | 訊息是怎麼進來的 |
| `Reply(t, p)` | 用原本進來的方式非同步回覆：同一條 stream，或用 datagram |
| `ReplySync(t, p)` | 同 `Reply`，但不經過送出佇列 |
| `Next()`、`Abort()`、`Errors()` | 控制 chain |

## 送出訊息

### 從 session 送（本節點）

| 方法 | 語意 |
|---|---|
| `Send(t, p)` | 排入 stream 0 的佇列。佇列滿時直接回 `ErrSendQueueFull`，不會阻塞。 |
| `SendSync(t, p)` | 立即寫到 stream 0。 |
| `SendOn(id, t, p)` | 排入 stream `id` 的佇列。沒有 `CapMultiStream` 時回 `ErrStreamUnsupported`；stream 沒開時回 `ErrStreamNotFound`。 |
| `OpenStream(ctx, id)` / `Stream(id)` | 由伺服器開一條 stream，或取得已開啟的 stream。 |
| `SendDatagram(t, p)` | 排入不可靠的 datagram（見 [Datagram](#datagram)）。 |
| `Close(reason)` / `CloseWithCode(code, reason)` | 送完佇列中的訊息後關閉。 |

### 從任何地方送：Hub 與 Client（叢集範圍）

叢集範圍的 API 依用途拆成幾個介面，讓每段程式只依賴它真正能用的部分：

```go
type Messenger interface { SendToSession; SendToUser; PublishGroup; BroadcastAll; Kick } // 透過 broker
type Directory interface { GroupMembers; GroupCount; IsOnline; UserSessions }          // 唯讀的 presence
type Client    interface { Messenger; Directory }                                       // 任何程序都能用
type Hub       interface { Client; NodeID; JoinGroup; LeaveGroup; LocalSession; LocalSessions } // 只有 realtime 節點
```

| 程序 | Wire set | 拿到的介面 | 實作 |
|---|---|---|---|
| realtime 節點 | `realtime.ServerSet` | `Hub`，同時綁定成 `Client`、`Messenger`、`Directory` | `*ClusterHub` |
| 管理平台、worker | `realtime.ClientSet` | `Client`、`Messenger`、`Directory` | `*ClusterClient` |

請依賴最小的介面。例如只讀 presence 的 service 就依賴 `Directory`，這樣不論放在哪一種程序都能直接使用。

```go
client.SendToSession(ctx, sessionID, t, payload)
client.SendToUser(ctx, userID, t, payload)                    // 該使用者的所有 session
client.PublishGroup(ctx, "room-1", t, payload, realtime.WithExclude(senderSessionID))
client.BroadcastAll(ctx, t, payload)
client.Kick(ctx, sessionID, "reason")
client.GroupMembers(ctx, "room-1") / client.GroupCount(...)   // 叢集範圍，來自 presence
client.IsOnline(ctx, userID) / client.UserSessions(...)

// 只有 Hub 有：操作本節點承載的 session
hub.JoinGroup(ctx, "room-1", session) / hub.LeaveGroup(...)
hub.LocalSession(id) / hub.LocalSessions(filter)
```

`ClusterClient` 不承載 session，所以啟動時做的事比 hub 少：

- 不訂閱任何 subject。hub 則會訂閱全體廣播和本機 session 需要的 subject。
- 以唯讀方式開啟 presence，沒有心跳也不寫入節點資料，所以這個程序不會被當成 realtime 節點。
- 必須使用叢集 driver。broker 或 presence 設成 `local` 時，啟動會以 `ErrClusterDriverRequired` 失敗，因為另一個程序碰不到 server 的記憶體。

送訊選項：

- `WithStream(id, fallback)`：投遞到 stream `id`。如果接收端 session 沒有這條 stream（WebSocket session，或 stream 沒開），`FallbackPrimary` 會改送 stream 0，`FallbackDrop` 則丟棄。
- `WithExclude(sessionIDs...)`：跳過指定的 session，例如發送者自己。

**投遞保證是 at-most-once（最多一次）**：送出的方法在訊息發布到 broker 後就回傳。節點掛掉，或 session 的佇列已滿，這則訊息就收不到，沒有持久化也不會重送。不能遺失的資料（聊天紀錄、結算結果）請存進資料庫，讓用戶端可以重新拉取。

### 範例：同一使用者只允許一個連線

框架允許同一個 identity 有任意多個 session。要限制成只能有一個，可以用「最新登入獲勝」（後踢前）的做法：使用者登入時，把他在叢集裡其他的 session 都踢掉，不管它們在哪個節點。

```go
func (h *AuthHandler) login(ctx context.Context, hub realtime.Hub, s realtime.Session, userID string) error {
    // 1. 先踢：這時 s 還沒 bind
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
    // 2. 再 bind、加入房間
    if err := s.BindIdentity(ctx, userID); err != nil {
        return err
    }
    return hub.JoinGroup(ctx, room, s)
}
```

**為什麼是踢掉舊的，而不是拒絕新的。** 連線斷掉時，伺服器不會馬上察覺：舊 session 會一直登記著，直到讀取失敗；如果它所在的節點當機，presence 項目也要等節點的存活 key 過期才會消失。如果拒絕第二次登入，使用者在網路斷線後重連，會被自己那個已經死掉的 session 擋在門外。踢掉舊的，重連就一定能成功。

要注意的事：

- **被踢的用戶端不能自動重連。** 否則它會重新登入、踢掉新的 session；新的 session 重連後再踢回來，兩個分頁就這樣無限互踢。`Kick` 會以 `CloseNormal` 關閉並送出[關閉通知](#關閉通知close-notice)，用戶端因此分得出「被踢」和「連線中斷」。用戶端必須把 `CloseNormal`（以及 `CloseIllegal`）當成最終結果，顯示原因，而不是重試。
- **在 `BindIdentity` 之前踢。** 這樣新的 session 還不會出現在 `UserSessions` 裡。同時跳過 `s.ID()`，就算之後順序被改動也不會踢到自己。
- **舊 session 的離開事件會晚到。** `Kick` 只要把 kick 發布出去就回傳。舊 session 在它自己的節點上執行 `OnDisconnected`，通常是在新 session 已經加入之後。這時「離開房間」的廣播會送到已經看見新 session 的用戶端。用戶端必須用 session ID 而不是 user ID 來辨識成員，否則這個離開事件會把新的 session 從成員清單移除。也不要在 `DisconnectKicked` 時省略離開廣播，否則其他用戶端的清單會一直留著舊的 session。
- **kick 是 at-most-once。** 如果舊 session 所在的節點已經掛掉，沒有人收得到 kick，也就什麼都不會發生；那個節點的項目要等它的存活 key 過期才會消失。在那之前，`UserSessions` 和 `GroupCount` 仍會算進舊的 session。
- **同時登入可能兩個都留下來。** 兩次登入同時發生時，雙方可能都在對方 bind 之前讀取 `UserSessions`，於是誰也沒踢到誰。如果需要嚴格保證，要以使用者為單位把「踢 + bind」序列化，例如用以 identity 為 key 的 Redis 鎖。
- **identity 必須經過驗證。** 登入時指定哪個 identity，就會踢掉那個 identity 的 session。如果用戶端可以不經驗證自己決定 ID，任何人都能把任何人踢下線。

## Datagram

WebTransport 的 datagram 和 stream 走**同一條連線**：同一個 session、同一次 TLS 握手、同一個 port。一個 session 可以同時使用兩者。

```go
// 可靠：開局、聊天、結算
s.Send(protocol.RespMatchStart, payload)

// 不可靠：玩家輸入、位置快照
r.OnDatagram(protocol.ReqInput, func(ctx realtime.Context) error {
    applyInput(ctx.Session(), ctx.Payload())
    return nil
})
s.SendDatagram(protocol.RespSnapshot, snapshot)
```

瀏覽器端使用同一個 `WebTransport` 物件：

```js
const writer = wt.datagrams.writable.getWriter();
writer.write(new Uint8Array([type, ...payload]));     // 1 byte type + payload
for await (const d of wt.datagrams.readable) { const type = d[0]; /* d.subarray(1) */ }
```

**語意比較**

| Stream | Datagram |
|---|---|
| 可靠、有序 | 可能遺失、亂序或重複 |
| 大小不限，有分框 | 一則訊息必須塞進一個 QUIC 封包：上限為 `transport.MaxDatagramPayload`（1024）bytes |
| 有送出佇列提供背壓 | 佇列滿時回 `ErrSendQueueFull`，該 datagram 被丟棄 |

**使用原則**

- 每個 datagram 都帶序號或 tick，收到過時的就丟掉。狀態用完整快照，或 delta 加定期完整快照，掉包就能自動恢復。
- stream 和 datagram 之間沒有先後保證。快照 datagram 可能比「開局」的 stream 訊息先到，所以在進入對應狀態之前收到的 datagram 要忽略。
- stream 和 datagram 共用同一個壅塞控制視窗。stream 上傳大量資料時，datagram 會掉包、延遲也會變高，所以不要在遊戲連線上做大型傳輸。
- payload 上限是常數 `transport.MaxDatagramPayload`（1024 bytes），不是設定項。網路上只保證 1200 bytes 的 UDP payload，扣掉 QUIC 和 WebTransport 的開銷後大約剩 1150 bytes，所以 1024 在任何路徑上都送得出去。`SendDatagram` 會在放進佇列之前先檢查上限，讓 `ErrDatagramTooLarge` 能回到呼叫端；QUIC 本身的上限依路徑而定，而且只會在背景送出的 goroutine 裡才發生錯誤。
- 收到格式錯誤或超過上限的 datagram 會直接丟棄。送出時超過上限回 `ErrDatagramTooLarge`。
- 沒有 `CapDatagram` 時（WebSocket，或開關關閉），`SendDatagram` 回 `ErrDatagramUnsupported`。如果遊戲也要能在 WebSocket 上跑，先用 `s.Supports(realtime.CapDatagram)` 判斷，不支援時改用 `Send`。
- **Datagram 只在本節點有效**：Hub 不會透過 broker 轉送 datagram，因為讓高頻的遊戲 tick 經過 NATS 就失去用 datagram 的意義了。請用 `hub.LocalSession` 或 `hub.LocalSessions`，並把同一場對局的玩家導到同一個 pod（見[限制與注意事項](#限制與注意事項)）。

## 叢集：broker 與 presence

### Broker

broker 只負責在節點之間搬運 bytes：投遞是 at-most-once，subject 採完全比對。

| Subject | 節點在什麼情況下訂閱 |
|---|---|
| `{prefix}.all` | 一直訂閱 |
| `{prefix}.group.<base64url(group)>` | 本機至少有一個該 group 的成員 |
| `{prefix}.user.<base64url(identity)>` | 本機至少有一個該 identity 的 session |
| `{prefix}.session.<base64url(id)>` | 本機承載該 session |

訂閱以 group、user、session 為單位做參考計數。傳送的內容是 msgpack 編碼的 **envelope**，包含操作（deliver 或 kick）、type、stream、fallback、排除名單和 payload。

| Driver | 用途 |
|---|---|
| `local` | 單節點或測試。這是程式預設值。 |
| `redis` | Redis Pub/Sub，所有訂閱共用一條連線 |
| `nats` | NATS core，每個 subject 一個訂閱。**本專案使用這個。** |

**在 Redis ACL 下使用 `redis` driver。** `Subscribe` 會等 server 回覆 SUBSCRIBE 之後才回傳。如果使用者的 ACL 拒絕這個 channel（`NOPERM`），會回傳錯誤，不會變成一個什麼都收不到的訂閱。go-redis 的 `Channel` 會把這個回覆丟掉，所以 broker 自己讀取連線。斷線重連後的重新訂閱如果被 server 拒絕（例如權限在這段期間被收回），會記成 error log。使用者需要 `@pubsub` 指令，以及 broker 的 channel，也就是它的 subject：`&<prefix>.*`，例如 `broker.prefix: slot-game` 時是 `&slot-game.*`。presence 用的是 key：`~<prefix>:presence:*`。

### Presence

| Key（Redis） | 內容 |
|---|---|
| `{prefix}:presence:node:{node}` | 節點存活：有 TTL 的 string，由 heartbeat 續期 |
| `{prefix}:presence:group:{group}` | hash，sessionID 對應成員資料 |
| `{prefix}:presence:user:{identity}` | hash，sessionID 對應成員資料 |

- 節點的存活 key 過期時（pod 當掉），它的資料在讀取時會被濾掉，並延遲刪除。
- 優雅關機時，該節點的資料會立即移除。
- 節點 ID 由 `node-id`（或 `POD_NAME`、hostname）加上 8 字元的隨機後綴組成，所以重啟後的 pod 不會繼承前一個實例的資料。

| Driver | 用途 |
|---|---|
| `local` | 單節點或測試。這是程式預設值。 |
| `redis` | 多節點共享。**本專案使用這個。** NATS core 沒有儲存能力，不能當作 presence。 |

## 線路協定

### Stream frame（兩種 transport 共用）

```
 0      2       3      4       5                9
 +------+-------+------+-------+----------------+---------------+
 |magic | ver   | type | flags | length (u32 BE)| payload ...   |
 |0x5754|       |      |       |                |               |
 +------+-------+------+-------+----------------+---------------+
```

header 固定 9 bytes。`length` 受 `max-message-size` 限制（預設 1 MiB），超過就關閉連線，以防止記憶體耗盡攻擊。

### WebTransport 對應方式

- **Stream 0**：用戶端開啟的第一條雙向 stream，直接傳 frame、沒有前綴，與既有的用戶端相容。
- **其他 stream**：開頭先放 2 bytes big-endian 的邏輯 stream ID，之後才是 frame。不論哪一方開啟的 stream 都一樣，ID 必須在 `accept-timeout` 內送達。
- **Datagram**：`[type:1][payload]`。datagram 本身就有邊界，所以不需要 magic、version 或 length。
- **Close code**：WebTransport session error code 直接等於 `CloseCode`。

### 其他 stream：範例

兩邊都可以開 stream。兩個方向都用雙向 stream，也都要先送 2 bytes 的 ID。stream 需要 `CapMultiStream`，所以 WebSocket 的 session 只有 stream 0。每個 session 最多 `max-streams` 條（預設 8，包含 stream 0），同一個 ID 不能重複開。

瀏覽器端的程式碼都會用到這個 frame 輔助函式（header 9 bytes，見 [Stream frame](#stream-frame兩種-transport-共用)）：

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

#### 情境一：用戶端開 stream

適合由用戶端發起、而且不該卡住 stream 0 的流程，例如上傳檔案或大量查詢。

瀏覽器：

```js
const STREAM_UPLOAD = 2;

const stream = await wt.createBidirectionalStream();
const writer = stream.writable.getWriter();
await writer.write(new Uint8Array([STREAM_UPLOAD >> 8, STREAM_UPLOAD & 0xff])); // ID 前綴，只送一次
await writer.write(encodeFrame(REQ_UPLOAD_CHUNK, chunk));                        // 之後都是 frame
// 回覆會從 stream.readable 回來，是不帶前綴的 frame
```

伺服器：accept loop 讀出 ID 並登記這條 stream，之後由 router 處理它的訊息。

```go
const StreamUpload realtime.StreamID = 2

func (h *UploadHandler) Register(r *realtime.Router) {
    up := r.Stream(StreamUpload)
    up.OnStream(protocol.ReqUploadChunk, h.chunk)
}

func (h *UploadHandler) chunk(ctx realtime.Context) error {
    // ... 儲存 ctx.Payload()
    return ctx.Reply(protocol.RespUploadAck, nil) // Reply 會從訊息進來的 stream（2）回覆
}
```

用戶端關閉這條 stream 時，它就結束了，伺服器也會釋放它。

#### 情境二：伺服器開 stream

適合伺服器用一條專屬 stream 推送某一類訊息，例如通知。

伺服器：在 session 上開 stream（例如登入後），之後可以直接送，也可以透過 hub 送。

```go
const StreamNotify realtime.StreamID = 3

if s.Supports(realtime.CapMultiStream) {
    st, err := s.OpenStream(ctx, StreamNotify) // 會自動寫入 ID 前綴
    if err != nil {
        return err
    }
    _ = st.Send(protocol.RespNotify, data)
}

// 從任何地方、任何節點送：沒有 stream 3 的 session（WebSocket，或還沒開）
// 改從 stream 0 收到
hub.SendToUser(ctx, userID, protocol.RespNotify, data,
    realtime.WithStream(StreamNotify, realtime.FallbackPrimary))
```

瀏覽器：接收對方開的 stream，先讀 2 bytes 的 ID，剩下的內容都是 frame。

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
  while (buf.length < 2) {                     // 前綴可能被拆成兩段送達
    const { value, done } = await reader.read();
    if (done) return;
    buf = concat(buf, value);
  }
  const id = (buf[0] << 8) | buf[1];
  // buf.subarray(2) 以及之後讀到的內容，都是 stream `id` 的 frame
  // （例如 id 3：通知）
}
```

用戶端也可以在伺服器開的 stream 上寫入，所以它一樣是雙向的。

#### 怎麼選

- **用戶端發起的流程**（上傳、查詢）：由用戶端開。
- **伺服器推送**：兩種都可以。比較簡單的做法通常是讓用戶端登入後先開好約定的 stream（用情境一的方式開 stream 3），伺服器再用 `WithStream(3, ...)` 推送。這樣用戶端只需要「開 stream」這一套流程，不必寫 accept loop。
- **一定要考慮 fallback**：WebSocket 的 session 只有 stream 0，所以推送時用 `FallbackPrimary`，用戶端也要能在 stream 0 處理這些訊息 type。

### WebSocket 對應方式

- 一則 binary WebSocket 訊息就是一個 frame，只有 stream 0。
- **Close code**：`4000 + CloseCode`，使用私有範圍以避開協定保留的代碼。

### Close code 一覽

| Code | 名稱 | 使用時機 |
|---|---|---|
| 0 | `CloseNormal` | 正常關閉、被踢出 |
| 1 | `CloseMaintenance` | 伺服器關機、hub 無法使用 |
| 2 | `CloseIllegal` | handshake 被拒或逾時、handler 回傳 `Terminate` |

### 關閉通知（close notice）

伺服器關閉 session 前，會在 stream 0 寫入最後一個 frame：一個控制幀，`flags = 0x08`（`FlagControl`）、`type = 1`（`ControlClose`），payload 是 `[code u32 BE][reason UTF-8]`，reason 最多 256 bytes。伺服器主動關閉時都會送（kick、`Close`、`Terminate`、handshake 被拒、關機）；用戶端已經離線時不送。

只靠 transport 的 close code 不夠：webtransport-go 關閉 session 時，會把 STOP_SENDING 排在 close capsule 前面送出，Chrome 因此讓 `WebTransport.closed` 以 "Connection lost" 失敗，拿不到 code。遇到錯誤就重連的用戶端，會因此讓 kick 失效，或不斷重試已被拒絕的登入。關閉通知走 stream 內的資料，可以完整送達。

- **用戶端**：收到關閉通知後記下 code 與 reason，再自行關閉連線。要不要重連，依通知裡的 code 判斷，不要看瀏覽器對 session 回報的結果。
- **伺服器**：送出通知後，最多等 `close-timeout` 讓用戶端先關閉，之後才用同一個 code 關閉連線。所以不認得通知的用戶端，仍然會收到 transport 的關閉。
- 用戶端送來的控制幀一律忽略。控制幀的 type 與應用訊息的 type 是分開的，handler 仍可使用完整的 `type` 範圍。

## 設定

設定 key 是 `servers.realtime`（見 `configs/server.yaml`），每個值都可以用 `REALTIME_*` 環境變數覆寫：

**預設值**：每個設定 struct 都在自己的 `ApplyDefaults()` 裡補上零值欄位，上層再依序呼叫每個內層設定的 `ApplyDefaults()`：`Config` → 兩種 transport、`Session`、`Broker` → `Nats` / `Redis` 覆寫區塊、`Presence` → `Redis` 覆寫區塊。`ProvideConfig` 解析完設定後會執行一次。重複呼叫不會有副作用，明確設定的值一定優先。如果是手動建立或修改設定，之後請呼叫 `cfg.ApplyDefaults()`。

```yaml
servers:
  realtime:
    transport: webtransport          # webtransport | websocket（擇一）
    node-id: ${POD_NAME:}            # 空白則用 hostname；一定會再加隨機後綴
    webtransport:
      host: ""
      port: 8443
      path: /webtransport
      cert-file: /certs/tls.crt
      key-file: /certs/tls.key
      use-self-cert: false           # 產生自簽憑證（開發用，搭配 cert hash pinning）
      max-incoming-streams: 16       # QUIC 層限制用戶端可開的 stream 數量
      accept-timeout: 10s            # 等待 stream 0 / stream ID 前綴的時間
      max-message-size: 1048576      # 單一 frame payload 上限（bytes）
    websocket:
      port: 8081                     # 獨立的 HTTP server，不與 http-server 共用
      path: /ws
      allowed-origins: ["*"]
      max-message-size: 1048576
    session:
      send-queue-size: 128           # 每條 stream
      datagram-queue-size: 64        # 每個 session
      max-streams: 8                 # 含 stream 0
      handshake-timeout: 10s
      close-timeout: 3s              # 關閉時送完佇列的時間上限
    broker:
      driver: nats                   # 程式預設：local
      prefix: rt
      nats:  { active: false, ... }  # 可選的獨立連線，見下方說明
      redis: { active: false, ... }
    presence:
      driver: redis                  # 程式預設：local
      prefix: rt
      ttl: 30s
      heartbeat: 10s
      redis: { active: false, ... }
```

### 連線：預設共用，需要時可獨立

預設情況下，broker 和 presence 都沿用整個程序共用的連線：`components.mq.nats`（`internal/frameworks/mq`）和 `components.db.redis`。一個程序對同一個 NATS 或 Redis 只開一條連線是官方建議的做法，而且這些元件已經處理好生命週期和 drain。

想把 realtime 的流量隔離出去（例如放到另一個 NATS 或 Redis 叢集，或使用不同的帳密），把對應的覆寫區塊設成 `active: true`：

| 區塊 | 覆寫的對象 | 生效條件 |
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
        # ... components.mq.nats 的所有欄位
```

- **相同的結構**：覆寫區塊的欄位和它覆寫的元件完全相同（`mq.NatsConfig` 或 `db.RedisConfig`），所以每一項都能覆寫，包括帳密、重連與逾時設定、連線池大小，以及 Redis 模式。
- **整塊取代，不合併**：`active: true` 時，連線只依照這個區塊的設定建立；沒填的欄位用 driver 的預設值，而不是共用元件的值。如果逐欄合併，可能把共用連線的帳密帶到另一個叢集，而且 `maxReconnects: 0`、`db: 0` 這種零值也分不出是「沒設定」還是「刻意設成 0」。專案附的 `server.yaml` 已經把每個欄位都填上和共用區塊相同的預設值。
- **生命週期**：獨立連線是 lifecycle 物件，包含在 `realtime.Objects` 裡（見 [Wire 注入與生命週期](#wire-注入與生命週期)）。lifecycle 會在 hub 之前開啟它、在 hub 之後 drain 並關閉，和共用元件完全一樣。連線失敗時啟動會失敗。在 lifecycle 的 log 裡，它們的名稱是 `realtime-broker-nats`、`realtime-broker-redis` 或 `realtime-presence-redis`。
- **環境變數**：`REALTIME_BROKER_NATS_*`、`REALTIME_BROKER_REDIS_*`、`REALTIME_PRESENCE_REDIS_*`，命名方式對應 `MQ_NATS_*` 和 `DB_REDIS_*`。
- `broker.redis` 和 `presence.redis` 同時啟用時，即使設定完全相同，也會各自建立一個 client。

## Wire 注入與生命週期

```go
realtime.ServerSet  // realtime 節點：*Server、*ClusterHub（Hub、Client、Messenger、Directory）、Objects
realtime.ClientSet  // 其他程序：*ClusterClient（Client、Messenger、Directory）、Objects
```

兩個 set 都會提供 `realtime.Objects`，裡面是 realtime 需要註冊到 lifecycle 的所有東西（server、hub 或 client，以及獨立連線）。使用的一方整包接收即可，不需要知道 realtime 內部有哪些元件：

```go
func ProvideServerObjects(s1 *https.HttpServer, rt realtime.Objects) Objects {
    return append(Objects{s1}, rt...)
}
```

- `*ClusterHub` 和 `*ClusterClient` 都是 `obj.Component`（phase 0），也是 `obj.Closeable`。它在資料庫、MQ 和獨立連線（phase 1）之後初始化，並在它們之前關閉。
- `*Server` 是 `obj.Server`。關機時 server 最先關閉，所以 session 關閉時 hub 和它依賴的元件都還在。hub 在那之後才關閉。

## 限制與注意事項

- **大型資料**：frame 會整包讀進記憶體，上限 1 MiB；NATS 預設的訊息上限也大約是 1 MB。不要用 realtime 傳檔案，請透過 HTTP 上傳到 object storage，再推播一個參照，例如 `{fileId, url}`。如果非串流不可，請在應用層切塊，並用專用的 stream 傳。
- **at-most-once 投遞**：見[送出訊息](#送出訊息)。
- **WebTransport 在 Kubernetes 上**需要一路都是 UDP，而大多數 Ingress controller 不代理 QUIC。請用 UDP 的 `Service` 對外（LoadBalancer 或 NodePort，搭配 `externalTrafficPolicy: Local` 保留用戶端 IP）。依賴本節點 datagram 的遊戲，要把同一場對局的玩家導到同一個 pod，可以用 sticky routing 或 Agones 這類 game server 分配方案。
- **瀏覽器對 WebTransport 的支援度不一**。如果必須支援所有瀏覽器，請保留 WebSocket transport 作為備援部署。
- **變更 subject 或 key 名稱**（例如修改 `prefix`）會讓 rolling update 期間新舊 pod 互相看不到對方。

## 擴充

- **新增 transport**：實作 `transport.Transport`，它的連線要實作 `transport.Conn`，可選擇再實作 `MultiStreamConn` 和 `DatagramConn`。框架依這些介面自動判斷 capability。接著在 `ProvideTransport` 加一個 case，並加上對應的設定區塊。
- **新增 broker**：實作 `broker.Broker`，subject 採完全比對、投遞為 at-most-once；本機的分發可以交給 `broker.Registry`。最後加進 `ProvideBroker`。
- **新增 presence 儲存**：實作 `presence.Presence`，包括過濾已死節點的資料，以及在 `Close` 時清除本節點的資料。最後加進 `ProvidePresence`。

## 測試

```bash
go test -race ./internal/frameworks/realtime/...          # 單元 + 整合測試
go test -race -short ./internal/frameworks/realtime/...   # 略過需要容器的測試
```

| 測試檔 | 涵蓋範圍 |
|---|---|
| `realtime_test.go` | 用記憶體內的 fake transport 測試 handshake、路由、stream 路由、datagram、多節點投遞、kick、fallback、關機和設定 |
| `client_test.go` | `ClusterClient`：投遞到節點上的 session、presence 查詢、唯讀的 Redis presence、拒絕 local driver |
| `override_test.go` | 連線覆寫與 lifecycle 物件 |
| `transport_integration_test.go` | 真實的 WebTransport（stream 與 datagram）和 WebSocket 端對端測試 |
| `redis_integration_test.go`、`nats_integration_test.go` | 透過 testcontainers 使用真實的 Redis 和 NATS。沒有 Docker 時會自動略過。 |

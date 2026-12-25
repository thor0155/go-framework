# NATS 的 inbox：設計與流程

[English](inbox.md) | 繁體中文

這份文件說明 NATS 怎麼把「回覆」送回發問的一方，JetStream 怎麼借用同一套機制，以及 `inboxPrefix`（[README](README.zh-TW.md#設定檔)）為什麼存在、要怎麼搭配伺服器的權限。

內容依 nats.go v1.56 與 nats-server 2.x 的實際行為撰寫；§10 的 trace 都是實際跑出來的輸出。

## 目錄

1. [先講結論](#1-先講結論)
2. [名詞](#2-名詞)
3. [一問一答：核心 NATS 的 inbox](#3-一問一答核心-nats-的-inbox)
4. [client 怎麼把回覆交給對的呼叫](#4-client-怎麼把回覆交給對的呼叫)
5. [JetStream 也用 inbox](#5-jetstream-也用-inbox)
6. [一則事件的完整旅程](#6-一則事件的完整旅程)
7. [權限：誰需要什麼](#7-權限誰需要什麼)
8. [為什麼要 inboxPrefix](#8-為什麼要-inboxprefix)
9. [程式碼追蹤](#9-程式碼追蹤)
10. [動手觀察](#10-動手觀察)
11. [常見誤解](#11-常見誤解)

---

## 1. 先講結論

- NATS 只有 publish 和 subscribe，沒有「回覆通道」。要一問一答，發問的一方要在請求上附一個**回信地址**（reply-to），並事先訂閱它。這個地址就叫 **inbox**，預設長得像 `_INBOX.<隨機>`。
- reply-to 是協定指令裡的一個**欄位**，不是 header。回答的一方不需要事先知道它，只要把答案 publish 到請求上寫的地址。
- JetStream 沒有自己的回覆通道。**發布確認、API 回應、pull consumer 拉到的訊息**，全都由 JetStream 伺服器送到發問方的 inbox。
- 每個請求都有自己的 reply-to，但 nats.go 對一般請求**只訂閱一次**共用的入口，再用最後一段 token 分辨是哪個請求的回覆。
- 伺服器只能用 subject 判斷誰能訂閱什麼。如果每個使用者都能訂閱 `_INBOX.>`，任何人都讀得到別人的回覆，包括別人拉取的 JetStream 訊息。`inboxPrefix` 讓每個使用者的回覆落在自己的前綴底下（例如 `_INBOX_game`），伺服器就能只准它訂閱 `_INBOX_game.>`。

## 2. 名詞

| 名詞 | 意思 |
|---|---|
| subject | 訊息的地址，例如 `game.round.settled`。以 `.` 分段，每段叫 token |
| `*`、`>` | 萬用字元。`*` 符合一段，`>` 符合後面所有段，只能放在最後 |
| reply-to | 協定指令裡的欄位，寫著「答案請送到這裡」。在 Go 裡是 `nats.Msg.Reply` |
| inbox | 用來收回覆的 subject。慣例以 `_INBOX` 開頭 |
| header | 訊息的附加欄位（`nats.Msg.Header`），例如 `traceparent`、`Nats-Msg-Id`。和 reply-to 無關 |
| sid | 訂閱編號。client 建立訂閱時自己編號，伺服器送訊息時附上，client 靠它把訊息交給對的訂閱 |
| 共用入口（response mux） | nats.go 為一般請求建的單一 wildcard 訂閱，所有請求共用 |
| token | 共用入口底下，每個請求自己的最後一段 subject |
| `respMap` | nats.go 內部的 map：token → 等待回覆的 channel |
| ack | consumer 處理完訊息後送給 JetStream 的確認，publish 到 `$JS.ACK.…` |

## 3. 一問一答：核心 NATS 的 inbox

### 3.1 協定裡的三種指令

client 和伺服器之間是一行一行的文字指令。跟 inbox 有關的是這三種：

```
SUB  <subject> <sid>                         client → 伺服器：我要訂閱
PUB  <subject> [reply-to] <大小>              client → 伺服器：發布（不帶 header）
HPUB <subject> [reply-to] <header 大小> <總大小>  client → 伺服器：發布（帶 header）
MSG  <subject> <sid> [reply-to] <大小>        伺服器 → client：送訊息給你的某個訂閱
HMSG <subject> <sid> [reply-to] <header 大小> <總大小>  同上，帶 header
```

reply-to 就在指令行上，跟 header、內容分開：

```
HPUB game.round.settled _INBOX_game.Ab12Cd.x7 62 190\r\n         ← 指令行：subject、reply-to、長度
NATS/1.0\r\nNats-Msg-Id: game-1234\r\ntraceparent: 00-…\r\n\r\n   ← header
{"roundId":"…"}\r\n                                                ← 內容
```

### 3.2 一問一答的四個步驟

```
 發問方                         NATS 伺服器                      回答方
   │ ① SUB _INBOX.abc 1            │                               │
   │──────────────────────────────▶│                               │
   │ ② PUB svc.echo _INBOX.abc 2   │                               │
   │──────────────────────────────▶│ MSG svc.echo 9 _INBOX.abc 2   │
   │                               │──────────────────────────────▶│ ③ 讀 msg.Reply
   │                               │       PUB _INBOX.abc 2        │    publish 答案
   │       MSG _INBOX.abc 1 2      │◀──────────────────────────────│
   │◀──────────────────────────────│                               │
   │ ④ 用 sid 1 交給等待的呼叫        │                               │
```

1. 發問方訂閱一個隨機的 inbox；
2. 發請求，reply-to 寫這個 inbox；
3. 伺服器把請求連同 reply-to 交給回答方，回答方把答案 publish 到 reply-to；
4. 答案回到發問方的訂閱。

回答方的程式碼：

```go
nc.Subscribe("svc.echo", func(m *nats.Msg) {
    // m.Reply 是發問方寫的回信地址，例如 "_INBOX.abc"
    m.Respond(answer) // 等於 nc.Publish(m.Reply, answer)
})
```

**回信地址是每封信自己附的，不是雙方預先約定的。** 回答方不需要任何關於 inbox 的設定。

### 3.3 為什麼 inbox 名字要隨機

所有訂閱 `_INBOX.abc` 的人都會收到送到那裡的答案。名字隨機，別人就猜不到。但萬用字元會讓「猜不到」失去意義：訂閱 `_INBOX.>` 的人收得到所有 inbox 的答案（見 §8）。

## 4. client 怎麼把回覆交給對的呼叫

### 4.1 第一層：sid 找到訂閱

伺服器送來的每則 `MSG` 都帶著 sid。nats.go 用 sid 找到對應的訂閱，再交給它的 handler，**不是用 subject 比對**。

### 4.2 第二層：一般請求用共用入口 + token

如果每個請求都 SUB 一次、收完再 UNSUB，每次都要多兩個指令。nats.go 改用共用入口（`createNewRequestAndSend`）：

```
連線第一次發請求時：
  前綴 = <inboxPrefix>.<nuid>.          例如 _INBOX_game.Ab12Cd.
  SUB _INBOX_game.Ab12Cd.* 1              ← 整條連線只訂閱這一次

之後每個請求：
  token = 8 個隨機字元                    例如 x7
  respMap["x7"] = 一個新的 channel
  PUB <subject> _INBOX_game.Ab12Cd.x7 …
  呼叫端在 channel 上等，直到收到回覆或逾時

回覆送到 _INBOX_game.Ab12Cd.x7 時（respHandler）：
  sid 1 → 共用入口 → 取最後一段 "x7" → respMap["x7"] 的 channel
  刪掉 respMap["x7"]（一個請求只收一個回覆）
  把回覆送進 channel，呼叫端醒來
```

逾時沒收到回覆時，呼叫端自己刪掉 `respMap` 裡那筆，並回傳 timeout 錯誤。

`nats.UseOldRequestStyle()` 會改回「每個請求各 SUB 一個 inbox」的舊作法。go-framework 沒有使用；但 `nats` CLI 的 `req` 指令是這樣做的（§10.2）。

### 4.3 inbox 名字的三段

以 `_INBOX_game.Ab12Cd.x7` 為例（`Ab12Cd` 實際有 22 個字元，這裡縮短）：

| 段落 | 誰決定 | 什麼時候決定 |
|---|---|---|
| `_INBOX_game` | 設定檔的 `inboxPrefix`；沒設就是 `_INBOX` | 部署時 |
| `Ab12Cd` | nats.go 用 `nuid` 隨機產生 | 每條連線第一次發請求時產生一次；不同 pod、重啟後都不同 |
| `x7` | nats.go 隨機產生 | 每個請求一個 |

伺服器的權限只寫 `_INBOX_game.>`，後面的隨機部分怎麼變都涵蓋得到。

## 5. JetStream 也用 inbox

JetStream 是蓋在核心 NATS 上面的，**回答方是 JetStream 伺服器本身**。它對每個請求做的事和 §3 的回答方一樣：讀 reply-to，把答案 publish 過去。

| 發問方做的事 | 送出的請求 | JetStream 的答案 | 答案送到 |
|---|---|---|---|
| `js.Publish`、`js.PublishMsg` | `HPUB game.round.settled <inbox>` | `{"stream":"GAME","seq":1234}` | 共用入口 |
| `PublishAsync` | 同上 | 同上 | 另一個共用入口：`<前綴>.<nuid>.*` |
| JetStream API：建 stream、建 consumer、查 info | `PUB $JS.API.CONSUMER.CREATE.… <inbox>` | API 的 JSON 回應 | 共用入口 |
| pull consumer 拉取 | `PUB $JS.API.CONSUMER.MSG.NEXT.<stream>.<consumer> <inbox>` | **訊息本身**，一次可能很多筆 | 這次拉取自己的 inbox |

### 5.1 發布就是一次請求

同步的 `js.PublishMsg` 要等 JetStream 確認「已經存好」，所以底層是 `conn.RequestMsgWithContext`。go-framework 的 outbox 就是這樣發布的（[outbox/handler.go](../outbox/handler.go)）。

### 5.2 pull consumer 的拉取

拉取請求的 reply-to 不是共用入口，而是這次拉取自己的 inbox：

```
SUB _INBOX_admin.Qw34Er 2
PUB $JS.API.CONSUMER.MSG.NEXT.PLATFORM.dashboard _INBOX_admin.Qw34Er
    {"batch":500,"expires":30000000000,…}
```

JetStream 會**記住這個拉取請求**：「要 500 筆，送到 `_INBOX_admin.Qw34Er`，30 秒內有效」。之後有符合的訊息就送過去，直到筆數用完或請求過期：

```
HMSG platform.round.closed 2 $JS.ACK.PLATFORM.dashboard.1.314.313.<時間>.0 …
```

- subject 是訊息**原本的主題**，不是 inbox。nats.go 靠 sid `2` 交給 handler，所以 `msg.Subject()` 拿到的是 `platform.round.closed`；
- reply-to 是 JetStream 產生的 **ack 地址**，`msg.Ack()` 就是 publish 到這裡。地址裡依序是 stream、consumer、投遞次數、stream 序號、consumer 序號、時間、剩餘數量，所以 JetStream 知道是哪一筆被確認了；
- header 原樣保留，`traceparent` 讓 consumer 接上發布方的 trace。

同一個 inbox 也會收到 JetStream 的狀態訊息（心跳、「目前沒有訊息」、請求過期）。它們沒有內容，只帶狀態 header，nats.go 在內部處理，不會交給你的 handler。

| 方式 | inbox 何時建立 |
|---|---|
| `Consume`、`Messages` | 開始時建一次，整段消費都用它；背景會在快用完前再送 MSG.NEXT。停止或重建時才換 |
| `Fetch` | 每次呼叫建一個，拉完就取消訂閱 |

一個服務有三個 consumer、各自 `Consume`，就有三個這種 inbox；但不論幾個，名字都以連線的前綴開頭。

## 6. 一則事件的完整旅程

以「platform 發布 `platform.round.closed`、admin 的 consumer 消費」為例。這其實是**兩段互不相干的一問一答**：

```
第一段：platform ⇄ JetStream
  platform：HPUB platform.round.closed _INBOX_platform.Mn90Pq.x7 …
  JetStream：存進 PLATFORM stream（存 subject、header、內容；不存 reply-to）
  JetStream：PUB _INBOX_platform.Mn90Pq.x7  {"stream":"PLATFORM","seq":314}
  platform 的 js.PublishMsg 回傳成功 → outbox 把這筆標成已發布

    （中間可以隔任意久；admin 甚至可以不在線）

第二段：admin ⇄ JetStream
  admin：PUB $JS.API.CONSUMER.MSG.NEXT.PLATFORM.dashboard _INBOX_admin.Qw34Er …
  JetStream：HMSG platform.round.closed 2 $JS.ACK.PLATFORM.dashboard.1.314.313.… …
  admin 處理完：PUB $JS.ACK.PLATFORM.dashboard.1.314.313.…  +ACK
```

重點：

- `_INBOX_platform.Mn90Pq.x7` 只用來回一次「存好了」，之後就沒用了。**consumer 看不到它，也沒辦法回覆給發布者。**
- 發布者只等 JetStream 的確認，不等任何 consumer 處理完。這正是用 JetStream 的目的：consumer 可以晚點處理、可以有很多個、可以重送。
- 需要「立刻拿到對方的處理結果」的時候，該用核心 NATS 的一問一答（§3），或 gRPC、HTTP，而不是 JetStream。

## 7. 權限：誰需要什麼

回答**一定是 publish**；差別在 publish 的人需不需要權限。

| 角色 | 需要的權限 | 原因 |
|---|---|---|
| 發問方 | **subscribe** 自己的 inbox，例如 `_INBOX_game.>` | 沒有這條，連自己的回覆都收不到，請求只會逾時 |
| 回答方是 JetStream | 不用設定 | 伺服器內部發出的回覆，不是以使用者身分連線，使用者權限管不到 |
| 回答方是一般服務 | 能 publish 到對方的 inbox，通常用 `allow_responses: true` | 只准回覆給剛送請求來的 reply-to，不准任意 publish 到 inbox |
| consumer 的 ack | **publish** `$JS.ACK.<stream>.<consumer>.>` | ack 是 consumer 自己發出的 publish。漏了這條，ack 被拒，過了 `AckWait` 訊息會重送 |

只跟 JetStream 打交道的服務，不需要任何「publish 到 inbox」的權限。所以它被入侵了，也無法冒充 JetStream 偽造別人的回覆。

## 8. 為什麼要 inboxPrefix

### 8.1 問題：共用的 `_INBOX.>`

預設的前綴是 `_INBOX`。要讓每個使用者都收得到自己的回覆，只能給大家 `subscribe: _INBOX.>`。而伺服器的規則是：**符合 subject 的訂閱者每個都收到一份**。

假設 game 被入侵：

```
SUB _INBOX.> 1
→ 收到 platform 的發布確認
→ 收到 admin 拉到的每一筆 platform.round.closed（玩家、下注、贏分）
→ 收到管理工具的 JetStream API 回應
```

它偽造不了回覆（沒有 publish 到 inbox 的權限），但**讀得到**。

### 8.2 解法：每個使用者一個前綴

client 端（設定檔，go-framework 會轉成 `nats.CustomInboxPrefix`）：

```yaml
components:
  mq:
    nats:
      username: game
      inboxPrefix: _INBOX_game
```

伺服器端（nats.conf）：

```
{ user: game,  permissions: { publish: ["game.>"],  subscribe: ["_INBOX_game.>"] } }
{ user: admin, permissions: { publish: [...],       subscribe: ["_INBOX_admin.>"] } }
```

nats.go 的共用入口（§4.2）、`PublishAsync` 的入口、pull consumer 的拉取（§5.2）都使用連線的前綴，所以一個設定就涵蓋所有回覆。現在 game 訂閱 `_INBOX_admin.>` 或 `_INBOX.>` 都會被拒（§10.3）。

### 8.3 為什麼是 `_INBOX_game`，不是 `_INBOX.game`

如果還有使用者需要 `_INBOX.>`（例如沒辦法改前綴的工具或 operator），`_INBOX.game` 會落在它的權限範圍裡，等於缺口換了位置。`_INBOX_game` 的第一段 token 就和 `_INBOX` 不同，`_INBOX.>` 完全碰不到它。

nats.go 會拒絕含 `*`、`>` 或結尾是 `.` 的前綴，`Init` 會失敗。

### 8.4 新增使用者的檢查清單

1. 設定檔設 `inboxPrefix: _INBOX_<user>`；
2. 伺服器權限的 subscribe 加 `_INBOX_<user>.>`；
3. 如果它有 consumer，publish 加上 `$JS.ACK.<stream>.<consumer>.>` 和它用到的 `$JS.API.…`。

兩邊沒配對時，client 收到 `Permissions Violation for Subscription to "<inbox>"` 的非同步錯誤（go-framework 會以 error 寫進日誌），之後的請求全部逾時；伺服器的日誌是 `Subscription Violation - Subject "<inbox>"`。

## 9. 程式碼追蹤

以 outbox 發布一則事件為例，由上而下：

| 位置 | 做的事 |
|---|---|
| [`mq/nats.go`](nats.go) `Init` | `inboxPrefix` 非空時加上 `nats.CustomInboxPrefix`，存在 `nc.Opts.InboxPrefix` |
| [`outbox/handler.go`](../outbox/handler.go) | 建 `nats.Msg{Subject, Data, Header}`，寫進 `traceparent`，呼叫 `js.PublishMsg(…, WithMsgID(…))`。這裡沒有 reply-to |
| nats.go `jetstream/publish.go` `PublishMsg` | 呼叫 `js.conn.RequestMsgWithContext(ctx, m)` |
| nats.go `context.go` `requestWithContext` | 呼叫 `createNewRequestAndSend`，在 channel 上等回覆或 `ctx` 結束 |
| nats.go `nats.go` `createNewRequestAndSend` | `newRespInbox()` 產生 `<前綴>.<nuid>.<token>`；登記 `respMap[token]`；第一次時訂閱 `<前綴>.<nuid>.*`；`publish(subj, respInbox, …)` |
| nats.go `nats.go` `publish` | 組出 `HPUB <subj> <reply> <hdr 大小> <總大小>`，寫進連線的緩衝區 |
| nats.go `nats.go` `respHandler` | 回覆到達：`respToken(m.Subject)` 取 token，從 `respMap` 拿出 channel 並刪掉，把回覆送進去 |
| nats.go `jetstream/pull.go` `Consume` 等 | `conn.NewInbox()` 產生 `<前綴>.<nuid>`，為它訂閱，再送 MSG.NEXT |
| nats.go `jetstream/jetstream.go` `New` | `replyPrefix` 取自 `nc.Opts.InboxPrefix`，`PublishAsync` 用它 |

[`mq/nats_integration_test.go`](nats_integration_test.go) 驗證：前綴設成 `_INBOX_test` 後，建 stream、publish、建 consumer、fetch 四個動作的回覆都到 `_INBOX_test.>`，`_INBOX.>` 一則都沒有。

## 10. 動手觀察

需要 Docker。在 Git Bash 執行時，指令前加 `MSYS_NO_PATHCONV=1`，避免路徑被改寫。

### 10.1 啟動一個會印出協定的 NATS

```sh
docker network create nats-lab
docker run -d --name nats-lab --network nats-lab nats:2-alpine -js -V   # -V：trace，印出每一行協定
docker run --rm -it --network nats-lab natsio/nats-box                  # 進入有 nats CLI 的容器
```

### 10.2 在 nats-box 裡

```sh
S="-s nats://nats-lab:4222 --inbox-prefix _INBOX_lab"
nats $S stream add DEMO --subjects "demo.>" --storage memory --defaults
nats $S req demo.hello '{"n":1}'                 # 發到 stream 的主題 = 一次發布；印出 {"stream":"DEMO","seq":1}
nats $S consumer add DEMO reader --pull --filter "demo.>" --ack explicit --deliver all --defaults
nats $S consumer next DEMO reader --count 1 --ack
```

另一個終端機看協定：

```sh
docker logs nats-lab 2>&1 | grep -E '\[(SUB|PUB|HPUB|MSG|HMSG) ' | grep -v '\$SYS'
```

實際輸出（節錄；`<<-` 是 client 送來的，`->>` 是伺服器送出的）：

```
建 stream：共用入口只訂閱一次，每個請求換 token
<<- [SUB _INBOX.q9shpvViwRxSkKNIGqUuLl.*  1]
<<- [PUB $JS.API.INFO _INBOX.q9shpvViwRxSkKNIGqUuLl.MQdDvX8C 0]
->> [MSG _INBOX.q9shpvViwRxSkKNIGqUuLl.MQdDvX8C 1 373]
<<- [PUB $JS.API.STREAM.CREATE.DEMO _INBOX.q9shpvViwRxSkKNIGqUuLl.jMgiuLMo 394]
->> [MSG _INBOX.q9shpvViwRxSkKNIGqUuLl.jMgiuLMo 1 823]

nats req：CLI 用舊作法，每個請求各 SUB 一個 inbox；前綴換成 _INBOX_lab
<<- [SUB _INBOX_lab.OIDhID8OLRBicLnN8hLm6o.u2RpiDck  1]
<<- [PUB demo.hello _INBOX_lab.OIDhID8OLRBicLnN8hLm6o.u2RpiDck 7]
->> [MSG _INBOX_lab.OIDhID8OLRBicLnN8hLm6o.u2RpiDck 1 25]          ← 25 bytes 的發布確認

consumer next：拉取用自己的 inbox；訊息以原本的主題送來，reply-to 是 ack 地址
<<- [SUB _INBOX_lab.HV6suNjaUc4e8QRGMg5mgM.7G9331Eb  2]
<<- [PUB $JS.API.CONSUMER.MSG.NEXT.DEMO.reader _INBOX_lab.HV6suNjaUc4e8QRGMg5mgM.7G9331Eb 32]
->> [MSG demo.hello 2 $JS.ACK.DEMO.reader.1.1.1.1798187241342085039.1 7]
<<- [PUB $JS.ACK.DEMO.reader.1.1.1.1798187241342085039.1 4]          ← +ACK
```

`$JS.API.CONSUMER.CREATE.DEMO.reader.demo.>` 這種請求旁邊，還會看到 `JETSTREAM - <<- [SUB …]`：那是伺服器內部的訂閱，不是任何使用者。

這裡的 `nats` CLI 只是代替任何一個 client。用 go-framework 的服務，可以從伺服器監控埠（8222）的 `/connz?subs=1` 看每條連線訂閱了什麼：發布過之後有一個 `<前綴>.<nuid>.*`，每個執行中的 `Consume` 再多一個 `<前綴>.<nuid>`。

### 10.3 權限實驗

換成有使用者的設定：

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

在 nats-box 裡：

```sh
nats -s nats://game:g@nats-lab:4222 sub "_INBOX_admin.>"     # Permissions Violation：讀不到 admin 的回覆
nats -s nats://game:g@nats-lab:4222 sub "_INBOX.>"           # Permissions Violation
nats -s nats://game:g@nats-lab:4222 --timeout 2s req game.x hi
    # 沒設前綴：連自己的 inbox 都不能訂閱
    # Permissions Violation for Subscription to "_INBOX.oQr2yvWG0JMsVc3bep7bhT.0kk4ba8J"
nats -s nats://game:g@nats-lab:4222 --inbox-prefix _INBOX_game sub "_INBOX_game.>"   # 正常
```

伺服器的日誌：

```
"$G/user:game" - Subscription Violation - Subject "_INBOX_admin.>", SID 1
```

### 10.4 收拾

```sh
docker rm -f nats-lab && docker network rm nats-lab
```

## 11. 常見誤解

**reply-to 放在 header 裡？**
不是。它是指令行上的欄位（§3.1）。header 放的是 `traceparent`、`Nats-Msg-Id` 這類附加資訊。

**每處理一個請求都要重新建 inbox？**
一般請求不用：共用入口整條連線只訂閱一次，每個請求只在記憶體裡產生一個 token（§4.2）。`Consume` 整段消費共用一個 inbox；只有 `Fetch` 每次呼叫建一個（§5.2）。

**發到三個不同主題，會建三個 inbox？**
不會。inbox 跟著連線，不跟著主題。三個主題的發布都走同一個共用入口，各用不同的 token。只有多個 `Consume` 才會有多個 inbox。

**前綴後面的 `Ab12Cd` 要在設定檔裡配？**
不用。只有前綴來自設定，其餘都是 nats.go 執行時產生的（§4.3）。回答方也什麼都不用配。

**consumer 會從訊息拿到發布者的 inbox，再回覆給它？**
不會。JetStream 存訊息時不保留 reply-to。consumer 收到的 reply-to 是 `$JS.ACK.…`，用來 ack，不是回覆給發布者（§6）。

**JetStream 沒有一問一答，所以才要 inbox？**
inbox 是核心 NATS 的機制，JetStream 是建在它上面的使用者：發布確認、API、拉取，都是發問方和 JetStream 伺服器之間的一問一答。JetStream 不做的，是讓發布者和 consumer 之間一問一答（§6）。

**回答方不用 publish？**
要。回答就是 publish 到 reply-to。只是回答方是 JetStream 時，伺服器內部的 publish 不需要使用者權限（§7）。

**收到的訊息怎麼知道該哪個主題的程式處理？**
nats.go 先用 sid 交給對的訂閱。一般請求再用 token 找到等待的呼叫；consumer 的訊息直接交給它的 handler，`msg.Subject()` 是原本的主題，handler 可以依它分流，或者每種主題用一個 consumer。consumer 的 `FilterSubject` 也已經讓伺服器只送符合的主題過來。

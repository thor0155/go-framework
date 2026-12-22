# ticker：在生命週期中定期執行函式

[English](README.md)

`ticker` 把一個每隔固定時間執行的函式，包成生命週期 server（`obj.Server`）。適合服務的背景工作，例如重新結算卡住的局、讓申請過期、清除舊資料。[outbox](../outbox/README.zh-TW.md) 的 Worker 就建立在它之上。

```go
loop := ticker.New("resettle", 30*time.Second, func(ctx context.Context) {
	if err := svc.ResettlePending(ctx); err != nil {
		log.Error("resettle", zap.Error(err))
	}
})
// 把 loop 加進生命週期的物件清單
```

- 第一次執行是在 `Start` 之後經過一個 interval，不是立刻執行。
- 各次執行不會重疊。某次執行超過 interval 時，下一次會延後，期間錯過的 tick 直接丟棄。
- `Close` 時 `ctx` 會被取消。執行時間長的函式應該留意它，例如資料庫呼叫都帶著這個 context。
- `Close` 會停止迴圈，並等待正在執行的那次完成；生命週期的關閉 context 先到期就不再等待。
- 錯誤由函式自己處理。請寫進日誌，迴圈會在下一個 tick 繼續。
- 有多個副本時，每個副本都會執行這個函式。要讓它可以安全地並行執行，例如以 `FOR UPDATE SKIP LOCKED` 鎖定資料列。

## API

| 名稱 | 用途 |
|---|---|
| `New(name, interval, tick)` | 建立迴圈；`name` 是它在生命週期日誌中的名稱 |
| `Loop` | `Start`、`Close`、`Name`：一個 `obj.Server` |

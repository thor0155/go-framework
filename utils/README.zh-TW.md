# utils：小型輔助函式

[English](README.md)

這裡放的是小到不值得獨立成套件的輔助函式，依處理的對象分組。

| 套件 | 內容 |
|---|---|
| `utils` | `ObjectToZapFields`、`IsZero` |
| `utils/cachetime` | 帶隨機抖動的時間長度 |
| `utils/gormtool` | gorm 查詢 scope、資料列鎖、`Take`、大量操作語句 |
| `utils/mongotool` | MongoDB driver 用的排序 builder 與運算子名稱 |
| `utils/nettool` | 分辨正常斷線與失敗 |
| `utils/slicetool` | slice 去重 |

## utils

`ObjectToZapFields(cfg)` 把 struct（或指向 struct 的指標）中非零值的欄位轉成 zap field，名稱取自 `mapstructure` tag。各 server 啟動時用它記錄自己的設定：

```go
log.Info("server configured", utils.ObjectToZapFields(cfg)...)
```

它會記錄所有非零值的欄位，包括密鑰。絕不要傳入含有密碼、token 或金鑰的 struct。`IsZero(v)` 是它判斷零值用的函式。

## utils/cachetime

```go
ttl := cachetime.WithJitter(30*time.Minute, 5*time.Minute) // 25 到 35 分鐘
ttl = cachetime.WithJitterRatio(30*time.Minute, 0.2)        // ±20%
```

讓快取的過期時間錯開，避免同時寫入的資料同時過期、一口氣把大量 cache miss 打到資料庫。改用 `WithJitterRatio` 的話，基準值調整時抖動範圍會跟著變，不用另外改。

## utils/gormtool

用可省略的篩選條件組出查詢的 scope，讓列表 handler 不必為每個條件寫一個 `if`：

```go
var status, from, to any // nil：不篩選
if req.Status != "" {
	status = req.Status
}
q := mysql.Session().WithContext(ctx).Model(&Member{}).Scopes(
	gormtool.IfEqual("status", status),
	gormtool.IfInRange("created_at", from, to), // 只有一端時變成 >= 或 <=
)
```

`If*` scope 是拿值和無型別的 `nil` 比較。nil 指標不算：`IfEqual("status", (*int)(nil))` 會被套用，變成 `status = NULL`。要省略條件，請傳 `nil` 本身，或型別為 `any` 的變數。

| Scope | 條件 |
|---|---|
| `Equal`、`In`、`GreaterThan`、`GEqThan`、`LessThan`、`LEqThan` | `=`、`IN`、`>`、`>=`、`<`、`<=` |
| `InRange(col, start, end)`、`Clamp(col, min, max)` | `BETWEEN`（包含兩端）；`>` 與 `<`（不含兩端） |
| `IfEqual`、`IfIn`、`IfGreaterThan`、…`IfInRange`、`IfClamp` | 同上，值為 `nil` 時省略；範圍只有一端是 `nil` 時，保留另一端 |
| `Join`、`LeftJoin`、`RightJoin` | join |

| 其他 | 用途 |
|---|---|
| `Take[T](q)` | 第一筆資料列；沒有符合的就回傳 `(nil, nil)`，而不是 `ErrRecordNotFound` |
| `LockForUpdate`、`InsertIgnore` | clause：`q.Clauses(gormtool.LockForUpdate)` 產生 `SELECT ... FOR UPDATE` |
| `InsertSelect`、`CreateTempTable`、`Truncate` | 大量操作的語句，供排程工作與報表使用 |
| `BatchSize` | 1000，供 `CreateInBatches` 等使用的批次大小 |

## utils/mongotool

`NewSortBuilder().Add("created_at", mongotool.DESC).Build()` 建立一個 `bson.D` 排序，依加入 key 的順序排列。`OperatorEq`（`$eq`）等常數是查詢運算子的名稱。

## utils/nettool

`IsExpectedDisconnect(err)` 判斷網路錯誤是否只是連線正常結束：context 被取消、EOF、連線已關閉等。WebSocket 或 stream server 用它，只把真正的失敗寫進日誌。

## utils/slicetool

| 函式 | 結果 |
|---|---|
| `Unique(xs)` | 不重複的值，依第一次出現的順序 |
| `UniqueBy(xs, key)` | key 不重複的項目，每個 key 取第一個 |
| `MapUnique(xs, fn)` | `fn` 結果中不重複的值 |

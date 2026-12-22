# cmder：在生命週期中執行的子命令

[English](README.md)

`cmder` 把一個執行檔變成一組 [cobra](https://github.com/spf13/cobra) 子命令。它以生命週期 server 的身分執行命令，所以命令擁有跟 server process 相同的 component：設定、資料庫連線與 logger，全都由生命週期啟動和關閉。命令結束時，`cmder` 會關閉生命週期。命令出錯時，`Lifecycle.Run` 會回傳這個錯誤，process 以非零的結束碼結束。這正是 Kubernetes Job 或 CI 步驟需要的行為。

[migrator](../migrator/README.zh-TW.md) 建立在它之上，服務的維運 CLI（`admin create`、`platform onboard` 等）也是。

```bash
./migrate migrate gorm                          # 一個命令
./migrate admin create --email a@b.c --name Ann # 兩個詞的命令，加上 flag
./migrate help
```

## 撰寫命令

命令要實作 `Cmder`：

```go
type adminCreate struct {
	mysql db.MysqlDB
	email string
}

func (*adminCreate) Command() string                  { return "admin create" } // 最多 5 個詞
func (*adminCreate) Description() string              { return "create an admin" }
func (*adminCreate) ProvideArgs() cobra.PositionalArgs { return cobra.NoArgs }
func (c *adminCreate) FlagSet(f *pflag.FlagSet) {
	f.StringVar(&c.email, "email", "", "the admin's email (required)")
}

func (c *adminCreate) Run(ctx cmder.CmderContext) {
	if c.email == "" {
		ctx.Error(errors.New("--email is required")) // process 會以這個錯誤失敗
		return
	}
	if err := create(c.mysql.Client().WithContext(ctx), c.email); err != nil {
		ctx.Error(err)
		return
	}
	fmt.Println("created", c.email)
}
```

- `Command()` 是命令的各個詞。多個命令可以共用開頭的詞，例如 `admin create` 和 `admin reset` 都在 `admin` 底下。一個命令最多 5 個詞；兩個命令的詞完全相同，啟動時就會出錯。
- `FlagSet` 宣告命令的 flag。`ProvideArgs` 宣告位置參數，例如 cobra 的 `NoArgs`、`ExactArgs(n)`、`MaximumNArgs(n)`。flag 或參數錯誤時，process 會帶著 cobra 的訊息失敗。
- `Run` 收到的 `CmderContext` 是一個 `context.Context`（關閉時會被取消），還提供參數（`Args()`），以及回報失敗用的 `Error(err)`。請回報失敗，不要 panic 或呼叫 `os.Exit`，這樣生命週期才會關閉連線。

## 設定方式

```go
func GenLifecycle(log *zap.Logger, helper config.ConfigHelper) (*obj.Lifecycle, error) {
	wire.Build(
		cmder.ProvideSet, // 設定、server、cmder.Objects
		db.ProvideSet,
		provideCmders,    // cmder.Cmders
		obj.LifecycleWithObjectsWireSet,
		obj.ProvideEmptyLifecycleOptions,
		provideObjects,
	)
	return nil, nil
}

func provideCmders(mysql db.MysqlDB) cmder.Cmders {
	return cmder.Cmders{&adminCreate{mysql: mysql}, &adminReset{mysql: mysql}}
}

func provideObjects(c cmder.Objects, dbs db.Objects) obj.Objects {
	return append(obj.Objects(c), dbs...)
}
```

生命週期會先初始化所有 component（資料庫），才啟動任何 server，所以命令執行時連線已經準備好了。

## 互動模式

```yaml
servers:
  cmder:
    enableReadEvalPrintLoop: ${CMDER_REPL:false}
```

開啟後，process 從 standard input 逐行讀取命令（提示字元 `app> `），一直執行到輸入 `exit` 為止。錯誤會寫進日誌，然後繼續等下一個命令。這個模式適合手動操作，不適合用在 Job。

## API

| 名稱 | 用途 |
|---|---|
| `Cmder`、`Cmders` | 一個命令，以及應用程式提供的命令清單 |
| `CmderContext` | `Run` 收到的內容：context、`Args()`、`Error(err)`、`GetErrors()` |
| `ProvideSet`、`Objects` | wire set，以及交給生命週期的 server |
| `NewCmderServer`、`Server` | server |
| `CmderConfig`、`NewCmderConfig` | `servers.cmder` |
| `ErrCmdDuplicated`、`ErrExceedingPhaseCmdLen`、`ErrEmptyCommand` | 命令定義上的錯誤，啟動時就會發現 |

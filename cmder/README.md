# cmder: subcommands run in the lifecycle

[繁體中文](README.zh-TW.md)

`cmder` turns a binary into a set of [cobra](https://github.com/spf13/cobra) subcommands. It runs them as a lifecycle server, so a command has the same components as a server process: its configuration, database connections and logger, all started and closed by the lifecycle. When the command finishes, `cmder` shuts the lifecycle down. An error makes `Lifecycle.Run` return it, so the process exits with a non-zero code. That is what a Kubernetes Job or a CI step needs.

[migrator](../migrator/README.md) is built on it, and so are the operations CLIs of a service (`admin create`, `platform onboard`, …).

```bash
./migrate migrate gorm                          # a command
./migrate admin create --email a@b.c --name Ann # a command of two words, with flags
./migrate help
```

## Writing a command

A command implements `Cmder`:

```go
type adminCreate struct {
	mysql db.MysqlDB
	email string
}

func (*adminCreate) Command() string                  { return "admin create" } // up to 5 words
func (*adminCreate) Description() string              { return "create an admin" }
func (*adminCreate) ProvideArgs() cobra.PositionalArgs { return cobra.NoArgs }
func (c *adminCreate) FlagSet(f *pflag.FlagSet) {
	f.StringVar(&c.email, "email", "", "the admin's email (required)")
}

func (c *adminCreate) Run(ctx cmder.CmderContext) {
	if c.email == "" {
		ctx.Error(errors.New("--email is required")) // the process fails with it
		return
	}
	if err := create(c.mysql.Client().WithContext(ctx), c.email); err != nil {
		ctx.Error(err)
		return
	}
	fmt.Println("created", c.email)
}
```

- `Command()` holds the words of the command. Several commands share their first words: `admin create` and `admin reset` are both under `admin`. A command has at most five words, and two commands with the same words are an error at startup.
- `FlagSet` declares the command's flags. `ProvideArgs` declares its positional arguments: cobra's `NoArgs`, `ExactArgs(n)`, `MaximumNArgs(n)` and the like. Wrong flags or arguments fail the process with cobra's message.
- `Run` gets a `CmderContext`, which is a `context.Context` (cancelled at shutdown), the arguments (`Args()`), and `Error(err)` to report a failure. Report the failure, don't panic or `os.Exit`, so that the lifecycle still closes the connections.

## Setup

```go
func GenLifecycle(log *zap.Logger, helper config.ConfigHelper) (*obj.Lifecycle, error) {
	wire.Build(
		cmder.ProvideSet, // config, the server, cmder.Objects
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

The lifecycle initializes every component (the databases) before it starts any server, so the connections are ready when a command runs.

## Interactive mode

```yaml
servers:
  cmder:
    enableReadEvalPrintLoop: ${CMDER_REPL:false}
```

With it on, the process reads one command per line from standard input (`app> `) and keeps running until you type `exit`. An error is logged, and the loop goes on. This mode is useful by hand, not in a Job.

## API

| Name | Use |
|---|---|
| `Cmder`, `Cmders` | A command, and the list the application provides |
| `CmderContext` | What `Run` gets: the context, `Args()`, `Error(err)`, `GetErrors()` |
| `ProvideSet`, `Objects` | Wire set, and the server for the lifecycle |
| `NewCmderServer`, `Server` | The server |
| `CmderConfig`, `NewCmderConfig` | `servers.cmder` |
| `ErrCmdDuplicated`, `ErrExceedingPhaseCmdLen`, `ErrEmptyCommand` | Mistakes in the commands, found at startup |

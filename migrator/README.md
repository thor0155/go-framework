# migrator: the migrate command

[繁體中文](README.zh-TW.md)

`migrator` adds a `migrate` command (a [cmder](../cmder/README.md) command) that runs a service's schema migrations:

- MySQL with [gormigrate](https://github.com/go-gormigrate/gormigrate);
- MongoDB with [mongo-migrate](https://github.com/xakep666/mongo-migrate).

A service builds it into a binary of its own, such as `cmd/migrate`, and runs it before the new version starts: a Compose service, or a Kubernetes Job.

```bash
./migrate migrate                 # every runner, up to the latest
./migrate migrate gorm            # MySQL, up to the latest
./migrate migrate gorm 202612210000      # MySQL, up to that migration
./migrate migrate gorm -r                # MySQL, roll back the last migration
./migrate migrate gorm -r 202612080000   # MySQL, roll back to that migration
./migrate migrate mongodb         # MongoDB, up to the latest
```

## Writing migrations (MySQL)

One package per migration, named by its date, and a list in order:

```go
// migration/v202612210000/migration.go
var GormMigration = &gormigrate.Migration{
	ID: "202612210000",
	Migrate: func(tx *gorm.DB) error {
		return tx.Exec(`CREATE TABLE adjust_requests (...)`).Error
	},
	Rollback: func(tx *gorm.DB) error {
		return tx.Exec(`DROP TABLE adjust_requests`).Error
	},
}

// migration/list.go
func GetGormMigrations() []*gormigrate.Migration {
	return []*gormigrate.Migration{
		v202612080000.GormMigration,
		v202612210000.GormMigration,
	}
}
```

- gormigrate records each applied ID in the `migrations` table and runs only the missing ones, in the order of the list.
- An ID never changes once released. Date it the day it is written, so a later migration never sorts before one already applied.
- Prefer migrations that only add (a table, a nullable column, an index). Then the previous release still runs on the newer schema while pods roll, and rolling back the code needs no rollback of the schema.

## Setup

```go
func GenLifecycle(log *zap.Logger, helper config.ConfigHelper) (*obj.Lifecycle, error) {
	wire.Build(
		cmder.ProvideSet,
		migrator.GormSet,            // migrate + migrate gorm (or MongoSet, AllSet)
		migration.GetGormMigrations, // []*gormigrate.Migration
		provideGormProducer,
		db.ProvideSet,
		obj.LifecycleWithObjectsWireSet,
		obj.ProvideEmptyLifecycleOptions,
		provideObjects,
	)
	return nil, nil
}

func provideGormProducer(mysql db.MysqlDB) migrator.GormProducerFunc {
	return mysql.Client // read when the command runs, once connected
}
```

| Set | Commands | Needs |
|---|---|---|
| `GormSet` | `migrate`, `migrate gorm` | `GormProducerFunc`, `[]*gormigrate.Migration` |
| `MongoSet` | `migrate`, `migrate mongodb` | `MongoDatabaseProducerFunc`, `[]migrate.Migration` |
| `AllSet` | all three | both |

To run more after the migrations, such as creating the first admin, build the commands yourself: `NewMigrateCmder(log, runners...)` runs every `MigrationRunner` in order. Add your own runner after the gorm one, and provide the `cmder.Cmders` list.

## The commands

| Command | Without a version | With a version |
|---|---|---|
| `migrate` | Runs every runner: each one up to the latest | — |
| `migrate gorm` | Up to the latest | Up to that ID (`MigrateTo`) |
| `migrate gorm -r` | Rolls back the last migration (`RollbackLast`) | Rolls back to that ID (`RollbackTo`), which stays applied |
| `migrate mongodb` | Up to the latest | Sets the stored version to the number first, then goes up |
| `migrate mongodb -r` | Rolls back **every** migration | Sets the stored version, then rolls back every migration from there |

A failure is reported through `cmder`, so the process exits with an error and the Job fails before the new release takes traffic. An empty list of migrations is an error too.

## API

| Name | Use |
|---|---|
| `GormSet`, `MongoSet`, `AllSet` | Wire sets |
| `MigrateCmder`, `NewMigrateCmder` | `migrate`: runs the runners |
| `GormMigrationCmder`, `NewGormMigrationCmder`, `GormProducerFunc` | `migrate gorm` |
| `MongoMigrationCmder`, `NewMongoMigrationCmder`, `MongoDatabaseProducerFunc` | `migrate mongodb` |
| `MigrationRunner` | What `migrate` runs; implement it to add a step |
| `ProvideGormCmders`, `ProvideMongoCmders`, `ProvideAllCmders`, `Provide...MigrationRunners` | The lists the sets provide |

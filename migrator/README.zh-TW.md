# migrator：migrate 命令

[English](README.md)

`migrator` 提供 `migrate` 命令（[cmder](../cmder/README.zh-TW.md) 的命令），用來執行服務的 schema 遷移：

- MySQL 使用 [gormigrate](https://github.com/go-gormigrate/gormigrate)；
- MongoDB 使用 [mongo-migrate](https://github.com/xakep666/mongo-migrate)。

服務把它建成自己的執行檔（例如 `cmd/migrate`），在新版本啟動之前執行：用 Compose 的一個 service，或 Kubernetes 的 Job。

```bash
./migrate migrate                 # 所有 runner，遷移到最新
./migrate migrate gorm            # MySQL，遷移到最新
./migrate migrate gorm 202612210000      # MySQL，遷移到指定的那一筆
./migrate migrate gorm -r                # MySQL，還原最後一筆
./migrate migrate gorm -r 202612080000   # MySQL，還原到指定的那一筆
./migrate migrate mongodb         # MongoDB，遷移到最新
```

## 撰寫遷移（MySQL）

每筆遷移一個以日期命名的套件，再依序列成清單：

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

- gormigrate 把每筆已套用的 ID 記在 `migrations` 資料表，只依清單順序執行還沒套用的。
- ID 一旦發布就不能再改。用撰寫當天的日期命名，後來的遷移才不會排在已套用的遷移之前。
- 盡量只寫「新增」的遷移（資料表、可為 NULL 的欄位、索引）。這樣 pod 滾動更新期間，舊版本仍能在較新的 schema 上執行；程式回滾時也不需要還原 schema。

## 設定方式

```go
func GenLifecycle(log *zap.Logger, helper config.ConfigHelper) (*obj.Lifecycle, error) {
	wire.Build(
		cmder.ProvideSet,
		migrator.GormSet,            // migrate + migrate gorm（或 MongoSet、AllSet）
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
	return mysql.Client // 命令執行時才取用，那時已連線
}
```

| Set | 命令 | 需要提供 |
|---|---|---|
| `GormSet` | `migrate`、`migrate gorm` | `GormProducerFunc`、`[]*gormigrate.Migration` |
| `MongoSet` | `migrate`、`migrate mongodb` | `MongoDatabaseProducerFunc`、`[]migrate.Migration` |
| `AllSet` | 三個命令都有 | 兩者都要 |

若遷移之後還要執行其他步驟（例如建立第一位管理員），就自己組裝命令：`NewMigrateCmder(log, runners...)` 會依序執行每個 `MigrationRunner`。把自己的 runner 加在 gorm runner 之後，並提供 `cmder.Cmders` 清單。

## 命令

| 命令 | 不指定版本 | 指定版本 |
|---|---|---|
| `migrate` | 執行所有 runner，各自遷移到最新 | — |
| `migrate gorm` | 遷移到最新 | 遷移到該 ID（`MigrateTo`） |
| `migrate gorm -r` | 還原最後一筆（`RollbackLast`） | 還原到該 ID（`RollbackTo`），該 ID 本身保留 |
| `migrate mongodb` | 遷移到最新 | 先把已存的版本設成這個數字，再往上遷移 |
| `migrate mongodb -r` | 還原**所有**遷移 | 先設定已存的版本，再從那裡還原所有遷移 |

失敗會透過 `cmder` 回報，process 以錯誤結束，Job 會在新版本接流量之前失敗。遷移清單是空的也算錯誤。

## API

| 名稱 | 用途 |
|---|---|
| `GormSet`、`MongoSet`、`AllSet` | wire set |
| `MigrateCmder`、`NewMigrateCmder` | `migrate`：執行各個 runner |
| `GormMigrationCmder`、`NewGormMigrationCmder`、`GormProducerFunc` | `migrate gorm` |
| `MongoMigrationCmder`、`NewMongoMigrationCmder`、`MongoDatabaseProducerFunc` | `migrate mongodb` |
| `MigrationRunner` | `migrate` 執行的步驟；實作它就能加入新步驟 |
| `ProvideGormCmders`、`ProvideMongoCmders`、`ProvideAllCmders`、`Provide...MigrationRunners` | 各個 set 提供的清單 |

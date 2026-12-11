package migrator

import (
	"github.com/google/wire"
	"github.com/thor0155/go-framework/cmder"
)

var AllSet = wire.NewSet(
	NewMigrateCmder,
	NewGormMigrationCmder,
	NewMongoMigrationCmder,
	ProvideAllCmders,
	ProvideMigrationRunners,
)

var GormSet = wire.NewSet(
	NewMigrateCmder,
	NewGormMigrationCmder,
	ProvideGormCmders,
	ProvideGormMigrationRunners,
)

var MongoSet = wire.NewSet(
	NewMigrateCmder,
	NewMongoMigrationCmder,
	ProvideMongoCmders,
	ProvideMongoMigrationRunners,
)

func ProvideAllCmders(root *MigrateCmder, gorm *GormMigrationCmder, mongo *MongoMigrationCmder) cmder.Cmders {
	return cmder.Cmders{root, gorm, mongo}
}

func ProvideMigrationRunners(gorm *GormMigrationCmder, mongo *MongoMigrationCmder) []MigrationRunner {
	return []MigrationRunner{gorm, mongo}
}

func ProvideMongoCmders(root *MigrateCmder, mongo *MongoMigrationCmder) cmder.Cmders {
	return cmder.Cmders{root, mongo}
}

func ProvideMongoMigrationRunners(mongo *MongoMigrationCmder) []MigrationRunner {
	return []MigrationRunner{mongo}
}

func ProvideGormCmders(root *MigrateCmder, gorm *GormMigrationCmder) cmder.Cmders {
	return cmder.Cmders{root, gorm}
}

func ProvideGormMigrationRunners(gorm *GormMigrationCmder) []MigrationRunner {
	return []MigrationRunner{gorm}
}

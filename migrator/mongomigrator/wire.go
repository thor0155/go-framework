package mongomigrator

import (
	"github.com/google/wire"
	"github.com/thor0155/go-framework/cmder"
	"github.com/thor0155/go-framework/migrator"
)

// Set is the migrate command with MongoDB's migrations only.
var Set = wire.NewSet(
	migrator.NewMigrateCmder,
	NewMongoMigrationCmder,
	ProvideCmders,
	ProvideMigrationRunners,
)

// AllSet is the migrate command with gorm's and MongoDB's migrations.
var AllSet = wire.NewSet(
	migrator.NewMigrateCmder,
	migrator.NewGormMigrationCmder,
	NewMongoMigrationCmder,
	ProvideAllCmders,
	ProvideAllMigrationRunners,
)

func ProvideCmders(root *migrator.MigrateCmder, mongo *MongoMigrationCmder) cmder.Cmders {
	return cmder.Cmders{root, mongo}
}

func ProvideMigrationRunners(mongo *MongoMigrationCmder) []migrator.MigrationRunner {
	return []migrator.MigrationRunner{mongo}
}

func ProvideAllCmders(root *migrator.MigrateCmder, gorm *migrator.GormMigrationCmder, mongo *MongoMigrationCmder) cmder.Cmders {
	return cmder.Cmders{root, gorm, mongo}
}

func ProvideAllMigrationRunners(gorm *migrator.GormMigrationCmder, mongo *MongoMigrationCmder) []migrator.MigrationRunner {
	return []migrator.MigrationRunner{gorm, mongo}
}

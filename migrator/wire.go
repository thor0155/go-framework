package migrator

import (
	"github.com/google/wire"
	"github.com/thor0155/go-framework/cmder"
)

var GormSet = wire.NewSet(
	NewMigrateCmder,
	NewGormMigrationCmder,
	ProvideGormCmders,
	ProvideGormMigrationRunners,
)

func ProvideGormCmders(root *MigrateCmder, gorm *GormMigrationCmder) cmder.Cmders {
	return cmder.Cmders{root, gorm}
}

func ProvideGormMigrationRunners(gorm *GormMigrationCmder) []MigrationRunner {
	return []MigrationRunner{gorm}
}

package migrator

import "github.com/thor0155/go-framework/cmder"

type MigrationRunner interface {
	Run(ctx cmder.CmderContext)
}

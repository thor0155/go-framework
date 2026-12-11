package migrator

import (
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/thor0155/go-framework/cmder"
	"go.uber.org/zap"
)

type MigrateCmder struct {
	logger  *zap.Logger
	runners []MigrationRunner
}

var (
	_ cmder.Cmder = (*MigrateCmder)(nil)
)

func NewMigrateCmder(logger *zap.Logger, runners ...MigrationRunner) *MigrateCmder {
	return &MigrateCmder{
		logger:  logger.Named("migrate_cmder"),
		runners: runners,
	}
}

func (cmder *MigrateCmder) Command() string {
	return "migrate"
}

func (cmder *MigrateCmder) Description() string {
	return "migration features"
}

func (cmder *MigrateCmder) ProvideArgs() cobra.PositionalArgs {
	return cobra.NoArgs
}

func (cmder *MigrateCmder) FlagSet(f *pflag.FlagSet) {
}

func (cmder *MigrateCmder) Run(ctx cmder.CmderContext) {
	for _, runner := range cmder.runners {
		runner.Run(ctx)
	}
}

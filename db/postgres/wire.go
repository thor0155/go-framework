package postgres

import (
	"github.com/google/wire"
	"github.com/thor0155/go-framework/obj"
)

type Objects obj.Objects

var ProvideSet = wire.NewSet(
	NewConfig,
	New,
	ProvideObjects,
)

func ProvideObjects(postgresDB DB) Objects {
	return Objects{postgresDB}
}

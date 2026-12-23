package mongodb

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

func ProvideObjects(mongoDB DB) Objects {
	return Objects{mongoDB}
}

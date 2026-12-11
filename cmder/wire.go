package cmder

import (
	"github.com/google/wire"
	"github.com/thor0155/go-framework/obj"
)

var ProvideSet = wire.NewSet(
	NewCmderConfig,
	NewCmderServer,
	ProvideObjects,
)

type Objects obj.Objects

func ProvideObjects(cmderServer *Server) Objects {
	return Objects{cmderServer}
}

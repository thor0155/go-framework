package mq

import (
	"github.com/google/wire"
	"github.com/thor0155/go-framework/obj"
)

type Objects obj.Objects

var ProvideSet = wire.NewSet(
	NewNatsConfig,
	NewNatsMQ,
	ProvideObjects,
)

func ProvideObjects(n NatsMQ) Objects {
	return Objects{n}
}

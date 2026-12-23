package tracing

import (
	"github.com/google/wire"
	"github.com/thor0155/go-framework/obj"
)

// Objects are the lifecycle objects of tracing.
type Objects obj.Objects

// ProvideSet provides the configuration, the Tracing and its lifecycle
// Objects.
var ProvideSet = wire.NewSet(ProvideConfig, New, ProvideObjects)

// ProvideObjects returns the Tracing, for the lifecycle.
func ProvideObjects(t *Tracing) Objects { return Objects{t} }

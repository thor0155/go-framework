package metrics

import "github.com/google/wire"

// ProvideSet provides the process's one *Registry. Add it to the
// application's wire set next to httpserver's and grpcserver's, which take
// the Registry.
var ProvideSet = wire.NewSet(New)

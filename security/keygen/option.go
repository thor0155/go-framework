package keygen

import (
	"io"
	"os"
)

// Option configures NewFileGenerator.
type Option func(*fileGenerator)

// WithLog names on w each file the generator creates (nothing by default).
func WithLog(w io.Writer) Option {
	return func(g *fileGenerator) { g.log = w }
}

// WithFileMode sets the mode of the files it creates. The default, 0644,
// lets a container's non-root user read files mounted from the host; 0600
// keeps them to their owner.
func WithFileMode(mode os.FileMode) Option {
	return func(g *fileGenerator) { g.mode = mode }
}

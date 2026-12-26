package keygen

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/cockroachdb/errors"
)

func (g *fileGenerator) path(name string) string { return filepath.Join(g.dir, name) }

func (g *fileGenerator) write(path string, data []byte) error {
	if err := os.WriteFile(path, data, g.mode); err != nil {
		return errors.WithStack(err)
	}
	_, _ = fmt.Fprintln(g.log, "created", path)
	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

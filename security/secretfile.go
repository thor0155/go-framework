package security

import (
	"os"
	"strings"

	"github.com/cockroachdb/errors"
)

// ReadSecretFile reads a secret (token, key) from a file, trimming whitespace.
// An empty file is an error, so a missing secret cannot pass as "".
func ReadSecretFile(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", errors.Wrapf(err, "read secret %q", path)
	}
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return "", errors.Newf("secret %q is empty", path)
	}
	return s, nil
}

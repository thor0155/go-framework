package otp

import (
	"encoding/hex"

	"github.com/thor0155/go-framework/security"
)

func (s *redisStore) codeKey(purpose, subject string) string {
	return s.prefix + "verify:" + purpose + ":" + subject
}

func (s *redisStore) cooldownKey(purpose, subject string) string {
	return s.prefix + "verify_cd:" + purpose + ":" + subject
}

// digest binds the code to its purpose and subject, so that a code never
// passes for another.
func digest(purpose, subject string, code Code) string {
	return hex.EncodeToString(security.SHA256(purpose, subject, code))
}

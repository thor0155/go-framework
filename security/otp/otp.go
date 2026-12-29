// Package otp holds one-time passwords of two kinds. TOTP (RFC 6238) is a
// second factor: a code an authenticator app derives from a shared secret
// and the time, nothing sent. A Store keeps codes that are sent: one mailed
// to prove that someone holds an address, to verify an email or reset a
// password, which proves the mailbox and nothing more. See README.md.
package otp

// Code is a one-time code as a person types it: digits, 6 by default.
type Code = string

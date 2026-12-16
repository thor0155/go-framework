// Package db provides MySQL (gorm), MongoDB and Redis connections as lifecycle
// components configured from YAML, and helpers to carry them in a
// context.Context, and Transaction, which retries a MySQL transaction that
// was rolled back for a deadlock or a lock wait timeout.
package db

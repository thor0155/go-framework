// Package db provides MySQL (gorm) and Redis connections as lifecycle
// components configured from YAML, helpers to carry them in a
// context.Context, and Transaction, which retries a MySQL or PostgreSQL
// transaction that was rolled back for a deadlock, a lock wait timeout or a
// serialization failure. PostgreSQL is package db/postgres and MongoDB is
// db/mongodb, so a program without them does not build their drivers.
package db

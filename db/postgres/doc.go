// Package postgres is the PostgreSQL component (gorm on pgx), apart from
// package db so that a program using only MySQL or Redis does not build the
// PostgreSQL driver.
//
// Transactions that retry are package db's: db.Transaction and db.Retryable
// know PostgreSQL's deadlocks and serialization failures too. The tests'
// container is testenv.Postgres.
package postgres

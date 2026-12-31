// Package migrator provides the migrate subcommand (a cmder.Cmder) that runs
// gormigrate migrations for MySQL or PostgreSQL. MongoDB's migrations are package
// migrator/mongomigrator's, so a program without MongoDB does not build its
// driver.
package migrator

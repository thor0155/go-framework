// Package cmder turns a binary into a set of cobra subcommands (Cmder), run
// as a lifecycle server that asks the lifecycle to shut down when the command
// finishes. Without the read-eval-print loop, an error of cobra or one a
// command reported with CmderContext.Error is the shutdown error
// (obj.ShutdownEmitter.ShutdownWithError), so Lifecycle.Run returns it and
// the process fails. Migrations (package migrator) are built on it.
package cmder

// Package obj is the application lifecycle: objects register as components
// (initialized in phase order), runners, servers (started, then closed in
// reverse order) and closeables, and Lifecycle runs them until a signal or a
// shutdown request, waiting for pending work before it exits.
package obj

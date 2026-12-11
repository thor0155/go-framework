// Package coroutine runs a handler over items grouped by phase: phases run one
// after another in ascending or descending order, and the items of a phase run
// concurrently on a worker pool. The lifecycle (package obj) uses it to start
// and stop components in order.
package coroutine

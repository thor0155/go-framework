// Package httpserver runs a gin engine as a lifecycle server: configuration
// (address, CORS, trusted proxies), route registration through
// RouterRegistry, health endpoints, Prometheus metrics of every request
// served at /metrics (see package metrics) and graceful shutdown.
package httpserver

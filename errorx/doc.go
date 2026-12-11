// Package errorx attaches a string error code to errors (CodeError), so that
// transport layers such as httpx can map a code to a status without knowing
// where the error came from.
package errorx

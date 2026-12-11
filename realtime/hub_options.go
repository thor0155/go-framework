package realtime

type sendOptions struct {
	stream   StreamID
	fallback Fallback
	exclude  []string
}

// SendOption customises hub deliveries.
type SendOption func(*sendOptions)

// WithStream delivers on the given logical stream, using fb when the target
// session does not have it.
func WithStream(id StreamID, fb Fallback) SendOption {
	return func(o *sendOptions) {
		o.stream = id
		o.fallback = fb
	}
}

// WithExclude skips the given session ids (e.g. the sender).
func WithExclude(sessionIDs ...string) SendOption {
	return func(o *sendOptions) {
		o.exclude = append(o.exclude, sessionIDs...)
	}
}

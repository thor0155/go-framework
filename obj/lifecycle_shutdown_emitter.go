package obj

import "sync"

type ShutdownEmitter struct {
	shutdownOnce sync.Once
	shutdownCh   chan string
	err          error
}

// Shutdown starts the shutdown, like a signal. Only the first request
// counts.
func (s *ShutdownEmitter) Shutdown(reason string) {
	s.ShutdownWithError(reason, nil)
}

// ShutdownWithError starts the shutdown and makes Lifecycle.Run return err
// once the shutdown completes: a command that failed ends the process with
// an error (exit code 1 where main log.Fatal-s it). Only the first request
// counts, its err included.
func (s *ShutdownEmitter) ShutdownWithError(reason string, err error) {
	s.shutdownOnce.Do(func() {
		s.err = err
		s.shutdownCh <- reason
	})
}

// Err is the error the shutdown was requested with; nil for none.
func (s *ShutdownEmitter) Err() error {
	return s.err
}

func NewShutdownEmitter() *ShutdownEmitter {
	return &ShutdownEmitter{
		shutdownCh: make(chan string, 1),
	}
}

package application

import (
	"context"
	"sync"
)

type sessionLockEntry struct {
	ch   chan struct{}
	refs int
}

// sessionLocker serializes mutating operations (SubmitAnswer, EndSession) per
// session ID within this process. Waiting stops when ctx ends, entries are
// removed when unused, and the map mutex is never held across I/O or AI calls.
type sessionLocker struct {
	mu    sync.Mutex
	locks map[string]*sessionLockEntry
}

func newSessionLocker() *sessionLocker {
	return &sessionLocker{
		locks: make(map[string]*sessionLockEntry),
	}
}

func (l *sessionLocker) acquire(ctx context.Context, sessionID string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	l.mu.Lock()
	e, ok := l.locks[sessionID]
	if !ok {
		e = &sessionLockEntry{ch: make(chan struct{}, 1)}
		l.locks[sessionID] = e
	}
	e.refs++
	l.mu.Unlock()

	select {
	case e.ch <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() {
				<-e.ch
				l.mu.Lock()
				e.refs--
				if e.refs == 0 {
					delete(l.locks, sessionID)
				}
				l.mu.Unlock()
			})
		}, nil
	case <-ctx.Done():
		l.mu.Lock()
		e.refs--
		if e.refs == 0 {
			delete(l.locks, sessionID)
		}
		l.mu.Unlock()
		return nil, ctx.Err()
	}
}

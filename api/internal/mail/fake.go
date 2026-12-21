package mail

import (
	"context"
	"sync"
)

// Fake is a Sender for tests: it keeps what it was given and answers Errs in
// order, then nil.
type Fake struct {
	mu    sync.Mutex
	Errs  []error
	tried []Outgoing
}

// Send keeps the message.
func (f *Fake) Send(_ context.Context, m Outgoing) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tried = append(f.tried, m)
	if len(f.Errs) == 0 {
		return nil
	}
	err := f.Errs[0]
	f.Errs = f.Errs[1:]
	return err
}

// Tried is every message handed to Send, one per attempt.
func (f *Fake) Tried() []Outgoing {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Outgoing(nil), f.tried...)
}

package places

import (
	"context"
	"fmt"
	"sync"
)

// Fake is a Provider in memory, for tests. It answers with what it is given
// and records what it was asked.
type Fake struct {
	mu sync.Mutex

	Suggestions []Suggestion
	Places      map[string]Place // by suggestion id
	Located     map[string]Place // by address
	Address     string           // what AddressAt answers; "" is ErrNotFound
	Err         error            // when set, every call fails with it
	Errs        map[string]error // Position fails with it for this id
	Panic       string           // Position panics for this id

	calls []string
}

func (f *Fake) call(format string, args ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf(format, args...))
	return f.Err
}

// Calls returns what was asked since the last Calls, in order.
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

func (f *Fake) Suggest(_ context.Context, text, session string) ([]Suggestion, error) {
	if err := f.call("suggest %s %s", text, session); err != nil {
		return nil, err
	}
	return f.Suggestions, nil
}

func (f *Fake) Resolve(_ context.Context, id, session string) (Place, error) {
	if err := f.call("resolve %s %s", id, session); err != nil {
		return Place{}, err
	}
	p, ok := f.Places[id]
	if !ok {
		return Place{}, ErrNotFound
	}
	return p, nil
}

// Position answers from Places, as Resolve does.
func (f *Fake) Position(_ context.Context, id string) (Place, error) {
	if err := f.call("position %s", id); err != nil {
		return Place{}, err
	}
	if f.Panic != "" && f.Panic == id {
		panic("places.Fake: told to")
	}
	if err := f.Errs[id]; err != nil {
		return Place{}, err
	}
	p, ok := f.Places[id]
	if !ok {
		return Place{}, ErrNotFound
	}
	return Place{ID: p.ID, Lat: p.Lat, Lng: p.Lng}, nil
}

func (f *Fake) AddressAt(_ context.Context, lat, lng float64) (string, error) {
	if err := f.call("address-at %g %g", lat, lng); err != nil {
		return "", err
	}
	if f.Address == "" {
		return "", ErrNotFound
	}
	return f.Address, nil
}

func (f *Fake) Locate(_ context.Context, address string) (Place, error) {
	if err := f.call("locate %s", address); err != nil {
		return Place{}, err
	}
	p, ok := f.Located[address]
	if !ok {
		return Place{}, ErrNotFound
	}
	return p, nil
}

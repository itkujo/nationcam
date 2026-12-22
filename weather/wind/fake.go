package wind

import "time"

// NewFake is a feed that holds these pictures and gets no others, for tests.
func NewFake(now func() time.Time, pictures ...*Picture) *Feed {
	f := New("fake", now)
	f.states = nil
	for _, p := range pictures {
		f.states = append(f.states, &state{source: p.Source, held: p})
	}
	return f
}

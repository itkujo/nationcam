// Package places looks up postal addresses (DAN-635): suggestions for one
// being typed, the coordinates of one, and the address at coordinates.
// Provider is the seam; google.go is the only file that knows Google.
package places

import (
	"context"
	"errors"
)

// ErrNotFound means the service answered and has nothing for what was asked:
// an unknown suggestion, or no address there. Every other error means the
// service did not give a usable answer.
var ErrNotFound = errors.New("places: nothing found")

// Suggestion is one address offered for what was typed.
type Suggestion struct {
	ID   string // give it to Resolve
	Text string // what a person sees
}

// Place is an address and where it is.
type Place struct {
	Address  string
	Lat, Lng float64
}

// Provider looks addresses up. A session is an opaque id the caller makes for
// one search: the same one for every Suggest while someone types and for the
// Resolve of what they picked. The service bills such a search as one.
type Provider interface {
	// Suggest returns up to a handful of addresses for the text; none is not
	// an error.
	Suggest(ctx context.Context, text, session string) ([]Suggestion, error)
	// Resolve returns the place of a suggestion.
	Resolve(ctx context.Context, id, session string) (Place, error)
	// AddressAt returns the address at coordinates.
	AddressAt(ctx context.Context, lat, lng float64) (string, error)
	// Locate returns where an address is. An address it can only half match,
	// or that names nothing smaller than a state, is ErrNotFound: a wrong
	// position is worse than none.
	Locate(ctx context.Context, address string) (Place, error)
}

package apiv1

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgtype"

	mw "github.com/brandon-relentnet/nationcam/api/internal/middleware"
	"github.com/brandon-relentnet/nationcam/api/internal/places"
)

// Address lookup (DAN-635): suggestions while an address is typed, the
// position of one, the address at a position, and the rule that a location
// saved with an address and no coordinates gets them looked up. The service
// behind it (places.Provider) is paid per call, so each caller has an
// allowance of its own on top of the ordinary rate limit.
const (
	// AddressLookupsPerMinute and AddressLookupsPerDay are what one
	// credential may look up, the automatic lookup on a save included. One
	// address typed out is around eight.
	AddressLookupsPerMinute = 60
	AddressLookupsPerDay    = 1000

	// fillTimeout bounds how long a save waits for its coordinates.
	fillTimeout = 4 * time.Second
)

// addressRule is fillCoordinates in the words of the operations that follow it.
const addressRule = "An `address` given for a location that has no coordinates, with none given, is looked up and the coordinates filled in when it is found; " +
	"coordinates given or already stored always stand, and a failed lookup never fails the save. "

type AddressSuggestion struct {
	ID   string `json:"id" doc:"Give this to resolve-address"`
	Text string `json:"text" doc:"The address as a person reads it" example:"125 Main St, Grand Isle, LA, USA"`
}

type AddressPlace struct {
	Address     string      `json:"address" doc:"The full address"`
	Coordinates Coordinates `json:"coordinates"`
}

type AddressAt struct {
	Address string `json:"address" doc:"The nearest full address"`
}

type suggestAddressesInput struct {
	Body struct {
		Text         string `json:"text" minLength:"1" maxLength:"200" doc:"What has been typed so far. Two letters rarely say anything useful; three or more do"`
		SessionToken string `json:"session_token" pattern:"^[A-Za-z0-9_-]{1,36}$" patternDescription:"1 to 36 letters, digits, - or _" doc:"An id you make for this one search, such as a UUID v4. Send the same one with every suggestion call of the search and with the resolve-address that ends it, then make a new one" example:"3f2b8c1e-8c1d-4f7a-9a55-0d6b1f0c2e77"`
	}
}

type suggestAddressesOutput struct {
	Body struct {
		Data []AddressSuggestion `json:"data" doc:"Best match first; empty when nothing matches"`
	}
}

type resolveAddressInput struct {
	Body struct {
		ID           string `json:"id" pattern:"^[A-Za-z0-9_-]{1,1000}$" patternDescription:"an id from suggest-addresses" doc:"The id of a suggestion"`
		SessionToken string `json:"session_token" pattern:"^[A-Za-z0-9_-]{1,36}$" patternDescription:"1 to 36 letters, digits, - or _" doc:"The session token its suggestions were asked for with"`
	}
}

type resolveAddressOutput struct{ Body AddressPlace }

type addressAtInput struct {
	Body struct {
		Coordinates Coordinates `json:"coordinates" doc:"The position to find the address of"`
	}
}

type addressAtOutput struct{ Body AddressAt }

func registerAddresses(api huma.API, d Deps) {
	op := func(id, path, summary, description string) huma.Operation {
		return huma.Operation{
			OperationID: id, Method: http.MethodPost, Path: path, Summary: summary,
			Description: description + " Nothing is stored. Address lookups have an allowance of their own, 60 a minute and 1000 a day for each credential (429 past it). " +
				"503 when this server has no address lookup set up, 502 when the lookup service gives no answer; locations can be saved without it either way.",
			Tags: []string{"Locations"}, Security: requires(scopeWriteLocations),
		}
	}

	huma.Register(api, op("suggest-addresses", "/addresses/suggest", "Suggest addresses for what is being typed",
		"Up to five addresses that match the text, United States first. Call it as someone types, after a short pause, then `resolve-address` with the one they pick. "+
			"Show the words \"Google Maps\" beside suggestions you put on a screen: the service requires it."),
		func(ctx context.Context, in *suggestAddressesInput) (*suggestAddressesOutput, error) {
			out := &suggestAddressesOutput{}
			out.Body.Data = []AddressSuggestion{}
			text := strings.TrimSpace(in.Body.Text)
			if text == "" {
				return nil, invalid(ctx, "body.text", "must not be blank")
			}
			if err := d.lookupReady(ctx); err != nil {
				return nil, err
			}
			found, err := d.Places.Suggest(ctx, text, in.Body.SessionToken)
			if err != nil {
				return nil, lookupFailed(ctx, err, "no such address")
			}
			for _, s := range found {
				out.Body.Data = append(out.Body.Data, AddressSuggestion{ID: s.ID, Text: s.Text})
			}
			return out, nil
		})

	huma.Register(api, op("resolve-address", "/addresses/resolve", "Get the full address and position of a suggestion",
		"Turns the id of a suggestion into its full address and coordinates, and ends that search's session. 404 for an id that is not a suggestion's."),
		func(ctx context.Context, in *resolveAddressInput) (*resolveAddressOutput, error) {
			if err := d.lookupReady(ctx); err != nil {
				return nil, err
			}
			p, err := d.Places.Resolve(ctx, in.Body.ID, in.Body.SessionToken)
			if err != nil {
				return nil, lookupFailed(ctx, err, "no such suggestion")
			}
			return &resolveAddressOutput{Body: AddressPlace{Address: p.Address, Coordinates: Coordinates{Lat: p.Lat, Lng: p.Lng}}}, nil
		})

	huma.Register(api, op("find-address-at", "/addresses/reverse", "Find the address at coordinates",
		"The nearest full address to a position. 404 where there is none, such as open water."),
		func(ctx context.Context, in *addressAtInput) (*addressAtOutput, error) {
			if err := d.lookupReady(ctx); err != nil {
				return nil, err
			}
			address, err := d.Places.AddressAt(ctx, in.Body.Coordinates.Lat, in.Body.Coordinates.Lng)
			if err != nil {
				return nil, lookupFailed(ctx, err, "no address at these coordinates")
			}
			return &addressAtOutput{Body: AddressAt{Address: address}}, nil
		})
}

// lookupReady is nil when this caller may make one address lookup now, and
// counts it.
func (d Deps) lookupReady(ctx context.Context) error {
	if d.Places == nil {
		return fail(ctx, http.StatusServiceUnavailable, "address lookup is not set up on this server")
	}
	if over := d.lookupsSpent(ctx); over != "" {
		return fail(ctx, http.StatusTooManyRequests, over)
	}
	return nil
}

// lookupsSpent counts one lookup by this caller and says why it may not be
// made, "" when it may. Like the ordinary limit it lets a call through when
// the counter cannot be reached.
func (d Deps) lookupsSpent(ctx context.Context) string {
	if d.RateLimits.Hit == nil {
		return ""
	}
	now := time.Now()
	if d.RateLimits.Now != nil {
		now = d.RateLimits.Now()
	}
	who, _ := d.RateLimits.limitFor(caller(ctx))
	for _, w := range []struct {
		name   string
		window time.Duration
		limit  int64
		over   string
	}{
		{"minute", time.Minute, AddressLookupsPerMinute, "too many address lookups; try again in a minute"},
		{"day", 24 * time.Hour, AddressLookupsPerDay, "this credential has used its address lookups for today; type the address and coordinates in instead"},
	} {
		n, err := d.RateLimits.Hit(ctx, "v1:addresses:"+w.name+":"+who, w.window, now)
		if err != nil {
			slog.Warn("address lookup limit: counter unavailable, letting the lookup through", "error", err)
			return ""
		}
		if n > w.limit {
			return w.over
		}
	}
	return ""
}

// lookupFailed is the answer to a failed lookup. The cause is logged, never
// sent; the provider's errors carry no key and nothing that was typed.
func lookupFailed(ctx context.Context, err error, notFound string) error {
	if errors.Is(err, places.ErrNotFound) {
		return fail(ctx, http.StatusNotFound, notFound)
	}
	slog.Warn("address lookup failed", "request_id", mw.RequestIDFrom(ctx), "error", err)
	return fail(ctx, http.StatusBadGateway, "the address lookup service did not answer; try again, or type the address and coordinates in")
}

// fillCoordinates is the one rule by which the API gives a location
// coordinates by itself. Every write of a location, an account's and staff's,
// calls it with what it is about to store, only when the request carried an
// address and no coordinates:
//
//   - coordinates that are there, given now or stored before, always stand;
//   - an address alone is looked up, and its position stored if it is found;
//   - whatever goes wrong with the lookup (not set up, over the allowance,
//     slow, failing, no such address), the location is saved without
//     coordinates. A lookup never fails a save.
func (d Deps) fillCoordinates(ctx context.Context, address string, lat, lng *pgtype.Float8) {
	if d.Places == nil || address == "" || lat.Valid || lng.Valid || d.lookupsSpent(ctx) != "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, fillTimeout)
	defer cancel()
	p, err := d.Places.Locate(ctx, address)
	if err != nil {
		if !errors.Is(err, places.ErrNotFound) {
			slog.Warn("address lookup failed: the location is saved without coordinates", "request_id", mw.RequestIDFrom(ctx), "error", err)
		}
		return
	}
	*lat, *lng = pgFloat(&p.Lat), pgFloat(&p.Lng)
}

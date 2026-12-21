package apiv1

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/brandon-relentnet/nationcam/api/internal/places"
)

const testSession = "3f2b8c1e-8c1d-4f7a-9a55-0d6b1f0c2e77"

var pier = places.Place{ID: "ChIJ_pier-1", Address: "1 Pier Rd, Grand Isle, LA 70358, USA", Lat: 29.26, Lng: -89.95}

func fakePlaces() *places.Fake {
	return &places.Fake{
		Suggestions: []places.Suggestion{{ID: "ChIJ_pier-1", Text: "1 Pier Rd, Grand Isle, LA, USA"}},
		Places:      map[string]places.Place{"ChIJ_pier-1": pier},
		Located:     map[string]places.Place{"1 Pier Rd, Grand Isle, LA": pier},
		Address:     pier.Address,
	}
}

var addressCalls = map[string]map[string]any{
	"/v1/addresses/suggest": {"text": " 1 pier ", "session_token": testSession},
	"/v1/addresses/resolve": {"id": "ChIJ_pier-1", "session_token": testSession},
	"/v1/addresses/reverse": {"coordinates": map[string]any{"lat": 29.26, "lng": -89.95}},
}

func TestAddressLookup(t *testing.T) {
	store := newFakeStore()
	seedCameras(store)
	f := fakePlaces()
	const siteKey = "site-key-site-key-site-key-site-key"
	h := routerFor(t, Deps{Store: store, Places: f, SiteKey: siteKey})

	rec := call(t, h, "POST", "/v1/addresses/suggest", as("alice"), addressCalls["/v1/addresses/suggest"])
	want(t, rec, 200, "suggest")
	got := decode[struct{ Data []AddressSuggestion }](t, rec.Body.Bytes())
	if len(got.Data) != 1 || got.Data[0] != (AddressSuggestion{ID: "ChIJ_pier-1", Text: "1 Pier Rd, Grand Isle, LA, USA"}) {
		t.Errorf("suggestions = %+v", got)
	}
	rec = call(t, h, "POST", "/v1/addresses/resolve", as("alice"), addressCalls["/v1/addresses/resolve"])
	want(t, rec, 200, "resolve")
	if p := decode[AddressPlace](t, rec.Body.Bytes()); p != (AddressPlace{Address: pier.Address, Coordinates: Coordinates{Lat: 29.26, Lng: -89.95}, PlaceID: "ChIJ_pier-1"}) {
		t.Errorf("place = %+v", p)
	}
	rec = call(t, h, "POST", "/v1/addresses/reverse", as("alice"), addressCalls["/v1/addresses/reverse"])
	want(t, rec, 200, "reverse")
	if a := decode[AddressAt](t, rec.Body.Bytes()); a.Address != pier.Address {
		t.Errorf("address = %+v", a)
	}
	// The text is trimmed and the session token passed on as given.
	if calls := strings.Join(f.Calls(), "; "); calls != "suggest 1 pier "+testSession+"; resolve ChIJ_pier-1 "+testSession+"; address-at 29.26 -89.95" {
		t.Errorf("asked: %s", calls)
	}

	// Nothing matching is an empty list, not null.
	f.Suggestions = nil
	if rec := call(t, h, "POST", "/v1/addresses/suggest", as("alice"), addressCalls["/v1/addresses/suggest"]); !strings.Contains(rec.Body.String(), `"data":[]`) {
		t.Errorf("no match = %s", rec.Body.String())
	}
	// Nothing found is 404.
	f.Address = ""
	want(t, call(t, h, "POST", "/v1/addresses/reverse", as("alice"), addressCalls["/v1/addresses/reverse"]), 404, "nowhere")
	want(t, call(t, h, "POST", "/v1/addresses/resolve", as("alice"), map[string]any{"id": "other", "session_token": testSession}), 404, "unknown id")

	// Who may ask: a token with write:locations, not one without; not the
	// website; nobody without a credential.
	ok, no := mustCreate(t, h, "write:locations").Token, mustCreate(t, h, "read:locations").Token
	f.Calls()
	for path, body := range addressCalls {
		for who, tc := range map[string]struct {
			headers map[string]string
			status  int
		}{
			"no credential":        {nil, 401},
			"token, read only":     {bearer(no), 403},
			"the website":          {bearer("nc_site_" + siteKey), 403},
			"token, may write":     {bearer(ok), 0},
			"staff":                {staff(), 0},
			"a bad session/id/pos": {as("alice"), 422},
		} {
			b := body
			if tc.status == 422 {
				b = map[string]any{"text": "x", "id": "../x", "session_token": "a b", "coordinates": map[string]any{"lat": 91, "lng": 0}}
			}
			rec := call(t, h, "POST", path, tc.headers, b)
			asked := len(f.Calls())
			if tc.status != 0 && (rec.Code != tc.status || asked != 0) {
				t.Errorf("%s, %s: %d (asked %d), want %d", path, who, rec.Code, asked, tc.status)
			}
			if tc.status == 0 && ((rec.Code != 200 && rec.Code != 404) || asked != 1) {
				t.Errorf("%s, %s: %d (asked %d)", path, who, rec.Code, asked)
			}
		}
	}
}

func TestAddressLookupFailing(t *testing.T) {
	store := newFakeStore()
	off := routerFor(t, Deps{Store: store})
	f := fakePlaces()
	f.Err = errors.New("google: HTTP 403 REQUEST_DENIED secret-detail")
	down := routerFor(t, Deps{Store: store, Places: f})
	for path, body := range addressCalls {
		rec := call(t, off, "POST", path, as("alice"), body)
		if e := decodeError(t, rec); rec.Code != 503 || e.Code != "unavailable" {
			t.Errorf("%s not set up: %d %+v", path, rec.Code, e)
		}
		rec = call(t, down, "POST", path, as("alice"), body)
		if e := decodeError(t, rec); rec.Code != 502 || e.Code != "upstream_failed" {
			t.Errorf("%s failing: %d %+v", path, rec.Code, e)
		}
		if s := strings.ToLower(rec.Body.String()); strings.Contains(s, "google") || strings.Contains(s, "secret") || strings.Contains(s, "denied") {
			t.Errorf("%s: the cause reached the answer: %s", path, s)
		}
	}
}

func TestAddressLookupAllowance(t *testing.T) {
	store := newFakeStore()
	seedCameras(store)
	f := fakePlaces()
	counter := &memCounter{n: map[string]int64{}}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	h := routerFor(t, Deps{Store: store, Places: f, RateLimits: RateLimits{
		SessionPerMinute: 100000, Hit: counter.hit, Now: func() time.Time { return now },
	}})
	suggest := func(who string) int {
		return call(t, h, "POST", "/v1/addresses/suggest", as(who), addressCalls["/v1/addresses/suggest"]).Code
	}
	for i := range AddressLookupsPerMinute {
		if s := suggest("alice"); s != 200 {
			t.Fatalf("lookup %d: %d", i, s)
		}
	}
	if s := suggest("alice"); s != 429 {
		t.Errorf("past the minute: %d, want 429", s)
	}
	if s := suggest("bob"); s != 200 {
		t.Errorf("another person: %d, want 200", s)
	}
	// A save past the allowance asks for nothing and still saves.
	f.Calls()
	rec := call(t, h, "POST", "/v1/accounts/1/locations", as("alice"), map[string]any{"name": "Pier", "state_id": 5, "address": "1 Pier Rd, Grand Isle, LA"})
	if l := decode[Location](t, rec.Body.Bytes()); rec.Code != 201 || l.Coordinates != nil || len(f.Calls()) != 0 {
		t.Errorf("a save past the allowance: %d %+v", rec.Code, l)
	}
	// The day's allowance, over many minutes.
	last := 0
	for i := 0; i < AddressLookupsPerDay+100 && last != 429; i++ {
		if i%50 == 0 {
			now = now.Add(time.Minute)
		}
		last = suggest("alice")
	}
	if last != 429 {
		t.Error("the day's allowance never ran out")
	}
	now = now.Add(24 * time.Hour)
	if s := suggest("alice"); s != 200 {
		t.Errorf("the next day: %d", s)
	}
	counter.fail = true
	if s := suggest("alice"); s != 200 {
		t.Errorf("the counter down: %d, want it let through", s)
	}
}

// The fill rule, through every operation that writes a location.
func TestLocationCoordinatesFromAddress(t *testing.T) {
	const address = "1 Pier Rd, Grand Isle, LA"
	mine := map[string]any{"lat": 30.5, "lng": -90.5}
	found := &Coordinates{Lat: pier.Lat, Lng: pier.Lng}
	given := &Coordinates{Lat: 30.5, Lng: -90.5}
	type surface struct {
		create, edit string
		as           map[string]string
	}
	for name, s := range map[string]surface{
		"account": {"/v1/accounts/1/locations", "/v1/locations/", as("alice")},
		"staff":   {"/v1/staff/locations", "/v1/staff/locations/", staff()},
	} {
		t.Run(name, func(t *testing.T) {
			store := newFakeStore()
			seedCameras(store)
			f := fakePlaces()
			h := routerFor(t, Deps{Store: store, Places: f})
			type row struct {
				ID          int32        `json:"id"`
				Address     string       `json:"address"`
				Coordinates *Coordinates `json:"coordinates"`
			}
			check := func(what string, method, path string, body map[string]any, at *Coordinates, asked int) row {
				t.Helper()
				rec := call(t, h, method, path, s.as, body)
				if rec.Code != 200 && rec.Code != 201 {
					t.Fatalf("%s: %d %s", what, rec.Code, rec.Body.String())
				}
				r := decode[row](t, rec.Body.Bytes())
				if (r.Coordinates == nil) != (at == nil) || (at != nil && *r.Coordinates != *at) {
					t.Errorf("%s: coordinates = %+v, want %+v", what, r.Coordinates, at)
				}
				if n := len(f.Calls()); n != asked {
					t.Errorf("%s: %d lookups, want %d", what, n, asked)
				}
				return r
			}
			add := func(what string, extra map[string]any, at *Coordinates, asked int) row {
				t.Helper()
				body := map[string]any{"name": what, "state_id": 5}
				for k, v := range extra {
					body[k] = v
				}
				return check(what, "POST", s.create, body, at, asked)
			}
			edit := func(what string, id int32, body map[string]any, at *Coordinates, asked int) {
				t.Helper()
				check(what, "PATCH", s.edit+strconv.Itoa(int(id)), body, at, asked)
			}

			if r := add("address only", map[string]any{"address": address}, found, 1); r.Address != address {
				t.Errorf("the address was rewritten: %q", r.Address)
			}
			add("both given", map[string]any{"address": address, "coordinates": mine}, given, 0)
			add("neither", nil, nil, 0)
			add("blank address", map[string]any{"address": "  "}, nil, 0)
			none := add("not an address", map[string]any{"address": "nowhere at all"}, nil, 1)

			edit("an edit without the address", none.ID, map[string]any{"description": "x"}, nil, 0)
			f.Err = errors.New("down")
			edit("the lookup failing", none.ID, map[string]any{"address": address}, nil, 1)
			f.Err = nil
			edit("a new address, coordinates given", none.ID, map[string]any{"address": address, "coordinates": mine}, given, 0)
			edit("a new address, coordinates stored", none.ID, map[string]any{"address": address + " "}, given, 0)
			edit("clearing them is honoured", none.ID, map[string]any{"address": address, "coordinates": nil}, nil, 0)
			// What a form with blank coordinates sends.
			edit("null, none stored", none.ID, map[string]any{"address": address, "coordinates": nil}, found, 1)
		})
	}

	// Not set up: saved as typed.
	store := newFakeStore()
	seedCameras(store)
	h := routerFor(t, Deps{Store: store})
	rec := call(t, h, "POST", "/v1/accounts/1/locations", as("alice"), map[string]any{"name": "Pier", "state_id": 5, "address": address})
	if l := decode[Location](t, rec.Body.Bytes()); rec.Code != 201 || l.Coordinates != nil || l.Address != address {
		t.Errorf("without a lookup service: %d %+v", rec.Code, l)
	}
}

func TestAddressOperationsInTheSpec(t *testing.T) {
	var api huma.API
	routerFor(t, Deps{Store: newFakeStore()}, &api)
	for path, id := range map[string]string{
		"/addresses/suggest": "suggest-addresses", "/addresses/resolve": "resolve-address", "/addresses/reverse": "find-address-at",
	} {
		item := api.OpenAPI().Paths[path]
		if item == nil || item.Post == nil || item.Post.OperationID != id || item.Post.Tags[0] != "Locations" || item.Post.Extensions["x-session-only"] == true ||
			len(item.Post.Security) == 0 || strings.Join(item.Post.Security[0][securityScheme], ",") != scopeWriteLocations {
			t.Errorf("%s in the spec = %+v", path, item)
		}
	}
}

package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
	"github.com/brandon-relentnet/nationcam/api/internal/places"
)

// ── The google_* columns in the fake store ───────────────────────────

func (f *fakeStore) setGoogle(id int32, place pgtype.Text, at pgtype.Timestamptz) {
	if !place.Valid {
		return
	}
	if f.google == nil {
		f.google = map[int32]db.ListGoogleCoordinatesV1Row{}
	}
	f.google[id] = db.ListGoogleCoordinatesV1Row{SublocationID: id, GooglePlaceID: place.String, GoogleFetchedAt: at.Time}
}

// trackGoogle is what the update statement and the trg_sublocations_google
// trigger do together; sql/google_places_test.go holds the real ones to it.
func (f *fakeStore) trackGoogle(was db.ListLocationsV1Row, lat, lng pgtype.Float8, place pgtype.Text, at pgtype.Timestamptz) {
	if !at.Valid && (lat != was.Lat || lng != was.Lng) {
		delete(f.google, was.SublocationID)
	}
	f.setGoogle(was.SublocationID, place, at)
}

func (f *fakeStore) ListGoogleCoordinatesV1(_ context.Context, arg db.ListGoogleCoordinatesV1Params) ([]db.ListGoogleCoordinatesV1Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rows := []db.ListGoogleCoordinatesV1Row{}
	for id, g := range f.google {
		l := f.loc(id)
		if id > arg.AfterID && (arg.Everything || g.GoogleFetchedAt.Before(arg.Overdue) || g.GoogleRefreshError == "gone") {
			g.Name, g.AccountID, g.Lat, g.Lng = l.Name, l.AccountID, l.Lat, l.Lng
			rows = append(rows, g)
		}
	}
	slices.SortFunc(rows, func(a, b db.ListGoogleCoordinatesV1Row) int { return int(a.SublocationID - b.SublocationID) })
	return rows[:min(len(rows), int(arg.RowLimit))], nil
}

// ── Tests ────────────────────────────────────────────────────────────

var googleNow = time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)

// Where a location's coordinates came from, through every operation that
// writes one.
func TestCoordinatesFromGoogle(t *testing.T) {
	const address = "1 Pier Rd, Grand Isle, LA"
	mine := map[string]any{"lat": 30.5, "lng": -90.5}
	for name, s := range map[string]struct {
		create, edit string
		as           func(t *testing.T, h http.Handler) map[string]string
	}{
		"account": {"/v1/accounts/1/locations", "/v1/locations/", func(*testing.T, http.Handler) map[string]string { return as("alice") }},
		"token": {"/v1/accounts/1/locations", "/v1/locations/", func(t *testing.T, h http.Handler) map[string]string {
			return bearer(mustCreate(t, h, "read:locations", "write:locations").Token)
		}},
		"staff": {"/v1/staff/locations", "/v1/staff/locations/", func(*testing.T, http.Handler) map[string]string { return staff() }},
	} {
		t.Run(name, func(t *testing.T) {
			store := newFakeStore()
			seedCameras(store)
			f := fakePlaces()
			f.Places["ChIJ_old"] = places.Place{ID: "ChIJ_new", Lat: 1, Lng: 2} // Google has replaced this id
			h := routerFor(t, Deps{Store: store, Places: f, Now: func() time.Time { return googleNow }})
			who := s.as(t, h)
			do := func(what, method, path string, body map[string]any, status int) int32 {
				t.Helper()
				rec := call(t, h, method, path, who, body)
				if rec.Code != status {
					t.Fatalf("%s: %d %s, want %d", what, rec.Code, rec.Body.String(), status)
				}
				if status < 300 && strings.Contains(rec.Body.String(), "ChIJ") {
					t.Errorf("%s: the place ID is in the answer: %s", what, rec.Body.String())
				}
				var r struct{ ID int32 }
				_ = json.Unmarshal(rec.Body.Bytes(), &r)
				return r.ID
			}
			add := func(what string, extra map[string]any) int32 {
				t.Helper()
				body := map[string]any{"name": what, "state_id": 5}
				for k, v := range extra {
					body[k] = v
				}
				return do(what, "POST", s.create, body, 201)
			}
			edit := func(what string, id int32, body map[string]any, status int) {
				t.Helper()
				do(what, "PATCH", s.edit+strconv.Itoa(int(id)), body, status)
			}
			is := func(what string, id int32, lat float64, place string) {
				t.Helper()
				l, g := store.loc(id), store.google[id]
				if l.Lat.Float64 != lat || l.Lat.Valid != (lat != 0) || g.GooglePlaceID != place || (place != "" && !g.GoogleFetchedAt.Equal(googleNow)) {
					t.Errorf("%s: lat %+v, google %+v; want %g from %q", what, l.Lat, g, lat, place)
				}
			}

			filled := add("filled in", map[string]any{"address": address})
			is("filled in from the address", filled, pier.Lat, "ChIJ_pier-1")
			picked := add("picked", map[string]any{"address": address, "place_id": "ChIJ_pier-1"})
			is("picked", picked, pier.Lat, "ChIJ_pier-1")
			typed := add("typed", map[string]any{"address": address, "coordinates": mine})
			is("typed", typed, 30.5, "")

			// A place ID is never attached to coordinates it came with.
			do("both on a create", "POST", s.create, map[string]any{"name": "x", "state_id": 5, "coordinates": mine, "place_id": "ChIJ_pier-1"}, 422)
			edit("both on an edit", typed, map[string]any{"coordinates": mine, "place_id": "ChIJ_pier-1"}, 422)
			edit("clearing and a place", typed, map[string]any{"coordinates": nil, "place_id": "ChIJ_pier-1"}, 422)
			is("refused, so unchanged", typed, 30.5, "")
			edit("an id nobody knows", typed, map[string]any{"place_id": "ChIJ_nowhere"}, 422)
			edit("not an id", typed, map[string]any{"place_id": "../x"}, 422)
			f.Err = errors.New("down")
			edit("the lookup down", typed, map[string]any{"place_id": "ChIJ_pier-1", "name": "Renamed"}, 502)
			f.Err = nil
			if store.loc(typed).Name != "typed" {
				t.Error("a refused edit saved something")
			}
			is("still unchanged", typed, 30.5, "")

			// A place asked for by name replaces what is stored; the id kept
			// is the one Google answers with.
			edit("a place", typed, map[string]any{"place_id": "ChIJ_old"}, 200)
			is("a place", typed, 1, "ChIJ_new")

			// What keeps the source, and what drops it.
			edit("another field", picked, map[string]any{"description": "x"}, 200)
			edit("a new address", picked, map[string]any{"address": "2 Other St"}, 200)
			edit("the same coordinates sent back", picked, map[string]any{"coordinates": map[string]any{"lat": pier.Lat, "lng": pier.Lng}}, 200)
			is("kept", picked, pier.Lat, "ChIJ_pier-1")
			edit("changed by hand", picked, map[string]any{"coordinates": mine}, 200)
			is("changed by hand", picked, 30.5, "")
			edit("cleared", filled, map[string]any{"coordinates": nil}, 200)
			is("cleared", filled, 0, "")
			edit("null, none stored", filled, map[string]any{"address": address, "coordinates": nil}, 200)
			is("filled in again", filled, pier.Lat, "ChIJ_pier-1")

			// Coordinates that could not be kept current are not stored.
			f.Located["no id"] = places.Place{Lat: 3, Lng: 4}
			is("an answer with no place ID", add("no id", map[string]any{"address": "no id"}), 0, "")
		})
	}

	store := newFakeStore()
	seedCameras(store)
	h := routerFor(t, Deps{Store: store})
	n := len(store.locs)
	rec := call(t, h, "POST", "/v1/accounts/1/locations", as("alice"), map[string]any{"name": "x", "state_id": 5, "place_id": "ChIJ_pier-1"})
	if rec.Code != 503 || len(store.locs) != n {
		t.Errorf("a place with no lookup service: %d", rec.Code)
	}
}

func TestListGoogleCoordinates(t *testing.T) {
	store := newFakeStore()
	seedCameras(store)
	f := fakePlaces()
	now := googleNow
	h := routerFor(t, Deps{Store: store, Places: f, Now: func() time.Time { return now }})
	add := func(name string) int32 {
		rec := call(t, h, "POST", "/v1/accounts/1/locations", as("alice"), map[string]any{"name": name, "state_id": 5, "place_id": "ChIJ_pier-1"})
		want(t, rec, 201, name)
		return decode[Location](t, rec.Body.Bytes()).ID
	}
	old, gone, fresh := add("Old"), add("Gone"), add("Fresh")
	typed := call(t, h, "POST", "/v1/accounts/1/locations", as("alice"), map[string]any{"name": "Typed", "state_id": 5, "coordinates": map[string]any{"lat": 1, "lng": 2}})
	want(t, typed, 201, "typed")
	set := func(id int32, age time.Duration, problem string) {
		g := store.google[id]
		g.GoogleFetchedAt, g.GoogleRefreshError = now.Add(-age), problem
		if problem != "" {
			g.GoogleTriedAt = pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true}
		}
		store.google[id] = g
	}
	const day = 24 * time.Hour
	set(old, 31*day, "failed")
	set(gone, 26*day, "gone")
	set(fresh, 30*day, "failed") // failing, but not over the 30 days yet

	list := func(q string) (out struct {
		Refreshing bool
		Data       []GoogleCoordinates
		NextCursor string `json:"next_cursor"`
	}) {
		rec := call(t, h, "GET", "/v1/staff/google-coordinates"+q, staff(), nil)
		want(t, rec, 200, "list"+q)
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	got := list("")
	if !got.Refreshing || len(got.Data) != 2 || got.Data[0].LocationID != old || got.Data[1].LocationID != gone {
		t.Fatalf("list = %+v", got)
	}
	if g := got.Data[0]; !g.Overdue || g.AgeDays != 31 || g.Problem != "failed" || g.PlaceID != "ChIJ_pier-1" || g.Name != "Old" || *g.AccountID != 1 ||
		g.Coordinates != (Coordinates{Lat: pier.Lat, Lng: pier.Lng}) || g.LastTriedAt == nil || !g.FetchedAt.Equal(now.Add(-31*day)) {
		t.Errorf("overdue = %+v", g)
	}
	if g := got.Data[1]; g.Overdue || g.AgeDays != 26 || g.Problem != "gone" {
		t.Errorf("gone = %+v", g)
	}
	if got := list("?all=true"); len(got.Data) != 3 {
		t.Errorf("all = %+v", got)
	}
	page := list("?all=true&limit=2")
	if next := list("?all=true&limit=2&cursor=" + page.NextCursor); len(page.Data) != 2 || len(next.Data) != 1 || next.Data[0].LocationID != fresh || next.NextCursor != "" {
		t.Errorf("pages = %+v, %+v", page, next)
	}
	want(t, call(t, h, "GET", "/v1/staff/google-coordinates", as("alice"), nil), 403, "a member")
}

// The place ID is staff's: no other shape has a field for it, but for
// resolve-address, whose caller needs it to save the place they just chose.
func TestPlaceIDInTheSpec(t *testing.T) {
	var api huma.API
	routerFor(t, Deps{Store: newFakeStore()}, &api)
	holders := []string{}
	for name, s := range api.OpenAPI().Components.Schemas.Map() {
		if s.Properties["place_id"] != nil {
			holders = append(holders, name)
		}
	}
	slices.Sort(holders)
	wantHolders := []string{"AddressPlace", "CreateLocationInputBody", "CreateStaffLocationInputBody", "GoogleCoordinates", "UpdateLocationInputBody", "UpdateStaffLocationInputBody"}
	if !slices.Equal(holders, wantHolders) {
		t.Errorf("schemas with a place_id = %v", holders)
	}
	op := api.OpenAPI().Paths["/staff/google-coordinates"].Get
	if op == nil || op.OperationID != "list-google-coordinates" {
		t.Errorf("list-google-coordinates in the spec = %+v", op)
	}
}

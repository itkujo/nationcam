package sql

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
)

// TestGooglePlaces runs what DAN-636 leaves to the database against a real
// one: the place ID goes when the coordinates change by any hand, a refresh
// moves updated_at only when it moved the location, what is due, and what
// staff are shown.
//
// Set TEST_DATABASE_URL to run it. Everything runs in one transaction that is
// rolled back; updated_at is now(), which stands still in one, so the test
// sets it back by hand (with the triggers off) and looks whether it moved.
func TestGooglePlaces(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(Schema)
	exec(Schema) // it runs at every start
	q := db.New(tx)

	var state int32
	if err := tx.QueryRow(ctx, `INSERT INTO states (name) VALUES ('Google Test State') RETURNING state_id`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	fetched := time.Date(2027, 1, 1, 0, 0, 0, 123456000, time.UTC)
	f8 := func(v float64) pgtype.Float8 { return pgtype.Float8{Float64: v, Valid: true} }
	txt := func(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }
	ts := func(at time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: at, Valid: true} }
	reset := func(id int32) {
		t.Helper()
		exec(`ALTER TABLE sublocations DISABLE TRIGGER USER`)
		exec(`UPDATE sublocations SET updated_at = $2 WHERE sublocation_id = $1`, id, old)
		exec(`ALTER TABLE sublocations ENABLE TRIGGER USER`)
	}
	type row struct {
		lat            pgtype.Float8
		place, problem pgtype.Text
		at, tried      pgtype.Timestamptz
		moved          bool
	}
	get := func(id int32) (r row) {
		t.Helper()
		if err := tx.QueryRow(ctx, `SELECT lat, google_place_id, google_refresh_error, google_fetched_at, google_tried_at, updated_at <> $2
			FROM sublocations WHERE sublocation_id = $1`, id, old).Scan(&r.lat, &r.place, &r.problem, &r.at, &r.tried, &r.moved); err != nil {
			t.Fatal(err)
		}
		return r
	}
	add := func(name, place string) int32 {
		t.Helper()
		id, err := q.CreateOwnerSublocation(ctx, db.CreateOwnerSublocationParams{Name: name, StateID: state, Lat: f8(1), Lng: f8(2),
			Status: "approved", Visibility: "public", GooglePlaceID: txt(place), GoogleFetchedAt: ts(fetched)})
		if err != nil {
			t.Fatal(err)
		}
		reset(id)
		return id
	}
	edit := func(id int32, name string, lat float64, src ...any) {
		t.Helper()
		arg := db.UpdateOwnerSublocationParams{SublocationID: id, Name: name, StateID: state, Lat: f8(lat), Lng: f8(2)}
		if len(src) == 2 {
			arg.GooglePlaceID, arg.GoogleFetchedAt = txt(src[0].(string)), ts(src[1].(time.Time))
		}
		if err := q.UpdateOwnerSublocation(ctx, arg); err != nil {
			t.Fatal(err)
		}
	}
	kept := func(what string, id int32, place string, at time.Time) {
		t.Helper()
		if r := get(id); r.place.String != place || !r.at.Time.Equal(at) {
			t.Errorf("%s: %+v, want %s at %v", what, r, place, at)
		}
	}
	dropped := func(what string, id int32) {
		t.Helper()
		if r := get(id); r.place.Valid || r.at.Valid || r.tried.Valid || r.problem.Valid {
			t.Errorf("%s: still %+v", what, r)
		}
	}

	// The account's edit.
	a := add("Google A", "pa")
	kept("created", a, "pa", fetched)
	edit(a, "Google A renamed", 1)
	kept("renamed", a, "pa", fetched)
	if !get(a).moved {
		t.Error("an edit did not move updated_at")
	}
	edit(a, "Google A", 1.5)
	dropped("changed by hand", a)
	edit(a, "Google A", 3, "pa2", fetched.Add(time.Hour))
	kept("a place again", a, "pa2", fetched.Add(time.Hour))

	// Staff's.
	b := add("Google B", "pb")
	staff := db.UpdateSublocationParams{SublocationID: b, Name: "Google B", StateID: state, HeroKind: "video", Lat: f8(1), Lng: f8(2)}
	if err := q.UpdateSublocation(ctx, staff); err != nil {
		t.Fatal(err)
	}
	kept("staff, same coordinates", b, "pb", fetched)
	staff.Lat, staff.Lng = pgtype.Float8{}, pgtype.Float8{}
	if err := q.UpdateSublocation(ctx, staff); err != nil {
		t.Fatal(err)
	}
	dropped("staff cleared them", b)
	staff.Lat, staff.Lng, staff.GooglePlaceID, staff.GoogleFetchedAt = f8(1), f8(2), txt("pb2"), ts(fetched)
	if err := q.UpdateSublocation(ctx, staff); err != nil {
		t.Fatal(err)
	}
	kept("staff picked a place", b, "pb2", fetched)
	made, err := q.CreateSublocation(ctx, db.CreateSublocationParams{Name: "Google Staff", StateID: state, HeroKind: "video", Lat: f8(1), Lng: f8(2),
		GooglePlaceID: txt("ps"), GoogleFetchedAt: ts(fetched)})
	if err != nil {
		t.Fatal(err)
	}
	kept("staff created", made.SublocationID, "ps", fetched)
	exec(`DELETE FROM sublocations WHERE sublocation_id = $1`, made.SublocationID)

	// A writer that has never heard of the columns, as the previous image's.
	c := add("Google C", "pc")
	exec(`UPDATE sublocations SET lat = 9 WHERE sublocation_id = $1`, c)
	dropped("an older writer", c)

	// A refresh that finds the same place does not move updated_at; nor does
	// a failed one; one that moves the location does.
	d := add("Google D", "pd")
	n, err := q.MarkGoogleRefreshFailed(ctx, db.MarkGoogleRefreshFailedParams{SublocationID: d, PlaceID: "pd", WasFetchedAt: fetched, TriedAt: fetched, Problem: "failed"})
	if r := get(d); err != nil || n != 1 || r.moved || r.problem.String != "failed" || r.lat.Float64 != 1 || r.place.String != "pd" {
		t.Errorf("a failed refresh: %d %v %+v", n, err, r)
	}
	refresh := db.RefreshGoogleCoordinatesParams{SublocationID: d, PlaceID: "pd", WasFetchedAt: fetched, NewPlaceID: "pd2", FetchedAt: fetched.Add(time.Hour), Lat: 1, Lng: 2}
	n, err = q.RefreshGoogleCoordinates(ctx, refresh)
	if r := get(d); err != nil || n != 1 || r.moved || r.problem.Valid || r.tried.Valid || r.place.String != "pd2" {
		t.Errorf("the same coordinates: %d %v %+v", n, err, r)
	}
	if n, err = q.RefreshGoogleCoordinates(ctx, refresh); err != nil || n != 0 {
		t.Errorf("a refresh of what is no longer there wrote %d, %v", n, err)
	}
	refresh.PlaceID, refresh.WasFetchedAt, refresh.FetchedAt, refresh.Lat = "pd2", fetched.Add(time.Hour), fetched.Add(2*time.Hour), 1.25
	n, err = q.RefreshGoogleCoordinates(ctx, refresh)
	if r := get(d); err != nil || n != 1 || !r.moved || r.lat.Float64 != 1.25 || r.place.String != "pd2" {
		t.Errorf("moved: %d %v %+v", n, err, r)
	}
	// Re-picking a place clears an old problem.
	exec(`UPDATE sublocations SET google_tried_at = now(), google_refresh_error = 'gone' WHERE sublocation_id = $1`, d)
	edit(d, "Google D", 1.25, "pd3", fetched)
	if r := get(d); r.problem.Valid || r.tried.Valid || r.place.String != "pd3" {
		t.Errorf("picked again: %+v", r)
	}
	// An update that changes nothing still moves updated_at, as it always has.
	reset(d)
	exec(`UPDATE sublocations SET name = name WHERE sublocation_id = $1`, d)
	if !get(d).moved {
		t.Error("an update that changes nothing no longer moves updated_at")
	}

	// What is due: at the age itself, never tried first, gone ones held back.
	exec(`DELETE FROM sublocations WHERE state_id = $1`, state)
	now := fetched.Add(25 * 24 * time.Hour)
	due, failed, gone, later, typed := add("Due", "1"), add("Failed", "2"), add("Gone", "3"), add("Later", "4"), add("Typed", "5")
	exec(`UPDATE sublocations SET google_tried_at = $2, google_refresh_error = 'failed' WHERE sublocation_id = $1`, failed, now.Add(-time.Hour))
	exec(`UPDATE sublocations SET google_tried_at = $2, google_refresh_error = 'gone' WHERE sublocation_id = $1`, gone, now.Add(-24*time.Hour))
	exec(`UPDATE sublocations SET google_fetched_at = $2 WHERE sublocation_id = $1`, later, fetched.Add(time.Microsecond))
	exec(`UPDATE sublocations SET lat = 5 WHERE sublocation_id = $1`, typed)
	ids := func(retryGone time.Time) (out []int32) {
		t.Helper()
		rows, err := q.ListGoogleCoordinatesDue(ctx, db.ListGoogleCoordinatesDueParams{Due: now.Add(-25 * 24 * time.Hour), RetryGone: retryGone, RowLimit: 1000})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.SublocationID >= due {
				out = append(out, r.SublocationID)
			}
		}
		return out
	}
	if got := ids(now.Add(-7 * 24 * time.Hour)); len(got) != 2 || got[0] != due || got[1] != failed {
		t.Errorf("due = %v, want %d then %d", got, due, failed)
	}
	if got := ids(now); len(got) != 3 || got[0] != due || got[1] != gone || got[2] != failed {
		t.Errorf("due with gone ones = %v", got)
	}

	list := func(everything bool, overdue time.Time) map[int32]db.ListGoogleCoordinatesV1Row {
		t.Helper()
		rows, err := q.ListGoogleCoordinatesV1(ctx, db.ListGoogleCoordinatesV1Params{Everything: everything, Overdue: overdue, AfterID: due - 1, RowLimit: 100})
		if err != nil {
			t.Fatal(err)
		}
		out := map[int32]db.ListGoogleCoordinatesV1Row{}
		for _, r := range rows {
			out[r.SublocationID] = r
		}
		return out
	}
	if got := list(false, fetched); len(got) != 1 || got[gone].GoogleRefreshError != "gone" {
		t.Errorf("none overdue = %+v", got)
	}
	if got := list(false, fetched.Add(time.Microsecond)); len(got) != 3 || got[due].GooglePlaceID != "1" || got[due].GoogleRefreshError != "" {
		t.Errorf("overdue = %+v", got)
	}
	if got := list(true, old); len(got) != 4 {
		t.Errorf("everything = %+v", got)
	}
}

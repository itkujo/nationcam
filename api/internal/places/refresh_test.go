package places

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
)

const day = 24 * time.Hour

var start = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

type refreshRow struct {
	id             int32
	place          string
	lat, lng       float64
	fetched, tried time.Time
	problem        string
}

// refreshStore applies the same rules as google_places.sql, which
// sql/google_places_test.go checks for real.
type refreshStore struct {
	rows    []*refreshRow
	listErr error
	markErr error
}

func (s *refreshStore) ListGoogleCoordinatesDue(_ context.Context, a db.ListGoogleCoordinatesDueParams) ([]db.ListGoogleCoordinatesDueRow, error) {
	due := []*refreshRow{}
	for _, r := range s.rows {
		if !r.fetched.After(a.Due) && (r.problem != "gone" || !r.tried.After(a.RetryGone)) {
			due = append(due, r)
		}
	}
	slices.SortStableFunc(due, func(x, y *refreshRow) int {
		return cmp.Or(x.tried.Compare(y.tried), x.fetched.Compare(y.fetched), cmp.Compare(x.id, y.id))
	})
	out := []db.ListGoogleCoordinatesDueRow{}
	for _, r := range due[:min(len(due), int(a.RowLimit))] {
		out = append(out, db.ListGoogleCoordinatesDueRow{SublocationID: r.id, GooglePlaceID: r.place, GoogleFetchedAt: r.fetched,
			Lat: pgtype.Float8{Float64: r.lat, Valid: true}, Lng: pgtype.Float8{Float64: r.lng, Valid: true}})
	}
	return out, s.listErr
}

func (s *refreshStore) find(id int32, place string, fetched time.Time) *refreshRow {
	for _, r := range s.rows {
		if r.id == id && r.place == place && r.fetched.Equal(fetched) {
			return r
		}
	}
	return nil
}

func (s *refreshStore) RefreshGoogleCoordinates(_ context.Context, a db.RefreshGoogleCoordinatesParams) (int64, error) {
	r := s.find(a.SublocationID, a.PlaceID, a.WasFetchedAt)
	if r == nil {
		return 0, nil
	}
	r.lat, r.lng, r.place, r.fetched, r.tried, r.problem = a.Lat, a.Lng, a.NewPlaceID, a.FetchedAt, time.Time{}, ""
	return 1, nil
}

func (s *refreshStore) MarkGoogleRefreshFailed(_ context.Context, a db.MarkGoogleRefreshFailedParams) (int64, error) {
	if r := s.find(a.SublocationID, a.PlaceID, a.WasFetchedAt); r != nil && s.markErr == nil {
		r.tried, r.problem = a.TriedAt, a.Problem
	}
	return 1, s.markErr
}

type rig struct {
	*Refresher
	store   *refreshStore
	fake    *Fake
	now     time.Time
	spent   map[string]int64
	changed int
	logs    *bytes.Buffer
}

func newRig(t *testing.T, rows ...*refreshRow) *rig {
	g := &rig{store: &refreshStore{rows: rows}, fake: &Fake{Places: map[string]Place{}, Errs: map[string]error{}}, now: start, spent: map[string]int64{}, logs: &bytes.Buffer{}}
	for _, r := range rows {
		g.fake.Places[r.place] = Place{ID: r.place, Lat: r.lat, Lng: r.lng}
	}
	g.Refresher = &Refresher{Store: g.store, Places: g.fake, Now: func() time.Time { return g.now }, Changed: func(context.Context) { g.changed++ },
		Spend: func(_ context.Context, now time.Time) (int64, error) {
			d := now.Format(time.DateOnly)
			g.spent[d]++
			return g.spent[d], nil
		}}
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(g.logs, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	return g
}

func (g *rig) warnings() int {
	n := strings.Count(g.logs.String(), "level=WARN")
	g.logs.Reset()
	return n
}

func TestRefreshAtDay25(t *testing.T) {
	r := &refreshRow{id: 1, place: "a", lat: 1, lng: 2, fetched: start}
	g := newRig(t, r)
	g.now = start.Add(24 * day)
	if g.RunOnce(context.Background()); len(g.fake.Calls()) != 0 || r.fetched != start {
		t.Fatal("refreshed at 24 days")
	}
	g.now = start.Add(25*day - time.Second)
	if g.RunOnce(context.Background()); len(g.fake.Calls()) != 0 {
		t.Fatal("refreshed a second early")
	}
	g.now = start.Add(25 * day)
	res := g.RunOnce(context.Background())
	if calls := g.fake.Calls(); len(calls) != 1 || calls[0] != "position a" || res.Refreshed != 1 || !r.fetched.Equal(g.now) || res.Moved != 0 || g.changed != 0 {
		t.Fatalf("at 25 days: %+v %+v, asked %v, flushed %d", res, r, calls, g.changed)
	}
	if g.RunOnce(context.Background()); len(g.fake.Calls()) != 0 {
		t.Error("refreshed twice")
	}
	if n := g.warnings(); n != 0 {
		t.Errorf("%d warnings when all went well", n)
	}

	// Moved, and under a new id: both stored, the caches flushed once.
	g.now = g.now.Add(25 * day)
	g.fake.Places["a"] = Place{ID: "b", Lat: 1.5, Lng: 2}
	res = g.RunOnce(context.Background())
	if r.place != "b" || r.lat != 1.5 || !r.fetched.Equal(g.now) || res.Moved != 1 || g.changed != 1 {
		t.Errorf("moved: %+v %+v, flushed %d", res, r, g.changed)
	}
}

func TestRefreshFailing(t *testing.T) {
	bad, gone, good := &refreshRow{id: 1, place: "bad", lat: 1, lng: 2, fetched: start}, &refreshRow{id: 2, place: "gone", lat: 3, lng: 4, fetched: start},
		&refreshRow{id: 3, place: "good", lat: 5, lng: 6, fetched: start}
	g := newRig(t, bad, gone, good)
	g.fake.Errs["bad"] = errors.New("google: HTTP 500")
	delete(g.fake.Places, "gone")
	g.now = start.Add(25 * day)
	res := g.RunOnce(context.Background())
	if res.Failed != 1 || !slices.Equal(res.Gone, []int32{2}) || res.Refreshed != 1 {
		t.Fatalf("pass = %+v", res)
	}
	logged := g.logs.String()
	if g.warnings() != 1 || !strings.Contains(logged, "gone_location_ids=[2]") {
		t.Errorf("logged: %s", logged)
	}
	// Forty days of failing: the coordinates and the ids are what they were.
	g.fake.Calls()
	for range 40 * 24 {
		g.now = g.now.Add(time.Hour)
		g.RunOnce(context.Background())
	}
	if bad.lat != 1 || bad.lng != 2 || bad.place != "bad" || !bad.fetched.Equal(start) || bad.problem != "failed" ||
		gone.lat != 3 || gone.lng != 4 || gone.place != "gone" || !gone.fetched.Equal(start) || gone.problem != "gone" {
		t.Errorf("after failing: %+v %+v", bad, gone)
	}
	asked := map[string]int{}
	for _, c := range g.fake.Calls() {
		asked[c]++
	}
	if asked["position bad"] != 40*24 || asked["position gone"] != 5 || asked["position good"] != 1 {
		t.Errorf("asked %v: a failure every pass, a gone place once a week", asked)
	}
	// Google answers again.
	delete(g.fake.Errs, "bad")
	g.now = g.now.Add(time.Hour)
	if g.RunOnce(context.Background()); bad.problem != "" || !bad.tried.IsZero() || !bad.fetched.Equal(g.now) {
		t.Errorf("recovered: %+v", bad)
	}
}

func TestRefreshIsBounded(t *testing.T) {
	rows := []*refreshRow{}
	for i := range 300 {
		rows = append(rows, &refreshRow{id: int32(i + 1), place: fmt.Sprintf("p%d", i), lat: 1, lng: 2, fetched: start})
	}
	g := newRig(t, rows...)
	g.now = start.Add(25 * day)
	g.RunOnce(context.Background())
	if n := len(g.fake.Calls()); n != RefreshPerPass {
		t.Errorf("a pass asked %d times", n)
	}
	last := RefreshResult{}
	for range 23 {
		g.now = g.now.Add(time.Hour)
		last = g.RunOnce(context.Background())
	}
	if n := len(g.fake.Calls()) + RefreshPerPass; n != RefreshPerDay || !last.Budget {
		t.Errorf("a day asked %d times, %+v", n, last)
	}
	// Three days are enough for all of them, five early.
	for range 48 {
		g.now = g.now.Add(time.Hour)
		g.RunOnce(context.Background())
	}
	for _, r := range rows {
		if r.fetched.Equal(start) {
			t.Fatalf("%d was not refreshed in three days", r.id)
		}
	}
	// Places that keep failing do not hold up the others.
	g = newRig(t, rows[:12]...)
	for i, r := range rows[:12] {
		r.fetched = start
		if i < 8 {
			g.fake.Errs[r.place] = errors.New("no")
		}
	}
	g.now = start.Add(25 * day)
	for range 3 {
		g.RunOnce(context.Background())
		g.now = g.now.Add(time.Hour)
	}
	for _, r := range rows[8:12] {
		if r.fetched.Equal(start) {
			t.Errorf("%d never had its turn", r.id)
		}
	}
	// No budget, no calls.
	g.fake.Calls()
	g.Spend = func(context.Context, time.Time) (int64, error) { return 0, errors.New("redis is down") }
	g.logs.Reset()
	if g.RunOnce(context.Background()); len(g.fake.Calls()) != 0 || g.warnings() != 1 {
		t.Error("asked without knowing the budget, or did not say so")
	}
}

func TestRefreshSurvives(t *testing.T) {
	a, b := &refreshRow{id: 1, place: "a", lat: 1, lng: 2, fetched: start}, &refreshRow{id: 2, place: "b", lat: 1, lng: 2, fetched: start}
	g := newRig(t, a, b)
	g.now = start.Add(25 * day)
	// A panic in one lookup is that location's failure.
	g.fake.Panic = "a"
	if res := g.RunOnce(context.Background()); res.Failed != 1 || res.Refreshed != 1 || a.problem != "failed" || a.lat != 1 {
		t.Errorf("a panic: %+v %+v", res, a)
	}
	g.fake.Panic = ""
	// One anywhere else ends the pass, not the process.
	g.Spend = func(context.Context, time.Time) (int64, error) { panic("x") }
	g.RunOnce(context.Background())

	// Changed by someone while it was being read: theirs stands.
	g = newRig(t, &refreshRow{id: 3, place: "c", lat: 1, lng: 2, fetched: start})
	g.now = start.Add(25 * day)
	g.fake.Places["c"] = Place{ID: "c", Lat: 9, Lng: 9}
	c := g.store.rows[0]
	spend := g.Spend
	g.Spend = func(ctx context.Context, now time.Time) (int64, error) {
		c.lat, c.place, c.fetched = 7, "", time.Time{}
		return spend(ctx, now)
	}
	if res := g.RunOnce(context.Background()); res.Lost != 1 || res.Moved != 0 || c.lat != 7 || g.changed != 0 {
		t.Errorf("changed meanwhile: %+v %+v", res, c)
	}

	g.store.listErr = errors.New("db")
	g.logs.Reset()
	if g.RunOnce(context.Background()); g.warnings() != 1 {
		t.Error("a failed list was not logged")
	}

	// Run passes, and stops with its context.
	ctx, cancel := context.WithCancel(context.Background())
	g = newRig(t, &refreshRow{id: 4, place: "d", lat: 1, lng: 2, fetched: start})
	g.now, g.First, g.Every = start.Add(25*day), time.Millisecond, time.Hour
	passed := make(chan struct{})
	spend = g.Spend
	g.Spend = func(ctx context.Context, now time.Time) (int64, error) { defer close(passed); return spend(ctx, now) }
	done := make(chan struct{})
	go func() { g.Run(ctx); close(done) }()
	<-passed
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
}

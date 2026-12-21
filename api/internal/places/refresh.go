package places

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/brandon-relentnet/nationcam/api/internal/db"
)

// Google's terms allow coordinates it gave to be kept for 30 consecutive
// days, and a place ID for good (DAN-636). So a location whose coordinates
// came from it also stores the place ID, and Refresher reads them again by it
// before the 30 days are up.
const (
	// RefreshAfter is the age at which coordinates are fetched again: five
	// days early, so a failure has 120 more passes to be put right in.
	RefreshAfter = 25 * 24 * time.Hour
	// KeepFor is how long Google allows. Older ones are listed for staff,
	// never deleted: a customer's weather record depends on them.
	KeepFor = 30 * 24 * time.Hour

	// RefreshPerPass and RefreshPerDay bound the calls the refresh makes. The
	// Google project allows 300 Place Details calls a day in all, which
	// people looking addresses up share. The pass bound also holds when the
	// day's counter turns over: 5 an hour is 120 in any 24 hours.
	RefreshPerPass = 5
	RefreshPerDay  = 100

	// goneRetry is how long a place ID Google does not know is left alone
	// before it is asked about once more.
	goneRetry = 7 * 24 * time.Hour

	refreshWrite = 10 * time.Second
)

// What a refresh that did not work is stored as.
const (
	RefreshFailed = "failed" // no usable answer; tried again next pass
	RefreshGone   = "gone"   // Google does not know the place ID any more
)

// RefreshStore is the database access a Refresher needs. *db.Queries is one.
type RefreshStore interface {
	ListGoogleCoordinatesDue(ctx context.Context, arg db.ListGoogleCoordinatesDueParams) ([]db.ListGoogleCoordinatesDueRow, error)
	RefreshGoogleCoordinates(ctx context.Context, arg db.RefreshGoogleCoordinatesParams) (int64, error)
	MarkGoogleRefreshFailed(ctx context.Context, arg db.MarkGoogleRefreshFailedParams) (int64, error)
}

// Refresher re-fetches the coordinates that came from Google. It only ever
// replaces a location's coordinates with new ones: whatever goes wrong, they
// stay, and the location is tried again.
type Refresher struct {
	Store  RefreshStore
	Places Provider
	// Spend counts one call and returns how many were made today. It is kept
	// outside the process, so restarts and a second server share one budget.
	// When it fails no call is made: a day's delay costs nothing here.
	Spend func(ctx context.Context, now time.Time) (int64, error)
	// Changed is called after a pass that moved a location, to drop the
	// cached public listings, as any write of a location does. May be nil.
	Changed func(ctx context.Context)
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// First and Every are when passes run after Run starts; 0 is two minutes
	// and an hour.
	First, Every time.Duration
}

// RefreshResult is what one pass did.
type RefreshResult struct {
	Refreshed int // read again; Moved of them to other coordinates
	Moved     int
	Failed    int
	Gone      []int32 // locations whose place ID Google does not know
	Lost      int     // changed by someone while being read: nothing written
	Budget    bool    // stopped because the day's calls are used up
}

func (r *Refresher) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Run passes until ctx ends.
func (r *Refresher) Run(ctx context.Context) {
	wait, every := r.First, r.Every
	if wait <= 0 {
		wait = 2 * time.Minute
	}
	if every <= 0 {
		every = time.Hour
	}
	for {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		r.RunOnce(ctx)
		wait = every
	}
}

// RunOnce is one pass. A panic ends it, never the process.
func (r *Refresher) RunOnce(ctx context.Context) (res RefreshResult) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("google coordinates refresh: panic", "panic", p, "stack", string(debug.Stack()))
		}
	}()
	now := r.now()
	due, err := r.Store.ListGoogleCoordinatesDue(ctx, db.ListGoogleCoordinatesDueParams{
		Due: now.Add(-RefreshAfter), RetryGone: now.Add(-goneRetry), RowLimit: RefreshPerPass,
	})
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("google coordinates refresh: could not list what is due", "error", err)
		}
		return res
	}
	var first error // the first thing that went wrong, for the pass's one line
	for _, l := range due {
		if ctx.Err() != nil {
			break
		}
		n, err := r.Spend(ctx, now)
		if err != nil {
			first = fmt.Errorf("the day's budget could not be read: %w", err)
			break
		}
		if n > RefreshPerDay {
			res.Budget = true
			break
		}
		if err := r.one(ctx, l, &res); err != nil && first == nil {
			first = err
		}
	}
	if res.Moved > 0 && r.Changed != nil {
		r.Changed(ctx)
	}
	switch {
	case ctx.Err() != nil:
	case first != nil || len(res.Gone) > 0:
		slog.Warn("google coordinates refresh: some locations keep the coordinates they had",
			"failed", res.Failed, "gone_location_ids", res.Gone, "refreshed", res.Refreshed, "moved", res.Moved, "error", first)
	case len(due) > 0:
		slog.Info("google coordinates refresh", "refreshed", res.Refreshed, "moved", res.Moved, "lost", res.Lost, "budget_used_up", res.Budget)
	}
	return res
}

// one refreshes one location and returns what went wrong, if anything.
func (r *Refresher) one(ctx context.Context, l db.ListGoogleCoordinatesDueRow, res *RefreshResult) error {
	at := r.now() // before the call: never later than the coordinates are
	p, err := r.position(ctx, l.GooglePlaceID)
	if ctx.Err() != nil {
		return nil // the server is stopping; that says nothing about the place
	}
	// Bounded, and apart from what is left of ctx's life: a paid answer is
	// written even if the server starts stopping now.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshWrite)
	defer cancel()
	if err != nil {
		problem := RefreshFailed
		if errors.Is(err, ErrNotFound) {
			problem, err = RefreshGone, nil
			res.Gone = append(res.Gone, l.SublocationID)
		} else {
			res.Failed++
		}
		if _, werr := r.Store.MarkGoogleRefreshFailed(wctx, db.MarkGoogleRefreshFailedParams{
			TriedAt: at, Problem: problem,
			SublocationID: l.SublocationID, PlaceID: l.GooglePlaceID, WasFetchedAt: l.GoogleFetchedAt,
		}); werr != nil && err == nil {
			err = werr
		}
		return err
	}
	n, err := r.Store.RefreshGoogleCoordinates(wctx, db.RefreshGoogleCoordinatesParams{
		Lat: p.Lat, Lng: p.Lng, NewPlaceID: p.ID, FetchedAt: at,
		SublocationID: l.SublocationID, PlaceID: l.GooglePlaceID, WasFetchedAt: l.GoogleFetchedAt,
	})
	switch {
	case err != nil:
		res.Failed++
		return err
	case n == 0:
		res.Lost++
	default:
		res.Refreshed++
		if l.Lat.Float64 != p.Lat || l.Lng.Float64 != p.Lng {
			res.Moved++
		}
	}
	return nil
}

// position is Provider.Position with a panic turned into a failure, so one
// answer that breaks the client does not cost the other locations their turn.
func (r *Refresher) position(ctx context.Context, id string) (p Place, err error) {
	defer func() {
		if v := recover(); v != nil {
			slog.Error("google coordinates refresh: panic", "panic", v, "stack", string(debug.Stack()))
			err = errors.New("the lookup panicked")
		}
	}()
	return r.Places.Position(ctx, id)
}

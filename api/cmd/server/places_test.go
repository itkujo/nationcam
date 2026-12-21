package main

import (
	"context"
	"testing"
	"time"

	"github.com/brandon-relentnet/nationcam/api/internal/places"
)

// Without GOOGLE_MAPS_KEY there is no lookup and nothing refreshes; with one,
// the refresh counts its calls on a counter of its own.
func TestCoordinateRefresher(t *testing.T) {
	if p := addressLookup(""); p != nil || coordinateRefresher(p, nil, nil, nil) != nil {
		t.Fatal("no key, but something to run")
	}
	var key string
	var window time.Duration
	r := coordinateRefresher(&places.Fake{}, nil, func(_ context.Context, k string, w time.Duration, _ time.Time) (int64, error) {
		key, window = k, w
		return 7, nil
	}, nil)
	if n, err := r.Spend(context.Background(), time.Now()); n != 7 || err != nil || key != "places:refresh:day" || window != 24*time.Hour {
		t.Errorf("spend = %d, %v on %s over %s", n, err, key, window)
	}
}

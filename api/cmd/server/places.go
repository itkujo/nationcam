package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/brandon-relentnet/nationcam/api/internal/places"
)

// addressLookup is the address lookup service (DAN-635), or nil without a
// key: its operations then answer 503 and nothing else changes. The key is
// never logged. It returns the interface so that "none" is a nil interface.
func addressLookup(key string) places.Provider {
	if key == "" {
		slog.Info("GOOGLE_MAPS_KEY not set: address lookup is off; locations are saved with the address and coordinates as typed, and none are refreshed")
		return nil
	}
	slog.Info("address lookup is on")
	return places.NewGoogle(key)
}

// coordinateRefresher keeps the coordinates that came from Google current
// (DAN-636), or is nil when there is no address lookup. hit is the shared
// counter its daily budget is kept in.
func coordinateRefresher(p places.Provider, store places.RefreshStore,
	hit func(ctx context.Context, key string, window time.Duration, now time.Time) (int64, error), changed func(ctx context.Context)) *places.Refresher {
	if p == nil {
		return nil
	}
	return &places.Refresher{
		Store: store, Places: p, Changed: changed,
		Spend: func(ctx context.Context, now time.Time) (int64, error) {
			return hit(ctx, "places:refresh:day", 24*time.Hour, now)
		},
	}
}

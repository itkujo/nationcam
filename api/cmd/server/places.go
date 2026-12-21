package main

import (
	"log/slog"

	"github.com/brandon-relentnet/nationcam/api/internal/places"
)

// addressLookup is the address lookup service (DAN-635), or nil without a
// key: its operations then answer 503 and nothing else changes. The key is
// never logged. It returns the interface so that "none" is a nil interface.
func addressLookup(key string) places.Provider {
	if key == "" {
		slog.Info("GOOGLE_MAPS_KEY not set: address lookup is off; locations are saved with the address and coordinates as typed")
		return nil
	}
	slog.Info("address lookup is on")
	return places.NewGoogle(key)
}

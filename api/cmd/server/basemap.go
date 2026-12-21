package main

import (
	"log/slog"

	"github.com/brandon-relentnet/nationcam/api/internal/basemap"
)

// openBasemap opens the map data (DAN-646), or answers nil when there is
// none: the map operations then answer 503, the radar card shows its plain
// picture, and nothing else changes. The file is opened once, at boot: after
// putting a new one in place, restart the api.
func openBasemap(path string) *basemap.Map {
	if path == "" {
		slog.Info("base map: BASEMAP_PATH not set, no map is served")
		return nil
	}
	m, err := basemap.Open(path)
	if err != nil {
		slog.Info("base map: no usable map data, no map is served", "path", path, "reason", err.Error())
		return nil
	}
	lowest, highest := m.Zooms()
	slog.Info("base map is on", "path", path, "build", m.Build(), "min_zoom", lowest, "max_zoom", highest)
	return m
}

package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/brandon-relentnet/nationcam/weather/basemap"
)

// The map's data fetches itself. It is cut out of Protomaps' daily build of
// OpenStreetMap with Protomaps' own tool, which reads only the part it needs:
// about 4 GB for the United States to zoom 13. Their builds may not be used
// as a tile server, but making one's own copy is what they are for.

const (
	mapSource = "https://build.protomaps.com/"
	// The builds of about the last week are kept. Today's may not be there
	// yet, so the first try is yesterday's, then the ones before.
	daysTried = 4
	// A whole fetch takes minutes on a server's line; one that takes this
	// long is stuck.
	fetchLimit = 3 * time.Hour
	firstPause = 15 * time.Minute
	maxPause   = 6 * time.Hour
	unfinished = ".unfinished-*"
)

type fetcher struct {
	file, region string
	maxZoom      int
	// run runs the tool with these arguments.
	run   func(ctx context.Context, args ...string) error
	now   func() time.Time
	pause time.Duration
}

// open opens the map's file, and gets it first when there is none that can be
// used. It returns when there is a map, however long that takes, or nil when
// ctx ends.
func (f *fetcher) open(ctx context.Context) *basemap.Map {
	pause := f.pause
	for try := 0; ; try++ {
		// Also after a failure: another copy of this service, on its way out
		// during a deploy, may have finished the file meanwhile.
		m, err := basemap.Open(f.file)
		if err == nil {
			_, highest := m.Zooms()
			slog.Info("map: serving", "file", f.file, "build", m.Build(), "max_zoom", highest)
			return m
		}
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("map: the file cannot be used and is fetched again", "file", f.file, "error", err)
		}
		day := f.now().UTC().AddDate(0, 0, -1-try%daysTried).Format("20060102")
		slog.Info("map: fetching, which takes some minutes", "build", day, "try", try+1)
		began := f.now()
		if err = f.fetch(ctx, day); err == nil {
			slog.Info("map: fetched", "build", day, "seconds", int(f.now().Sub(began).Seconds()))
			continue
		}
		if ctx.Err() != nil {
			return nil
		}
		slog.Error("map: not fetched", "build", day, "try", try+1, "next_try_minutes", pause.Minutes(), "error", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pause):
		}
		pause = min(2*pause, maxPause)
	}
}

// fetch makes the file under another name, checks it, and only then gives it
// its own: there is never a part of a map in its place.
func (f *fetcher) fetch(ctx context.Context, day string) error {
	ctx, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	dir := filepath.Dir(f.file)
	// What a fetch that was killed left behind.
	old, _ := filepath.Glob(filepath.Join(dir, unfinished))
	for _, path := range old {
		_ = os.Remove(path)
	}
	tmp, err := os.CreateTemp(dir, unfinished)
	if err != nil {
		return err
	}
	tmp.Close()
	defer os.Remove(tmp.Name()) // nothing is there once it was renamed

	if err := f.run(ctx, "extract", mapSource+day+".pmtiles", tmp.Name(), "--region="+f.region, "--maxzoom="+strconv.Itoa(f.maxZoom)); err != nil {
		return fmt.Errorf("extract: %w", err)
	}
	if err := f.run(ctx, "verify", tmp.Name()); err != nil {
		return fmt.Errorf("verify: %w", err)
	}
	m, err := basemap.Open(tmp.Name())
	if err != nil {
		return err
	}
	_, highest := m.Zooms()
	m.Close()
	if highest != f.maxZoom {
		return fmt.Errorf("it ends at zoom %d, not %d", highest, f.maxZoom)
	}
	return os.Rename(tmp.Name(), f.file)
}

// runTool runs Protomaps' pmtiles tool, which is in the image (Dockerfile).
func runTool(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, "pmtiles", args...).CombinedOutput()
	if err == nil {
		return nil
	}
	// The end of what it said holds the reason; before it is a progress bar.
	said := strings.TrimSpace(string(out[max(0, len(out)-300):]))
	return fmt.Errorf("%w: %s", err, said)
}

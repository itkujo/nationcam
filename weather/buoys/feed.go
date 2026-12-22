package buoys

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

const (
	// NDBC's addresses. Fixed: no setting reaches them.
	LatestURL   = "https://www.ndbc.noaa.gov/data/latest_obs/latest_obs.txt"
	StationsURL = "https://www.ndbc.noaa.gov/data/stations/station_table.txt"

	// The file is new about every 5 minutes and NDBC's own cache keeps it 10;
	// NDBC asks that requests be kept to what the data's updates need.
	every = 10 * time.Minute
	// Names and kinds of stations hardly change.
	stationsEvery = 24 * time.Hour
	// After a failure the pause doubles, from `every` to this.
	lastPause = time.Hour

	requestLimit = 30 * time.Second
	// The latest file is under 100 KB, the station table under 400 KB.
	latestMost   = 1 << 20
	stationsMost = 4 << 20

	userAgent = "NationCam weather service (https://nationcam.com)"
)

// Feed keeps the last good set of readings and the station table, and fetches
// them again when they are due.
type Feed struct {
	client      *http.Client
	now         func() time.Time
	latest      string
	stationsURL string

	mu       sync.Mutex
	readings []Buoy
	stations map[string]Station

	// Only the loop reads and writes these.
	modified      string // the last Last-Modified, to ask "only if newer"
	nextLatest    time.Time
	nextStations  time.Time
	pauseLatest   time.Duration
	pauseStations time.Duration
}

// New is a feed of NDBC's files.
func New(now func() time.Time) *Feed {
	return newFeed(now, LatestURL, StationsURL)
}

func newFeed(now func() time.Time, latest, stations string) *Feed {
	return &Feed{now: now, latest: latest, stationsURL: stations,
		client: &http.Client{Timeout: requestLimit, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Now is every buoy with a reading of the last two hours.
func (f *Feed) Now() []Buoy {
	f.mu.Lock()
	all, stations := f.readings, f.stations
	f.mu.Unlock()
	return Current(all, stations, f.now())
}

// Run fetches until ctx ends.
func (f *Feed) Run(ctx context.Context) {
	for {
		wait := f.step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// step fetches what is due and says how long until something is due again.
func (f *Feed) step(ctx context.Context) time.Duration {
	now := f.now()
	if !now.Before(f.nextStations) {
		if err := f.fetchStations(ctx); err != nil {
			f.pauseStations = min(max(2*f.pauseStations, every), lastPause)
			f.nextStations = now.Add(f.pauseStations)
			slog.Error("buoys: the station table was not fetched", "next_try_minutes", f.pauseStations.Minutes(), "error", err)
		} else {
			f.pauseStations = 0
			f.nextStations = now.Add(stationsEvery)
		}
	}
	if !now.Before(f.nextLatest) {
		if err := f.fetchLatest(ctx); err != nil {
			f.pauseLatest = min(max(2*f.pauseLatest, every), lastPause)
			f.nextLatest = now.Add(f.pauseLatest)
			slog.Error("buoys: the latest observations were not fetched", "next_try_minutes", f.pauseLatest.Minutes(), "error", err)
		} else {
			f.pauseLatest = 0
			f.nextLatest = now.Add(every)
		}
	}
	next := f.nextLatest
	if f.nextStations.Before(next) {
		next = f.nextStations
	}
	return max(next.Sub(f.now()), time.Second)
}

func (f *Feed) fetchStations(ctx context.Context) error {
	b, _, err := f.get(ctx, f.stationsURL, "", stationsMost)
	if err != nil {
		return err
	}
	s, err := ParseStations(bytes.NewReader(b))
	if err != nil {
		return err
	}
	if len(s) == 0 {
		return errors.New("the station table lists no station")
	}
	f.mu.Lock()
	f.stations = s
	f.mu.Unlock()
	return nil
}

func (f *Feed) fetchLatest(ctx context.Context) error {
	b, modified, err := f.get(ctx, f.latest, f.modified, latestMost)
	if err != nil || b == nil { // nil: not changed since the last one
		return err
	}
	all, bad, err := ParseLatest(bytes.NewReader(b))
	if err != nil {
		return err
	}
	if len(all) == 0 {
		return errors.New("the file lists no station")
	}
	if bad > 0 {
		slog.Warn("buoys: lines of the latest observations could not be read", "lines", bad)
	}
	f.mu.Lock()
	f.readings = all
	f.mu.Unlock()
	f.modified = modified
	slog.Info("buoys: latest observations", "stations", len(all), "bytes", len(b))
	return nil
}

// get is one file, at most `most` bytes. With `since`, a file not changed
// since then is answered with nil.
func (f *Feed) get(ctx context.Context, url, since string, most int64) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, requestLimit)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", err
	}
	r.Header.Set("User-Agent", userAgent)
	if since != "" {
		r.Header.Set("If-Modified-Since", since)
	}
	resp, err := f.client.Do(r)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		return nil, since, nil
	default:
		return nil, "", fmt.Errorf("%s answered %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, most+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(b)) > most {
		return nil, "", fmt.Errorf("%s is larger than %d bytes", url, most)
	}
	return b, resp.Header.Get("Last-Modified"), nil
}

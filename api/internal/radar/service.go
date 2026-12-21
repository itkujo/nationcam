package radar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"log/slog"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	// inFlight is the most requests to NOAA at once, whoever is asking.
	inFlight = 4
	// budget bounds one answer, waiting for a turn included.
	budget = 8 * time.Second

	// timesFresh is how long a list of times is used without asking again;
	// timesKept how long it may still stand in when NOAA cannot be asked.
	timesFresh = time.Minute
	timesKept  = 10 * time.Minute
	// A picture never changes once it is out, so an old one is kept for as
	// long as anyone can ask for it. One that has only just appeared is kept
	// briefly, in case it was read before it was complete.
	settledAfter = 5 * time.Minute
	settledTTL   = 2 * time.Hour
	newestTTL    = 5 * time.Minute

	// After a failure nothing is asked of NOAA for this long (their own
	// guideline); after a 429 for what it asked, within these bounds.
	failurePause = time.Minute
	maxPause     = 10 * time.Minute
)

// Cache is the shared store of lists and cells (cache.Cache in the server).
type Cache interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, value string, ttl time.Duration) error
}

// Service answers the radar pictures around a place. It is safe for many
// callers at once: each list and each cell is fetched once for all of them.
type Service struct {
	src   Source
	cache Cache
	now   func() time.Time

	flights singleflight.Group
	turns   chan struct{}

	mu          sync.Mutex
	pausedUntil time.Time
}

func NewService(src Source, cache Cache, now func() time.Time) *Service {
	return &Service{src: src, cache: cache, now: now, turns: make(chan struct{}, inFlight)}
}

// Frames lists the times of the loop for a place, oldest first.
func (s *Service) Frames(ctx context.Context, lat, lng float64) ([]time.Time, error) {
	cell, err := CellFor(lat, lng)
	if err != nil {
		return nil, err
	}
	times, err := s.times(ctx, cell.Region)
	if err != nil {
		return nil, err
	}
	return Loop(times), nil
}

// Picture is the PNG around a place at one of the times Frames gave: the place
// in the middle of a square of PictureSize pixels, transparent where no
// precipitation was seen (or where no radar sees).
func (s *Service) Picture(ctx context.Context, lat, lng float64, at time.Time) ([]byte, error) {
	cell, err := CellFor(lat, lng)
	if err != nil {
		return nil, err
	}
	if err := s.listed(ctx, cell.Region, at); err != nil {
		return nil, err
	}
	raw, err := s.cell(ctx, "", cell, at, func(raw []byte) ([]byte, error) {
		_, err := decodeCell(raw, cell) // never keep a broken one
		return raw, err
	})
	if err != nil {
		return nil, err
	}
	src, err := decodeCell(raw, cell)
	if err != nil {
		return nil, ErrUnavailable
	}
	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, around(cell, src, lat, lng)); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// listed refuses a time that may not be asked for. NOAA answers a time it has
// no picture for with an empty one, which would read as "no rain". So only a
// time it lists is ever asked for, and not one about to drop off the end of
// its two hours.
func (s *Service) listed(ctx context.Context, region string, at time.Time) error {
	times, err := s.times(ctx, region)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(times, at.Equal) || at.Before(times[len(times)-1].Add(-oldestServed)) {
		return ErrNoFrame
	}
	return nil
}

type timesEntry struct {
	FetchedAt time.Time   `json:"fetched_at"`
	Times     []time.Time `json:"times"`
}

// times is a region's list. It fails when the newest picture is too old to
// call current.
func (s *Service) times(ctx context.Context, region string) ([]time.Time, error) {
	key := "radar:times:" + region
	var kept timesEntry
	if v, err := s.cache.Get(ctx, key); err == nil && v != "" {
		if json.Unmarshal([]byte(v), &kept) != nil {
			kept = timesEntry{}
		}
	}
	times := kept.Times
	if len(times) == 0 || s.now().Sub(kept.FetchedAt) >= timesFresh {
		v, err := s.fetch(ctx, key, func(ctx context.Context) (any, error) {
			got, err := s.src.Times(ctx, region)
			if err == nil && len(got) == 0 {
				err = &UpstreamError{Reason: "bad response"}
			}
			if err != nil {
				return nil, err
			}
			if b, err := json.Marshal(timesEntry{FetchedAt: s.now(), Times: got}); err == nil {
				_ = s.cache.Set(ctx, key, string(b), timesKept)
			}
			return got, nil
		})
		switch {
		case err == nil:
			times = v.([]time.Time)
		case len(times) == 0:
			return nil, err
		}
	}
	if s.now().Sub(times[len(times)-1]) > StaleAfter {
		return nil, ErrUnavailable
	}
	return times, nil
}

// cellKey names a cell's picture in the cache: public radar for a square of
// the map at a time. No place, location or account is part of it, so what one
// caller's read stored tells another nothing.
func cellKey(c Cell, at time.Time) string {
	return fmt.Sprintf("radar:cell:%s:%d:%d:%d:%d:%d", c.Region, c.Box.South, c.Box.West, c.Box.North, c.Box.East, at.Unix())
}

// cell is a cell's picture as keep makes it of NOAA's, from the cache or from
// NOAA. What keep refuses is a bad answer and is not kept. kind goes in front
// of the cache's key where that is not NOAA's picture itself.
func (s *Service) cell(ctx context.Context, kind string, cell Cell, at time.Time, keep func(raw []byte) ([]byte, error)) ([]byte, error) {
	key := kind + cellKey(cell, at)
	if v, err := s.cache.Get(ctx, key); err == nil && v != "" {
		return []byte(v), nil
	}
	v, err := s.fetch(ctx, key, func(ctx context.Context) (any, error) {
		raw, err := s.src.Frame(ctx, cell, at)
		if err != nil {
			return nil, err
		}
		out, err := keep(raw)
		if err != nil {
			return nil, &UpstreamError{Reason: "bad response"}
		}
		ttl := settledTTL
		if s.now().Sub(at) < settledAfter {
			ttl = newestTTL
		}
		_ = s.cache.Set(ctx, key, string(out), ttl)
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]byte), nil
}

// fetch runs one request to the source for everyone waiting for key, when it
// is its turn and the source is not paused. It goes on when the caller who
// started it leaves: others may be waiting, and the answer is kept.
func (s *Service) fetch(ctx context.Context, key string, do func(context.Context) (any, error)) (any, error) {
	if s.paused() {
		return nil, ErrUnavailable
	}
	ch := s.flights.DoChan(key, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget)
		defer cancel()
		select {
		case s.turns <- struct{}{}:
			defer func() { <-s.turns }()
		case <-ctx.Done(): // too many in front: not the source's fault
			return nil, ErrUnavailable
		}
		if s.paused() { // it failed while this one waited
			return nil, ErrUnavailable
		}
		v, err := do(ctx)
		if err != nil {
			s.pause(err)
			return nil, ErrUnavailable
		}
		return v, nil
	})
	select {
	case r := <-ch:
		return r.Val, r.Err
	case <-ctx.Done():
		return nil, ErrUnavailable
	}
}

func (s *Service) paused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now().Before(s.pausedUntil)
}

// pause stops asking for a while, and says so once, without the address: the
// cell in it would say roughly where the place is.
func (s *Service) pause(err error) {
	reason, wait := "unexpected error", failurePause
	var up *UpstreamError
	if errors.As(err, &up) {
		reason = up.Reason
		wait = min(max(up.RetryAfter, failurePause), maxPause)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	was, until := s.pausedUntil, s.now().Add(wait)
	if until.After(was) {
		s.pausedUntil = until
	}
	if !s.now().Before(was) {
		slog.Warn("weather radar: source paused", "reason", reason, "seconds", int(wait.Seconds()))
	}
}

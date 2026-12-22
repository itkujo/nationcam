package wind

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// lookEvery is the time between two looks for a file that is due and not
	// there. A source that has what it wants is not asked at all.
	lookEvery = 2 * time.Minute
	// After a failure the pause doubles, from the first to the last.
	firstPause = 2 * time.Minute
	lastPause  = time.Hour

	stepLimit    = 3 * time.Minute // for one picture, from the index to the end
	requestLimit = time.Minute
	mostIndex    = 1 << 20 // an index is about 50 KB
	mostField    = 8 << 20 // a field is 1 to 3 MB
)

// Picture is one hour of one model's wind, or sea.
type Picture struct {
	Source *Source
	// ID names these very bytes, so an address with it can be kept for good.
	ID         string
	Run, Valid time.Time
	PNG        []byte
}

// Until is when it stops passing for now.
func (p *Picture) Until() time.Time { return p.Valid.Add(p.Source.Stale) }

// Feed holds the newest picture of each source.
type Feed struct {
	name   string // in the log: "wind" or "swell"
	now    func() time.Time
	client *http.Client
	run    func(ctx context.Context) runner
	states []*state

	mu sync.RWMutex // guards each state's pictures
}

type state struct {
	source *Source
	// last is the one before: a page may have just been told of it.
	held, last *Picture
	next       time.Time
	pause      time.Duration
	missing    bool // it was said that there is no picture for now
}

// New is a feed of these sources with nothing in it until Run runs. The
// better source comes first.
func New(name string, now func() time.Time, sources ...*Source) *Feed {
	f := &Feed{name: name, now: now, run: wgrib2,
		client: &http.Client{Timeout: requestLimit, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	for _, s := range sources {
		f.states = append(f.states, &state{source: s})
	}
	return f
}

// NewWind is the wind: HRRR where it reaches, GFS elsewhere.
func NewWind(now func() time.Time) *Feed { return New("wind", now, HRRR, GFS) }

// NewSwell is the sea: GFS-Wave.
func NewSwell(now func() time.Time) *Feed { return New("swell", now, GFSWave) }

// busy lets one picture at a time be fetched and decoded, whichever feed it
// is for, so that never two files and their numbers are in memory at once.
var busy sync.Mutex

// Now is the pictures that pass for now, the better source first.
func (f *Feed) Now() []*Picture {
	f.mu.RLock()
	defer f.mu.RUnlock()
	var out []*Picture
	for _, s := range f.states {
		if s.held != nil && f.now().Before(s.held.Until()) {
			out = append(out, s.held)
		}
	}
	return out
}

// Picture is the one with this ID, or nil.
func (f *Feed) Picture(id string) *Picture {
	f.mu.RLock()
	defer f.mu.RUnlock()
	for _, s := range f.states {
		for _, p := range []*Picture{s.held, s.last} {
			if p != nil && p.ID == id {
				return p
			}
		}
	}
	return nil
}

// Run keeps the pictures current until ctx ends. One source after the other,
// and one feed's fetch at a time (busy): never two files in memory at once.
func (f *Feed) Run(ctx context.Context) {
	for ctx.Err() == nil {
		for _, s := range f.states {
			f.look(ctx, s)
		}
		select {
		case <-ctx.Done():
		case <-time.After(30 * time.Second):
		}
	}
}

// look gets the source's best forecast for now, unless it is held already.
func (f *Feed) look(ctx context.Context, s *state) {
	now := f.now()
	if now.Before(s.next) {
		return
	}
	s.next = now.Add(lookEvery)
	for _, step := range s.source.steps(now) {
		if s.held != nil && s.held.Valid.Equal(step.valid()) && !step.run.After(s.held.Run) {
			break
		}
		p, err := f.get(ctx, s.source, step)
		if errors.Is(err, errNotThere) {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.pause = min(max(2*s.pause, firstPause), lastPause)
			s.next = f.now().Add(s.pause)
			slog.Error(f.name+": not fetched", "source", s.source.Name, "run", step.run, "hours_ahead", step.ahead, "next_try_minutes", s.pause.Minutes(), "error", err)
			break
		}
		f.mu.Lock()
		s.last, s.held = s.held, p
		f.mu.Unlock()
		s.pause = 0
		break
	}
	missing := s.held == nil || !f.now().Before(s.held.Until())
	if missing && !s.missing {
		slog.Warn(f.name+": no picture for now", "source", s.source.Name)
	}
	s.missing = missing
}

func (f *Feed) get(ctx context.Context, src *Source, of step) (*Picture, error) {
	busy.Lock()
	defer busy.Unlock()
	ctx, cancel := context.WithTimeout(ctx, stepLimit)
	defer cancel()
	began := time.Now()
	grib, err := f.fetch(ctx, src, of)
	if err != nil {
		return nil, err
	}
	fetched := time.Now()

	dir, err := os.MkdirTemp("", f.name+"-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, f.name+".grib2")
	if err := os.WriteFile(file, grib, 0o600); err != nil {
		return nil, err
	}
	v, err := src.values(file, of, f.run(ctx))
	if err != nil {
		return nil, err
	}
	picture, err := encode(src.Planes, v, src.Grid)
	if err != nil {
		return nil, err
	}
	id := fmt.Sprintf("%s-%s-%.4x", src.ID, of.valid().Format("2006010215"), sha256.Sum256(picture))
	slog.Info(f.name+": new picture", "source", src.Name, "valid", of.valid(), "hours_ahead", of.ahead,
		"fetched_bytes", len(grib), "fetch_ms", fetched.Sub(began).Milliseconds(), "decode_ms", time.Since(fetched).Milliseconds(), "picture_bytes", len(picture))
	return &Picture{Source: src, ID: id, Run: of.run, Valid: of.valid(), PNG: picture}, nil
}

var errNotThere = errors.New("not there yet")

// fetch gets our few fields out of a file of some hundred, by the index NOAA
// puts beside it once the file is whole.
func (f *Feed) fetch(ctx context.Context, src *Source, of step) ([]byte, error) {
	url := src.url(of.run, of.ahead)
	index, err := f.ask(ctx, url+".idx", "", mostIndex)
	if err != nil {
		return nil, err
	}
	var out []byte
	for _, field := range src.fields {
		first, last, err := find(string(index), of.inventory(field))
		if err != nil {
			return nil, err
		}
		part, err := f.ask(ctx, url, fmt.Sprintf("bytes=%d-%d", first, last), last-first+1)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", field, err)
		}
		if int64(len(part)) != last-first+1 {
			return nil, fmt.Errorf("%s: %d bytes of %d", field, len(part), last-first+1)
		}
		out = append(out, part...)
	}
	return out, nil
}

// find is the first and last byte of a field. A line of an index is
// "number:first byte:d=run:field:level:hours ahead:".
func find(index, want string) (first, last int64, err error) {
	lines := strings.Split(strings.TrimSpace(index), "\n")
	start := func(line string) int64 {
		n, err := strconv.ParseInt(strings.SplitN(line+"::", ":", 3)[1], 10, 64)
		if err != nil {
			return -1
		}
		return n
	}
	for i, line := range lines[:len(lines)-1] { // no field of ours is a file's last
		if !strings.Contains(line, want) {
			continue
		}
		first, last = start(line), start(lines[i+1])-1
		if first < 0 || last <= first || last-first >= mostField {
			return 0, 0, fmt.Errorf("the index makes no sense at %q", line)
		}
		return first, last, nil
	}
	return 0, 0, fmt.Errorf("the index has no %q", want)
}

// ask gets a file, or the part of it named in bytes, of at most so many bytes.
func (f *Feed) ask(ctx context.Context, url, bytes string, most int64) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "NationCam weather service")
	want := http.StatusOK
	if bytes != "" {
		r.Header.Set("Range", bytes)
		want = http.StatusPartialContent
	}
	resp, err := f.client.Do(r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if bytes == "" && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden) {
		return nil, errNotThere // S3 says either of a file it does not have
	}
	if resp.StatusCode != want {
		return nil, fmt.Errorf("%s answered %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, most+1))
	if err == nil && int64(len(b)) > most {
		err = fmt.Errorf("%s: more than %d bytes", url, most)
	}
	return b, err
}

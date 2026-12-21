package radar

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brandon-relentnet/nationcam/api/internal/lightning"
)

var t0 = time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)

// every is a list of times two minutes apart over two hours, ending at last.
func every(last time.Time) []time.Time {
	var out []time.Time
	for i := 60; i >= 0; i-- {
		out = append(out, last.Add(-time.Duration(i)*2*time.Minute))
	}
	return out
}

type memCache struct {
	mu  sync.Mutex
	m   map[string]string
	ttl map[string]time.Duration
}

func newMem() *memCache { return &memCache{m: map[string]string{}, ttl: map[string]time.Duration{}} }
func (c *memCache) Get(_ context.Context, k string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.m[k], nil
}
func (c *memCache) Set(_ context.Context, k, v string, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[k], c.ttl[k] = v, ttl
	return nil
}

type clock struct{ ns atomic.Int64 }

func newClock(t time.Time) *clock    { c := &clock{}; c.ns.Store(t.UnixNano()); return c }
func (c *clock) now() time.Time      { return time.Unix(0, c.ns.Load()).UTC() }
func (c *clock) add(d time.Duration) { c.ns.Add(int64(d)) }
func frame(s *Service, lat, lng float64, at time.Time) (*image.NRGBA, error) {
	b, err := s.Picture(context.Background(), lat, lng, at)
	if err != nil {
		return nil, err
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return img.(*image.NRGBA), nil
}

// ── The grid ─────────────────────────────────────────────────────────

// What is asked of NOAA is the same for every place in a square degree, so a
// request cannot say which of them it is about, and it always holds the whole
// picture around any of them.
func TestCellHidesThePlace(t *testing.T) {
	want, err := CellFor(30.21, -90.13)
	if err != nil || want != (Cell{"conus", Box{29, -92, 32, -89}}) {
		t.Fatalf("cell = %+v, %v", want, err)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 500 {
		c, err := CellFor(30+rng.Float64(), -91+rng.Float64())
		if err != nil || c != want {
			t.Fatalf("a place in the same square degree has %+v, %v", c, err)
		}
	}
	for _, r := range Regions {
		for range 2000 {
			lat, lng := r.South+rng.Float64()*(r.North-r.South), r.West+rng.Float64()*(r.East-r.West)
			c, err := CellFor(lat, lng)
			if err != nil {
				continue // the picture would run over the mosaic's edge
			}
			lm := lonMargin(lat)
			if lat-latMargin < float64(c.Box.South) || lat+latMargin > float64(c.Box.North) || lng-lm < float64(c.Box.West) || lng+lm > float64(c.Box.East) {
				t.Fatalf("%s: the picture around %.3f,%.3f does not fit %+v", r.Name, lat, lng, c.Box)
			}
		}
	}
}

func TestRegions(t *testing.T) {
	for name, c := range map[string]struct {
		lat, lng float64
		region   string
	}{
		"New Orleans": {29.95, -90.07, "conus"}, "Seattle": {47.6, -122.3, "conus"}, "Key West": {24.56, -81.78, "conus"},
		"Anchorage": {61.2, -149.9, "alaska"}, "Juneau": {58.3, -134.4, "alaska"}, "Honolulu": {21.3, -157.86, "hawaii"},
		"San Juan": {18.4, -66.1, "carib"}, "Guam": {13.45, 144.78, "guam"},
	} {
		if got, err := CellFor(c.lat, c.lng); err != nil || got.Region != c.region {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	for name, p := range map[string][2]float64{"London": {51.5, -0.1}, "the pole": {90, 0}, "not a number": {math.NaN(), -90}} {
		if _, err := CellFor(p[0], p[1]); !errors.Is(err, ErrNoCoverage) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// ── The picture ──────────────────────────────────────────────────────

// Distances and directions in the picture are the real ones, by the same sum
// the lightning strikes use, wherever the place is.
func TestPictureIsTrueToScale(t *testing.T) {
	for _, p := range [][2]float64{{29.95, -90.07}, {47.99, -117.01}, {61.2, -149.9}, {18.4, -66.1}, {13.45, 144.78}} {
		lat, lng := p[0], p[1]
		red, blue := color.NRGBA{255, 0, 0, 255}, color.NRGBA{0, 0, 255, 255}
		// Within 30 miles is red; beyond, blue to the east and empty to the west.
		src := &Fake{At: every(t0), Paint: func(_ Cell, la, ln float64) color.NRGBA {
			switch {
			case lightning.DistanceMi(lat, lng, la, ln) <= 30:
				return red
			case ln > lng:
				return blue
			}
			return color.NRGBA{}
		}}
		img, err := frame(NewService(src, newMem(), newClock(t0).now), lat, lng, t0)
		if err != nil {
			t.Fatal(err)
		}
		if img.Rect.Dx() != PictureSize || img.Rect.Dy() != PictureSize {
			t.Fatalf("size = %v", img.Rect)
		}
		for deg := 0; deg < 360; deg += 15 {
			sin, cos := math.Sincos(float64(deg) * math.Pi / 180)
			at := func(mi float64) color.NRGBA {
				r := mi / MilesPerPixel
				return img.NRGBAAt(int(PictureSize/2+r*sin), int(PictureSize/2-r*cos))
			}
			if got := at(28.9); got != red {
				t.Errorf("%v: 28.9 miles at %d° = %v", p, deg, got)
			}
			want := color.NRGBA{}
			if deg > 0 && deg < 180 {
				want = blue
			}
			if got := at(31.1); deg%180 != 0 && got != want {
				t.Errorf("%v: 31.1 miles at %d° = %v", p, deg, got)
			}
		}
		// To the very corners there is a picture.
		if img.NRGBAAt(PictureSize-1, 0) != blue || img.NRGBAAt(PictureSize-1, PictureSize-1) != blue {
			t.Errorf("%v: a corner is empty", p)
		}
	}
}

func TestLoop(t *testing.T) {
	loop := Loop(every(t0.Add(time.Minute)))
	if n := len(loop); n < 12 || n > 14 {
		t.Fatalf("%d frames: %v", n, loop)
	}
	if !loop[len(loop)-1].Equal(t0.Add(time.Minute)) || loop[0].Before(t0.Add(time.Minute-Window)) {
		t.Errorf("from %v to %v", loop[0], loop[len(loop)-1])
	}
	// Two minutes later, all but the newest are the same pictures.
	seen := map[time.Time]bool{}
	for _, at := range loop {
		seen[at] = true
	}
	fresh := 0
	for _, at := range Loop(every(t0.Add(3 * time.Minute))) {
		if !seen[at] {
			fresh++
		}
	}
	if fresh > 1 {
		t.Errorf("%d new pictures after two minutes", fresh)
	}
	if got := Loop(nil); got == nil || len(got) != 0 {
		t.Errorf("no times: %v", got)
	}
}

// ── The cache and the source ─────────────────────────────────────────

// Two customers' sites in one square degree share one request and one cache
// entry, and a key says nothing but which square of the map and when.
func TestCacheHoldsPublicCellsOnly(t *testing.T) {
	src, mem := &Fake{At: every(t0)}, newMem()
	s := NewService(src, mem, newClock(t0).now)
	for _, p := range [][2]float64{{30.2134, -90.1378}, {30.7777, -90.9111}} {
		if _, err := frame(s, p[0], p[1], t0); err != nil {
			t.Fatal(err)
		}
	}
	times, cells := src.Calls()
	if times != 1 || len(cells) != 1 {
		t.Errorf("asked for %d lists and %d cells", times, len(cells))
	}
	want := map[string]bool{"radar:times:conus": true, fmt.Sprintf("radar:cell:conus:29:-92:32:-89:%d", t0.Unix()): true}
	if len(mem.m) != len(want) {
		t.Errorf("cache = %v", mem.ttl)
	}
	for k, v := range mem.m {
		if !want[k] {
			t.Errorf("key %q", k)
		}
		for _, private := range []string{"30.2134", "90.1378", "30.7777"} {
			if strings.Contains(k+v, private) {
				t.Errorf("%q holds %s", k, private)
			}
		}
	}
}

func TestCacheTimes(t *testing.T) {
	src, mem, clk := &Fake{At: every(t0)}, newMem(), newClock(t0)
	s := NewService(src, mem, clk.now)
	old := t0.Add(-30 * time.Minute)
	for _, at := range []time.Time{t0, old} {
		if _, err := frame(s, 30.2, -90.1, at); err != nil {
			t.Fatal(err)
		}
	}
	cell, _ := CellFor(30.2, -90.1)
	if n, o := mem.ttl[cellKey(cell, t0)], mem.ttl[cellKey(cell, old)]; n != newestTTL || o != settledTTL {
		t.Errorf("newest kept %v, old %v", n, o)
	}
	clk.add(timesFresh)
	_, _ = s.Frames(context.Background(), 30.2, -90.1)
	if n, _ := src.Calls(); n != 2 {
		t.Errorf("%d lists after a minute", n)
	}
}

// NOAA draws an empty picture for a time it has nothing for, so a time not on
// its list is refused without asking.
func TestOnlyListedTimes(t *testing.T) {
	src := &Fake{At: every(t0)}
	s := NewService(src, newMem(), newClock(t0).now)
	for name, at := range map[string]time.Time{"between two": t0.Add(-time.Minute), "to come": t0.Add(time.Hour), "about to drop off": t0.Add(-2 * time.Hour)} {
		if _, err := frame(s, 30.2, -90.1, at); !errors.Is(err, ErrNoFrame) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, cells := src.Calls(); len(cells) != 0 {
		t.Errorf("asked for %v", cells)
	}
}

func TestStaleFeedIsUnavailable(t *testing.T) {
	src, clk := &Fake{At: every(t0)}, newClock(t0.Add(StaleAfter))
	s := NewService(src, newMem(), clk.now)
	if _, err := s.Frames(context.Background(), 30.2, -90.1); err != nil {
		t.Fatalf("at the limit: %v", err)
	}
	clk.add(time.Second)
	if _, err := s.Frames(context.Background(), 30.2, -90.1); !errors.Is(err, ErrUnavailable) {
		t.Errorf("past it: %v", err)
	}
}

// One failure stops everyone asking for a minute, a 429 for as long as it
// says; what is already held is still served; the log names no place.
func TestPause(t *testing.T) {
	var logged bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	defer slog.SetDefault(was)

	src, clk := &Fake{At: every(t0)}, newClock(t0)
	s := NewService(src, newMem(), clk.now)
	if _, err := frame(s, 30.2, -90.1, t0); err != nil {
		t.Fatal(err)
	}
	src.Set(every(t0), &UpstreamError{Reason: "upstream 5xx"})
	older := t0.Add(-10 * time.Minute)
	for range 5 {
		if _, err := frame(s, 30.2, -90.1, older); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("failing: %v", err)
		}
	}
	if _, cells := src.Calls(); len(cells) != 2 {
		t.Errorf("%d cells asked for, want the good one and one failure", len(cells))
	}
	if _, err := frame(s, 30.2, -90.1, t0); err != nil {
		t.Errorf("held picture while paused: %v", err)
	}

	clk.add(failurePause)
	src.Set(every(t0), &UpstreamError{Reason: "rate limited", RetryAfter: 3 * time.Minute})
	_, _ = frame(s, 30.2, -90.1, older)
	src.Set(every(t0), nil)
	clk.add(2 * time.Minute)
	if _, err := frame(s, 30.2, -90.1, older); !errors.Is(err, ErrUnavailable) {
		t.Errorf("inside Retry-After: %v", err)
	}
	clk.add(time.Minute)
	if _, err := frame(s, 30.2, -90.1, older); err != nil {
		t.Errorf("after it: %v", err)
	}
	if n := strings.Count(logged.String(), "\n"); n != 2 {
		t.Errorf("%d log lines:\n%s", n, logged.String())
	}
	for _, private := range []string{"30.", "-90", "29", "bbox", "http"} {
		if strings.Contains(strings.ReplaceAll(logged.String(), "time=", ""), " "+private) {
			t.Errorf("the log holds %q:\n%s", private, logged.String())
		}
	}
}

func TestBrokenPictureIsNeverKept(t *testing.T) {
	mem := newMem()
	s := NewService(brokenSource{}, mem, newClock(t0).now)
	if _, err := frame(s, 30.2, -90.1, t0); !errors.Is(err, ErrUnavailable) {
		t.Errorf("got %v", err)
	}
	if len(mem.m) != 1 {
		t.Errorf("kept %v", mem.ttl)
	}
}

type brokenSource struct{}

func (brokenSource) Times(context.Context, string) ([]time.Time, error) { return every(t0), nil }
func (brokenSource) Frame(context.Context, Cell, time.Time) ([]byte, error) {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 10, 10))) // a PNG, but not the one asked for
	return b.Bytes(), nil
}

// A crowd opening the page at once is one request per picture, a few at a
// time.
func TestCrowd(t *testing.T) {
	src := &Fake{At: every(t0), Block: make(chan struct{})}
	s := NewService(src, newMem(), newClock(t0).now)
	loop, err := s.Frames(context.Background(), 30.2, -90.1)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 10 {
		for _, at := range loop {
			wg.Go(func() {
				if _, err := s.Picture(context.Background(), 30.2, -90.1, at); err != nil {
					t.Error(err)
				}
			})
		}
	}
	time.Sleep(100 * time.Millisecond)
	if _, cells := src.Calls(); len(cells) != inFlight {
		t.Errorf("%d requests at once, want %d", len(cells), inFlight)
	}
	close(src.Block)
	wg.Wait()
	if _, cells := src.Calls(); len(cells) != len(loop) {
		t.Errorf("%d requests for %d pictures", len(cells), len(loop))
	}
}

// Someone leaving the page is not a failure of NOAA's, and the picture they
// started is still kept for the next.
func TestCallerWhoLeaves(t *testing.T) {
	src := &Fake{At: every(t0), Block: make(chan struct{})}
	s := NewService(src, newMem(), newClock(t0).now)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { _, err := s.Picture(ctx, 30.2, -90.1, t0); done <- err }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := <-done; !errors.Is(err, ErrUnavailable) {
		t.Errorf("got %v", err)
	}
	close(src.Block)
	if _, err := frame(s, 30.2, -90.1, t0); err != nil {
		t.Errorf("the next caller: %v", err)
	}
	if _, cells := src.Calls(); len(cells) != 1 {
		t.Errorf("%d requests", len(cells))
	}
}

// ── NOAA's client ────────────────────────────────────────────────────

const caps = `<?xml version="1.0"?><WMS_Capabilities xmlns="http://www.opengis.net/wms"><Capability><Layer><Layer>
<Dimension name="elevation">0</Dimension>
<Dimension name="time" default="2027-03-01T12:00:00Z" units="ISO8601" nearestValue="1">2027-03-01T11:57:58.000Z,2027-03-01T12:00:00.000Z</Dimension>
</Layer></Layer></Capability></WMS_Capabilities>`

func noaaAt(t *testing.T, h http.HandlerFunc) *NOAA {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	n := NewNOAA()
	if n.base != "https://opengeo.ncep.noaa.gov" {
		t.Fatalf("host = %s", n.base)
	}
	n.base, n.pause = srv.URL, time.Millisecond
	return n
}

func TestNOAARequests(t *testing.T) {
	var got []*http.Request
	n := noaaAt(t, func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r)
		if r.URL.Query().Get("request") == "GetCapabilities" {
			w.Header().Set("Content-Type", "text/xml")
			fmt.Fprint(w, caps)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		fmt.Fprint(w, "png")
	})
	times, err := n.Times(context.Background(), "conus")
	if err != nil || len(times) != 2 || !times[1].Equal(t0) || !times[0].Equal(t0.Add(-122*time.Second)) {
		t.Fatalf("times = %v, %v", times, err)
	}
	cell, _ := CellFor(30.2134, -90.1378)
	if b, err := n.Frame(context.Background(), cell, t0); err != nil || string(b) != "png" {
		t.Fatalf("frame = %q, %v", b, err)
	}
	if got[0].URL.Path != "/geoserver/conus/conus_bref_qcd/ows" || got[0].Header.Get("User-Agent") != noaaAgent {
		t.Errorf("list: %s %v", got[0].URL, got[0].Header)
	}
	q := got[1].URL.Query()
	for k, want := range map[string]string{"request": "GetMap", "layers": "conus_bref_qcd", "crs": "EPSG:4326", "bbox": "29,-92,32,-89",
		"width": "300", "height": "300", "format": "image/png", "transparent": "true", "time": "2027-03-01T12:00:00.000Z"} {
		if q.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, q.Get(k), want)
		}
	}
	for _, private := range []string{"30.2", "90.1"} {
		if strings.Contains(got[1].URL.String(), private) {
			t.Errorf("the request holds %s: %s", private, got[1].URL)
		}
	}
}

func TestNOAAFailures(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	for name, c := range map[string]struct {
		h      http.HandlerFunc
		reason string
		calls  int32
		after  time.Duration
	}{
		"5xx is tried once more": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(502) }, "upstream 5xx", 2, 0},
		"429 is not": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "90")
			w.WriteHeader(429)
		}, "rate limited", 1, 90 * time.Second},
		"404": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }, "upstream error", 1, 0},
		"an error document with 200": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/xml")
			fmt.Fprint(w, "<ServiceExceptionReport/>")
		}, "bad response", 1, 0},
		"too big": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(make([]byte, noaaMaxBody+1))
		}, "bad response", 1, 0},
		"a redirect": {func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) }, "upstream error", 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			n := noaaAt(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); c.h(w, r) })
			_, err := n.Frame(context.Background(), Cell{"conus", Box{29, -92, 32, -89}}, t0)
			var up *UpstreamError
			if !errors.As(err, &up) || up.Reason != c.reason || up.RetryAfter != c.after || calls.Load() != c.calls {
				t.Errorf("err = %v after %d calls", err, calls.Load())
			}
		})
	}
	if elsewhere.Load() != 0 {
		t.Error("a redirect was followed")
	}

	// No answer at all: quickly, and without the address in the error.
	n := noaaAt(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	n.hc.Timeout = 50 * time.Millisecond
	if _, err := n.Times(context.Background(), "conus"); err == nil || err.Error() != "radar source: timeout" {
		t.Errorf("silent: %v", err)
	}
	n.base = "http://127.0.0.1:1"
	if _, err := n.Times(context.Background(), "conus"); err == nil || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("unreachable: %v", err)
	}
	// Not the document expected.
	for _, body := range []string{"<html/>", `<a><Dimension name="time">2027-03-01/2027-03-02/PT5M</Dimension></a>`} {
		if times, err := parseTimes([]byte(body)); err == nil {
			t.Errorf("%s = %v", body, times)
		}
	}
}

func BenchmarkPicture(b *testing.B) {
	s := NewService(&Fake{At: every(t0)}, newMem(), newClock(t0).now)
	for b.Loop() {
		if _, err := s.Picture(context.Background(), 30.2, -90.1, t0); err != nil {
			b.Fatal(err)
		}
	}
}

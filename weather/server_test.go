package main

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/brandon-relentnet/nationcam/weather/basemap"
	"github.com/brandon-relentnet/nationcam/weather/buoys"
	"github.com/brandon-relentnet/nationcam/weather/wind"
)

func withMap(t *testing.T, hops int) (*server, http.Handler) {
	t.Helper()
	s := newServer("", hops, func() time.Time { return time.Unix(6000, 0) })
	m, err := basemap.NewFake(map[basemap.Address][]byte{{}: []byte("the world"), {Z: 1, X: 1}: []byte("a quarter")}, [4]float64{-180, -85, 180, 85})
	if err != nil {
		t.Fatal(err)
	}
	s.ground.Store(m)
	return s, s.routes()
}

func get(h http.Handler, path string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i < len(headers); i += 2 {
		r.Header.Add(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func body(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	r := io.Reader(w.Body)
	if w.Header().Get("Content-Encoding") == "gzip" {
		z, err := gzip.NewReader(r)
		if err != nil {
			t.Fatal(err)
		}
		r = z
	}
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMapFiles(t *testing.T) {
	s, h := withMap(t, 1)
	m := s.ground.Load()
	letters, _ := basemap.Glyphs("noto-sans-regular", "0-255")
	for path, want := range map[string]struct{ contentType, cache, body string }{
		"/map/style":                                {"application/json", styleCache, string(m.Style())},
		"/map/tiles/" + m.Build() + "/0/0/0":        {"application/vnd.mapbox-vector-tile", tileCache, "the world"},
		"/map/tiles/00000000/0/0/0":                 {"application/vnd.mapbox-vector-tile", oldTileCache, "the world"},
		"/map/glyphs/noto-sans-regular/0-255":       {"application/x-protobuf", glyphCache, string(letters)},
		"/map/glyphs/noto-sans-regular/19968-20223": {"application/x-protobuf", glyphCache, ""},
	} {
		for _, accept := range []string{"", "gzip, br"} {
			w := get(h, path, "Accept-Encoding", accept)
			packed := w.Header().Get("Content-Encoding") == "gzip"
			if got := body(t, w); w.Code != 200 || got != want.body || packed != (accept != "") ||
				w.Header().Get("Content-Type") != want.contentType || w.Header().Get("Cache-Control") != want.cache {
				t.Errorf("%s (%q): %d %v %.40q", path, accept, w.Code, w.Header(), got)
			}
		}
	}
	for _, path := range []string{
		"/", "/map", "/map/tiles/x/1/0/0", "/map/tiles/x/9/0/0", "/map/tiles/x/0/5/5", "/map/tiles/x/0/-1/0", "/map/tiles/x/0/0/x",
		"/map/tiles/x/99999999999999999999/0/0", "/map/glyphs/..%2Fstyle.json/0-255", "/map/glyphs/noto-sans-regular/1-256", "/map/glyphs/OFL.txt/0-255",
		"/wind", "/wind/pictures/hrrr-2026122112-00000000", "/swell", "/swell/pictures/hrrr-1",
	} {
		if w := get(h, path); w.Code != 404 || strings.Contains(w.Header().Get("Cache-Control"), "max-age") {
			t.Errorf("%s: %d %q", path, w.Code, w.Header().Get("Cache-Control"))
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/map/style", nil)
	w := httptest.NewRecorder()
	if h.ServeHTTP(w, r); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", w.Code)
	}
}

// Without a map it is alive, says so, and nobody may remember the refusal.
func TestBeforeTheMapIsThere(t *testing.T) {
	h := newServer("", 1, time.Now).routes()
	if w := get(h, "/health"); w.Code != 200 || !strings.Contains(w.Body.String(), `"map":"fetching"`) {
		t.Errorf("health: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{"/map/style", "/map/tiles/00000000/0/0/0", "/wind/now", "/swell/now", "/buoys/now"} {
		w := get(h, path, "Origin", "https://nationcam.com")
		if w.Code != 503 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") == "" {
			t.Errorf("%s: %d %v", path, w.Code, w.Header())
		}
	}
	_, h = withMap(t, 1)
	if w := get(h, "/health"); !strings.Contains(w.Body.String(), `"map":"ready"`) {
		t.Errorf("health with a map: %s", w.Body)
	}
}

// someWind is a picture of each model; HRRR's is good for an hour more.
func someWind(now func() time.Time) *wind.Feed {
	hour := now().UTC().Add(-2 * time.Hour)
	return wind.NewFake(now,
		&wind.Picture{Source: wind.HRRR, ID: "hrrr-1", Run: hour.Add(-time.Hour), Valid: hour, PNG: []byte("the south")},
		&wind.Picture{Source: wind.GFS, ID: "gfs-1", Run: hour.Add(-6 * time.Hour), Valid: hour, PNG: []byte("the rest")})
}

func TestWind(t *testing.T) {
	now := time.Unix(1797865200, 0) // 2026-12-21 15:00 UTC
	s := newServer("", 1, func() time.Time { return now })
	s.wind = someWind(s.now)
	h := s.routes()
	w := get(h, "/wind/now")
	said := body(t, w)
	if w.Code != 200 || w.Header().Get("Cache-Control") != windCache || w.Header().Get("Content-Type") != "application/json" ||
		!strings.HasPrefix(said, `{"data":[{"id":"hrrr-1","source":"HRRR","run":"2026-12-21T12:00:00Z","valid":"2026-12-21T13:00:00Z","good_until":"2026-12-21T16:00:00Z","outline":[[238,21.6],`) ||
		!strings.Contains(said, `"grid":{"bounds":{"west":225.96875,"south":20.96875,"east":299.96875,"north":52.96875},"width_px":1184,"height_px":512}},{"id":"gfs-1"`) ||
		!strings.HasSuffix(said, `"values":{"no_value":0,"step_ms":0.5,"planes":[{"name":"u","zero":128,"step":0.5},{"name":"v","zero":128,"step":0.5},{"name":"gust","zero":1,"step":0.5}]}}`) {
		t.Errorf("%d %v %s", w.Code, w.Header(), said)
	}
	if w := get(h, "/wind/pictures/gfs-1"); w.Code != 200 || body(t, w) != "the rest" || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Cache-Control") != pictureCache {
		t.Errorf("picture: %d %v", w.Code, w.Header())
	}
	if w := get(h, "/health"); !strings.Contains(w.Body.String(), `"wind":"ready"`) {
		t.Errorf("health: %s", w.Body)
	}
	// Past its time a model is not offered as now, and in the end neither is.
	now = now.Add(time.Hour)
	if said := body(t, get(h, "/wind/now")); strings.Contains(said, "HRRR") || !strings.Contains(said, "GFS") {
		t.Errorf("an hour later: %s", said)
	}
	now = now.Add(9 * time.Hour)
	if w := get(h, "/wind/now"); w.Code != 503 || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("half a day later: %d %v", w.Code, w.Header())
	}
}

// someSwell is a picture of the sea, three hours old.
func someSwell(now func() time.Time) *wind.Feed {
	hour := now().UTC().Add(-3 * time.Hour)
	return wind.NewFake(now, &wind.Picture{Source: wind.GFSWave, ID: "gfswave-1", Run: hour.Add(-6 * time.Hour), Valid: hour, PNG: []byte("the sea")})
}

func TestSwell(t *testing.T) {
	now := time.Unix(1797865200, 0) // 2026-12-21 15:00 UTC
	s := newServer("", 1, func() time.Time { return now })
	h := s.routes()
	if w := get(h, "/health"); !strings.Contains(w.Body.String(), `"swell":"none"`) {
		t.Errorf("health without: %s", w.Body)
	}
	s.swell = someSwell(s.now)
	w := get(h, "/swell/now")
	said := body(t, w)
	if w.Code != 200 || w.Header().Get("Cache-Control") != windCache ||
		!strings.HasPrefix(said, `{"data":[{"id":"gfswave-1","source":"GFS-Wave","run":"2026-12-21T06:00:00Z","valid":"2026-12-21T12:00:00Z","good_until":"2026-12-22T00:00:00Z",`) ||
		!strings.Contains(said, `"grid":{"bounds":{"west":139.875,"south":-15.125,"east":299.875,"north":75.125},"width_px":640,"height_px":361}}]`) ||
		!strings.HasSuffix(said, `"values":{"no_value":0,"planes":[{"name":"height","zero":1,"step":0.1},{"name":"period","zero":1,"step":0.1},`+
			`{"name":"east","zero":128,"step":0.007874015748031496},{"name":"north","zero":128,"step":0.007874015748031496}]}}`) {
		t.Errorf("%d %v %s", w.Code, w.Header(), said)
	}
	if w := get(h, "/swell/pictures/gfswave-1"); w.Code != 200 || body(t, w) != "the sea" || w.Header().Get("Cache-Control") != pictureCache {
		t.Errorf("picture: %d %v", w.Code, w.Header())
	}
	if w := get(h, "/wind/pictures/gfswave-1"); w.Code != 404 {
		t.Error("the sea's picture is not the wind's")
	}
	if w := get(h, "/health"); !strings.Contains(w.Body.String(), `"swell":"ready"`) {
		t.Errorf("health: %s", w.Body)
	}
	// Twelve hours past its time it is not the sea of now.
	now = now.Add(9 * time.Hour)
	if w := get(h, "/swell/now"); w.Code != 503 || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("past its time: %d %v", w.Code, w.Header())
	}
}

// someBuoys is one buoy that read 20 minutes ago.
func someBuoys(now func() time.Time) *buoys.Feed {
	ft, s := 9.2, 14.0
	return buoys.NewFake(now, []buoys.Buoy{{ID: "46042", Lat: 36.787, Lon: -122.408, Time: now().UTC().Add(-20 * time.Minute).Truncate(time.Minute), WaveHeightFt: &ft, WavePeriodS: &s}},
		map[string]buoys.Station{"46042": {Name: "MONTEREY", Kind: "3-meter foam buoy"}})
}

func TestBuoys(t *testing.T) {
	now := time.Unix(1797865200, 0) // 2026-12-21 15:00 UTC
	s := newServer("", 1, func() time.Time { return now })
	h := s.routes()
	if w := get(h, "/health"); !strings.Contains(w.Body.String(), `"buoys":"none"`) {
		t.Errorf("health without: %s", w.Body)
	}
	s.buoys = someBuoys(s.now)
	w := get(h, "/buoys/now", "Accept-Encoding", "gzip")
	if said := body(t, w); w.Code != 200 || w.Header().Get("Cache-Control") != windCache || w.Header().Get("Content-Type") != "application/json" ||
		said != `{"source":"NOAA National Data Buoy Center","data":[{"id":"46042","name":"MONTEREY","lat":36.787,"lon":-122.408,"time":"2026-12-21T14:40:00Z","wave_height_ft":9.2,"wave_period_s":14}]}` {
		t.Errorf("%d %v %s", w.Code, w.Header(), said)
	}
	if w := get(h, "/health"); !strings.Contains(w.Body.String(), `"buoys":"ready"`) {
		t.Errorf("health: %s", w.Body)
	}
	// Two hours on, that reading is not the latest any more.
	now = now.Add(2 * time.Hour)
	if w := get(h, "/buoys/now"); w.Code != 503 || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("two hours on: %d %v", w.Code, w.Header())
	}
}

func TestWhichPagesMayRead(t *testing.T) {
	_, h := withMap(t, 1)
	for origin, may := range map[string]bool{
		"https://nationcam.com": true, "https://www.nationcam.com": true, "https://overwatch.nationcam.com": true,
		"http://localhost:3000": true, "http://localhost": true,
		"": false, "null": false, "http://nationcam.com": false, "https://nationcam.com.evil.example": false,
		"https://other.nationcam.com": false, "https://localhost.evil.example": false, "https://evil.example": false,
	} {
		w := get(h, "/map/style", "Origin", origin)
		got := w.Header().Get("Access-Control-Allow-Origin")
		if (got == origin && got != "") != may || (!may && got != "") || !strings.Contains(w.Header().Get("Vary"), "Origin") {
			t.Errorf("%q: %q, vary %q", origin, got, w.Header().Get("Vary"))
		}
	}
}

func TestAllowancePerAddress(t *testing.T) {
	s, h := withMap(t, 2)
	now := time.Unix(6000, 0)
	s.now = func() time.Time { return now }
	// What is written before our proxies' own entries counts for nothing.
	for i := range perMinute {
		who := []string{"203.0.113.7, 10.0.0.1", "198.51.100.1, 203.0.113.7, 10.0.0.1"}[i%2]
		if w := get(h, "/map/style", "X-Forwarded-For", who); w.Code != 200 {
			t.Fatalf("request %d: %d", i+1, w.Code)
		}
	}
	if w := get(h, "/map/style", "X-Forwarded-For", "203.0.113.7, 10.0.0.1"); w.Code != 429 || w.Header().Get("Retry-After") == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("past the allowance: %d %v", w.Code, w.Header())
	}
	if w := get(h, "/map/style", "X-Forwarded-For", "203.0.113.8, 10.0.0.1"); w.Code != 200 {
		t.Errorf("another address: %d", w.Code)
	}
	if w := get(h, "/health"); w.Code != 200 {
		t.Errorf("health: %d", w.Code)
	}
	now = now.Add(time.Minute)
	if w := get(h, "/map/style", "X-Forwarded-For", "203.0.113.7, 10.0.0.1"); w.Code != 200 || len(s.asked) != 1 {
		t.Errorf("a minute later: %d, %d addresses held", w.Code, len(s.asked))
	}
}

func TestCaller(t *testing.T) {
	for _, c := range []struct {
		hops          int
		fwd, from, is string
	}{
		{1, "", "192.0.2.1:99", "192.0.2.1/32"},
		{1, "", "[::ffff:192.0.2.1]:99", "192.0.2.1/32"},
		{1, "1.1.1.1, 203.0.113.7", "10.0.0.1:1", "203.0.113.7/32"},
		{2, "203.0.113.7", "10.0.0.1:1", "203.0.113.7/32"},
		{1, "2001:db8:1:2:3:4:5:6", "10.0.0.1:1", "2001:db8:1:2::/64"},
		{1, "nonsense", "10.0.0.1:1", "invalid Prefix"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = c.from
		if c.fwd != "" {
			r.Header.Set("X-Forwarded-For", c.fwd)
		}
		if got := newServer("", c.hops, time.Now).caller(r).String(); got != c.is {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

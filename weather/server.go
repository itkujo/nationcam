package main

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brandon-relentnet/nationcam/weather/basemap"
	"github.com/brandon-relentnet/nationcam/weather/buoys"
	"github.com/brandon-relentnet/nationcam/weather/wind"
)

const (
	// For the browser that asked, not for a cache many share, which would
	// hand files to those without a pass.
	//
	// A tile's address names the version of the data, so it never changes.
	tileCache = "private, max-age=2592000, immutable"
	// An address of another version than the one served (a page left open
	// over an update): answered with what there is, and asked for again soon.
	oldTileCache = "private, max-age=300"
	glyphCache   = "private, max-age=2592000"
	styleCache   = "private, max-age=3600"
	// What wind or sea there is changes about once an hour; a picture never does.
	// A buoy's reading comes about once an hour too, and is fetched every 10
	// minutes.
	windCache    = "private, max-age=60"
	pictureCache = "private, max-age=86400, immutable"

	// perMinute is what one address may ask for. A first look at a map is
	// some 15 small files, a quick pan a hundred; an office shares an address.
	perMinute = 3000
)

// The pages that may read this service from a browser.
var pages = map[string]bool{
	"https://nationcam.com":           true,
	"https://www.nationcam.com":       true,
	"https://overwatch.nationcam.com": true,
}

type server struct {
	// ground is the open map; nil until there is one.
	ground atomic.Pointer[basemap.Map]
	wind   *wind.Feed
	swell  *wind.Feed
	buoys  *buoys.Feed
	// key checks passes (pass.go); empty, anyone may ask.
	key  []byte
	hops int
	now  func() time.Time

	mu     sync.Mutex
	minute int64
	asked  map[netip.Prefix]int
}

func newServer(key string, hops int, now func() time.Time) *server {
	return &server{wind: wind.NewWind(now), swell: wind.NewSwell(now), buoys: buoys.New(now), key: []byte(key), hops: hops, now: now, asked: map[netip.Prefix]int{}}
}

func (s *server) routes() http.Handler {
	files := http.NewServeMux()
	files.HandleFunc("GET /map/style", s.style)
	files.HandleFunc("GET /map/tiles/{build}/{z}/{x}/{y}", s.tile)
	files.HandleFunc("GET /map/glyphs/{font}/{range}", s.glyphs)
	files.HandleFunc("GET /wind/now", s.windNow)
	files.HandleFunc("GET /wind/pictures/{id}", s.windPicture)
	files.HandleFunc("GET /swell/now", s.swellNow)
	files.HandleFunc("GET /swell/pictures/{id}", s.swellPicture)
	files.HandleFunc("GET /buoys/now", s.buoysNow)

	guarded := s.locked(files)

	mux := http.NewServeMux()
	// Alive, whether or not the map is there yet: a deploy must not be undone
	// because the map takes its time.
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		ground, air, sea, floats := "ready", "ready", "ready", "ready"
		if s.ground.Load() == nil {
			ground = "fetching"
		}
		if len(s.wind.Now()) == 0 {
			air = "none"
		}
		if len(s.swell.Now()) == 0 {
			sea = "none"
		}
		if len(s.buoys.Now()) == 0 {
			floats = "none"
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","map":"` + ground + `","wind":"` + air + `","swell":"` + sea + `","buoys":"` + floats + `"}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Vary", "Origin, Accept-Encoding")
		if o := r.Header.Get("Origin"); mayRead(o) {
			w.Header().Set("Access-Control-Allow-Origin", o)
		}
		if r.Method == http.MethodOptions {
			preflight(w)
			return
		}
		if !s.allow(s.caller(r)) {
			w.Header().Set("Retry-After", "60")
			refuse(w, http.StatusTooManyRequests, "too many requests")
			return
		}
		guarded.ServeHTTP(w, r)
	})
	return mux
}

func mayRead(origin string) bool {
	if pages[origin] {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Hostname() == "localhost"
}

func (s *server) style(w http.ResponseWriter, r *http.Request) {
	if m := s.groundOr503(w); m != nil {
		send(w, r, "application/json", styleCache, m.Style())
	}
}

func (s *server) tile(w http.ResponseWriter, r *http.Request) {
	m := s.groundOr503(w)
	if m == nil {
		return
	}
	z, err1 := strconv.Atoi(r.PathValue("z"))
	x, err2 := strconv.Atoi(r.PathValue("x"))
	y, err3 := strconv.Atoi(r.PathValue("y"))
	if errors.Join(err1, err2, err3) != nil {
		refuse(w, http.StatusNotFound, "no such tile")
		return
	}
	b, err := m.Tile(z, x, y)
	packed := takesGzip(r)
	if err == nil && !packed {
		b, err = basemap.Unpack(b)
	}
	switch {
	case errors.Is(err, basemap.ErrNoTile):
		refuse(w, http.StatusNotFound, "no such tile")
		return
	case err != nil:
		slog.Error("map: a tile could not be read", "z", z, "x", x, "y", y, "error", err)
		refuse(w, http.StatusInternalServerError, "the tile could not be read")
		return
	}
	cache := tileCache
	if r.PathValue("build") != m.Build() {
		cache = oldTileCache
	}
	head(w, "application/vnd.mapbox-vector-tile", cache)
	if packed {
		w.Header().Set("Content-Encoding", "gzip")
	}
	_, _ = w.Write(b)
}

func (s *server) glyphs(w http.ResponseWriter, r *http.Request) {
	b, err := basemap.Glyphs(r.PathValue("font"), r.PathValue("range"))
	if err != nil {
		refuse(w, http.StatusNotFound, "no such font or range")
		return
	}
	send(w, r, "application/x-protobuf", glyphCache, b)
}

// windNow says which pictures there are of the wind now and how to read them,
// the better model first. One past its time is not among them.
func (s *server) windNow(w http.ResponseWriter, r *http.Request) {
	s.feedNow(w, r, s.wind, "there is no wind for now", struct {
		NoValue int          `json:"no_value"`
		StepMS  float64      `json:"step_ms"` // m/s = (byte - zero) * step_ms
		Planes  []wind.Plane `json:"planes"`  // from top to bottom
	}{0, wind.StepMS, wind.Planes})
}

// swellNow is the same for the sea: height in metres, period in seconds, and
// the way the main waves travel as an arrow (east, north) of length one.
// value = (byte - zero) * step.
func (s *server) swellNow(w http.ResponseWriter, r *http.Request) {
	s.feedNow(w, r, s.swell, "there is no swell for now", struct {
		NoValue int          `json:"no_value"`
		Planes  []wind.Plane `json:"planes"` // from top to bottom
	}{0, wind.WavePlanes})
}

// buoysNow is every NOAA buoy with a reading of the last two hours (DAN-661):
// measurements, the same list for everyone. A site's page picks the ones near
// it; the request names no place.
func (s *server) buoysNow(w http.ResponseWriter, r *http.Request) {
	list := s.buoys.Now()
	if len(list) == 0 {
		w.Header().Set("Retry-After", "300")
		refuse(w, http.StatusServiceUnavailable, "there are no buoy readings for now")
		return
	}
	b, _ := json.Marshal(struct {
		Source string       `json:"source"`
		Data   []buoys.Buoy `json:"data"`
	}{"NOAA National Data Buoy Center", list})
	send(w, r, "application/json", windCache, b)
}

func (s *server) windPicture(w http.ResponseWriter, r *http.Request) {
	s.feedPicture(w, r, s.wind)
}

func (s *server) swellPicture(w http.ResponseWriter, r *http.Request) {
	s.feedPicture(w, r, s.swell)
}

func (s *server) feedNow(w http.ResponseWriter, r *http.Request, f *wind.Feed, none string, values any) {
	type grid struct {
		// The outer edges of the pixels, half a step beyond the points. East
		// is past 180 for a grid over the date line.
		Bounds wind.Box `json:"bounds"`
		Width  int      `json:"width_px"` // of one plane
		Height int      `json:"height_px"`
	}
	type picture struct {
		ID     string    `json:"id"`
		Source string    `json:"source"`
		Run    time.Time `json:"run"`
		Valid  time.Time `json:"valid"`
		Until  time.Time `json:"good_until"`
		// The corners of the area where every place has a value (the sea:
		// only the box; land has none).
		Outline [][2]float64 `json:"outline"`
		Grid    grid         `json:"grid"`
	}
	out := struct {
		Data   []picture `json:"data"`
		Values any       `json:"values"`
	}{Values: values}
	for _, p := range f.Now() {
		g := p.Source.Grid
		west, south := g.West-g.Step/2, g.South-g.Step/2
		out.Data = append(out.Data, picture{p.ID, p.Source.Name, p.Run, p.Valid, p.Until(), p.Source.Outline, grid{
			wind.Box{West: west, South: south, East: west + float64(g.Width)*g.Step, North: south + float64(g.Height)*g.Step}, g.Width, g.Height}})
	}
	if out.Data == nil {
		w.Header().Set("Retry-After", "300")
		refuse(w, http.StatusServiceUnavailable, none)
		return
	}
	b, _ := json.Marshal(out)
	send(w, r, "application/json", windCache, b)
}

func (s *server) feedPicture(w http.ResponseWriter, r *http.Request, f *wind.Feed) {
	p := f.Picture(r.PathValue("id"))
	if p == nil {
		refuse(w, http.StatusNotFound, "no such picture")
		return
	}
	head(w, "image/png", pictureCache)
	_, _ = w.Write(p.PNG)
}

// groundOr503 is the open map, or nil after saying that there is none.
func (s *server) groundOr503(w http.ResponseWriter) *basemap.Map {
	m := s.ground.Load()
	if m == nil {
		w.Header().Set("Retry-After", "300")
		refuse(w, http.StatusServiceUnavailable, "the map is not here yet")
	}
	return m
}

func head(w http.ResponseWriter, contentType, cache string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", cache)
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func send(w http.ResponseWriter, r *http.Request, contentType, cache string, b []byte) {
	head(w, contentType, cache)
	if !takesGzip(r) {
		_, _ = w.Write(b)
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	z := gzip.NewWriter(w)
	_, _ = z.Write(b)
	_ = z.Close()
}

func refuse(w http.ResponseWriter, status int, why string) {
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, why, status)
}

func takesGzip(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept-Encoding"), "gzip")
}

// caller is the address asking, as the outermost of our own proxies saw it:
// what stands before that in the header, anyone can write.
func (s *server) caller(r *http.Request) netip.Prefix {
	from, _, _ := net.SplitHostPort(r.RemoteAddr)
	if fwd := strings.Join(r.Header.Values("X-Forwarded-For"), ","); fwd != "" {
		all := strings.Split(fwd, ",")
		from = strings.TrimSpace(all[max(0, len(all)-s.hops)])
	}
	a, err := netip.ParseAddr(from)
	if err != nil {
		return netip.Prefix{} // these share one allowance
	}
	a = a.Unmap()
	bits := 32
	if a.Is6() {
		bits = 64 // what one line usually has
	}
	p, _ := a.Prefix(bits)
	return p
}

// allow counts a request against its address's allowance for this minute.
func (s *server) allow(who netip.Prefix) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.now().Unix() / 60; m != s.minute {
		s.minute = m
		clear(s.asked)
	}
	s.asked[who]++
	return s.asked[who] <= perMinute
}

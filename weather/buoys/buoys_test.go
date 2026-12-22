package buoys

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The recorded files were fetched from NDBC on 2026-12-22 at 07:06 UTC; the
// station table is cut to the stations of the observations file.
func recorded(t *testing.T) ([]Buoy, map[string]Station) {
	t.Helper()
	obs, err := os.Open("testdata/latest_obs.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer obs.Close()
	all, bad, err := ParseLatest(obs)
	if err != nil || bad != 0 {
		t.Fatalf("latest_obs.txt: %d bad lines, %v", bad, err)
	}
	tbl, err := os.Open("testdata/station_table.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer tbl.Close()
	stations, err := ParseStations(tbl)
	if err != nil {
		t.Fatal(err)
	}
	return all, stations
}

func find(all []Buoy, id string) Buoy {
	for _, b := range all {
		if b.ID == id {
			return b
		}
	}
	return Buoy{}
}

func num(p *float64) any {
	if p == nil {
		return "absent"
	}
	return *p
}

func deg(p *int) any {
	if p == nil {
		return "absent"
	}
	return *p
}

func TestRecordedFile(t *testing.T) {
	all, stations := recorded(t)
	if len(all) != 768 {
		t.Fatalf("stations read: %d, the file has 768", len(all))
	}

	// 46042 MONTEREY: 340 degT 14.0 m/s gust 18.0 m/s, no waves, water 18.3 C.
	b := find(all, "46042")
	want := map[string]any{
		"time": "2026-12-22T06:40:00Z", "wind_mph": 31.3, "gust_mph": 40.3, "wind_from_deg": 340, "wind_from": "NNW",
		"wave_height_ft": "absent", "wave_period_s": "absent", "wave_from_deg": "absent", "water_temp_f": 64.9,
	}
	got := map[string]any{
		"time": b.Time.Format(time.RFC3339), "wind_mph": num(b.WindMph), "gust_mph": num(b.GustMph), "wind_from_deg": deg(b.WindFromDeg),
		"wind_from": b.WindFrom, "wave_height_ft": num(b.WaveHeightFt), "wave_period_s": num(b.WavePeriodS), "wave_from_deg": deg(b.WaveFromDeg),
		"water_temp_f": num(b.WaterTempF),
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("46042 %s: %v, want %v", k, got[k], v)
		}
	}

	// 46236 Monterey Canyon Outer: 3.5 m every 13 s, MWD 291 degT, no wind.
	b = find(all, "46236")
	if num(b.WaveHeightFt) != 11.5 || num(b.WavePeriodS) != 13.0 || deg(b.WaveFromDeg) != 291 || b.WaveFrom != "WNW" {
		t.Errorf("46236 waves: %v ft, %v s, from %v %s", num(b.WaveHeightFt), num(b.WavePeriodS), deg(b.WaveFromDeg), b.WaveFrom)
	}
	if b.WindMph != nil || b.GustMph != nil || b.WindFromDeg != nil || b.WindFrom != "" {
		t.Errorf("46236 reported no wind, got %v mph from %q", num(b.WindMph), b.WindFrom)
	}

	// 22101 reported a wave height of 0.0 m and a period of 0: the height is a
	// reading, the period is not.
	b = find(all, "22101")
	if num(b.WaveHeightFt) != 0.0 || b.WavePeriodS != nil {
		t.Errorf("22101: %v ft every %v s", num(b.WaveHeightFt), num(b.WavePeriodS))
	}

	if s := stations["46042"]; !s.IsBuoy() || s.Name != "MONTEREY - 27NM WNW of Monterey, CA" {
		t.Errorf("46042 in the table: %+v", s)
	}
}

// NDBC gives where the wind and the waves come FROM; nothing here may turn
// that round. A buoy beside a model reading the other way would read as the
// model being 180 degrees off.
func TestDirectionsAreComingFrom(t *testing.T) {
	all, _ := recorded(t)
	for id, want := range map[string][2]string{
		"46042": {"NNW", ""}, // WDIR 340, no MWD
		"46236": {"", "WNW"}, // MWD 291
		"46026": {"N", "W"},  // WDIR 350, MWD 279
	} {
		b := find(all, id)
		if b.WindFrom != want[0] || b.WaveFrom != want[1] {
			t.Errorf("%s: wind from %q, waves from %q; want %q, %q", id, b.WindFrom, b.WaveFrom, want[0], want[1])
		}
	}
}

func TestBadLines(t *testing.T) {
	const file = `#STN       LAT      LON  YYYY MM DD hh mm WDIR WSPD   GST WVHT  DPD APD MWD   PRES  PTDY  ATMP  WTMP  DEWP  VIS   TIDE
#text      deg      deg   yr mo day hr mn degT  m/s   m/s   m   sec sec degT   hPa   hPa  degC  degC  degC  nmi     ft
GOOD1    36.787 -122.408 2026 12 22 06 40 340  14.0  18.0   MM  MM   MM  MM 1020.2    MM  13.2  18.3   6.5   MM     MM
SHORT    36.787 -122.408 2026 12 22 06 40 340  14.0
BADLAT   96.000 -122.408 2026 12 22 06 40 340  14.0  18.0   MM  MM   MM  MM 1020.2    MM  13.2  18.3   6.5   MM     MM
BADDAY   36.787 -122.408 2026 13 22 06 40 340  14.0  18.0   MM  MM   MM  MM 1020.2    MM  13.2  18.3   6.5   MM     MM
WORDS    north   west    2026 12 22 06 40 340  14.0  18.0   MM  MM   MM  MM 1020.2    MM  13.2  18.3   6.5   MM     MM

ODD      36.787 -122.408 2026 12 22 06 40 999  -3.0  xx  40.0   0  MM 361 1020.2    MM  13.2  99.0   6.5   MM     MM
`
	all, bad, err := ParseLatest(strings.NewReader(file))
	if err != nil || bad != 4 || len(all) != 2 {
		t.Fatalf("read %d, %d bad, %v; want 2 read, 4 bad", len(all), bad, err)
	}
	// Values outside what the sea can do are absent, never zero.
	odd := all[1]
	if odd.WindFromDeg != nil || odd.WindMph != nil || odd.GustMph != nil || odd.WaveHeightFt != nil ||
		odd.WavePeriodS != nil || odd.WaveFromDeg != nil || odd.WaterTempF != nil {
		t.Errorf("ODD kept a value: %+v", odd)
	}

	if _, _, err := ParseLatest(strings.NewReader("46042 36.787 -122.408 2026 12 22 06 40 340\n")); !errors.Is(err, ErrHeader) {
		t.Errorf("no header: %v", err)
	}
	if _, _, err := ParseLatest(strings.NewReader("#STN LAT LON\n")); !errors.Is(err, ErrHeader) {
		t.Errorf("a header without the columns: %v", err)
	}
}

func TestCurrent(t *testing.T) {
	all, stations := recorded(t)
	at := time.Date(2026, 12, 22, 7, 10, 0, 0, time.UTC)
	now := Current(all, stations, at)
	if len(now) < 150 || len(now) > 300 {
		t.Errorf("%d buoys now", len(now))
	}
	for _, b := range now {
		if !stations[b.ID].IsBuoy() {
			t.Errorf("%s is a %q, not a buoy", b.ID, stations[b.ID].Kind)
		}
	}
	if b := find(now, "46042"); b.Name != "MONTEREY - 27NM WNW of Monterey, CA" {
		t.Errorf("46042: %+v", b)
	}
	// A C-MAN station measures, but is not a buoy.
	for _, b := range now {
		if strings.Contains(stations[b.ID].Kind, "C-MAN") {
			t.Errorf("%s left in", b.ID)
		}
	}
	// 41025 is a buoy with a reading but nothing the site shows but water.
	if b := find(now, "41025"); b.ID == "" || b.WaterTempF == nil || b.WindMph != nil {
		t.Errorf("41025: %+v", b)
	}

	// Two hours after 06:40, 46042 is still the latest; a minute more and it
	// is gone.
	if find(Current(all, stations, time.Date(2026, 12, 22, 8, 40, 0, 0, time.UTC)), "46042").ID == "" {
		t.Error("46042 dropped at two hours")
	}
	if find(Current(all, stations, time.Date(2026, 12, 22, 8, 41, 0, 0, time.UTC)), "46042").ID != "" {
		t.Error("46042 kept past two hours")
	}
	if n := len(Current(all, stations, at.Add(4*time.Hour))); n != 0 {
		t.Errorf("%d buoys four hours on", n)
	}
	// Nor a reading from the future.
	if n := len(Current(all, stations, at.Add(-3*time.Hour))); n != 0 {
		t.Errorf("%d buoys from three hours ahead", n)
	}
	// Without the table, nobody knows which are buoys: none.
	if n := len(Current(all, nil, at)); n != 0 {
		t.Errorf("%d buoys with no table", n)
	}
}

func TestCompass(t *testing.T) {
	for d, want := range map[int]string{0: "N", 11: "N", 12: "NNE", 45: "NE", 90: "E", 180: "S", 270: "W", 291: "WNW", 340: "NNW", 349: "N", 359: "N", 360: "N", -90: "W"} {
		if got := Compass(d); got != want {
			t.Errorf("%d: %s, want %s", d, got, want)
		}
	}
}

func TestFeed(t *testing.T) {
	latest, _ := os.ReadFile("testdata/latest_obs.txt")
	table, _ := os.ReadFile("testdata/station_table.txt")
	var failing atomic.Bool
	var asked atomic.Int32
	var conditional atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.UserAgent() != "NationCam weather service (https://nationcam.com)" {
			t.Errorf("User-Agent %q", r.UserAgent())
		}
		if failing.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		switch r.URL.Path {
		case "/latest":
			if r.Header.Get("If-Modified-Since") == "Tue, 22 Dec 2026 07:05:41 GMT" {
				conditional.Add(1)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Last-Modified", "Tue, 22 Dec 2026 07:05:41 GMT")
			_, _ = w.Write(latest)
		case "/stations":
			_, _ = w.Write(table)
		case "/big":
			_, _ = w.Write(make([]byte, latestMost+1))
		}
	}))
	defer srv.Close()

	clock := time.Date(2026, 12, 22, 7, 10, 0, 0, time.UTC)
	f := newFeed(func() time.Time { return clock }, srv.URL+"/latest", srv.URL+"/stations")
	ctx := context.Background()
	if wait := f.step(ctx); wait != every {
		t.Errorf("next in %v", wait)
	}
	if n := len(f.Now()); n == 0 {
		t.Fatal("no buoys after a good fetch")
	}
	held := len(f.Now())

	// Not again until due; then only "if newer".
	f.step(ctx)
	if asked.Load() != 2 {
		t.Errorf("%d requests before anything was due", asked.Load())
	}
	clock = clock.Add(every)
	f.step(ctx)
	if conditional.Load() != 1 || len(f.Now()) != held {
		t.Errorf("not modified: %d conditional, %d buoys", conditional.Load(), len(f.Now()))
	}

	// A failure keeps the last good set and backs off, doubling.
	failing.Store(true)
	for _, want := range []time.Duration{every, 2 * every, 4 * every, lastPause, lastPause} {
		clock = clock.Add(f.nextLatest.Sub(clock))
		f.step(ctx)
		if f.pauseLatest != want {
			t.Errorf("pause %v, want %v", f.pauseLatest, want)
		}
		if len(f.Now()) == 0 && clock.Before(time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)) {
			t.Error("the last good set was dropped")
		}
	}
	// Kept, but past two hours nothing is shown as current.
	if n := len(f.Now()); n != 0 {
		t.Errorf("%d buoys at %v", n, clock)
	}

	// A file over the cap is refused.
	failing.Store(false)
	g := newFeed(func() time.Time { return clock }, srv.URL+"/big", srv.URL+"/stations")
	if err := g.fetchLatest(ctx); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Errorf("too large: %v", err)
	}
}

// What one fetch of the file costs to read (DAN-661 asks for the job's memory).
func BenchmarkParseLatest(b *testing.B) {
	file, _ := os.ReadFile("testdata/latest_obs.txt")
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := ParseLatest(strings.NewReader(string(file))); err != nil {
			b.Fatal(err)
		}
	}
}

package wind

import (
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// The two checks of docs/weather-decoder-trial.md that catch winds pointing
// the wrong way, on recorded files (testdata/README.md) and through the very
// commands the service runs. CI runs them inside the image, where wgrib2 is.

func decoded(t *testing.T, s *Source, of step) []float32 {
	t.Helper()
	if _, err := exec.LookPath("wgrib2"); err != nil {
		if os.Getenv("NEED_WGRIB2") != "" {
			t.Fatal(err)
		}
		t.Skip("no wgrib2 here")
	}
	b, err := os.ReadFile(filepath.Join("testdata", s.ID+".grib2"))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "wind.grib2")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := s.values(file, of, wgrib2(t.Context()))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func recorded(t *testing.T) (hrrr, gfs []float32) {
	return decoded(t, HRRR, step{time.Date(2026, 12, 21, 6, 0, 0, 0, time.UTC), 1}),
		decoded(t, GFS, step{time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC), 7})
}

// at is the wind at the grid's point nearest a place: where it comes from, in
// degrees, and how strong it is in m/s.
func at(g Grid, v []float32, lng, lat float64) (from, speed float64) {
	x := int(math.Round((math.Mod(lng+360, 360) - g.West) / g.Step))
	y := int(math.Round((lat - g.South) / g.Step))
	i := y*g.Width + x
	east, north := float64(v[i]), float64(v[i+g.Width*g.Height])
	return math.Mod(math.Atan2(-east, -north)*180/math.Pi+360, 360), math.Hypot(east, north)
}

// apart is a - b the short way round.
func apart(a, b float64) float64 { return math.Mod(a-b+540, 360) - 180 }

// Two models that share no grid agree, coast by coast. Unturned, HRRR is off
// by +11 degrees in the west and -15 in the east, and by nothing on average.
func TestHRRRAgainstGFS(t *testing.T) {
	hrrr, gfs := recorded(t)
	for _, band := range [][2]float64{{-125, -113}, {-113, -103}, {-103, -92}, {-92, -80}, {-80, -65}} {
		sum, n := 0.0, 0.0
		for lng := band[0]; lng < band[1]; lng += 0.25 {
			for lat := 25.0; lat <= 49; lat += 0.25 {
				if !HRRR.inside(lng+360, lat) {
					continue
				}
				a, fast := at(HRRR.Grid, hrrr, lng, lat)
				b, fast2 := at(GFS.Grid, gfs, lng, lat)
				if fast > 5 && fast2 > 5 {
					sum, n = sum+apart(a, b), n+1
				}
			}
		}
		t.Logf("%v: %+.1f degrees over %.0f places", band, sum/n, n)
		if n < 300 || math.Abs(sum/n) > 8 {
			t.Errorf("%v: %+.1f degrees apart over %.0f places", band, sum/n, n)
		}
	}
}

// Airports say where the wind comes FROM, and so must we: U is towards the
// east and V towards the north. Their reports of 06:51 to 06:56 UTC that day,
// of 8 knots or more.
func TestAgainstAirports(t *testing.T) {
	hrrr, gfs := recorded(t)
	airports := []struct {
		id              string
		lat, lng        float64
		said, saidKnots float64
	}{
		{"KLAS", 36.0719, -115.1634, 190, 8}, {"KDLH", 46.8435, -92.1866, 300, 8}, {"KAST", 46.157, -123.8833, 310, 18},
		{"KEUG", 44.1331, -123.2156, 210, 11}, {"KBOS", 42.3606, -71.0097, 230, 12}, {"KSLC", 40.7707, -111.965, 160, 26},
		{"KBUF", 42.94, -78.7361, 280, 16}, {"KAMA", 35.2203, -101.7173, 180, 10}, {"KBOI", 43.567, -116.2406, 200, 15},
		{"KDEN", 39.8466, -104.6562, 200, 16}, {"KDFW", 32.8974, -97.022, 190, 15}, {"KDTW", 42.2311, -83.3312, 280, 10},
		{"KFAT", 36.78, -119.7202, 340, 16}, {"KICT", 37.6475, -97.43, 190, 9}, {"KOAK", 37.7178, -122.233, 280, 14},
		{"KSEA", 47.4447, -122.3144, 320, 13}, {"KOKC", 35.3843, -97.6003, 160, 8}, {"KPIT", 40.4814, -80.2083, 240, 12},
		{"KJFK", 40.6392, -73.7639, 230, 13}, {"KORF", 36.9037, -76.1927, 230, 13}, {"KCLE", 41.4057, -81.8519, 270, 11},
	}
	for _, m := range []struct {
		*Source
		v []float32
	}{{HRRR, hrrr}, {GFS, gfs}} {
		off := 0.0
		for _, a := range airports {
			from, speed := at(m.Grid, m.v, a.lng, a.lat)
			off += math.Abs(apart(from, a.said)) / float64(len(airports))
			t.Logf("%s %s: said %.0f at %.0f kt, model %.0f at %.0f kt", m.Name, a.id, a.said, a.saidKnots, from, speed*1.943844)
		}
		t.Logf("%s: off by %.1f degrees on average", m.Name, off)
		if off > 25 {
			t.Errorf("%s: off by %.1f degrees on average", m.Name, off)
		}
	}
}

// Waves that a strong wind is raising run with it. The file says where waves
// come from; the picture's arrow must say where they go, so in a gale it points
// downwind, and the other way round it would be off by 180 degrees.
func TestSeaAgainstWind(t *testing.T) {
	_, gfs := recorded(t)
	sea := decoded(t, GFSWave, step{time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC), 7})
	g, cells := GFS.Grid, GFS.Grid.Width*GFS.Grid.Height
	var offs []float64
	for i := range cells {
		height, east, north := sea[i], sea[2*cells+i], sea[3*cells+i]
		u, v := float64(gfs[i]), float64(gfs[cells+i])
		if height != height || height < 2 || math.Hypot(u, v) < 15 {
			continue
		}
		goes := math.Atan2(float64(east), float64(north)) * 180 / math.Pi
		blows := math.Atan2(u, v) * 180 / math.Pi // where the wind goes
		offs = append(offs, math.Abs(apart(goes, blows)))
	}
	slices.Sort(offs)
	if len(offs) < 500 {
		t.Fatalf("only %d places of gale over high seas", len(offs))
	}
	median := offs[len(offs)/2]
	t.Logf("%d places on the %dx%d grid: the waves go %.1f degrees from downwind (median)", len(offs), g.Width, g.Height, median)
	if median > 30 {
		t.Errorf("the waves go %.1f degrees from downwind: the picture has their direction the wrong way", median)
	}
}

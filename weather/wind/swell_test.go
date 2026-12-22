package wind

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWaveSteps(t *testing.T) {
	var got []string
	for _, s := range GFSWave.steps(clock(15, 30)) {
		got = append(got, fmt.Sprintf("%02d+%d", s.run.Hour(), s.ahead))
	}
	if strings.Join(got, " ") != "12+4 06+10 00+16" {
		t.Error(got)
	}
	if u := GFSWave.url(noon, 7); u != "https://noaa-gfs-bdp-pds.s3.amazonaws.com/gfs.20261221/12/wave/gridded/gfswave.t12z.global.0p25.f007.grib2" {
		t.Error(u)
	}
	if GFSWave.Stale != 12*time.Hour || len(GFSWave.Planes) != 4 || len(GFSWave.fields) != 3 {
		t.Error("the sea is not as promised")
	}
}

// A wave that comes from the west travels east: the picture's arrow points
// where the crests go, the opposite of what the file says.
func TestTowards(t *testing.T) {
	none := float32(math.NaN())
	// One cell for each of: from the west, from the north, from the south-east, no value.
	v := []float32{
		1, 2, 3, none, // height
		8, 9, 10, none, // period
		270, 0, 135, none, // from
	}
	out := towards(v, 4)
	if len(out) != 16 {
		t.Fatal(len(out))
	}
	near := func(a float32, b float64) bool { return math.Abs(float64(a)-b) < 1e-6 }
	plane := func(p int) []float32 { return out[4*p : 4*p+4] }
	east, north := plane(2), plane(3)
	if !near(east[0], 1) || !near(north[0], 0) {
		t.Error("from the west must go east", east[0], north[0])
	}
	if !near(east[1], 0) || !near(north[1], -1) {
		t.Error("from the north must go south", east[1], north[1])
	}
	if !near(east[2], -math.Sqrt2/2) || !near(north[2], math.Sqrt2/2) {
		t.Error("from the south-east must go north-west", east[2], north[2])
	}
	if east[3] == east[3] || north[3] == north[3] {
		t.Error("no direction must stay no value")
	}
	if h, p := plane(0), plane(1); h[2] != 3 || p[0] != 8 {
		t.Error("heights and periods pass through", h, p)
	}
}

// A sea has no value on land, which must not be taken for a broken file, and
// its three fields become four planes.
func TestSeaWithLand(t *testing.T) {
	src := *GFSWave
	src.Grid = Grid{West: 140, South: -15, Width: 3, Height: 3, Step: 10}
	world := 36 * 19
	of := step{noon, 6}
	run := func(args ...string) (string, error) {
		if len(args) == 1 {
			out := ""
			for i, field := range src.fields {
				out += fmt.Sprintf("%d:%d:d=2026122112:%s:6 hour fcst:\n", i+1, i*40, field)
			}
			return out, nil
		}
		var raw []byte
		for f := range src.fields {
			for i := range world {
				n := []float32{2, 9, 270}[f]
				if i%2 == 0 {
					n = 9.999e20 // land
				}
				raw = binary.LittleEndian.AppendUint32(raw, math.Float32bits(n))
			}
		}
		return "", os.WriteFile(args[len(args)-1], raw, 0o600)
	}
	v, err := src.values(filepath.Join(t.TempDir(), "sea.grib2"), of, run)
	if err != nil {
		t.Fatal(err)
	}
	if len(v) != 4*9 {
		t.Fatal(len(v))
	}
	land, sea := 0, 0
	for i := range 9 {
		if v[2*9+i] != v[2*9+i] {
			land++
			continue
		}
		sea++
		if math.Abs(float64(v[2*9+i])-1) > 1e-6 || math.Abs(float64(v[3*9+i])) > 1e-6 {
			t.Error("waves from the west must go east")
		}
	}
	if land == 0 || sea == 0 {
		t.Error("both land and sea were expected", land, sea)
	}
	if _, err := encode(src.Planes, v, src.Grid); err != nil {
		t.Error(err)
	}
}

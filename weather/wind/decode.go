package wind

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// runner runs wgrib2 with these arguments and returns what it printed. It is a
// program of its own beside this one (partly GPL): never link it.
type runner func(args ...string) (string, error)

func wgrib2(ctx context.Context) runner {
	return func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "wgrib2", args...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("wgrib2: %w: %s", err, bytes.TrimSpace(out[max(0, len(out)-300):]))
		}
		return string(out), nil
	}
}

// The fields of a picture, in the order wgrib2 needs: V directly after its U,
// or it does not take the two for a wind and does not turn them.
var fields = []string{"UGRD:10 m above ground", "VGRD:10 m above ground", "GUST:surface"}

// inventory is what the .idx and wgrib2 both write for a field of a step.
func (s step) inventory(field string) string {
	return fmt.Sprintf(":d=%s:%s:%d hour fcst:", s.run.Format("2006010215"), field, s.ahead)
}

// values turns a file with the three fields into numbers on the source's grid:
// m/s towards the true east and north, west to east, then south to north, one
// field after the other, and NaN for no value.
func (s *Source) values(grib string, of step, run runner) ([]float32, error) {
	said, err := run(grib)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(said), "\n")
	for i, field := range fields {
		if len(lines) != len(fields) || !strings.Contains(lines[i], of.inventory(field)) {
			return nil, fmt.Errorf("the file holds something else: %.300q", said)
		}
	}
	v, err := s.decode(grib, s.Grid, run)
	if err != nil {
		return nil, err
	}
	for i := range v {
		if v[i] > 9e20 { // how wgrib2 writes "no value"
			v[i] = float32(math.NaN())
		}
	}
	return v, s.complete(v)
}

// complete checks what Outline promises.
func (s *Source) complete(v []float32) error {
	g := s.Grid
	for y := range g.Height {
		lat := g.South + float64(y)*g.Step
		for x := range g.Width {
			lng := g.West + float64(x)*g.Step
			if !s.inside(lng, lat) {
				continue
			}
			for f := range fields {
				if n := v[(f*g.Height+y)*g.Width+x]; n != n {
					return fmt.Errorf("no %s at %.2f, %.2f", fields[f], lat, lng)
				}
			}
		}
	}
	return nil
}

// inside counts the edges north of a place: an odd number from within.
func (s *Source) inside(lng, lat float64) bool {
	in := false
	for i, a := range s.Outline {
		b := s.Outline[(i+1)%len(s.Outline)]
		if (a[0] > lng) != (b[0] > lng) && lat < a[1]+(b[1]-a[1])*(lng-a[0])/(b[0]-a[0]) {
			in = !in
		}
	}
	return in
}

// regridded has wgrib2 put the fields on our grid. HRRR's winds point along
// its own grid, and wgrib2 turns a U and the V after it to true north ("earth");
// fields it does not take for a pair stay up to 16 degrees off on the coasts.
func regridded(grib string, g Grid, run runner) ([]float32, error) {
	ours := grib + ".ours"
	if _, err := run(grib, "-set_grib_type", "s", "-new_grid_winds", "earth", "-new_grid_interpolation", "bilinear",
		"-new_grid", "latlon", fmt.Sprintf("%g:%d:%g", g.West, g.Width, g.Step), fmt.Sprintf("%g:%d:%g", g.South, g.Height, g.Step), ours); err != nil {
		return nil, err
	}
	return numbers(ours, g.Width, g.Height, run)
}

// cutOut takes our part out of GFS's grid of the whole world, which begins at
// the south pole and longitude 0.
func cutOut(grib string, g Grid, run runner) ([]float32, error) {
	perDegree := 1 / g.Step
	width, height := int(360*perDegree), int(180*perDegree)+1
	all, err := numbers(grib, width, height, run)
	if err != nil {
		return nil, err
	}
	left, below := int(g.West*perDegree), int((g.South+90)*perDegree)
	out := make([]float32, 0, len(fields)*g.Width*g.Height)
	for f := range fields {
		for y := range g.Height {
			from := (f*height+below+y)*width + left
			out = append(out, all[from:from+g.Width]...)
		}
	}
	return out, nil
}

// numbers reads a file's fields as they are, each this wide and high.
func numbers(grib string, width, height int, run runner) ([]float32, error) {
	raw := grib + ".f32"
	if _, err := run(grib, "-no_header", "-little_endian", "-order", "we:sn", "-bin", raw); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(raw)
	if err != nil {
		return nil, err
	}
	out := make([]float32, len(fields)*width*height)
	if len(b) != 4*len(out) {
		return nil, fmt.Errorf("%s: %d bytes, not %d", filepath.Base(raw), len(b), 4*len(out))
	}
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return out, nil
}

// How a number becomes a byte: 0 is no value, else (byte - zero) * StepMS.
const StepMS = 0.5

// Planes are a picture's parts from top to bottom, each with its zero.
var Planes = []struct {
	Name string `json:"name"`
	Zero int    `json:"zero"`
}{{"u", 128}, {"v", 128}, {"gust", 1}}

// encode makes the picture: grey, north up, the planes on top of each other.
func encode(v []float32, g Grid) ([]byte, error) {
	if len(v) != len(Planes)*g.Width*g.Height {
		return nil, errors.New("not three whole fields")
	}
	img := image.NewGray(image.Rect(0, 0, g.Width, len(Planes)*g.Height))
	for p, plane := range Planes {
		for y := range g.Height {
			from := v[(p*g.Height+g.Height-1-y)*g.Width:]
			to := img.Pix[(p*g.Height+y)*img.Stride:]
			for x := range g.Width {
				if n := float64(from[x]); n == n {
					to[x] = byte(min(max(math.RoundToEven(n/StepMS)+float64(plane.Zero), 1), 255))
				}
			}
		}
	}
	var out bytes.Buffer
	err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&out, img)
	return out.Bytes(), err
}

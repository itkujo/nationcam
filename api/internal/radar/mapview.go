package radar

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"slices"
	"sync"
	"time"
)

// Radar for a map one can pan and zoom (DAN-646). One picture covers a whole
// area of the map around the place's grid cell, and it is the only area the
// map shows: moving about in it asks nothing more of NOAA. It holds echo
// strengths rather than colours, so that whoever draws it can smooth and fade
// the strengths and colour the result, instead of blending colours into ones
// that mean something else.

const (
	// MapReachMi is how far the area reaches beyond the grid cell the place
	// is in, at the least: storms an hour or more away are on it.
	MapReachMi = 200

	// The strengths are kept in half dBZ, NOAA's own step: a pixel of v is
	// MapFloorDBZ + v*MapStepDBZ, and 0 is no echo.
	MapFloorDBZ = -32
	MapStepDBZ  = 0.5
)

// MapArea is the area of the map for a place: whole degrees around its grid
// cell, the same for every place in the cell, inside the mosaic.
func MapArea(lat, lng float64) (Cell, error) {
	small, err := CellFor(lat, lng) // the same places are covered
	if err != nil {
		return Cell{}, err
	}
	const perDeg = earthRadiusMi * math.Pi / 180
	south, west := math.Floor(lat/CellDeg)*CellDeg, math.Floor(lng/CellDeg)*CellDeg
	dLat := math.Ceil(MapReachMi / perDeg)
	widest := math.Max(math.Abs(south), math.Abs(south+CellDeg))
	dLon := math.Ceil(MapReachMi / (perDeg * math.Cos(widest*math.Pi/180)))
	for _, r := range Regions {
		if r.Name == small.Region {
			return Cell{Region: r.Name, Box: Box{
				South: int(math.Max(south-dLat, r.South)), West: int(math.Max(west-dLon, r.West)),
				North: int(math.Min(south+CellDeg+dLat, r.North)), East: int(math.Min(west+CellDeg+dLon, r.East)),
			}}, nil
		}
	}
	return Cell{}, ErrNoCoverage
}

// MapFrames lists the times of the map's loop, oldest first: every picture
// NOAA has of the last Window, about two minutes apart. The plain pictures
// make do with one every Step.
func (s *Service) MapFrames(ctx context.Context, lat, lng float64) ([]time.Time, error) {
	area, err := MapArea(lat, lng)
	if err != nil {
		return nil, err
	}
	times, err := s.times(ctx, area.Region)
	if err != nil {
		return nil, err
	}
	from := times[len(times)-1].Add(-Window)
	i, _ := slices.BinarySearchFunc(times, from, time.Time.Compare)
	return times[i:], nil
}

// MapPicture is the area's echo strengths at one of the times MapFrames gave: a
// grey PNG of PixelsPerDegree pixels a degree both ways, north up.
func (s *Service) MapPicture(ctx context.Context, lat, lng float64, at time.Time) ([]byte, error) {
	area, err := MapArea(lat, lng)
	if err != nil {
		return nil, err
	}
	if err := s.listed(ctx, area.Region, at); err != nil {
		return nil, err
	}
	return s.cell(ctx, "dbz:", area, at, func(raw []byte) ([]byte, error) {
		img, err := decodeCell(raw, area)
		if err != nil {
			return nil, err
		}
		grey, err := strengths(img)
		if err != nil {
			return nil, err
		}
		var out bytes.Buffer
		err = png.Encode(&out, grey)
		return out.Bytes(), err
	})
}

// The legend NOAA publishes with the layer (WMS GetLegendGraphic): 500 pixels
// from -25 to 75 dBZ, five to a dBZ. The layer itself is a picture in these
// colours, there are no numbers behind it to ask for, so the numbers are read
// back from the colours.
//
//go:embed noaa_legend.png
var legendPNG []byte

const (
	legendMinDBZ    = -25
	legendPerDBZ    = 5
	legendRow       = 5
	nearEnough      = 24 // red, green and blue added up
	mostlyUnknown   = 50 // one pixel in this many
	fullyOpaqueFrom = 128
)

type legendMark struct {
	c color.NRGBA
	v uint8
}

var legend = sync.OnceValue(func() []legendMark {
	img, err := png.Decode(bytes.NewReader(legendPNG))
	if err != nil {
		panic("radar: the embedded legend: " + err.Error())
	}
	out := make([]legendMark, img.Bounds().Dx())
	for x := range out {
		out[x] = legendMark{c: color.NRGBAModel.Convert(img.At(x, legendRow)).(color.NRGBA),
			v: encodeDBZ(legendMinDBZ + float64(x)/legendPerDBZ)}
	}
	return out
})

func encodeDBZ(dbz float64) uint8 { return uint8(math.Round((dbz - MapFloorDBZ) / MapStepDBZ)) }

// strengths reads a picture's colours back into echo strengths. A picture
// with many colours that are not on the legend is refused: NOAA would have
// changed its colours, and every strength read from them would be wrong.
func strengths(img *image.NRGBA) (*image.Gray, error) {
	out := image.NewGray(img.Rect)
	known := map[color.NRGBA]uint8{} // about 130 colours in a picture
	odd := map[color.NRGBA]bool{}
	echoes, unknown := 0, 0
	for i := 0; i < len(img.Pix); i += 4 {
		c := color.NRGBA{img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3]}
		if c.A < fullyOpaqueFrom {
			continue
		}
		echoes++
		v, ok := known[c]
		if !ok {
			best := math.MaxInt
			for _, m := range legend() {
				if d := apart(c.R, m.c.R) + apart(c.G, m.c.G) + apart(c.B, m.c.B); d < best {
					best, v = d, m.v
				}
			}
			known[c], odd[c] = v, best > nearEnough
		}
		if odd[c] {
			unknown++
		}
		out.Pix[i/4] = v
	}
	if unknown*mostlyUnknown > echoes {
		return nil, errors.New("not in the colours of the legend")
	}
	return out, nil
}

func apart(a, b uint8) int { return max(int(a), int(b)) - min(int(a), int(b)) }

// MapShade is one mark of the map's own colours.
type MapShade struct {
	DBZ     int
	Color   string
	Opacity float64
}

// MapScale is how the map colours echo strengths: straight between the marks,
// nothing below the first. The order is the one people know from weather maps
// (blue and green for light, yellow and orange for heavy, red and violet for
// severe), quieter than NOAA's own. Light rain lets the map through, but is
// bright enough to be seen over dark water. The numbers mean what NOAA's
// mean: only the paint is ours.
var MapScale = []MapShade{
	{5, "#6fb4e0", 0}, {10, "#62b2e2", 0.55}, {15, "#4cbcd2", 0.66}, {20, "#42c0a0", 0.72},
	{25, "#4fbd78", 0.76}, {30, "#84c257", 0.79}, {35, "#d3c451", 0.82}, {40, "#eaa445", 0.86},
	{45, "#e67a3c", 0.88}, {50, "#d6493f", 0.9}, {55, "#b52f5c", 0.92}, {60, "#a03c9c", 0.94},
	{65, "#b978d6", 0.95}, {70, "#e6c9f5", 0.95},
}

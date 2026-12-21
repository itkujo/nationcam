// Package radar gets weather radar pictures around a place from NOAA
// (DAN-641): NOAA's own MRMS base-reflectivity mosaics, read from the public
// map server the National Weather Service runs.
//
// The place can be a customer's private job site, so NOAA is never told where
// it is. What is asked for is always a whole grid cell (one degree of latitude
// by one of longitude) with a margin around it, the same request for every
// place in that cell, and the picture around the place is cut out here. The
// cache holds those cells, keyed by region, cell and time, and nothing about
// who asked or for which place.
//
// Source is the seam, shaped like places.Provider: noaa.go is the only file
// that knows NOAA's server, Fake is for tests, and Service is what callers
// use.
package radar

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"
)

// Credit is the line shown wherever a picture is.
const Credit = "Radar: NOAA/National Weather Service"

const (
	// HalfMiles is how far a picture reaches from the place at its centre to
	// each side: the 30 mile ring with 10 miles of margin.
	HalfMiles = 40
	// PictureSize is a picture's width and height in pixels.
	PictureSize = 480
	// MilesPerPixel is the scale of a picture, the same in every direction.
	MilesPerPixel = 2.0 * HalfMiles / PictureSize

	// CellDeg is the grid the requests to NOAA are snapped to, in degrees. A
	// cell is about 69 miles north to south and 35 to 65 across in the lower
	// 48 states: thousands of square miles, so the request says no more than
	// "somewhere around this city". It is no larger because the box also has
	// to be fetched and kept: with its margin a cell is about 300 by 300
	// pixels, 100 KB at most in heavy weather.
	CellDeg = 1
	// PixelsPerDegree is NOAA's own grid, 0.01 degree (about 1 km).
	PixelsPerDegree = 100

	// Window is how much of the past a loop covers, and Step how far apart
	// its pictures are. NOAA publishes one about every two minutes.
	Window = time.Hour
	Step   = 5 * time.Minute
	// StaleAfter is the age at which the newest picture is no longer "now":
	// NOAA's feed has stopped, and an old picture would be taken for current.
	StaleAfter = 30 * time.Minute
	// oldestServed is how far behind the newest a picture may be asked for:
	// the loop, and a little for a client holding an older list.
	oldestServed = Window + 30*time.Minute

	// The same sphere lightning.DistanceMi uses, so that a strike and a
	// shower at one place are drawn at one place.
	earthRadiusMi = 3958.7613
)

var (
	// ErrNoCoverage: none of NOAA's mosaics covers the place.
	ErrNoCoverage = errors.New("radar: no mosaic covers this place")
	// ErrNoFrame: there is no picture for exactly that time.
	ErrNoFrame = errors.New("radar: no picture for that time")
	// ErrUnavailable: NOAA could not be asked, did not answer, or its newest
	// picture is too old. Never to be shown as "no rain".
	ErrUnavailable = errors.New("radar: unavailable")
)

// Region is one of NOAA's mosaics. The bounds are the mosaic's own.
type Region struct {
	Name                     string
	South, West, North, East float64
}

// Regions are the mosaics, in the order a place is looked up. The lower 48
// come first: that box also holds the Florida Keys, which the Caribbean's
// touches.
var Regions = []Region{
	{"conus", 20, -130, 55, -60},
	{"alaska", 50, -176, 72, -126},
	{"hawaii", 15, -164, 26, -151},
	{"carib", 10, -90, 25, -60},
	{"guam", 9, 140, 18, 150},
}

// Box is a rectangle of whole degrees.
type Box struct{ South, West, North, East int }

// Cell is what is asked of NOAA for a place: a grid cell with its margin, in
// one region. Every place in the grid cell has the same Cell.
type Cell struct {
	Region string
	Box    Box
}

// Size is the cell's picture in pixels.
func (c Cell) Size() (width, height int) {
	return (c.Box.East - c.Box.West) * PixelsPerDegree, (c.Box.North - c.Box.South) * PixelsPerDegree
}

// lonMargin is the degrees of longitude HalfMiles spans at a latitude.
func lonMargin(lat float64) float64 {
	return latMargin / math.Cos(math.Min(math.Abs(lat)+latMargin, 89)*math.Pi/180)
}

// latMargin is the degrees of latitude HalfMiles spans.
const latMargin = HalfMiles / earthRadiusMi * 180 / math.Pi

// CellFor finds the cell of a place. The margin is worked out from the cell's
// own edges, never from the place, so it gives nothing away.
func CellFor(lat, lng float64) (Cell, error) {
	i := slices.IndexFunc(Regions, func(r Region) bool {
		lm := lonMargin(lat)
		return lat-latMargin >= r.South && lat+latMargin <= r.North && lng-lm >= r.West && lng+lm <= r.East
	})
	if i < 0 { // a NaN lands here too: every comparison with one is false
		return Cell{}, ErrNoCoverage
	}
	south, west := int(math.Floor(lat/CellDeg))*CellDeg, int(math.Floor(lng/CellDeg))*CellDeg
	north, east := south+CellDeg, west+CellDeg
	dLat := int(math.Ceil(latMargin))
	dLon := int(math.Ceil(math.Max(lonMargin(float64(south)), lonMargin(float64(north)))))
	return Cell{Region: Regions[i].Name, Box: Box{South: south - dLat, West: west - dLon, North: north + dLat, East: east + dLon}}, nil
}

// Source is where the mosaics come from.
type Source interface {
	// Times lists the times a region has a picture for, oldest first.
	Times(ctx context.Context, region string) ([]time.Time, error)
	// Frame is the PNG of a cell at one of those times, exactly Size pixels.
	Frame(ctx context.Context, cell Cell, at time.Time) ([]byte, error)
}

// UpstreamError is a request to the source that failed. Reason is one of a
// few fixed words; nothing the source said, and no address, is in it.
type UpstreamError struct {
	Reason     string
	RetryAfter time.Duration // what a 429 asked for, 0 when it did not say
}

func (e *UpstreamError) Error() string { return "radar source: " + e.Reason }

// Loop picks the pictures of a loop from all the times there are: the first of
// each Step in the last Window, and the newest. A step's first picture stays
// its first, so everyone's loops share the same pictures.
func Loop(times []time.Time) []time.Time {
	out := []time.Time{}
	if len(times) == 0 {
		return out
	}
	newest := times[len(times)-1]
	var step time.Time
	for _, t := range times {
		s := t.Truncate(Step)
		first := !s.Equal(step)
		step = s
		if (first && !t.Before(newest.Add(-Window))) || t.Equal(newest) {
			out = append(out, t)
		}
	}
	return out
}

// Shade is one mark of the colour scale.
type Shade struct {
	DBZ   int
	Color string
}

// Scale is the colours of the pictures, read off the legend NOAA publishes
// with the layer (WMS GetLegendGraphic, 500 pixels for -25 to 75 dBZ). The
// colours run into one another between marks and change sharply at 35, 40, 50,
// 60 and 70. Weaker echoes, down to grey, are drawn too.
var Scale = []Shade{
	{0, "#8f97b4"}, {5, "#5f73a7"}, {10, "#4566a4"}, {15, "#5cb1ca"}, {20, "#4bd694"},
	{25, "#0dce13"}, {30, "#0b840e"}, {35, "#216b08"}, {40, "#fddd04"}, {45, "#ecb229"},
	{50, "#f50101"}, {55, "#a30e0f"}, {60, "#fcf1ff"}, {65, "#e574fc"}, {70, "#a300f8"},
}

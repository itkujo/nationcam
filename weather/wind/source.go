// Package wind keeps the wind of now (DAN-652): NOAA's model forecast for the
// hour nearest the present, 10 m above the ground, fetched from NOAA's public
// buckets, decoded with NOAA's own wgrib2 and kept in memory as one picture of
// numbers per model. docs/weather-decoder-trial.md is where the files, grids,
// commands and encoding were tried out.
package wind

import (
	"fmt"
	"time"
)

// Grid is where a picture's points lie: the south-western one, how many, and
// the degrees between two. A longitude goes past 180 rather than below 0.
type Grid struct {
	West, South   float64
	Width, Height int
	Step          float64
}

// Box is an area in degrees.
type Box struct {
	West  float64 `json:"west"`
	South float64 `json:"south"`
	East  float64 `json:"east"`
	North float64 `json:"north"`
}

// Source is one of NOAA's models.
type Source struct {
	ID   string // in addresses
	Name string // as people know it
	// url is where the forecast lies that a run made for so many hours ahead.
	url func(run time.Time, ahead int) string
	// A run starts every so many hours, and is not looked for before lag has
	// passed since.
	every int
	lag   time.Duration
	// furthest is how many hours ahead is still used: enough to do without
	// some missed runs.
	furthest int
	// Stale is how long after its time a picture still passes for now.
	Stale time.Duration
	Grid  Grid
	// Outline runs around the area where every point has a value: its corners
	// as [longitude, latitude], longitudes as the grid's. Without Sparse it is
	// checked on every picture.
	Outline [][2]float64
	// Sparse is a source with no value on land: Outline is only its box.
	Sparse bool
	// fields are what is fetched, in the order the picture is made from.
	fields []string
	// Planes are the picture's parts from top to bottom.
	Planes []Plane
	// planes turns the fields into the planes' values; nil, they are the same.
	planes func(fields []float32, cells int) []float32
	decode func(grib string, g Grid, fields int, run runner) ([]float32, error)
}

// HRRR covers the lower 48 in 3 km squares, with a run every hour. Its own
// grid is a cone, so its edges are bent and the corners of ours have no value.
var HRRR = &Source{
	ID: "hrrr", Name: "HRRR",
	url: func(run time.Time, ahead int) string {
		return fmt.Sprintf("https://noaa-hrrr-bdp-pds.s3.amazonaws.com/hrrr.%s/conus/hrrr.t%02dz.wrfsfcf%02d.grib2", run.Format("20060102"), run.Hour(), ahead)
	},
	every: 1, lag: 50 * time.Minute, furthest: 6, Stale: 3 * time.Hour,
	Grid: Grid{West: 226, South: 21, Width: 1184, Height: 512, Step: 0.0625},
	Outline: [][2]float64{{238, 21.6}, {250, 23.8}, {262.5, 24.6}, {275, 23.8}, {287, 21.6}, {290.6, 34},
		{297, 47}, {287, 50.2}, {262.5, 52.2}, {238, 50.2}, {228, 47}, {234.4, 34}},
	decode: regridded, fields: windFields, Planes: Planes,
}

// GFS covers the world in quarter degrees, with a run every six hours. Kept is
// the part from Guam to Bermuda and from American Samoa to the Arctic.
var GFS = &Source{
	ID: "gfs", Name: "GFS",
	url: func(run time.Time, ahead int) string {
		return fmt.Sprintf("https://noaa-gfs-bdp-pds.s3.amazonaws.com/gfs.%s/%02d/atmos/gfs.t%02dz.pgrb2.0p25.f%03d", run.Format("20060102"), run.Hour(), run.Hour(), ahead)
	},
	every: 6, lag: 3*time.Hour + 30*time.Minute, furthest: 18, Stale: 12 * time.Hour,
	Grid:    Grid{West: 140, South: -15, Width: 640, Height: 361, Step: 0.25},
	Outline: [][2]float64{{140, -15}, {299.75, -15}, {299.75, 75}, {140, 75}},
	decode:  cutOut, fields: windFields, Planes: Planes,
}

// GFSWave is the sea of GFS (DAN-658): its global quarter-degree grid, the
// same part as GFS. Bays, sounds and the Great Lakes have no value in it, nor
// has land. Its directions say where the waves come from (checked against
// buoys in docs/weather-decoder-trial.md); the picture says where they go.
var GFSWave = &Source{
	ID: "gfswave", Name: "GFS-Wave",
	url: func(run time.Time, ahead int) string {
		return fmt.Sprintf("https://noaa-gfs-bdp-pds.s3.amazonaws.com/gfs.%s/%02d/wave/gridded/gfswave.t%02dz.global.0p25.f%03d.grib2", run.Format("20060102"), run.Hour(), run.Hour(), ahead)
	},
	every: 6, lag: 3*time.Hour + 30*time.Minute, furthest: 18, Stale: 12 * time.Hour,
	Grid:    GFS.Grid,
	Outline: GFS.Outline, Sparse: true,
	decode: cutOut, fields: waveFields, Planes: WavePlanes, planes: towards,
}

// step is one forecast: which run made it, for how many hours ahead.
type step struct {
	run   time.Time
	ahead int
}

func (s step) valid() time.Time { return s.run.Add(time.Duration(s.ahead) * time.Hour) }

// steps are the forecasts for the full hour nearest now that may be there, the
// newest run first.
func (s *Source) steps(now time.Time) []step {
	hour := now.UTC().Add(30 * time.Minute).Truncate(time.Hour)
	var out []step
	for ahead := 1; ahead <= s.furthest; ahead++ {
		run := hour.Add(-time.Duration(ahead) * time.Hour)
		if run.Hour()%s.every == 0 && !now.Before(run.Add(s.lag)) {
			out = append(out, step{run, ahead})
		}
	}
	return out
}

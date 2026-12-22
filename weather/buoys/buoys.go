// Package buoys reads what NOAA's buoys measured last (DAN-661): waves, wind
// and the water's temperature, from the National Data Buoy Center's combined
// file of every station's latest observation. Measurements, not a model:
// whoever shows them must say so, and say which buoy, where and when.
//
// Two files, both NDBC's own and both public:
//
//   - data/latest_obs/latest_obs.txt: one line per station, its position and
//     its newest observation (NDBC leaves out any older than two hours). Under
//     100 KB, new about every 5 minutes.
//   - data/stations/station_table.txt: every station's name and kind. Read once
//     a day, only to keep the buoys (tide gauges and shore stations are in the
//     first file too) and to name them.
//
// Nothing is stored: the last good set is held in memory, and a reading older
// than MaxAge is dropped when the list is asked for.
package buoys

import (
	"bufio"
	"errors"
	"html"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MaxAge is how old a reading may be and still be shown as the latest.
const MaxAge = 2 * time.Hour

// ahead is how far past now a reading's time may be: a buoy's clock, or ours.
const ahead = 15 * time.Minute

// Buoy is one buoy and what it measured last, in the units the site shows.
// A value the buoy did not report is absent, never zero. Directions are where
// the wind and the waves come FROM, as NDBC gives them.
type Buoy struct {
	ID   string    `json:"id"`
	Name string    `json:"name,omitempty"`
	Lat  float64   `json:"lat"`
	Lon  float64   `json:"lon"`
	Time time.Time `json:"time"` // of every value below

	WaveHeightFt *float64 `json:"wave_height_ft,omitempty"` // significant height
	WavePeriodS  *float64 `json:"wave_period_s,omitempty"`  // dominant period
	WaveFromDeg  *int     `json:"wave_from_deg,omitempty"`
	WaveFrom     string   `json:"wave_from,omitempty"` // "WNW"
	WindMph      *float64 `json:"wind_mph,omitempty"`
	GustMph      *float64 `json:"gust_mph,omitempty"`
	WindFromDeg  *int     `json:"wind_from_deg,omitempty"`
	WindFrom     string   `json:"wind_from,omitempty"`
	WaterTempF   *float64 `json:"water_temp_f,omitempty"`
}

// Station is what the station table says of one station.
type Station struct {
	Name string
	Kind string // "3-meter foam buoy", "C-MAN Station", ...
}

// IsBuoy says whether the station is a buoy, by its kind.
func (s Station) IsBuoy() bool { return strings.Contains(strings.ToLower(s.Kind), "buoy") }

// The columns read, by the names in the file's header. Their units are on the
// header's second line (m/s, m, sec, degT, degC).
var columns = []string{"STN", "LAT", "LON", "YYYY", "MM", "DD", "hh", "mm", "WDIR", "WSPD", "GST", "WVHT", "DPD", "MWD", "WTMP"}

// ErrHeader is a file that does not start with the header this reads: NDBC
// would have changed its format, and nothing in it is trusted.
var ErrHeader = errors.New("buoys: the latest observations file has no header we know")

// ParseLatest reads latest_obs.txt into buoys, every station and not only the
// buoys, with nothing dropped for its age. Lines that cannot be read are
// skipped and counted.
func ParseLatest(r io.Reader) (out []Buoy, bad int, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), 64*1024)
	at := map[string]int{}
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "#") {
			if len(at) == 0 { // the first line names the columns
				for i, name := range strings.Fields(strings.TrimPrefix(line, "#")) {
					at[name] = i
				}
				for _, c := range columns {
					if _, ok := at[c]; !ok {
						return nil, 0, ErrHeader
					}
				}
			}
			continue
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		if len(at) == 0 {
			return nil, 0, ErrHeader
		}
		f := strings.Fields(line)
		if len(f) != len(at) {
			bad++
			continue
		}
		b, ok := readLine(func(c string) string { return f[at[c]] })
		if !ok {
			bad++
			continue
		}
		out = append(out, b)
	}
	if err := sc.Err(); err != nil {
		return nil, 0, err
	}
	if len(at) == 0 {
		return nil, 0, ErrHeader
	}
	return out, bad, nil
}

func readLine(col func(string) string) (Buoy, bool) {
	id := strings.ToUpper(col("STN"))
	lat, err1 := strconv.ParseFloat(col("LAT"), 64)
	lon, err2 := strconv.ParseFloat(col("LON"), 64)
	if id == "" || errors.Join(err1, err2) != nil || math.Abs(lat) > 90 || math.Abs(lon) > 180 {
		return Buoy{}, false
	}
	var n [5]int
	for i, c := range []string{"YYYY", "MM", "DD", "hh", "mm"} {
		v, err := strconv.Atoi(col(c))
		if err != nil {
			return Buoy{}, false
		}
		n[i] = v
	}
	t := time.Date(n[0], time.Month(n[1]), n[2], n[3], n[4], 0, 0, time.UTC)
	// time.Date accepts 13 o'clock on the 32nd; NDBC never writes it.
	if t.Year() != n[0] || int(t.Month()) != n[1] || t.Day() != n[2] || t.Hour() != n[3] || t.Minute() != n[4] {
		return Buoy{}, false
	}
	b := Buoy{ID: id, Lat: lat, Lon: lon, Time: t}

	// Each value only within what the sea can do; outside, it is a fault and
	// absent. A wave height of 0 is a reading; a period of 0 is not.
	const msToMph, mToFt = 2.2369362920544, 3.280839895
	if v, ok := value(col("WVHT"), 0, 25); ok {
		b.WaveHeightFt = round(v * mToFt)
	}
	if v, ok := value(col("DPD"), 0.5, 40); ok {
		b.WavePeriodS = round(v)
	}
	b.WaveFromDeg, b.WaveFrom = direction(col("MWD"))
	if v, ok := value(col("WSPD"), 0, 90); ok {
		b.WindMph = round(v * msToMph)
	}
	if v, ok := value(col("GST"), 0, 110); ok {
		b.GustMph = round(v * msToMph)
	}
	b.WindFromDeg, b.WindFrom = direction(col("WDIR"))
	if v, ok := value(col("WTMP"), -5, 40); ok {
		b.WaterTempF = round(v*9/5 + 32)
	}
	return b, true
}

// value is a number in [lo, hi]; "MM" (NDBC's "missing") and anything else
// are absent.
func value(s string, lo, hi float64) (float64, bool) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || v < lo || v > hi {
		return 0, false
	}
	return v, true
}

func direction(s string) (*int, string) {
	v, ok := value(s, 0, 360)
	if !ok {
		return nil, ""
	}
	d := int(math.Round(v)) % 360
	return &d, Compass(d)
}

// round is to one decimal, as the site shows them at most.
func round(v float64) *float64 {
	r := math.Round(v*10) / 10
	return &r
}

var points = strings.Fields("N NNE NE ENE E ESE SE SSE S SSW SW WSW W WNW NW NNW")

// Compass is the nearest of the 16 points of the compass to a bearing.
func Compass(deg int) string {
	i := int(math.Round(float64(((deg%360)+360)%360)/22.5)) % 16
	return points[i]
}

// ParseStations reads station_table.txt: "ID|OWNER|TTYPE|HULL|NAME|...".
// Lines that do not have those fields are skipped.
func ParseStations(r io.Reader) (map[string]Station, error) {
	sc := bufio.NewScanner(r)
	// A station's note can be a long run of HTML.
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	out := map[string]Station{}
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.SplitN(line, "|", 6)
		if len(f) < 5 || strings.TrimSpace(f[0]) == "" {
			continue
		}
		out[strings.ToUpper(strings.TrimSpace(f[0]))] = Station{
			Name: strings.TrimSpace(html.UnescapeString(f[4])),
			Kind: strings.TrimSpace(f[2]),
		}
	}
	return out, sc.Err()
}

// Current is the buoys among `all` whose reading is no older than MaxAge at
// `now` and that measured at least one thing shown, named from `stations`,
// in the order of their ids. A station the table does not call a buoy is
// left out.
func Current(all []Buoy, stations map[string]Station, now time.Time) []Buoy {
	var out []Buoy
	for _, b := range all {
		s, ok := stations[b.ID]
		if !ok || !s.IsBuoy() || b.Time.Before(now.Add(-MaxAge)) || b.Time.After(now.Add(ahead)) {
			continue
		}
		if b.WaveHeightFt == nil && b.WavePeriodS == nil && b.WaveFromDeg == nil && b.WindMph == nil &&
			b.GustMph == nil && b.WindFromDeg == nil && b.WaterTempF == nil {
			continue
		}
		b.Name = s.Name
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b Buoy) int { return strings.Compare(a.ID, b.ID) })
	return out
}

package buoys

import "time"

// NewFake is a feed that holds these readings and that table and fetches
// nothing, for tests.
func NewFake(now func() time.Time, readings []Buoy, stations map[string]Station) *Feed {
	f := newFeed(now, "", "")
	f.readings, f.stations = readings, stations
	return f
}

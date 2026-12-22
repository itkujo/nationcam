package basemap

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestTileID(t *testing.T) {
	for _, c := range []struct {
		z    int
		x, y uint32
		want uint64
	}{{0, 0, 0, 0}, {1, 0, 0, 1}, {1, 0, 1, 2}, {1, 1, 1, 3}, {1, 1, 0, 4}, {2, 0, 0, 5}, {12, 3423, 1763, 19078479}} {
		if got := tileID(c.z, c.x, c.y); got != c.want {
			t.Errorf("tileID(%d, %d, %d) = %d, want %d", c.z, c.x, c.y, got, c.want)
		}
	}
}

const span = 40 // tiles each way at zoom 6: more than one directory's worth

func testTiles() map[Address][]byte {
	tiles := map[Address][]byte{{0, 0, 0}: []byte("the world")}
	for x := range span {
		for y := range span {
			tiles[Address{6, x, y}] = fmt.Appendf(nil, "tile %d %d", x, y)
		}
	}
	return tiles
}

// unpacked is Tile with the tile's own words.
func unpacked(m *Map, z, x, y int) (string, error) {
	b, err := m.Tile(z, x, y)
	if err == nil {
		b, err = Unpack(b)
	}
	return string(b), err
}

func TestTile(t *testing.T) {
	m, err := NewFake(testTiles(), [4]float64{-180, -85, 180, 85})
	if err != nil {
		t.Fatal(err)
	}
	if lo, hi := m.Zooms(); lo != 0 || hi != 6 {
		t.Errorf("zooms %d to %d", lo, hi)
	}
	for at, want := range testTiles() {
		if b, err := unpacked(m, at.Z, at.X, at.Y); err != nil || b != string(want) {
			t.Fatalf("%v: %q %v", at, b, err)
		}
	}
	for _, at := range []Address{{6, 50, 50}, {3, 0, 0}, {7, 0, 0}, {-1, 0, 0}, {6, -1, 0}, {6, 0, -1}, {6, 64, 0}, {0, 0, 1}, {60, 0, 0}} {
		if b, err := m.Tile(at.Z, at.X, at.Y); !errors.Is(err, ErrNoTile) {
			t.Errorf("%v: %q %v", at, b, err)
		}
	}
}

// Many readers at once, with fewer directories kept than are read.
func TestTileFromMany(t *testing.T) {
	m, err := NewFake(testTiles(), [4]float64{-180, -85, 180, 85})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for n := range 8 {
		wg.Go(func() {
			for i := range span * span {
				x, y := (i*7+n)%span, i/span
				if b, err := unpacked(m, 6, x, y); err != nil || b != fmt.Sprintf("tile %d %d", x, y) {
					t.Errorf("%d %d: %q %v", x, y, b, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestDirectoriesKeptAreBounded(t *testing.T) {
	b := Encode(testTiles(), [4]float64{})
	a, err := openArchive(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	real := a.root[0]
	for i := range leavesKept { // as many as are kept, read before it
		a.leaves[uint64(1e9)+uint64(i)] = nil
		a.recent = append(a.recent, uint64(1e9)+uint64(i))
	}
	if _, err := a.leaf(real); err != nil {
		t.Fatal(err)
	}
	if len(a.leaves) != leavesKept || len(a.recent) != leavesKept || a.recent[leavesKept-1] != real.off {
		t.Errorf("%d directories kept, %d in order", len(a.leaves), len(a.recent))
	}
}

func TestOpenRefusesWhatItCannotServe(t *testing.T) {
	good := Encode(testTiles(), [4]float64{})
	change := func(at int, v byte) []byte {
		b := bytes.Clone(good)
		b[at] = v
		return b
	}
	dir := t.TempDir()
	for name, b := range map[string][]byte{
		"empty":          {},
		"text":           []byte(strings.Repeat("not a map ", 100)),
		"cut short":      good[:len(good)-1],
		"half a header":  good[:60],
		"older format":   change(7, 2),
		"pictures":       change(99, 2),
		"brotli tiles":   change(98, 3),
		"no zoom levels": change(101, 99),
		"broken index":   change(headerLen+3, 0xff),
	} {
		path := filepath.Join(dir, "x.pmtiles")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path); err == nil {
			t.Errorf("%s was opened", name)
		}
	}
	for _, path := range []string{dir, filepath.Join(dir, "nothing.pmtiles")} {
		if _, err := Open(path); err == nil {
			t.Errorf("%s was opened", path)
		}
	}
}

// The style is what makes a browser ask for things: every address in it must
// be ours, which here means relative to the style's own.
func TestStyleAsksNobodyElse(t *testing.T) {
	m, err := NewFake(testTiles(), [4]float64{-100, 20, -90, 30})
	if err != nil {
		t.Fatal(err)
	}
	var style struct {
		Glyphs  string
		Sprite  any
		Sources map[string]struct {
			Type        string
			URL         string
			Tiles       []string
			MaxZoom     int
			Attribution string
		}
		Metadata map[string]json.RawMessage
		Layers   []struct {
			ID     string
			Type   string
			Source string
			Layout map[string]json.RawMessage
			Paint  map[string]json.RawMessage
		}
	}
	if err := json.Unmarshal(m.Style(), &style); err != nil {
		t.Fatal(err)
	}
	base := style.Sources["base"]
	if len(style.Sources) != 1 || base.URL != "" || base.Type != "vector" || base.MaxZoom != 6 || style.Sprite != nil ||
		len(base.Tiles) != 1 || base.Tiles[0] != "tiles/"+m.Build()+"/{z}/{x}/{y}" || style.Glyphs != "glyphs/{fontstack}/{range}" {
		t.Errorf("style asks for %+v %v %v", style.Sources, style.Glyphs, style.Sprite)
	}
	// Nothing anywhere names another host, but for the credit's own link.
	rest := strings.ReplaceAll(string(m.Style()), "https://www.openstreetmap.org/copyright", "")
	if i := strings.Index(rest, "//"); i >= 0 {
		t.Errorf("an address in the style: ...%s", rest[i:min(len(rest), i+60)])
	}
	if !strings.Contains(base.Attribution, "OpenStreetMap") {
		t.Errorf("credit = %q", base.Attribution)
	}
	var overlayBefore string
	_ = json.Unmarshal(style.Metadata["nationcam:overlay-before"], &overlayBefore)
	overlay := false
	ids := map[string]string{}
	for _, l := range style.Layers {
		ids[l.ID] = l.Type
		overlay = overlay || l.ID == overlayBefore
		if l.Source != "" && l.Source != "base" {
			t.Errorf("%s reads %s", l.ID, l.Source)
		}
		if l.Layout["icon-image"] != nil || l.Paint["fill-pattern"] != nil {
			t.Errorf("%s needs a sprite", l.ID)
		}
		if raw := l.Layout["text-font"]; raw != nil {
			var fonts []string
			if err := json.Unmarshal(raw, &fonts); err != nil || len(fonts) != 1 || !slices.Contains(Fonts, fonts[0]) {
				t.Errorf("%s is written in %s", l.ID, raw)
			}
		}
	}
	if !overlay {
		t.Error("the layer to put weather under is not in the style")
	}

	// The look of the map under a model's colour (DAN-660) names only layers
	// the style has, and the colour goes under the lines it brightens.
	var model struct {
		Before      map[string]string
		Labels      map[string]any
		Lines       map[string]map[string]any
		SwellGround map[string]map[string]any `json:"swell-ground"`
	}
	if err := json.Unmarshal(style.Metadata["nationcam:model"], &model); err != nil {
		t.Fatal(err)
	}
	if len(model.Before) != 2 || len(model.Labels) == 0 || len(model.Lines) == 0 {
		t.Errorf("model look = %+v", model)
	}
	for view, id := range model.Before {
		if _, ok := ids[id]; !ok {
			t.Errorf("%s goes before %q, which is not in the style", view, id)
		}
	}
	for _, set := range []map[string]map[string]any{model.Lines, model.SwellGround} {
		for id := range set {
			if _, ok := ids[id]; !ok {
				t.Errorf("the model look changes %q, which is not in the style", id)
			}
		}
	}
	order := map[string]int{}
	for i, l := range style.Layers {
		order[l.ID] = i
	}
	for id := range model.Lines {
		for view, before := range model.Before {
			if order[id] < order[before] {
				t.Errorf("%s is drawn under the %s colour", id, view)
			}
		}
	}
	if ids["coast"] != "line" {
		t.Error("no coast line")
	}
}

func TestBuildNamesTheData(t *testing.T) {
	one, _ := NewFake(testTiles(), [4]float64{})
	same, _ := NewFake(testTiles(), [4]float64{})
	tiles := testTiles()
	tiles[Address{6, 60, 60}] = []byte("new")
	other, _ := NewFake(tiles, [4]float64{})
	if one.Build() != same.Build() || one.Build() == other.Build() || len(one.Build()) != 8 {
		t.Errorf("builds %s %s %s", one.Build(), same.Build(), other.Build())
	}
}

func TestGlyphs(t *testing.T) {
	for _, font := range Fonts {
		for _, r := range []string{"0-255", "256-511", "512-767", "8192-8447"} {
			if b, err := Glyphs(font, r); err != nil || len(b) < 1000 {
				t.Errorf("%s %s: %d bytes, %v", font, r, len(b), err)
			}
		}
	}
	if b, err := Glyphs(Fonts[0], "19968-20223"); err != nil || len(b) != 0 {
		t.Errorf("letters we have no use for: %d bytes, %v", len(b), err)
	}
	for _, c := range [][2]string{
		{"..", "0-255"}, {"../glyphs/noto-sans-regular", "0-255"}, {"", "0-255"}, {"OFL.txt", "0-255"}, {"Noto Sans Regular", "0-255"},
		{Fonts[0], "../../style"}, {Fonts[0], "0-255.pbf"}, {Fonts[0], "1-256"}, {Fonts[0], "0-511"}, {Fonts[0], "-256--1"}, {Fonts[0], "65536-65791"}, {Fonts[0], ""},
	} {
		if b, err := Glyphs(c[0], c[1]); !errors.Is(err, ErrNoGlyphs) {
			t.Errorf("%q: %d bytes, %v", c, len(b), err)
		}
	}
}

// region.geojson is what the map is cut out by (../fetch.go).
func TestRegionHoldsTheCountry(t *testing.T) {
	raw, err := os.ReadFile("region.geojson")
	if err != nil {
		t.Fatal(err)
	}
	var region struct {
		Type        string
		Coordinates [][][][2]float64
	}
	if err := json.Unmarshal(raw, &region); err != nil || region.Type != "MultiPolygon" {
		t.Fatal(region.Type, err)
	}
	inside := func(lng, lat float64) bool {
		for _, poly := range region.Coordinates {
			in, ring := false, poly[0]
			if ring[0] != ring[len(ring)-1] {
				t.Fatal("a ring is not closed")
			}
			for i := 1; i < len(ring); i++ {
				a, b := ring[i-1], ring[i]
				if (a[1] > lat) != (b[1] > lat) && lng < (b[0]-a[0])*(lat-a[1])/(b[1]-a[1])+a[0] {
					in = !in
				}
			}
			if in {
				return true
			}
		}
		return false
	}
	for name, at := range map[string][2]float64{
		"Key West": {-81.8, 24.55}, "Miami": {-80.13, 25.79}, "Cape Hatteras": {-75.53, 35.25}, "Montauk": {-71.86, 41.07},
		"Nantucket": {-69.96, 41.25}, "Eastport": {-66.99, 44.9}, "Madawaska": {-68.33, 47.35}, "Buffalo": {-78.88, 42.89},
		"Sault Ste. Marie": {-84.35, 46.5}, "Isle Royale": {-88.55, 48.17}, "Angle Inlet": {-95.07, 49.35}, "Blaine": {-122.75, 48.99},
		"Cape Flattery": {-124.71, 48.38}, "Cape Mendocino": {-124.41, 40.44}, "San Diego": {-117.16, 32.72}, "Nogales": {-110.94, 31.34},
		"El Paso": {-106.44, 31.76}, "Big Bend": {-103.25, 29.17}, "Brownsville": {-97.5, 25.9}, "Galveston": {-94.8, 29.3},
		"Port Eads": {-89.16, 29.0}, "Denver": {-104.99, 39.74}, "Chicago": {-87.63, 41.88},
		"Anchorage": {-149.9, 61.22}, "Juneau": {-134.42, 58.3}, "Ketchikan": {-131.65, 55.34}, "Utqiagvik": {-156.79, 71.29},
		"Nome": {-165.41, 64.5}, "Unalaska": {-166.53, 53.87}, "Kodiak": {-152.41, 57.79},
		"Honolulu": {-157.86, 21.31}, "Hilo": {-155.09, 19.71}, "Lihue": {-159.37, 21.98},
		"San Juan": {-66.1, 18.47}, "St. Croix": {-64.7, 17.73}, "Hagatna": {144.75, 13.47}, "Saipan": {145.75, 15.19}, "Pago Pago": {-170.7, -14.28},
	} {
		if !inside(at[0], at[1]) {
			t.Errorf("%s is not on the map", name)
		}
	}
	for name, at := range map[string][2]float64{"Havana": {-82.38, 23.11}, "Mexico City": {-99.13, 19.43}, "Edmonton": {-113.49, 53.55}, "London": {-0.1, 51.5}} {
		if inside(at[0], at[1]) {
			t.Errorf("%s is on the map", name)
		}
	}
}

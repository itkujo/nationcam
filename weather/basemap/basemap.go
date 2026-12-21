// Package basemap serves the ground a map is drawn on (DAN-646): vector tiles
// of OpenStreetMap data out of one file on this server, the letters for its
// labels, and the style that says how it all looks.
//
// Everything is ours to serve, so that a page showing a map asks nobody else:
// a request for a map tile says where someone is looking, and on the member
// pages that is a private job site. The data is public and the same for
// everyone; nothing here knows who asks or why.
//
// The file is not in the repository or the image (it is about 4 GB for the
// United States): the service fetches it onto its volume (../fetch.go).
// Without it there is no map, and whoever shows one falls back.
package basemap

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

// Attribution is what must be readable on or beside every map made with the
// tiles. OpenStreetMap's licence (ODbL) asks for the credit and for the link,
// which leads to the licence.
const (
	Attribution    = "© OpenStreetMap"
	AttributionURL = "https://www.openstreetmap.org/copyright"
)

var (
	// ErrNoTile: the archive has nothing there.
	ErrNoTile = errors.New("basemap: no such tile")
	// ErrNoGlyphs: no such font or range.
	ErrNoGlyphs = errors.New("basemap: no such glyphs")
)

//go:embed style.json
var styleFile []byte

// The letters: Noto Sans as MapLibre glyph files, from protomaps/basemaps-assets
// at commit 028c18f713ba. SIL Open Font License, in glyphs/OFL.txt.
//
//go:embed glyphs
var glyphFiles embed.FS

// Fonts are the font names a style may use.
var Fonts = []string{"noto-sans-regular", "noto-sans-medium", "noto-sans-italic"}

// Map is an open map archive. It is safe for many readers at once.
type Map struct {
	a     *archive
	build string
	style []byte
}

// Open opens the archive at path, for as long as the server runs.
func Open(path string) (*Map, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("not a file")
	}
	var a *archive
	if err == nil {
		a, err = openArchive(f, info.Size())
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	m, err := newMap(a)
	if err != nil {
		f.Close()
	}
	return m, err
}

func newMap(a *archive) (*Map, error) {
	// The header holds the sizes of everything after it, so another extract
	// has another one; it stands for the file in the tiles' addresses, which
	// lets a browser keep a tile for good.
	sum := sha256.Sum256(a.header[:])
	m := &Map{a: a, build: hex.EncodeToString(sum[:4])}
	var style map[string]any
	if err := json.Unmarshal(styleFile, &style); err != nil {
		return nil, fmt.Errorf("style: %w", err)
	}
	// Relative to the style's own address: whichever way a caller reaches the
	// style, the rest is beside it.
	style["glyphs"] = "glyphs/{fontstack}/{range}"
	style["sources"] = map[string]any{"base": map[string]any{
		"type": "vector", "tiles": []string{"tiles/" + m.build + "/{z}/{x}/{y}"},
		"minzoom": a.minZoom, "maxzoom": a.maxZoom, "bounds": a.bounds,
		"attribution": `<a href="` + AttributionURL + `">` + Attribution + `</a>`,
	}}
	var err error
	m.style, err = json.Marshal(style)
	return m, err
}

// Close lets go of the file.
func (m *Map) Close() error {
	if f, ok := m.a.r.(io.Closer); ok {
		return f.Close()
	}
	return nil
}

// Build names this version of the data in the tiles' addresses.
func (m *Map) Build() string { return m.build }

// Style is the MapLibre style as JSON. Its addresses are relative to its own.
func (m *Map) Style() []byte { return m.style }

// Zooms is the range of zoom levels there are tiles for.
func (m *Map) Zooms() (lowest, highest int) { return m.a.minZoom, m.a.maxZoom }

// Tile is one vector tile, gzipped: as the archive holds it, and as nearly
// every browser takes it. The numbers are checked here and only ever compared
// with the archive's own index: none becomes a path.
func (m *Map) Tile(z, x, y int) ([]byte, error) {
	if z < m.a.minZoom || z > m.a.maxZoom || x < 0 || y < 0 || x >= 1<<z || y >= 1<<z {
		return nil, ErrNoTile
	}
	b, err := m.a.tileAt(z, uint32(x), uint32(y))
	if err == nil && b == nil {
		err = ErrNoTile
	}
	return b, err
}

// Glyphs is one range of a font's letters. A range nobody drew letters for is
// an empty answer, not an error: the label is drawn without those letters
// instead of not at all.
func Glyphs(font, span string) ([]byte, error) {
	known := false
	for _, f := range Fonts {
		known = known || f == font
	}
	from, to, ok := strings.Cut(span, "-")
	a, err1 := strconv.Atoi(from)
	b, err2 := strconv.Atoi(to)
	if !known || !ok || err1 != nil || err2 != nil || a < 0 || a%256 != 0 || a > 65280 || b != a+255 {
		return nil, ErrNoGlyphs
	}
	// Built from one of our own names and two numbers, inside the embedded files.
	out, err := glyphFiles.ReadFile(fmt.Sprintf("glyphs/%s/%d-%d.pbf", font, a, b))
	if errors.Is(err, fs.ErrNotExist) {
		return []byte{}, nil
	}
	return out, err
}

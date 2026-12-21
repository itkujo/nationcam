package basemap

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
)

// The reader for a PMTiles v3 archive (https://github.com/protomaps/PMTiles,
// spec/v3): a header of 127 bytes, a root directory, leaf directories and the
// tiles, all in one file. Only what a map of vector tiles needs is here:
// gzip or no compression, one level of leaf directories.

const (
	headerLen = 127
	// A root directory is at most 16 KB by the format. A leaf or a tile larger
	// than this is not one: the largest tile of the US is about 350 KB.
	maxRoot  = 16 << 10
	maxBlob  = 4 << 20
	maxInner = 32 << 20 // the same, unpacked
	// leavesKept bounds the memory of unpacked directories. One covers a
	// contiguous piece of the map, so a viewer needs one or two per zoom.
	leavesKept = 64
)

const (
	noCompression = 1
	gzipped       = 2
	typeMVT       = 1
)

type entry struct {
	id, off uint64
	len     uint32
	run     uint32
}

type archive struct {
	r                io.ReaderAt
	header           [headerLen]byte
	leafOff, dataOff uint64
	leafLen, dataLen uint64
	inner, tile      byte
	minZoom, maxZoom int
	// west, south, east, north, in degrees.
	bounds [4]float64
	root   []entry

	mu     sync.Mutex
	leaves map[uint64][]entry
	recent []uint64 // least recently used first
}

// openArchive reads the header and the root directory, and refuses a file
// that is not a whole archive of vector tiles: a copy cut short fails here,
// not on the first tile past the cut.
func openArchive(r io.ReaderAt, size int64) (*archive, error) {
	a := &archive{r: r, leaves: map[uint64][]entry{}}
	if _, err := r.ReadAt(a.header[:], 0); err != nil {
		return nil, errors.New("too short to be a PMTiles archive")
	}
	h := a.header[:]
	if string(h[:7]) != "PMTiles" || h[7] != 3 {
		return nil, errors.New("not a PMTiles version 3 archive")
	}
	u := func(at int) uint64 { return binary.LittleEndian.Uint64(h[at:]) }
	rootOff, rootLen := u(8), u(16)
	a.leafOff, a.leafLen, a.dataOff, a.dataLen = u(40), u(48), u(56), u(64)
	a.inner, a.tile = h[97], h[98]
	a.minZoom, a.maxZoom = int(h[100]), int(h[101])
	for i := range a.bounds {
		a.bounds[i] = float64(int32(binary.LittleEndian.Uint32(h[102+4*i:]))) / 1e7
	}
	within := func(off, n uint64) bool { return off <= uint64(size) && n <= uint64(size)-off }
	switch {
	case h[99] != typeMVT:
		return nil, errors.New("not vector tiles")
	case (a.inner != gzipped && a.inner != noCompression) || (a.tile != gzipped && a.tile != noCompression):
		return nil, errors.New("compressed in a way this server does not read")
	case a.maxZoom < a.minZoom || a.maxZoom > 24:
		return nil, errors.New("its zoom levels make no sense")
	case rootLen == 0 || rootLen > maxRoot || !within(rootOff, rootLen) || !within(a.leafOff, a.leafLen) || !within(a.dataOff, a.dataLen):
		return nil, errors.New("not complete: the file ends before its data does")
	}
	var err error
	if a.root, err = a.directory(rootOff, rootLen); err != nil {
		return nil, fmt.Errorf("root directory: %w", err)
	}
	return a, nil
}

func (a *archive) blob(off, n uint64, compression byte) ([]byte, error) {
	if n == 0 || n > maxBlob {
		return nil, errors.New("a part of the archive has an impossible size")
	}
	b := make([]byte, n)
	if _, err := a.r.ReadAt(b, int64(off)); err != nil {
		return nil, err
	}
	if compression == noCompression {
		return b, nil
	}
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	out, err := io.ReadAll(io.LimitReader(z, maxInner+1))
	if err == nil && len(out) > maxInner {
		err = errors.New("a part of the archive is too large unpacked")
	}
	return out, err
}

func (a *archive) directory(off, n uint64) ([]entry, error) {
	b, err := a.blob(off, n, a.inner)
	if err != nil {
		return nil, err
	}
	bad := errors.New("broken directory")
	r := bytes.NewReader(b)
	num := func() uint64 {
		v, e := binary.ReadUvarint(r)
		if e != nil {
			err = bad
		}
		return v
	}
	count := num()
	// An entry takes at least four bytes.
	if err != nil || count == 0 || count > uint64(len(b))/4 {
		return nil, bad
	}
	es := make([]entry, count)
	var id uint64
	for i := range es {
		id += num()
		es[i].id = id
	}
	for i := range es {
		es[i].run = uint32(num())
	}
	for i := range es {
		es[i].len = uint32(num())
	}
	for i := range es {
		if v := num(); v > 0 {
			es[i].off = v - 1
		} else if i > 0 {
			es[i].off = es[i-1].off + uint64(es[i-1].len)
		}
	}
	return es, err
}

func (a *archive) leaf(e entry) ([]entry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	es, ok := a.leaves[e.off]
	if ok {
		for i, off := range a.recent {
			if off == e.off {
				a.recent = append(append(a.recent[:i:i], a.recent[i+1:]...), off)
				break
			}
		}
		return es, nil
	}
	if e.off > a.leafLen || uint64(e.len) > a.leafLen-e.off {
		return nil, errors.New("a directory lies outside the archive")
	}
	es, err := a.directory(a.leafOff+e.off, uint64(e.len))
	if err != nil {
		return nil, err
	}
	if len(a.recent) >= leavesKept {
		delete(a.leaves, a.recent[0])
		a.recent = a.recent[1:]
	}
	a.leaves[e.off], a.recent = es, append(a.recent, e.off)
	return es, nil
}

// tileAt is a tile, unpacked; nil when the archive has none there.
func (a *archive) tileAt(z int, x, y uint32) ([]byte, error) {
	id, es := tileID(z, x, y), a.root
	for range 4 { // the format allows few levels; a loop in a broken file ends
		i := sort.Search(len(es), func(i int) bool { return es[i].id > id }) - 1
		if i < 0 {
			return nil, nil
		}
		e := es[i]
		if e.run > 0 {
			if id-e.id >= uint64(e.run) {
				return nil, nil
			}
			if e.off > a.dataLen || uint64(e.len) > a.dataLen-e.off {
				return nil, errors.New("a tile lies outside the archive")
			}
			return a.blob(a.dataOff+e.off, uint64(e.len), a.tile)
		}
		var err error
		if es, err = a.leaf(e); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("directories nested too deeply")
}

// tileID is a tile's place on the format's curve: every zoom level after the
// one before it, and within a level along a Hilbert curve.
func tileID(z int, x, y uint32) uint64 {
	id := (uint64(1)<<(2*z) - 1) / 3
	for s := uint32(1) << z >> 1; s > 0; s >>= 1 {
		rx, ry := x&s, y&s
		var q uint64
		if rx > 0 {
			q = 3
		}
		if ry > 0 {
			q ^= 1
		}
		id += uint64(s) * uint64(s) * q
		x, y = x&(s-1), y&(s-1)
		if ry == 0 {
			if rx > 0 {
				x, y = s-1-x, s-1-y
			}
			x, y = y, x
		}
	}
	return id
}

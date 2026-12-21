package basemap

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"math"
	"slices"
)

// Address is one tile's.
type Address struct{ Z, X, Y int }

// Encode writes a small archive holding tiles, for tests. bounds is west,
// south, east, north. The real one is made with the publisher's own tool.
func Encode(tiles map[Address][]byte, bounds [4]float64) []byte {
	type placed struct {
		id  uint64
		at  Address
		off uint64
		len uint64
	}
	pack := func(b []byte) []byte {
		var out bytes.Buffer
		z := gzip.NewWriter(&out)
		_, _ = z.Write(b)
		_ = z.Close()
		return out.Bytes()
	}
	var ts []placed
	lowest, highest := 24, 0
	for at := range tiles {
		ts = append(ts, placed{id: tileID(at.Z, uint32(at.X), uint32(at.Y)), at: at})
		lowest, highest = min(lowest, at.Z), max(highest, at.Z)
	}
	slices.SortFunc(ts, func(a, b placed) int { return int(int64(a.id) - int64(b.id)) })
	var data bytes.Buffer
	for i := range ts {
		b := pack(tiles[ts[i].at])
		ts[i].off, ts[i].len = uint64(data.Len()), uint64(len(b))
		data.Write(b)
	}
	directory := func(ts []placed, run uint64) []byte {
		b := binary.AppendUvarint(nil, uint64(len(ts)))
		var last uint64
		for _, t := range ts {
			b = binary.AppendUvarint(b, t.id-last)
			last = t.id
		}
		for range ts {
			b = binary.AppendUvarint(b, run)
		}
		for _, t := range ts {
			b = binary.AppendUvarint(b, t.len)
		}
		for i, t := range ts {
			if i > 0 && t.off == ts[i-1].off+ts[i-1].len {
				b = binary.AppendUvarint(b, 0)
			} else {
				b = binary.AppendUvarint(b, t.off+1)
			}
		}
		return pack(b)
	}
	// Always through leaves, as a real archive of any size is.
	var leaves bytes.Buffer
	var roots []placed
	for part := range slices.Chunk(ts, 500) {
		b := directory(part, 1)
		roots = append(roots, placed{id: part[0].id, off: uint64(leaves.Len()), len: uint64(len(b))})
		leaves.Write(b)
	}
	root := directory(roots, 0)

	h := make([]byte, headerLen)
	copy(h, "PMTiles\x03")
	u := func(at int, v int) { binary.LittleEndian.PutUint64(h[at:], uint64(v)) }
	leafOff := headerLen + len(root)
	dataOff := leafOff + leaves.Len()
	u(8, headerLen)
	u(16, len(root))
	u(24, leafOff) // no metadata
	u(40, leafOff)
	u(48, leaves.Len())
	u(56, dataOff)
	u(64, data.Len())
	u(72, len(ts))
	u(80, len(ts))
	u(88, len(ts))
	h[96], h[97], h[98], h[99], h[100], h[101] = 1, gzipped, gzipped, typeMVT, byte(lowest), byte(highest)
	for i, v := range bounds {
		binary.LittleEndian.PutUint32(h[102+4*i:], uint32(int32(math.Round(v*1e7))))
	}
	return slices.Concat(h, root, leaves.Bytes(), data.Bytes())
}

// NewFake is an open map made of tiles, for tests.
func NewFake(tiles map[Address][]byte, bounds [4]float64) (*Map, error) {
	b := Encode(tiles, bounds)
	a, err := openArchive(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, err
	}
	return newMap(a)
}

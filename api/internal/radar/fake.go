package radar

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"sync"
	"time"
)

// Fake is a Source in memory, for tests.
type Fake struct {
	mu sync.Mutex
	// At is the times every region has.
	At []time.Time
	// Err, when set, is what every call answers.
	Err error
	// Paint colours a cell; nil leaves it empty.
	Paint func(cell Cell, lat, lng float64) color.NRGBA
	// Block, when set, is waited for by every Frame.
	Block chan struct{}

	timesCalls int
	cells      []Cell
}

func (f *Fake) Times(context.Context, string) ([]time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.timesCalls++
	return f.At, f.Err
}

func (f *Fake) Frame(ctx context.Context, cell Cell, _ time.Time) ([]byte, error) {
	f.mu.Lock()
	f.cells = append(f.cells, cell)
	err, paint, block := f.Err, f.Paint, f.Block
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	w, h := cell.Size()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	if paint != nil {
		for y := range h {
			for x := range w {
				img.SetNRGBA(x, y, paint(cell,
					float64(cell.Box.North)-(float64(y)+0.5)/PixelsPerDegree,
					float64(cell.Box.West)+(float64(x)+0.5)/PixelsPerDegree))
			}
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Set changes what the next calls answer.
func (f *Fake) Set(times []time.Time, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.At, f.Err = times, err
}

// Calls is how many lists were asked for, and every cell that was.
func (f *Fake) Calls() (times int, cells []Cell) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.timesCalls, append([]Cell(nil), f.cells...)
}

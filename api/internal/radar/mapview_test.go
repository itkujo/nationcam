package radar

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"
	"time"

	"github.com/brandon-relentnet/nationcam/api/internal/lightning"
)

// Every place in a square degree has the same map, in whole degrees, so what
// is asked of NOAA does not say where in it the site is; and the map reaches
// far enough around all of them.
func TestMapAreaHidesThePlace(t *testing.T) {
	want, err := MapArea(29.5, -94.5)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range [][2]float64{{29, -95}, {29.3, -94.8}, {29.999, -94.001}} {
		got, err := MapArea(at[0], at[1])
		if err != nil || got != want {
			t.Errorf("%v: %+v %v", at, got, err)
		}
		b := got.Box
		for _, edge := range [][2]float64{{float64(b.North), at[1]}, {float64(b.South), at[1]}, {at[0], float64(b.West)}, {at[0], float64(b.East)}} {
			if mi := lightning.DistanceMi(at[0], at[1], edge[0], edge[1]); mi < MapReachMi {
				t.Errorf("%v: only %.0f mi to %v", at, mi, edge)
			}
		}
	}
	if other, _ := MapArea(30.1, -94.5); other == want {
		t.Error("the next square degree has the same map")
	}
	// At the mosaic's edge the map ends with it.
	for _, r := range Regions {
		a, err := MapArea(r.South+1.5, r.West+1.5)
		if err != nil || float64(a.Box.South) != r.South || float64(a.Box.West) != r.West {
			t.Errorf("%s: %+v %v", r.Name, a, err)
		}
		// Within what NOAA's server draws and a phone holds.
		mid, _ := MapArea((r.South+r.North)/2, (r.West+r.East)/2)
		if w, h := mid.Size(); w > 2500 || h > 1000 {
			t.Errorf("%s: %d by %d pixels", r.Name, w, h)
		}
	}
	if _, err := MapArea(51.5, -0.1); !errors.Is(err, ErrNoCoverage) {
		t.Errorf("London: %v", err)
	}
}

func hexColor(t *testing.T, s string) color.NRGBA {
	t.Helper()
	c := color.NRGBA{A: 255}
	if _, err := fmt.Sscanf(s, "#%02x%02x%02x", &c.R, &c.G, &c.B); err != nil {
		t.Fatal(s, err)
	}
	return c
}

// The strengths keep NOAA's meaning: each colour of the published scale comes
// back as the strength the scale gives it.
func TestStrengthsMeanWhatNOAAMeans(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, len(Scale)+1, 1))
	for i, s := range Scale {
		img.SetNRGBA(i, 0, hexColor(t, s.Color))
	}
	got, err := strengths(img)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range Scale {
		dbz := MapFloorDBZ + float64(got.GrayAt(i, 0).Y)*MapStepDBZ
		if math.Abs(dbz-float64(s.DBZ)) > 1 {
			t.Errorf("%s is %d dBZ and reads as %.1f", s.Color, s.DBZ, dbz)
		}
	}
	if v := got.GrayAt(len(Scale), 0).Y; v != 0 {
		t.Errorf("no echo reads as %d", v)
	}
	// Along the whole legend, stronger never reads as weaker.
	last := uint8(0)
	for _, m := range legend() {
		if m.v < last || m.v == 0 {
			t.Fatalf("the legend goes from %d to %d", last, m.v)
		}
		last = m.v
	}
}

func TestMapScaleIsAScale(t *testing.T) {
	for i, s := range MapScale {
		hexColor(t, s.Color)
		if s.Opacity < 0 || s.Opacity >= 1 {
			t.Errorf("%d dBZ covers %v of the map", s.DBZ, s.Opacity)
		}
		if i > 0 && (s.DBZ <= MapScale[i-1].DBZ || s.Opacity < MapScale[i-1].Opacity) {
			t.Errorf("%d dBZ after %d", s.DBZ, MapScale[i-1].DBZ)
		}
	}
	if MapScale[0].Opacity != 0 {
		t.Error("the weakest echo appears at once, with an edge")
	}
}

func TestMapPicture(t *testing.T) {
	c := newClock(t0)
	src := &Fake{At: every(t0.Add(-3 * time.Minute))}
	red := hexColor(t, Scale[len(Scale)-2].Color)
	src.Paint = func(_ Cell, lat, lng float64) color.NRGBA {
		if lat > 29 && lat < 30 && lng > -95 && lng < -94 {
			return red
		}
		return color.NRGBA{}
	}
	cache := newMem()
	s := NewService(src, cache, c.now)
	at := src.At[60]
	var first []byte
	for _, place := range [][2]float64{{29.3, -94.8}, {29.9, -94.1}} {
		b, err := s.MapPicture(context.Background(), place[0], place[1], at)
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = b
		} else if !bytes.Equal(b, first) {
			t.Error("two places in one square degree have different maps")
		}
	}
	area, _ := MapArea(29.3, -94.8)
	if _, cells := src.Calls(); len(cells) != 1 || cells[0] != area {
		t.Errorf("asked NOAA for %+v", cells)
	}
	img, err := png.Decode(bytes.NewReader(first))
	if err != nil {
		t.Fatal(err)
	}
	grey, ok := img.(*image.Gray)
	w, h := area.Size()
	if !ok || grey.Bounds() != image.Rect(0, 0, w, h) {
		t.Fatalf("%T %v", img, img.Bounds())
	}
	px := func(lat, lng float64) uint8 {
		return grey.GrayAt(int((lng-float64(area.Box.West))*PixelsPerDegree), int((float64(area.Box.North)-lat)*PixelsPerDegree)).Y
	}
	if px(29.5, -94.5) == 0 || px(28.5, -94.5) != 0 || px(29.5, -93.5) != 0 {
		t.Error("the echo is not where NOAA has it")
	}
	// The other operation's picture of the same time is another entry.
	if _, err := s.Picture(context.Background(), 29.3, -94.8, at); err != nil {
		t.Fatal(err)
	}
	if b, err := s.MapPicture(context.Background(), 29.3, -94.8, at); err != nil || !bytes.Equal(b, first) {
		t.Errorf("after the plain picture: %v", err)
	}
	if _, err := s.MapPicture(context.Background(), 29.3, -94.8, at.Add(time.Second)); !errors.Is(err, ErrNoFrame) {
		t.Errorf("a time not on the list: %v", err)
	}
}

// Colours that are not on the legend mean that NOAA changed them: no numbers
// are read from such a picture, and it is not kept.
func TestUnknownColoursAreRefused(t *testing.T) {
	src := &Fake{At: every(t0.Add(-3 * time.Minute)), Paint: func(Cell, float64, float64) color.NRGBA { return color.NRGBA{255, 0, 200, 255} }}
	cache := newMem()
	s := NewService(src, cache, newClock(t0).now)
	if _, err := s.MapPicture(context.Background(), 29.3, -94.8, src.At[60]); !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v", err)
	}
	for k := range cache.m {
		if len(k) > 9 && k[:9] == "radar:cel" {
			t.Errorf("kept %s", k)
		}
	}
}

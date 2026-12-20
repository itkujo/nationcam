package stamp

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

// photo is a w×h test picture with a pattern, so a pixel that moved shows.
func photo(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 7), uint8(y * 5), uint8((x + y) * 3), 0xff})
		}
	}
	return img
}

var lines = Lines{"North gate", "Wed, Jul 1, 2026 · 9:00 AM CDT", "88°F · Wind S 10 mph", "Model reading for 9:00 AM CDT · Weather data by Open-Meteo.com"}

// The strip goes below: every pixel of the photo is where it was, and the
// canvas is taller by the strip.
func TestRenderKeepsThePhoto(t *testing.T) {
	for _, w := range []int{640, 1920, 4320} {
		src := photo(w, w/2)
		out, err := Render(src, lines)
		if err != nil {
			t.Fatal(err)
		}
		b := out.Bounds()
		if b.Dx() != w || b.Dy() <= w/2 {
			t.Fatalf("w=%d: output %v", w, b)
		}
		for y := 0; y < w/2; y += 7 {
			for x := 0; x < w; x += 7 {
				if out.RGBAAt(x, y) != src.RGBAAt(x, y) {
					t.Fatalf("w=%d: pixel %d,%d changed", w, x, y)
				}
			}
		}
		// Something was drawn in the strip besides the background.
		lit := 0
		for y := w / 2; y < b.Dy(); y++ {
			for x := 0; x < w; x++ {
				if out.RGBAAt(x, y).R > 0x80 {
					lit++
				}
			}
		}
		if lit == 0 {
			t.Errorf("w=%d: no text in the strip", w)
		}
	}
}

// The type grows with the frame: the strip is the same share of a 640px and
// a 4320px frame, and never too small to read.
func TestStripScalesWithWidth(t *testing.T) {
	height := func(w int) int {
		out, err := Render(photo(w, 10), lines)
		if err != nil {
			t.Fatal(err)
		}
		return out.Bounds().Dy() - 10
	}
	small, large := height(640), height(4320)
	ratio := float64(large) / float64(small)
	if ratio < 6 || ratio > 7.5 {
		t.Errorf("strip %dpx at 640, %dpx at 4320: ratio %.2f, want about 6.75", small, large, ratio)
	}
	if TextSize(200) != 12 || TextSize(640) < 13 || TextSize(4320) != 90 {
		t.Errorf("TextSize: %v %v %v", TextSize(200), TextSize(640), TextSize(4320))
	}
}

// No lines, no strip; empty lines take no room.
func TestEmptyLines(t *testing.T) {
	out, _ := Render(photo(640, 100), nil)
	if out.Bounds().Dy() != 100 {
		t.Errorf("no lines: height %d", out.Bounds().Dy())
	}
	a, _ := Render(photo(640, 100), Lines{"A", "B"})
	b, _ := Render(photo(640, 100), Lines{"A", "", "B", ""})
	if a.Bounds() != b.Bounds() {
		t.Errorf("empty lines took room: %v vs %v", a.Bounds(), b.Bounds())
	}
}

// A line too long for a narrow frame is cut with an ellipsis, not drawn past
// the edge.
func TestLongLineIsCut(t *testing.T) {
	long := Lines{"A camera", "word word word word word word word word word word word word word word word word word word word word word word"}
	out, err := Render(photo(320, 50), long)
	if err != nil {
		t.Fatal(err)
	}
	pad := int(TextSize(320) * 0.7)
	for y := 50; y < out.Bounds().Dy(); y++ {
		for x := 320 - pad + 2; x < 320; x++ {
			if out.RGBAAt(x, y) != background {
				t.Fatalf("text drawn in the right margin at %d,%d", x, y)
			}
		}
	}
}

func TestComposeJPEG(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, photo(640, 320), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	in := append([]byte(nil), buf.Bytes()...)
	out, err := Compose(buf.Bytes(), lines)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(in, buf.Bytes()) {
		t.Error("the input was changed")
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 640 || b.Dy() <= 320 {
		t.Errorf("stamped %v", b)
	}
	if _, err := Compose([]byte("not a jpeg"), lines); err == nil {
		t.Error("not a JPEG: no error")
	}
}

// A long line with separators is wrapped onto more lines, not cut.
func TestLongLineWraps(t *testing.T) {
	one, _ := Render(photo(1920, 10), lines)
	narrow, _ := Render(photo(320, 10), lines)
	rows := func(img *image.RGBA, w int) int {
		return (img.Bounds().Dy() - 10 - 2*int(TextSize(w)*0.7)) / int(TextSize(w)*1.4)
	}
	if rows(one, 1920) != 4 || rows(narrow, 320) <= 4 {
		t.Errorf("rows: %d at 1920, %d at 320", rows(one, 1920), rows(narrow, 320))
	}
}

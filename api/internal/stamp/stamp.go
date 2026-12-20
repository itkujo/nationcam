// Package stamp prints a strip of text below a photo: the camera, the date
// and time it was taken and the weather recorded for that moment (DAN-592).
//
// The strip is added under the picture (the canvas grows), so it never
// covers the photo or the NationCam watermark already in it, and its type is
// sized from the frame's width so it reads the same on a 640px and a 4320px
// frame. Pure Go, no CGO: the text is drawn with the Go fonts
// (golang.org/x/image/font/gofont, BSD licence, see FONT-LICENSE).
//
// The package knows nothing of cameras or weather: it is given the lines and
// draws them. What the lines say is decided by the caller (apiv1/stamp.go).
package stamp

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// Lines is what the strip says: the first line in bold, the rest regular,
// top to bottom. Empty lines are skipped.
type Lines []string

// Quality is the JPEG quality of a stamped photo, the same as a watermarked
// still's.
const Quality = 85

var (
	background = color.RGBA{0x10, 0x14, 0x1a, 0xff}
	headColour = color.RGBA{0xff, 0xff, 0xff, 0xff}
	bodyColour = color.RGBA{0xd6, 0xdb, 0xe1, 0xff}
)

var (
	parsed     sync.Once
	regular    *opentype.Font
	bold       *opentype.Font
	parseError error
)

func fonts() (*opentype.Font, *opentype.Font, error) {
	parsed.Do(func() {
		if regular, parseError = opentype.Parse(goregular.TTF); parseError != nil {
			return
		}
		bold, parseError = opentype.Parse(gobold.TTF)
	})
	return regular, bold, parseError
}

// TextSize is the type size, in pixels, for a frame w pixels wide: about 48
// characters of body text across the frame, never under 12px.
func TextSize(w int) float64 {
	s := float64(w) / 48
	if s < 12 {
		s = 12
	}
	return s
}

// Compose decodes a JPEG, adds the strip below it and encodes the result.
// The input is never changed.
func Compose(src []byte, lines Lines) ([]byte, error) {
	img, err := jpeg.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, fmt.Errorf("stamp: decode: %w", err)
	}
	out, err := Render(img, lines)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: Quality}); err != nil {
		return nil, fmt.Errorf("stamp: encode: %w", err)
	}
	return buf.Bytes(), nil
}

// Render draws img with the strip below it. The result is as wide as img and
// taller by the strip's height.
func Render(img image.Image, lines Lines) (*image.RGBA, error) {
	reg, bld, err := fonts()
	if err != nil {
		return nil, fmt.Errorf("stamp: font: %w", err)
	}
	var text []string
	for _, l := range lines {
		if l != "" {
			text = append(text, l)
		}
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	size := TextSize(w)
	pad := int(size * 0.7)
	lineH := int(size * 1.4)

	mk := func(f *opentype.Font, s float64) (font.Face, error) {
		return opentype.NewFace(f, &opentype.FaceOptions{Size: s, DPI: 72, Hinting: font.HintingNone})
	}
	head, err := mk(bld, size*1.08)
	if err != nil {
		return nil, fmt.Errorf("stamp: face: %w", err)
	}
	defer head.Close()
	body, err := mk(reg, size)
	if err != nil {
		return nil, fmt.Errorf("stamp: face: %w", err)
	}
	defer body.Close()

	// Lay the lines out first: a line wider than the frame is wrapped at its
	// " · " separators, so a narrow frame loses nothing.
	type row struct {
		text string
		face font.Face
		col  color.Color
	}
	maxW := fixed.I(w - 2*pad)
	var rows []row
	for i, line := range text {
		face, col := body, color.Color(bodyColour)
		if i == 0 {
			face, col = head, headColour
		}
		d := &font.Drawer{Face: face}
		for _, part := range wrap(d, line, maxW) {
			rows = append(rows, row{fit(d, part, maxW), face, col})
		}
	}
	strip := 0
	if len(rows) > 0 {
		strip = 2*pad + lineH*len(rows)
	}

	out := image.NewRGBA(image.Rect(0, 0, w, h+strip))
	draw.Draw(out, image.Rect(0, 0, w, h), img, b.Min, draw.Src)
	if strip == 0 {
		return out, nil
	}
	draw.Draw(out, image.Rect(0, h, w, h+strip), image.NewUniform(background), image.Point{}, draw.Src)
	for i, r := range rows {
		d := &font.Drawer{Dst: out, Src: image.NewUniform(r.col), Face: r.face}
		// The baseline sits about three quarters down the line's box.
		d.Dot = fixed.P(pad, h+pad+i*lineH+int(float64(lineH)*0.74))
		d.DrawString(r.text)
	}
	return out, nil
}

// sep is where a long line may be broken.
const sep = " · "

// wrap breaks a line wider than max at its separators, greedily; the
// separator at a break is dropped.
func wrap(d *font.Drawer, s string, max fixed.Int26_6) []string {
	if d.MeasureString(s) <= max {
		return []string{s}
	}
	var out []string
	cur := ""
	for _, part := range strings.Split(s, sep) {
		switch {
		case cur == "":
			cur = part
		case d.MeasureString(cur+sep+part) <= max:
			cur += sep + part
		default:
			out = append(out, cur)
			cur = part
		}
	}
	return append(out, cur)
}

// fit shortens a line that is wider than max, ending it with an ellipsis, so
// nothing is drawn past the frame's edge.
func fit(d *font.Drawer, s string, max fixed.Int26_6) string {
	if d.MeasureString(s) <= max {
		return s
	}
	r := []rune(s)
	for len(r) > 0 {
		r = r[:len(r)-1]
		if t := string(r) + "…"; d.MeasureString(t) <= max {
			return t
		}
	}
	return ""
}

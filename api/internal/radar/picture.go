package radar

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"math"
)

// decodeCell reads a cell's PNG. The size is checked before the pixels are
// decoded, so a picture that is not the one asked for costs nothing.
func decodeCell(raw []byte, cell Cell) (*image.NRGBA, error) {
	w, h := cell.Size()
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if cfg.Width != w || cfg.Height != h {
		return nil, errors.New("not the size asked for")
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if n, ok := img.(*image.NRGBA); ok {
		return n, nil
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(out, out.Bounds(), img, img.Bounds().Min, draw.Src)
	return out, nil
}

// around cuts the square around a place out of its cell: the place exactly in
// the middle, north up, the same miles per pixel in every direction. Each
// pixel is the mosaic's own at that distance and bearing (the nearest one,
// never a blend, so no colour appears that NOAA did not publish).
func around(cell Cell, src *image.NRGBA, lat, lng float64) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, PictureSize, PictureSize))
	const rad = math.Pi / 180
	sinLat, cosLat := math.Sincos(lat * rad)
	for y := range PictureSize {
		north := (PictureSize/2 - (float64(y) + 0.5)) * MilesPerPixel
		for x := range PictureSize {
			east := ((float64(x) + 0.5) - PictureSize/2) * MilesPerPixel
			dist := math.Hypot(east, north)
			// Where one ends up that far from the place in that direction.
			sinD, cosD := math.Sincos(dist / earthRadiusMi)
			sinPhi := sinLat*cosD + cosLat*sinD*north/dist
			phi := math.Asin(sinPhi)
			dLng := math.Atan2(east/dist*sinD*cosLat, cosD-sinLat*sinPhi)
			sx := int(math.Floor((lng + dLng/rad - float64(cell.Box.West)) * PixelsPerDegree))
			sy := int(math.Floor((float64(cell.Box.North) - phi/rad) * PixelsPerDegree))
			if !(image.Point{X: sx, Y: sy}).In(src.Rect) {
				continue
			}
			copy(out.Pix[out.PixOffset(x, y):][:4], src.Pix[src.PixOffset(sx, sy):][:4])
		}
	}
	return out
}

package main

import (
	"image"
	"image/color"
	"math"
)

// The icon is drawn here and not kept as a file: every desktop wants another size.

var colors = map[mood]color.NRGBA{
	gray: {0x6b, 0x72, 0x80, 0xff}, green: {0x15, 0x80, 0x3d, 0xff}, yellow: {0xb4, 0x53, 0x09, 0xff}, red: {0xb9, 0x1c, 0x1c, 0xff},
}

// stroke is a line with round ends in a square with sides of length 1.
type stroke struct{ x1, y1, x2, y2 float64 }

const strokeWidth = 0.11

// signs are white on the color: a check mark, an exclamation mark, a cross and a bar.
var signs = map[mood][]stroke{
	green:  {{0.31, 0.51, 0.45, 0.65}, {0.45, 0.65, 0.70, 0.36}},
	yellow: {{0.50, 0.26, 0.50, 0.55}, {0.50, 0.74, 0.50, 0.74}},
	red:    {{0.35, 0.35, 0.65, 0.65}, {0.65, 0.35, 0.35, 0.65}},
	gray:   {{0.32, 0.50, 0.68, 0.50}},
}

// far is the distance of a point from a stroke.
func (s stroke) far(x, y float64) float64 {
	dx, dy := s.x2-s.x1, s.y2-s.y1
	t := 0.0
	if n := dx*dx + dy*dy; n > 0 {
		t = max(0, min(1, ((x-s.x1)*dx+(y-s.y1)*dy)/n))
	}
	return math.Hypot(x-s.x1-t*dx, y-s.y1-t*dy)
}

// draw makes the icon with sides of size pixels: a disk with a sign.
func draw(m mood, size int) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	const parts = 4 // of a pixel in each direction, for smooth edges
	fill := colors[m]
	for y := range size {
		for x := range size {
			disk, sign := 0, 0
			for i := range parts * parts {
				px := (float64(x) + (float64(i%parts)+0.5)/parts) / float64(size)
				py := (float64(y) + (float64(i/parts)+0.5)/parts) / float64(size)
				if math.Hypot(px-0.5, py-0.5) > 0.48 {
					continue
				}
				disk++
				for _, s := range signs[m] {
					if s.far(px, py) < strokeWidth/2 {
						sign++
						break
					}
				}
			}
			if disk == 0 {
				continue
			}
			mix := func(c uint8) uint8 {
				return uint8((int(c)*(disk-sign) + 0xff*sign) / disk) //nolint:gosec // G115: between two bytes
			}
			out.SetNRGBA(x, y, color.NRGBA{R: mix(fill.R), G: mix(fill.G), B: mix(fill.B), A: uint8(disk * 0xff / (parts * parts))}) //nolint:gosec // G115: at most 255
		}
	}
	return out
}

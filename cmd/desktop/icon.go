package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// buildAppIconPNG renders a crisp 64x64 rounded-square AGF emblem PNG in memory.
// When running is true, a glowing emerald status dot is drawn in the bottom-right corner.
func buildAppIconPNG(running bool) []byte {
	const size = 64
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	cx, cy := float64(size-1)/2.0, float64(size-1)/2.0
	half := float64(size)/2.0 - 2.0
	radius := 14.0

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx, fy := float64(x), float64(y)
			dx := math.Abs(fx-cx) - (half - radius)
			dy := math.Abs(fy-cy) - (half - radius)
			ox := math.Max(dx, 0)
			oy := math.Max(dy, 0)
			dist := math.Hypot(ox, oy) + math.Min(math.Max(dx, dy), 0) - radius

			alpha := clamp01(0.5 - dist)
			if alpha <= 0 {
				continue
			}

			// Diagonal Fluent mecha-blue to cyan gradient
			t := clamp01((fx*0.65 + fy*0.85) / (float64(size) * 1.35))
			r := lerp(10, 0, t)
			g := lerp(94, 183, t)
			b := lerp(196, 212, t)

			// Subtle inner top-edge sheen
			if dist > -2.4 && dist < 0 {
				edge := clamp01(1.0 - math.Abs(dist+1.2)/1.2)
				r = lerp(r, 225, edge*0.35)
				g = lerp(g, 245, edge*0.35)
				b = lerp(b, 255, edge*0.35)
			}

			// Geometric chevron / shield core ("A" silhouette)
			nx := (fx - cx) / 18.0
			ny := (fy - cy) / 18.0
			// Outer chevron legs
			legDist := math.Min(
				segDist(nx, ny, 0.0, -0.78, -0.68, 0.72),
				segDist(nx, ny, 0.0, -0.78, 0.68, 0.72),
			)
			barDist := segDist(nx, ny, -0.36, 0.22, 0.36, 0.22)
			glyphDist := math.Min(legDist, barDist) - 0.145
			glyphAlpha := clamp01((0.04 - glyphDist) / 0.08)
			if glyphAlpha > 0 {
				r = lerp(r, 248, glyphAlpha)
				g = lerp(g, 252, glyphAlpha)
				b = lerp(b, 255, glyphAlpha)
			}

			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(math.Round(r)),
				G: uint8(math.Round(g)),
				B: uint8(math.Round(b)),
				A: uint8(math.Round(alpha * 255)),
			})
		}
	}

	if running {
		// Emerald online badge at bottom-right
		bx, by := 51.0, 51.0
		for y := 38; y < size; y++ {
			for x := 38; x < size; x++ {
				d := math.Hypot(float64(x)-bx, float64(y)-by)
				if d <= 11.0 {
					ringA := clamp01(11.0 - d)
					base := img.NRGBAAt(x, y)
					var dr, dg, db float64
					if d <= 7.8 {
						dr, dg, db = 34, 211, 118
					} else {
						dr, dg, db = 11, 18, 29
					}
					img.SetNRGBA(x, y, color.NRGBA{
						R: uint8(math.Round(lerp(float64(base.R), dr, ringA))),
						G: uint8(math.Round(lerp(float64(base.G), dg, ringA))),
						B: uint8(math.Round(lerp(float64(base.B), db, ringA))),
						A: uint8(math.Max(float64(base.A), math.Round(ringA*255))),
					})
				}
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func lerp(a, b, t float64) float64 {
	return a + (b-a)*t
}

func segDist(px, py, ax, ay, bx, by float64) float64 {
	vx, vy := bx-ax, by-ay
	wx, wy := px-ax, py-ay
	c1 := wx*vx + wy*vy
	if c1 <= 0 {
		return math.Hypot(px-ax, py-ay)
	}
	c2 := vx*vx + vy*vy
	if c2 <= c1 {
		return math.Hypot(px-bx, py-by)
	}
	t := c1 / c2
	return math.Hypot(px-(ax+t*vx), py-(ay+t*vy))
}

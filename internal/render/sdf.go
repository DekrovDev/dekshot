package render

import (
	"image"
	"image/color"
	"math"
)

// roundedRectSDF returns signed distance from point (px, py) to rounded rect [x0,y0]-[x1,y1] with radius r.
// Negative values are inside, 0 is on the boundary, positive values are outside.
func roundedRectSDF(px, py, x0, y0, x1, y1, r float64) float64 {
	cx := (x0 + x1) * 0.5
	cy := (y0 + y1) * 0.5
	hw := (x1 - x0) * 0.5
	hh := (y1 - y0) * 0.5
	maxR := math.Min(hw, hh)
	if r > maxR {
		r = maxR
	}
	if r < 0 {
		r = 0
	}
	qx := math.Abs(px-cx) - (hw - r)
	qy := math.Abs(py-cy) - (hh - r)
	dx := math.Max(qx, 0)
	dy := math.Max(qy, 0)
	outside := math.Hypot(dx, dy)
	inside := math.Min(math.Max(qx, qy), 0)
	return outside + inside - r
}

// smoothAlpha maps signed inside-distance v to [0..1] anti-aliased coverage across +-edge.
func smoothAlpha(v, edge float64) float64 {
	if v <= -edge {
		return 0
	}
	if v >= edge {
		return 1
	}
	t := (v + edge) / (2.0 * edge)
	return t * t * (3.0 - 2.0*t)
}

// compositeRoundedShot composites src into dst at dstRect with anti-aliased rounded corners,
// an inner 1px crisp hairline border, and optional outer border / soft glow.
func compositeRoundedShot(
	dst *image.NRGBA,
	src *image.NRGBA,
	dstRect image.Rectangle,
	radius int,
	hairline bool,
	outerWidth int,
	outerColor color.NRGBA,
	glowRadius int,
) {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	if sw <= 0 || sh <= 0 {
		return
	}

	x0 := float64(dstRect.Min.X)
	y0 := float64(dstRect.Min.Y)
	x1 := float64(dstRect.Max.X)
	y1 := float64(dstRect.Max.Y)
	rf := float64(radius)

	expand := outerWidth + glowRadius + 2
	minX := maxInt(0, dstRect.Min.X-expand)
	minY := maxInt(0, dstRect.Min.Y-expand)
	maxX := minInt(dw, dstRect.Max.X+expand)
	maxY := minInt(dh, dstRect.Max.Y+expand)

	const aa = 0.75
	ow := float64(outerWidth)
	gr := float64(glowRadius)

	for y := minY; y < maxY; y++ {
		py := float64(y) + 0.5
		sy := clampInt(y-dstRect.Min.Y, 0, sh-1)
		sRow := sy * src.Stride
		dRow := y * dst.Stride

		for x := minX; x < maxX; x++ {
			px := float64(x) + 0.5
			d := roundedRectSDF(px, py, x0, y0, x1, y1, rf)
			off := dRow + x*4

			// 1) Optional soft outer glow outside border
			if gr > 0 && d > ow-aa {
				distFromBorder := math.Max(0, d-ow)
				if distFromBorder < gr {
					t := 1.0 - distFromBorder/gr
					ga := t * t * 0.52 * (float64(outerColor.A) / 255.0)
					if ga > 0.002 {
						blendNRGBA(dst.Pix[off:off+4], outerColor.R, outerColor.G, outerColor.B, ga)
					}
				}
			}

			// 2) Optional solid outer border [0 .. outerWidth]
			if ow > 0 && d > -aa && d < ow+aa {
				innerCov := smoothAlpha(d, aa)
				outerCov := smoothAlpha(ow-d, aa)
				ba := innerCov * outerCov * (float64(outerColor.A) / 255.0)
				if ba > 0.002 {
					blendNRGBA(dst.Pix[off:off+4], outerColor.R, outerColor.G, outerColor.B, ba)
				}
			}

			// 3) Screenshot body (d <= aa)
			if d < aa {
				cov := smoothAlpha(-d, aa)
				sx := clampInt(x-dstRect.Min.X, 0, sw-1)
				sOff := sRow + sx*4
				sr, sg, sb := src.Pix[sOff], src.Pix[sOff+1], src.Pix[sOff+2]
				sa := (float64(src.Pix[sOff+3]) / 255.0) * cov

				blendNRGBA(dst.Pix[off:off+4], sr, sg, sb, sa)

				// 4) Inner 0.85px ultra-thin crisp hairline contour (-0.85 <= d <= 0)
				if hairline && d > -1.0 && d < aa {
					luma := 0.299*float64(sr) + 0.587*float64(sg) + 0.114*float64(sb)
					rimCov := smoothAlpha(d+0.9, 0.45) * smoothAlpha(-d, 0.45)
					if luma > 185 {
						blendNRGBA(dst.Pix[off:off+4], 23, 23, 27, 0.15*rimCov)
					} else {
						blendNRGBA(dst.Pix[off:off+4], 255, 255, 255, 0.16*rimCov)
					}
				}
			}
		}
	}
}

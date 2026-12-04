package render

import (
	"image"
	"image/color"
	"math"
)

// renderAlphaShadow builds a blurred alpha mask from a rounded rectangle and composites it with color c onto dst.
func compositeShadow(dst *image.NRGBA, rect image.Rectangle, radius int, blurRadius int, offsetY int, c color.NRGBA) {
	if c.A == 0 || blurRadius <= 0 || rect.Empty() {
		return
	}
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	// Work on tight bounding box around the shadow to keep rendering fast even on 4K shots.
	pad := blurRadius*2 + 4
	bx0 := maxInt(0, rect.Min.X-pad)
	by0 := maxInt(0, rect.Min.Y+offsetY-pad)
	bx1 := minInt(dw, rect.Max.X+pad)
	by1 := minInt(dh, rect.Max.Y+offsetY+pad)
	bw, bh := bx1-bx0, by1-by0
	if bw <= 0 || bh <= 0 {
		return
	}

	mask := make([]float64, bw*bh)
	rx0 := float64(rect.Min.X - bx0)
	ry0 := float64(rect.Min.Y + offsetY - by0)
	rx1 := float64(rect.Max.X - bx0)
	ry1 := float64(rect.Max.Y + offsetY - by0)
	rf := float64(radius)

	for y := 0; y < bh; y++ {
		py := float64(y) + 0.5
		row := y * bw
		for x := 0; x < bw; x++ {
			px := float64(x) + 0.5
			d := roundedRectSDF(px, py, rx0, ry0, rx1, ry1, rf)
			if d < 0.75 {
				mask[row+x] = smoothAlpha(-d, 0.75)
			}
		}
	}

	// 3-pass separable box blur approximates a true Gaussian blur in O(bw * bh).
	r := maxInt(1, blurRadius/2)
	tmp := make([]float64, bw*bh)
	for pass := 0; pass < 3; pass++ {
		boxBlurH(mask, tmp, bw, bh, r)
		boxBlurV(tmp, mask, bw, bh, r)
	}

	baseAlpha := float64(c.A) / 255.0
	for y := 0; y < bh; y++ {
		dy := by0 + y
		dRow := dy * dst.Stride
		mRow := y * bw
		for x := 0; x < bw; x++ {
			a := mask[mRow+x] * baseAlpha
			if a <= 0.002 {
				continue
			}
			dx := bx0 + x
			off := dRow + dx*4
			blendNRGBA(dst.Pix[off:off+4], c.R, c.G, c.B, a)
		}
	}
}

func boxBlurH(src, dst []float64, w, h, r int) {
	inv := 1.0 / float64(2*r+1)
	for y := 0; y < h; y++ {
		row := y * w
		var sum float64
		for i := -r; i <= r; i++ {
			sum += src[row+clampInt(i, 0, w-1)]
		}
		for x := 0; x < w; x++ {
			dst[row+x] = sum * inv
			addIdx := clampInt(x+r+1, 0, w-1)
			remIdx := clampInt(x-r, 0, w-1)
			sum += src[row+addIdx] - src[row+remIdx]
		}
	}
}

func boxBlurV(src, dst []float64, w, h, r int) {
	inv := 1.0 / float64(2*r+1)
	for x := 0; x < w; x++ {
		var sum float64
		for i := -r; i <= r; i++ {
			sum += src[clampInt(i, 0, h-1)*w+x]
		}
		for y := 0; y < h; y++ {
			dst[y*w+x] = sum * inv
			addIdx := clampInt(y+r+1, 0, h-1)
			remIdx := clampInt(y-r, 0, h-1)
			sum += src[addIdx*w+x] - src[remIdx*w+x]
		}
	}
}

// blendNRGBA blends straight-alpha (sr, sg, sb, sa in [0..1]) over dst[0..4] (straight NRGBA).
func blendNRGBA(dst []uint8, sr, sg, sb uint8, sa float64) {
	if sa <= 0 {
		return
	}
	if sa >= 1 && dst[3] == 0 {
		dst[0], dst[1], dst[2], dst[3] = sr, sg, sb, 255
		return
	}
	da := float64(dst[3]) / 255.0
	outA := sa + da*(1.0-sa)
	if outA <= 0.0001 {
		dst[0], dst[1], dst[2], dst[3] = 0, 0, 0, 0
		return
	}
	invOut := 1.0 / outA
	r := (float64(sr)*sa + float64(dst[0])*da*(1.0-sa)) * invOut
	g := (float64(sg)*sa + float64(dst[1])*da*(1.0-sa)) * invOut
	b := (float64(sb)*sa + float64(dst[2])*da*(1.0-sa)) * invOut
	dst[0] = uint8(math.Round(clampFloat(r, 0, 255)))
	dst[1] = uint8(math.Round(clampFloat(g, 0, 255)))
	dst[2] = uint8(math.Round(clampFloat(b, 0, 255)))
	dst[3] = uint8(math.Round(clampFloat(outA*255.0, 0, 255)))
}

package render

import (
	"image"
	"image/color"
	"math"
)

// Render applies redactions, frame/border/shadow/gradient styling and returns the finished image.
func Render(src image.Image, opts Options) *image.NRGBA {
	shot := CloneNRGBA(src)
	ApplyRedacts(shot, opts.Redacts)

	sw, sh := shot.Bounds().Dx(), shot.Bounds().Dy()
	if sw <= 0 || sh <= 0 {
		return shot
	}

	preset := ParsePreset(string(opts.Preset))
	if preset == PresetRaw {
		return shot
	}

	radius := clampInt(opts.BorderRadius, 0, minInt(sw, sh)/2)
	shadowBlur := opts.ShadowBlur
	if shadowBlur <= 0 {
		shadowBlur = 18
	}
	shadowAlpha := opts.ShadowAlpha
	if shadowAlpha == 0 {
		shadowAlpha = 115
	}

	switch preset {
	case PresetCrisp:
		margin := shadowBlur + 6
		offsetY := maxInt(3, shadowBlur/4)
		cw := sw + margin*2
		ch := sh + margin*2 + offsetY
		canvas := image.NewNRGBA(image.Rect(0, 0, cw, ch))
		shotRect := image.Rect(margin, margin, margin+sw, margin+sh)
		compositeShadow(canvas, shotRect, radius, shadowBlur, offsetY, color.NRGBA{0, 0, 0, shadowAlpha})
		compositeRoundedShot(canvas, shot, shotRect, radius, true, 0, color.NRGBA{}, 0)
		return canvas

	case PresetFrame:
		bw := maxInt(1, opts.BorderWidth)
		margin := shadowBlur + bw + 6
		offsetY := maxInt(3, shadowBlur/4)
		cw := sw + margin*2
		ch := sh + margin*2 + offsetY
		canvas := image.NewNRGBA(image.Rect(0, 0, cw, ch))
		shotRect := image.Rect(margin, margin, margin+sw, margin+sh)
		compositeShadow(canvas, shotRect, radius, shadowBlur, offsetY, color.NRGBA{0, 0, 0, shadowAlpha})
		compositeRoundedShot(canvas, shot, shotRect, radius, true, bw, opts.BorderColor, 0)
		return canvas

	case PresetGlow:
		bw := maxInt(1, opts.BorderWidth)
		glowR := 18
		margin := glowR + bw + 6
		cw := sw + margin*2
		ch := sh + margin*2
		canvas := image.NewNRGBA(image.Rect(0, 0, cw, ch))
		shotRect := image.Rect(margin, margin, margin+sw, margin+sh)
		compositeRoundedShot(canvas, shot, shotRect, radius, true, bw, opts.BorderColor, glowR)
		return canvas

	case PresetCard:
		pad := maxInt(16, opts.Padding)
		cw := sw + pad*2
		ch := sh + pad*2
		cw, ch = applyAspectRatio(cw, ch, opts.AspectRatio)
		canvas := image.NewNRGBA(image.Rect(0, 0, cw, ch))
		fillDiagonalGradient(canvas, opts.GradientStart, opts.GradientEnd)
		ox := (cw - sw) / 2
		oy := (ch - sh) / 2
		shotRect := image.Rect(ox, oy, ox+sw, oy+sh)
		cardShadow := minInt(shadowBlur+4, maxInt(8, pad-2))
		offsetY := maxInt(4, pad/5)
		compositeShadow(canvas, shotRect, radius, cardShadow, offsetY, color.NRGBA{0, 0, 0, minUint8(220, shadowAlpha+35)})
		compositeRoundedShot(canvas, shot, shotRect, radius, true, 0, color.NRGBA{}, 0)
		return canvas
	}

	return shot
}

// CompositeOpaque flattens an NRGBA image onto a solid RGB background color (useful for legacy CF_DIB paste targets).
func CompositeOpaque(src *image.NRGBA, bg color.NRGBA) *image.NRGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sRow := y * src.Stride
		dRow := y * out.Stride
		for x := 0; x < w; x++ {
			so := sRow + x*4
			do := dRow + x*4
			sa := float64(src.Pix[so+3]) / 255.0
			inv := 1.0 - sa
			out.Pix[do] = uint8(math.Round(float64(src.Pix[so])*sa + float64(bg.R)*inv))
			out.Pix[do+1] = uint8(math.Round(float64(src.Pix[so+1])*sa + float64(bg.G)*inv))
			out.Pix[do+2] = uint8(math.Round(float64(src.Pix[so+2])*sa + float64(bg.B)*inv))
			out.Pix[do+3] = 255
		}
	}
	return out
}

func fillDiagonalGradient(dst *image.NRGBA, c1, c2 color.NRGBA) {
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	denom := float64(maxInt(1, w+h-2))
	for y := 0; y < h; y++ {
		row := y * dst.Stride
		for x := 0; x < w; x++ {
			t := float64(x+y) / denom
			// Subtle smooth curve for softer diagonal transition.
			t = t * t * (3.0 - 2.0*t)
			// Tiny subtle vignette toward edges for richness.
			nx := (float64(x)/float64(maxInt(1, w)) - 0.5) * 2.0
			ny := (float64(y)/float64(maxInt(1, h)) - 0.5) * 2.0
			vig := 1.0 - 0.08*(nx*nx+ny*ny)
			r := (float64(c1.R)*(1-t) + float64(c2.R)*t) * vig
			g := (float64(c1.G)*(1-t) + float64(c2.G)*t) * vig
			b := (float64(c1.B)*(1-t) + float64(c2.B)*t) * vig
			off := row + x*4
			dst.Pix[off] = uint8(clampFloat(r, 0, 255))
			dst.Pix[off+1] = uint8(clampFloat(g, 0, 255))
			dst.Pix[off+2] = uint8(clampFloat(b, 0, 255))
			dst.Pix[off+3] = 255
		}
	}
}

func applyAspectRatio(w, h int, ratio string) (int, int) {
	var target float64
	switch ratio {
	case "16:9":
		target = 16.0 / 9.0
	case "4:3":
		target = 4.0 / 3.0
	case "1:1":
		target = 1.0
	default:
		return w, h
	}
	cur := float64(w) / float64(h)
	if cur < target {
		w = int(math.Ceil(float64(h) * target))
	} else if cur > target {
		h = int(math.Ceil(float64(w) / target))
	}
	return w, h
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minUint8(a, b uint8) uint8 {
	if a < b {
		return a
	}
	return b
}

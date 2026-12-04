package render

import (
	"image"
	"math"
)

// ScaleToFit resizes src cleanly using area averaging (downscale) or bilinear sampling (upscale).
func ScaleToFit(src *image.NRGBA, maxW, maxH int) *image.NRGBA {
	if src == nil || maxW <= 0 || maxH <= 0 {
		return image.NewNRGBA(image.Rect(0, 0, 1, 1))
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	if sw <= 0 || sh <= 0 {
		return image.NewNRGBA(image.Rect(0, 0, 1, 1))
	}
	scale := math.Min(float64(maxW)/float64(sw), float64(maxH)/float64(sh))
	if scale >= 1.0 {
		// Do not bloat tiny captures beyond original size in preview unless needed.
		scale = 1.0
	}
	tw := maxInt(1, int(math.Round(float64(sw)*scale)))
	th := maxInt(1, int(math.Round(float64(sh)*scale)))
	if tw == sw && th == sh {
		return CloneNRGBA(src)
	}
	return ResizeNRGBA(src, tw, th)
}

// ResizeNRGBA resamples src to (tw, th) with area averaging when shrinking so UI text stays sharp.
func ResizeNRGBA(src *image.NRGBA, tw, th int) *image.NRGBA {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	if tw <= 0 || th <= 0 || sw <= 0 || sh <= 0 {
		return image.NewNRGBA(image.Rect(0, 0, maxInt(1, tw), maxInt(1, th)))
	}
	dst := image.NewNRGBA(image.Rect(0, 0, tw, th))
	scaleX := float64(sw) / float64(tw)
	scaleY := float64(sh) / float64(th)

	if scaleX >= 1.0 && scaleY >= 1.0 {
		// Area-average box filter over the footprint mapped into source pixels.
		for y := 0; y < th; y++ {
			sy0 := float64(y) * scaleY
			sy1 := float64(y+1) * scaleY
			iy0 := clampInt(int(math.Floor(sy0)), 0, sh-1)
			iy1 := clampInt(int(math.Ceil(sy1))-1, iy0, sh-1)

			dRow := y * dst.Stride
			for x := 0; x < tw; x++ {
				sx0 := float64(x) * scaleX
				sx1 := float64(x+1) * scaleX
				ix0 := clampInt(int(math.Floor(sx0)), 0, sw-1)
				ix1 := clampInt(int(math.Ceil(sx1))-1, ix0, sw-1)

				var pr, pg, pb, pa, wsum float64
				for sy := iy0; sy <= iy1; sy++ {
					wy := math.Min(float64(sy+1), sy1) - math.Max(float64(sy), sy0)
					if wy <= 0 {
						continue
					}
					sRow := sy * src.Stride
					for sx := ix0; sx <= ix1; sx++ {
						wx := math.Min(float64(sx+1), sx1) - math.Max(float64(sx), sx0)
						if wx <= 0 {
							continue
						}
						w := wx * wy
						off := sRow + sx*4
						a := float64(src.Pix[off+3]) / 255.0
						pr += float64(src.Pix[off]) * a * w
						pg += float64(src.Pix[off+1]) * a * w
						pb += float64(src.Pix[off+2]) * a * w
						pa += a * w
						wsum += w
					}
				}
				dOff := dRow + x*4
				if wsum <= 0 || pa <= 0.0001 {
					dst.Pix[dOff], dst.Pix[dOff+1], dst.Pix[dOff+2], dst.Pix[dOff+3] = 0, 0, 0, 0
					continue
				}
				outA := pa / wsum
				dst.Pix[dOff] = uint8(math.Round(clampFloat(pr/pa, 0, 255)))
				dst.Pix[dOff+1] = uint8(math.Round(clampFloat(pg/pa, 0, 255)))
				dst.Pix[dOff+2] = uint8(math.Round(clampFloat(pb/pa, 0, 255)))
				dst.Pix[dOff+3] = uint8(math.Round(clampFloat(outA*255.0, 0, 255)))
			}
		}
		return dst
	}

	// Bilinear fallback for upscaling.
	for y := 0; y < th; y++ {
		fy := (float64(y)+0.5)*scaleY - 0.5
		y0 := clampInt(int(math.Floor(fy)), 0, sh-1)
		y1 := clampInt(y0+1, 0, sh-1)
		wy := clampFloat(fy-float64(y0), 0, 1)

		dRow := y * dst.Stride
		for x := 0; x < tw; x++ {
			fx := (float64(x)+0.5)*scaleX - 0.5
			x0 := clampInt(int(math.Floor(fx)), 0, sw-1)
			x1 := clampInt(x0+1, 0, sw-1)
			wx := clampFloat(fx-float64(x0), 0, 1)

			c00 := src.Pix[y0*src.Stride+x0*4 : y0*src.Stride+x0*4+4]
			c10 := src.Pix[y0*src.Stride+x1*4 : y0*src.Stride+x1*4+4]
			c01 := src.Pix[y1*src.Stride+x0*4 : y1*src.Stride+x0*4+4]
			c11 := src.Pix[y1*src.Stride+x1*4 : y1*src.Stride+x1*4+4]

			w00 := (1 - wx) * (1 - wy)
			w10 := wx * (1 - wy)
			w01 := (1 - wx) * wy
			w11 := wx * wy

			dOff := dRow + x*4
			for ch := 0; ch < 4; ch++ {
				v := float64(c00[ch])*w00 + float64(c10[ch])*w10 + float64(c01[ch])*w01 + float64(c11[ch])*w11
				dst.Pix[dOff+ch] = uint8(math.Round(clampFloat(v, 0, 255)))
			}
		}
	}
	return dst
}

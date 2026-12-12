package render

import (
	"image"
	"image/color"
	"math"
)

// CloneNRGBA returns an independent *image.NRGBA copy with 0,0 origin.
func CloneNRGBA(src image.Image) *image.NRGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	if srcNRGBA, ok := src.(*image.NRGBA); ok && srcNRGBA.Stride == w*4 && b.Min.X == 0 && b.Min.Y == 0 {
		copy(dst.Pix, srcNRGBA.Pix)
		return dst
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(src.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			dst.SetNRGBA(x, y, c)
		}
	}
	return dst
}

// CropNRGBA returns a copy of src restricted to r (clamped to src bounds).
func CropNRGBA(src *image.NRGBA, r image.Rectangle) *image.NRGBA {
	if src == nil {
		return nil
	}
	r = r.Intersect(src.Bounds())
	if r.Empty() {
		return image.NewNRGBA(image.Rect(0, 0, 1, 1))
	}
	dst := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := 0; y < r.Dy(); y++ {
		srcOff := src.PixOffset(r.Min.X, r.Min.Y+y)
		copy(dst.Pix[y*dst.Stride:(y+1)*dst.Stride], src.Pix[srcOff:srcOff+r.Dx()*4])
	}
	return dst
}

// ApplyRedacts obscures normalized regions on dst in-place.
func ApplyRedacts(dst *image.NRGBA, rects []RedactRect) {
	if dst == nil || len(rects) == 0 {
		return
	}
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return
	}
	for _, rr := range rects {
		x0 := clampInt(int(math.Round(math.Min(rr.X0, rr.X1)*float64(w))), 0, w)
		y0 := clampInt(int(math.Round(math.Min(rr.Y0, rr.Y1)*float64(h))), 0, h)
		x1 := clampInt(int(math.Round(math.Max(rr.X0, rr.X1)*float64(w))), 0, w)
		y1 := clampInt(int(math.Round(math.Max(rr.Y0, rr.Y1)*float64(h))), 0, h)
		if x1-x0 < 2 || y1-y0 < 2 {
			continue
		}
		if rr.Mode == RedactBlur {
			blurRegion(dst, x0, y0, x1, y1, maxInt(6, minInt(x1-x0, y1-y0)/6))
		} else if rr.Mode == RedactSolid {
			fillRegion(dst, x0, y0, x1, y1)
		} else {
			block := maxInt(8, minInt(16, minInt(x1-x0, y1-y0)/3))
			pixelateRegion(dst, x0, y0, x1, y1, block)
		}
	}
}

// fillRegion replaces a region with fully opaque black so no original signal remains.
func fillRegion(img *image.NRGBA, x0, y0, x1, y1 int) {
	for y := y0; y < y1; y++ {
		row := y * img.Stride
		for x := x0; x < x1; x++ {
			i := row + x*4
			img.Pix[i] = 0
			img.Pix[i+1] = 0
			img.Pix[i+2] = 0
			img.Pix[i+3] = 255
		}
	}
}

func pixelateRegion(img *image.NRGBA, x0, y0, x1, y1, block int) {
	if block < 2 {
		block = 2
	}
	for by := y0; by < y1; by += block {
		bh := minInt(by+block, y1)
		for bx := x0; bx < x1; bx += block {
			bw := minInt(bx+block, x1)
			var sr, sg, sb, sa, count int
			for y := by; y < bh; y++ {
				row := y * img.Stride
				for x := bx; x < bw; x++ {
					i := row + x*4
					sr += int(img.Pix[i])
					sg += int(img.Pix[i+1])
					sb += int(img.Pix[i+2])
					sa += int(img.Pix[i+3])
					count++
				}
			}
			if count == 0 {
				continue
			}
			r := uint8(sr / count)
			g := uint8(sg / count)
			b := uint8(sb / count)
			a := uint8(sa / count)
			for y := by; y < bh; y++ {
				row := y * img.Stride
				for x := bx; x < bw; x++ {
					i := row + x*4
					img.Pix[i] = r
					img.Pix[i+1] = g
					img.Pix[i+2] = b
					img.Pix[i+3] = a
				}
			}
		}
	}
}

func blurRegion(img *image.NRGBA, x0, y0, x1, y1, radius int) {
	rw, rh := x1-x0, y1-y0
	if rw <= 0 || rh <= 0 {
		return
	}
	if radius > 24 {
		radius = 24
	}
	if radius < 2 {
		radius = 2
	}
	tmp := make([]uint8, rw*rh*4)
	buf := make([]uint8, rw*rh*4)
	for y := 0; y < rh; y++ {
		srcOff := (y0+y)*img.Stride + x0*4
		copy(buf[y*rw*4:(y+1)*rw*4], img.Pix[srcOff:srcOff+rw*4])
	}
	for pass := 0; pass < 3; pass++ {
		// Horizontal
		for y := 0; y < rh; y++ {
			for x := 0; x < rw; x++ {
				var sr, sg, sb, sa, cnt int
				lx0 := maxInt(0, x-radius)
				lx1 := minInt(rw-1, x+radius)
				for k := lx0; k <= lx1; k++ {
					i := (y*rw + k) * 4
					sr += int(buf[i])
					sg += int(buf[i+1])
					sb += int(buf[i+2])
					sa += int(buf[i+3])
					cnt++
				}
				o := (y*rw + x) * 4
				tmp[o] = uint8(sr / cnt)
				tmp[o+1] = uint8(sg / cnt)
				tmp[o+2] = uint8(sb / cnt)
				tmp[o+3] = uint8(sa / cnt)
			}
		}
		// Vertical
		for y := 0; y < rh; y++ {
			ly0 := maxInt(0, y-radius)
			ly1 := minInt(rh-1, y+radius)
			for x := 0; x < rw; x++ {
				var sr, sg, sb, sa, cnt int
				for k := ly0; k <= ly1; k++ {
					i := (k*rw + x) * 4
					sr += int(tmp[i])
					sg += int(tmp[i+1])
					sb += int(tmp[i+2])
					sa += int(tmp[i+3])
					cnt++
				}
				o := (y*rw + x) * 4
				buf[o] = uint8(sr / cnt)
				buf[o+1] = uint8(sg / cnt)
				buf[o+2] = uint8(sb / cnt)
				buf[o+3] = uint8(sa / cnt)
			}
		}
	}
	for y := 0; y < rh; y++ {
		dstOff := (y0+y)*img.Stride + x0*4
		copy(img.Pix[dstOff:dstOff+rw*4], buf[y*rw*4:(y+1)*rw*4])
	}
}

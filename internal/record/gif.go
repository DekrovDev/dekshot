package record

import (
	"fmt"
	"image"
	"image/color"
	"image/color/palette"
	"image/draw"
	"image/gif"
	"os"
	"path/filepath"
)

// EncodeGIF writes a looping animated GIF from NRGBA frames, scaling down proportionally if wider than maxWidth.
func EncodeGIF(outPath string, frames []*image.NRGBA, delayCs []int, maxWidth int) error {
	if len(frames) == 0 {
		return fmt.Errorf("no frames to encode")
	}
	if maxWidth <= 0 {
		maxWidth = 800
	}

	anim := &gif.GIF{
		LoopCount: 0,
	}

	var firstBounds image.Rectangle
	for i, frame := range frames {
		if frame == nil || frame.Bounds().Dx() <= 0 || frame.Bounds().Dy() <= 0 {
			continue
		}
		scaled := downscaleNRGBA(frame, maxWidth)
		b := scaled.Bounds()
		if len(anim.Image) == 0 {
			firstBounds = b
			anim.Config = image.Config{
				ColorModel: color.Palette(palette.Plan9),
				Width:      b.Dx(),
				Height:     b.Dy(),
			}
		} else if b != firstBounds {
			// Ensure uniform canvas bounds for valid GIF playback across browsers and Telegram.
			uniform := image.NewNRGBA(firstBounds)
			draw.Draw(uniform, firstBounds, scaled, b.Min, draw.Src)
			scaled = uniform
		}

		palImg := image.NewPaletted(firstBounds, palette.Plan9)
		draw.FloydSteinberg.Draw(palImg, firstBounds, scaled, image.Point{})

		d := 8 // ~12.5 FPS fallback (80ms)
		if i < len(delayCs) && delayCs[i] >= 2 {
			d = delayCs[i]
		}
		anim.Image = append(anim.Image, palImg)
		anim.Delay = append(anim.Delay, d)
		anim.Disposal = append(anim.Disposal, gif.DisposalNone)
	}

	if len(anim.Image) == 0 {
		return fmt.Errorf("no valid frames to encode")
	}

	dir := filepath.Dir(outPath)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	tmp, err := os.CreateTemp(dir, "dekshot-gif-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpName)
		}
	}()

	if err := gif.EncodeAll(tmp, anim); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Remove(outPath)
	if err := os.Rename(tmpName, outPath); err != nil {
		return err
	}
	cleanupTmp = false
	return nil
}

func downscaleNRGBA(src *image.NRGBA, maxWidth int) *image.NRGBA {
	w := src.Bounds().Dx()
	h := src.Bounds().Dy()
	if maxWidth <= 0 || w <= maxWidth {
		if src.Bounds().Min == (image.Point{}) {
			return src
		}
		out := image.NewNRGBA(image.Rect(0, 0, w, h))
		draw.Draw(out, out.Bounds(), src, src.Bounds().Min, draw.Src)
		return out
	}

	dstW := maxWidth
	dstH := int(float64(h) * (float64(dstW) / float64(w)))
	if dstH < 2 {
		dstH = 2
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	xRatio := float64(w) / float64(dstW)
	yRatio := float64(h) / float64(dstH)

	for dy := 0; dy < dstH; dy++ {
		sy0 := int(float64(dy) * yRatio)
		sy1 := int(float64(dy+1) * yRatio)
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		if sy1 > h {
			sy1 = h
		}
		for dx := 0; dx < dstW; dx++ {
			sx0 := int(float64(dx) * xRatio)
			sx1 := int(float64(dx+1) * xRatio)
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			if sx1 > w {
				sx1 = w
			}
			var rSum, gSum, bSum, count uint32
			for sy := sy0; sy < sy1; sy++ {
				rowOff := (src.Bounds().Min.Y+sy-src.Bounds().Min.Y)*src.Stride + src.Bounds().Min.X*4
				for sx := sx0; sx < sx1; sx++ {
					off := rowOff + sx*4
					rSum += uint32(src.Pix[off])
					gSum += uint32(src.Pix[off+1])
					bSum += uint32(src.Pix[off+2])
					count++
				}
			}
			if count == 0 {
				count = 1
			}
			dst.SetNRGBA(dx, dy, color.NRGBA{
				R: uint8(rSum / count),
				G: uint8(gSum / count),
				B: uint8(bSum / count),
				A: 255,
			})
		}
	}
	return dst
}

package render

import (
	"image"
	"image/color"
	"testing"
)

func makeCheckerImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 {
				img.SetNRGBA(x, y, color.NRGBA{R: 25, G: 30, B: 45, A: 255})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{R: 235, G: 240, B: 250, A: 255})
			}
		}
	}
	return img
}

func TestRenderPresets(t *testing.T) {
	src := makeCheckerImage(160, 100)

	// Raw preserves exact dimensions and corners.
	raw := Render(src, Options{Preset: PresetRaw})
	if raw.Bounds().Dx() != 160 || raw.Bounds().Dy() != 100 {
		t.Fatalf("raw size = %v, want 160x100", raw.Bounds())
	}
	if raw.NRGBAAt(0, 0).A != 255 {
		t.Fatalf("raw corner alpha = %d, want 255", raw.NRGBAAt(0, 0).A)
	}

	// Crisp adds margin + transparent corners + shadow.
	opts := DefaultOptions()
	opts.Preset = PresetCrisp
	crisp := Render(src, opts)
	if crisp.Bounds().Dx() <= 160 || crisp.Bounds().Dy() <= 100 {
		t.Fatalf("crisp should add shadow margins, got %v", crisp.Bounds())
	}
	if crisp.NRGBAAt(0, 0).A != 0 {
		t.Fatalf("expected transparent outer corner in crisp, got alpha %d", crisp.NRGBAAt(0, 0).A)
	}
	center := crisp.NRGBAAt(crisp.Bounds().Dx()/2, crisp.Bounds().Dy()/2)
	if center.A != 255 {
		t.Fatalf("expected opaque center pixel in crisp, got alpha %d", center.A)
	}

	// Card produces opaque gradient background and respects 16:9 aspect ratio.
	opts.Preset = PresetCard
	opts.AspectRatio = "16:9"
	card := Render(src, opts)
	if card.NRGBAAt(0, 0).A != 255 {
		t.Fatalf("card background should be opaque, got alpha %d", card.NRGBAAt(0, 0).A)
	}
	ratio := float64(card.Bounds().Dx()) / float64(card.Bounds().Dy())
	if ratio < 1.75 || ratio > 1.80 {
		t.Fatalf("card 16:9 ratio = %.3f, want ~1.778", ratio)
	}

	// Frame draws colored border around rounded shot.
	opts.Preset = PresetFrame
	opts.AspectRatio = "auto"
	opts.BorderWidth = 3
	opts.BorderColor = color.NRGBA{R: 255, G: 0, B: 128, A: 255}
	frame := Render(src, opts)
	margin := opts.ShadowBlur + opts.BorderWidth + 6
	borderPx := frame.NRGBAAt(margin-2, margin+50)
	if borderPx.R < 180 || borderPx.B < 80 || borderPx.A < 200 {
		t.Fatalf("expected colored frame border pixel, got %+v", borderPx)
	}

	// Glow emits colored translucent halo.
	opts.Preset = PresetGlow
	glow := Render(src, opts)
	if glow.Bounds().Dx() <= 160 {
		t.Fatalf("expected glow margin, got %v", glow.Bounds())
	}
}

func TestApplyRedacts(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			// Fine stripes inside [20..80) to test pixelation/blurring.
			if (x+y)%2 == 0 {
				img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 0, B: 0, A: 255})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 255, A: 255})
			}
		}
	}
	origCorner := img.NRGBAAt(5, 5)
	ApplyRedacts(img, []RedactRect{
		{X0: 0.2, Y0: 0.2, X1: 0.8, Y1: 0.8, Mode: RedactPixelate},
	})
	if img.NRGBAAt(5, 5) != origCorner {
		t.Fatalf("outside redact region modified: got %+v want %+v", img.NRGBAAt(5, 5), origCorner)
	}
	mid := img.NRGBAAt(50, 50)
	if mid.R < 80 || mid.B < 80 {
		t.Fatalf("expected averaged pixelated color near purple, got %+v", mid)
	}
}

func TestScaleToFitAndParseHex(t *testing.T) {
	src := makeCheckerImage(400, 200)
	scaled := ScaleToFit(src, 100, 100)
	if scaled.Bounds().Dx() != 100 || scaled.Bounds().Dy() != 50 {
		t.Fatalf("scaled size = %v, want 100x50", scaled.Bounds())
	}
	c := ParseHexColor("#5B8CFF", color.NRGBA{})
	if c.R != 0x5B || c.G != 0x8C || c.B != 0xFF || c.A != 255 {
		t.Fatalf("ParseHexColor failed: %+v", c)
	}
}

//go:build windows

package win

import (
	"fmt"
	"image"
	"image/color"
	"math"

	"github.com/DekrovDev/dekshot/internal/render"
)

type hitRegion struct {
	ID   string
	Rect image.Rectangle
}

type cardLayout struct {
	Width     int
	Height    int
	Pad       int
	ImageArea image.Rectangle
	ResizeTL  image.Rectangle
	ResizeTR  image.Rectangle
	ResizeBL  image.Rectangle
	ResizeBR  image.Rectangle
}

type barLayout struct {
	Width    int
	Height   int
	PillRect image.Rectangle
	Buttons  []hitRegion
}

type gripCandidate struct {
	Edge string
	Rect image.Rectangle // screen coordinates
	Dist float64
}

// computeCardLayout builds a tight, borderless-when-idle screenshot card with 4 free corner resize zones.
func computeCardLayout(rendered *image.NRGBA, cardWidth int, scale float64) cardLayout {
	rw, rh := 160, 100
	if rendered != nil && rendered.Bounds().Dx() > 0 && rendered.Bounds().Dy() > 0 {
		rw = rendered.Bounds().Dx()
		rh = rendered.Bounds().Dy()
	}
	return computeCardLayoutDims(rw, rh, cardWidth, scale)
}

func computeCardLayoutDims(rw, rh, cardWidth int, scale float64) cardLayout {
	if cardWidth < 100 {
		cardWidth = 175
	}
	pad := int(math.Round(8 * scale))
	if pad < 6 {
		pad = 6
	}

	targetImgW := int(math.Round(float64(cardWidth) * scale))
	maxImgH := int(math.Round(float64(targetImgW) * 0.92))
	if maxImgH < int(math.Round(90*scale)) {
		maxImgH = int(math.Round(90 * scale))
	}

	if rw <= 0 || rh <= 0 {
		rw, rh = 160, 100
	}
	fitScale := math.Min(float64(targetImgW)/float64(rw), float64(maxImgH)/float64(rh))
	if fitScale > 1.0 && targetImgW <= rw {
		fitScale = 1.0
	}
	imgW := maxIntWin(int(math.Round(96*scale)), int(math.Round(float64(rw)*fitScale)))
	imgH := maxIntWin(int(math.Round(60*scale)), int(math.Round(float64(rh)*fitScale)))

	w := imgW + pad*2
	h := imgH + pad*2
	imgRect := image.Rect(pad, pad, pad+imgW, pad+imgH)

	rz := int(math.Round(14 * scale))
	halfR := rz / 2
	resizeTL := image.Rect(imgRect.Min.X-halfR-2, imgRect.Min.Y-halfR-2, imgRect.Min.X+halfR+2, imgRect.Min.Y+halfR+2)
	resizeTR := image.Rect(imgRect.Max.X-halfR-2, imgRect.Min.Y-halfR-2, imgRect.Max.X+halfR+2, imgRect.Min.Y+halfR+2)
	resizeBL := image.Rect(imgRect.Min.X-halfR-2, imgRect.Max.Y-halfR-2, imgRect.Min.X+halfR+2, imgRect.Max.Y+halfR+2)
	resizeBR := image.Rect(imgRect.Max.X-halfR-2, imgRect.Max.Y-halfR-2, imgRect.Max.X+halfR+2, imgRect.Max.Y+halfR+2)

	return cardLayout{
		Width:     w,
		Height:    h,
		Pad:       pad,
		ImageArea: imgRect,
		ResizeTL:  resizeTL,
		ResizeTR:  resizeTR,
		ResizeBL:  resizeBL,
		ResizeBR:  resizeBR,
	}
}

// computeActionBarLayout builds the standalone floating Ghost UI toolbar pill that lives outside below the card.
func computeActionBarLayout(scale float64, showDockBtn bool, isVideo bool) barLayout {
	var btnIDs []string
	if isVideo {
		btnIDs = []string{"copy", "gif", "open"}
	} else {
		btnIDs = []string{"copy", "style", "blur", "save"}
	}
	if showDockBtn {
		btnIDs = append(btnIDs, "dock")
	}
	btnIDs = append(btnIDs, "close")

	btnW := int(math.Round(22 * scale))
	btnH := int(math.Round(18 * scale))
	gap := int(math.Round(3 * scale))
	padX := int(math.Round(5 * scale))
	padY := int(math.Round(4 * scale))

	pillW := len(btnIDs)*btnW + (len(btnIDs)-1)*gap + padX*2
	pillH := btnH + padY*2
	extraTipH := int(math.Round(20 * scale))

	pillRect := image.Rect(2, 2, 2+pillW, 2+pillH)
	btns := make([]hitRegion, 0, len(btnIDs))
	bx := pillRect.Min.X + padX
	by := pillRect.Min.Y + padY
	for _, id := range btnIDs {
		btns = append(btns, hitRegion{
			ID:   id,
			Rect: image.Rect(bx, by, bx+btnW, by+btnH),
		})
		bx += btnW + gap
	}

	return barLayout{
		Width:    pillW + 4,
		Height:   pillH + 4 + extraTipH,
		PillRect: pillRect,
		Buttons:  btns,
	}
}

// computeGripCandidates mirrors GhostHandles.cs Geometry.Grips:
// places a single movable capsule 2px OUTSIDE each eligible edge, tracking the pointer along that edge
// while keeping the 14px corners completely free for resizing.
func computeGripCandidates(imgScreen, barPillScreen image.Rectangle, barActive bool, work image.Rectangle, pt image.Point, scale float64) []gripCandidate {
	thickness := maxIntWin(10, int(math.Round(12*scale)))
	length := maxIntWin(36, int(math.Round(88*scale)))
	gap := maxIntWin(2, int(math.Round(3*scale)))
	corner := maxIntWin(12, int(math.Round(14*scale)))

	edges := []string{"top", "left", "right", "bottom"}
	out := make([]gripCandidate, 0, 4)

	for _, edge := range edges {
		var r image.Rectangle

		switch edge {
		case "left", "right":
			cross := imgScreen.Min.X - gap - thickness
			if edge == "right" {
				cross = imgScreen.Max.X + gap
			}
			if cross < work.Min.X || cross+thickness > work.Max.X {
				continue
			}
			start := maxIntWin(imgScreen.Min.Y+corner, work.Min.Y)
			end := minIntWin(imgScreen.Max.Y-corner, work.Max.Y)
			if end-start < thickness*2 {
				continue
			}
			sz := minIntWin(length, end-start)
			along := clampIntWin(pt.Y-sz/2, start, end-sz)
			r = image.Rect(cross, along, cross+thickness, along+sz)

		case "top", "bottom":
			var cross int
			if edge == "top" {
				cross = imgScreen.Min.Y - gap - thickness
			} else {
				baseY := imgScreen.Max.Y
				if barActive && !barPillScreen.Empty() {
					// Keep bottom grip outside the floating action pill if it's currently visible below the shot
					baseY = barPillScreen.Max.Y
				}
				cross = baseY + gap
			}
			if cross < work.Min.Y || cross+thickness > work.Max.Y {
				continue
			}
			start := maxIntWin(imgScreen.Min.X+corner, work.Min.X)
			end := minIntWin(imgScreen.Max.X-corner, work.Max.X)
			if end-start < thickness*2 {
				continue
			}
			sz := minIntWin(length, end-start)
			along := clampIntWin(pt.X-sz/2, start, end-sz)
			r = image.Rect(along, cross, along+sz, cross+thickness)
		}

		out = append(out, gripCandidate{
			Edge: edge,
			Rect: r,
			Dist: rectPointDistance(r, pt),
		})
	}
	return out
}

func rectPointDistance(r image.Rectangle, p image.Point) float64 {
	dx := 0
	if p.X < r.Min.X {
		dx = r.Min.X - p.X
	} else if p.X >= r.Max.X {
		dx = p.X - r.Max.X
	}
	dy := 0
	if p.Y < r.Min.Y {
		dy = r.Min.Y - p.Y
	} else if p.Y >= r.Max.Y {
		dy = p.Y - r.Max.Y
	}
	return math.Hypot(float64(dx), float64(dy))
}

// drawRoundedPanel draws a smooth anti-aliased rounded box with optional thin rim border onto dst.
func drawRoundedPanel(dst *image.NRGBA, r image.Rectangle, radius float64, fill color.NRGBA, border color.NRGBA) {
	if dst == nil || r.Empty() {
		return
	}
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	minX := maxIntWin(0, r.Min.X-1)
	minY := maxIntWin(0, r.Min.Y-1)
	maxX := minIntWin(dw, r.Max.X+1)
	maxY := minIntWin(dh, r.Max.Y+1)

	x0, y0 := float64(r.Min.X), float64(r.Min.Y)
	x1, y1 := float64(r.Max.X), float64(r.Max.Y)
	cx := (x0 + x1) * 0.5
	cy := (y0 + y1) * 0.5
	hw := (x1 - x0) * 0.5
	hh := (y1 - y0) * 0.5
	rad := math.Min(radius, math.Min(hw, hh))

	innerX0 := int(math.Ceil(cx - (hw - rad) - 1))
	innerX1 := int(math.Floor(cx + (hw - rad) + 1))
	innerY0 := int(math.Ceil(cy - (hh - rad) - 1))
	innerY1 := int(math.Floor(cy + (hh - rad) + 1))

	for y := minY; y < maxY; y++ {
		py := float64(y) + 0.5
		dRow := y * dst.Stride
		inMidY := y >= innerY0 && y < innerY1
		for x := minX; x < maxX; x++ {
			if fill.A == 0 && inMidY && x >= innerX0 && x < innerX1 {
				// Fast skip for hollow border-only panels
				x = innerX1 - 1
				continue
			}
			px := float64(x) + 0.5
			qx := math.Abs(px-cx) - (hw - rad)
			qy := math.Abs(py-cy) - (hh - rad)
			var d float64
			if qx <= 0 && qy <= 0 {
				d = math.Max(qx, qy) - rad
			} else {
				d = math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) - rad
			}
			if d >= 0.75 {
				continue
			}
			cov := smoothStep01((0.75 - d) / 1.5)
			off := dRow + x*4
			if fill.A > 0 {
				blendPixel(dst.Pix[off:off+4], fill.R, fill.G, fill.B, (float64(fill.A)/255.0)*cov)
			}
			if border.A > 0 && d > -0.95 {
				rim := smoothStep01((d+0.95)/0.5) * smoothStep01((0.75-d)/0.5)
				blendPixel(dst.Pix[off:off+4], border.R, border.G, border.B, (float64(border.A)/255.0)*rim)
			}
		}
	}
}

// drawGhostCapsule renders a Firefox Ghost UI adaptive capsule:
// full semicircular pill ends, vertical gradient #27272d -> #1f1f23 (#2d2d33 on hover),
// and a crisp 0.8px white rim (alpha 40 normal, 66 hover).
func drawGhostCapsule(dst *image.NRGBA, r image.Rectangle, hover bool, opacity float64) {
	if dst == nil || r.Empty() || opacity <= 0.005 {
		return
	}
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	minX := maxIntWin(0, r.Min.X-1)
	minY := maxIntWin(0, r.Min.Y-1)
	maxX := minIntWin(dw, r.Max.X+1)
	maxY := minIntWin(dh, r.Max.Y+1)

	x0, y0 := float64(r.Min.X)+0.5, float64(r.Min.Y)+0.5
	x1, y1 := float64(r.Max.X)-0.5, float64(r.Max.Y)-0.5
	cx := (x0 + x1) * 0.5
	cy := (y0 + y1) * 0.5
	hw := (x1 - x0) * 0.5
	hh := (y1 - y0) * 0.5
	rad := math.Min(hw, hh)

	topR, topG, topB := 39.0, 39.0, 45.0
	rimA := 40.0 / 255.0
	if hover {
		topR, topG, topB = 45.0, 45.0, 51.0
		rimA = 66.0 / 255.0
	}
	botR, botG, botB := 31.0, 31.0, 35.0
	fillBaseA := (242.0 / 255.0) * opacity
	rimBaseA := rimA * opacity
	spanY := math.Max(1.0, y1-y0)

	for y := minY; y < maxY; y++ {
		py := float64(y) + 0.5
		ty := clampFloatWin((py-y0)/spanY, 0, 1)
		fr := uint8(math.Round(topR*(1-ty) + botR*ty))
		fg := uint8(math.Round(topG*(1-ty) + botG*ty))
		fb := uint8(math.Round(topB*(1-ty) + botB*ty))
		dRow := y * dst.Stride

		for x := minX; x < maxX; x++ {
			px := float64(x) + 0.5
			qx := math.Abs(px-cx) - (hw - rad)
			qy := math.Abs(py-cy) - (hh - rad)
			d := math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - rad
			if d >= 0.75 {
				continue
			}
			cov := smoothStep01((0.75 - d) / 1.5)
			off := dRow + x*4
			blendPixel(dst.Pix[off:off+4], fr, fg, fb, fillBaseA*cov)
			if d > -0.95 {
				rim := smoothStep01((d+0.95)/0.5) * smoothStep01((0.75-d)/0.5)
				blendPixel(dst.Pix[off:off+4], 255, 255, 255, rimBaseA*rim)
			}
		}
	}
}

// renderCardBitmap builds the screenshot card with zero permanent frame; on hover only a thin rim & 4-corner dots appear.
func renderCardBitmap(
	shot *ShotItem,
	layout cardLayout,
	scale float64,
	rimReveal float64,
	hoverCorner string,
) *image.NRGBA {
	canvas := image.NewNRGBA(image.Rect(0, 0, layout.Width, layout.Height))

	// Draw the screenshot itself (100% unobstructed — zero overlays or thick shell!)
	if shot.Preview == nil || shot.Preview.Bounds().Dx() != layout.ImageArea.Dx() || shot.Preview.Bounds().Dy() != layout.ImageArea.Dy() {
		srcForPreview := shot.ThumbBase
		if srcForPreview == nil {
			srcForPreview = shot.Rendered
		}
		if srcForPreview == nil {
			srcForPreview = shot.Raw
		}
		shot.Preview = render.ResizeNRGBA(srcForPreview, layout.ImageArea.Dx(), layout.ImageArea.Dy())
	}
	blitNRGBA(canvas, shot.Preview, layout.ImageArea.Min)

	if badge := shot.mediaBadge(); badge != "" {
		bw := minIntWin(layout.ImageArea.Dx()-8, int(math.Round(float64(len(badge)*6+14)*scale)))
		bh := maxIntWin(14, int(math.Round(16*scale)))
		bx := layout.ImageArea.Max.X - bw - maxIntWin(4, int(math.Round(5*scale)))
		by := layout.ImageArea.Max.Y - bh - maxIntWin(4, int(math.Round(5*scale)))
		if bx >= layout.ImageArea.Min.X+2 && by >= layout.ImageArea.Min.Y+2 {
			br := image.Rect(bx, by, bx+bw, by+bh)
			drawRoundedPanel(canvas, br, 6*scale, color.NRGBA{R: 16, G: 16, B: 20, A: 215}, color.NRGBA{R: 255, G: 255, B: 255, A: 48})
			dotCol := color.NRGBA{R: 248, G: 113, B: 113, A: 255}
			if shot.PreferGIF && shot.GIFPath != "" {
				dotCol = color.NRGBA{R: 74, G: 222, B: 128, A: 255}
			}
			drawAADot(canvas, float64(br.Min.X)+7*scale, float64(br.Min.Y+br.Max.Y)*0.5, 2.3*scale, dotCol)
			txtR := image.Rect(br.Min.X+int(math.Round(10*scale)), br.Min.Y, br.Max.X-2, br.Max.Y)
			DrawTextNRGBA(canvas, badge, txtR, maxIntWin(9, int(math.Round(9.5*scale))), true, color.NRGBA{R: 244, G: 244, B: 245, A: 255}, false)
		}
	}

	if rimReveal > 0.02 {
		// Subtle 0.8px rim around the screenshot edge (never thick) + 4 tiny corner resize dots
		rimRect := image.Rect(layout.ImageArea.Min.X-1, layout.ImageArea.Min.Y-1, layout.ImageArea.Max.X+1, layout.ImageArea.Max.Y+1)
		drawRoundedPanel(canvas, rimRect, 8*scale, color.NRGBA{}, color.NRGBA{R: 255, G: 255, B: 255, A: uint8(math.Round(34 * rimReveal))})

		cornerDotR := 2.4 * scale
		cornerCol := color.NRGBA{R: 235, G: 238, B: 245, A: uint8(math.Round(165 * rimReveal))}
		cornerHovCol := color.NRGBA{R: 255, G: 255, B: 255, A: uint8(math.Round(250 * rimReveal))}
		corners := []struct {
			id string
			cx float64
			cy float64
		}{
			{"resize_tl", float64(layout.ImageArea.Min.X) - 2*scale, float64(layout.ImageArea.Min.Y) - 2*scale},
			{"resize_tr", float64(layout.ImageArea.Max.X) + 2*scale, float64(layout.ImageArea.Min.Y) - 2*scale},
			{"resize_bl", float64(layout.ImageArea.Min.X) - 2*scale, float64(layout.ImageArea.Max.Y) + 2*scale},
			{"resize_br", float64(layout.ImageArea.Max.X) + 2*scale, float64(layout.ImageArea.Max.Y) + 2*scale},
		}
		for _, c := range corners {
			col := cornerCol
			rad := cornerDotR
			if hoverCorner == c.id {
				col = cornerHovCol
				rad = cornerDotR * 1.35
			}
			drawAADot(canvas, c.cx, c.cy, 6*scale, color.NRGBA{R: 23, G: 23, B: 27, A: 1})
			drawAADot(canvas, c.cx, c.cy, rad+1.1*scale, color.NRGBA{R: 23, G: 23, B: 27, A: uint8(math.Round(210 * rimReveal))})
			drawAADot(canvas, c.cx, c.cy, rad, col)
		}
	}

	return canvas
}

// renderActionBarBitmap renders the standalone outside Ghost action bar + micro tooltip/toast pill below it.
func renderActionBarBitmap(shot *ShotItem, bl barLayout, scale float64, reveal float64, hoverBtn string, toastText string) *image.NRGBA {
	canvas := image.NewNRGBA(image.Rect(0, 0, bl.Width, bl.Height))
	if reveal <= 0.02 && toastText == "" {
		return canvas
	}
	barA := reveal
	if barA > 0.02 {
		drawGhostCapsule(canvas, bl.PillRect, false, 0.96*barA)
		for _, btn := range bl.Buttons {
			isHov := hoverBtn == btn.ID
			drawGhostCapsule(canvas, btn.Rect, isHov, barA)
			icCol := color.NRGBA{R: 235, G: 238, B: 245, A: uint8(math.Round(235 * barA))}
			if btn.ID == "close" && isHov {
				icCol = color.NRGBA{R: 252, G: 165, B: 165, A: 255}
			} else if isHov {
				icCol = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
			}
			drawButtonIcon(canvas, btn.ID, btn.Rect, scale, icCol)
		}
	}

	tip := toastText
	if tip == "" && barA > 0.35 {
		switch hoverBtn {
		case "copy":
			if shot.VideoPath != "" {
				tip = "Copy File"
			} else {
				tip = "Copy"
			}
		case "style":
			tip = shot.Opts.Preset.Label()
		case "blur":
			tip = "Blur"
		case "save":
			tip = "Save"
		case "gif":
			if shot.GIFExporting {
				tip = "Saving GIF"
			} else if shot.GIFPath != "" && shot.PreferGIF {
				tip = "Use MP4"
			} else {
				tip = "GIF"
			}
		case "open":
			tip = "Play"
		case "dock":
			tip = "To Stack"
		case "close":
			tip = "Close"
		}
	}
	if tip != "" {
		alpha := barA
		if toastText != "" {
			alpha = 1.0
		}
		tipW := clampIntWin(int(math.Round(float64(len(tip)*6+14)*scale)), int(math.Round(38*scale)), bl.Width-4)
		tipH := int(math.Round(16 * scale))
		tx := (bl.Width - tipW) / 2
		ty := bl.PillRect.Max.Y + int(math.Round(2*scale))
		tipR := image.Rect(tx, ty, tx+tipW, ty+tipH)
		drawGhostCapsule(canvas, tipR, false, alpha)
		tc := color.NRGBA{R: 245, G: 247, B: 252, A: uint8(math.Round(240 * alpha))}
		if toastText != "" {
			tc = color.NRGBA{R: 167, G: 243, B: 208, A: 255}
		}
		DrawTextNRGBA(canvas, tip, tipR, int(math.Round(10*scale)), false, tc, true)
	}
	return canvas
}

// renderGripBitmap renders the standalone GhostHandles.cs capsule (12xL or Lx12).
func renderGripBitmap(w, h int, hover bool) *image.NRGBA {
	canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
	drawGhostCapsule(canvas, image.Rect(0, 0, w, h), hover, 1.0)
	return canvas
}

// drawButtonIcon draws razor-sharp anti-aliased vector icons centered inside compact Ghost capsule buttons.
func drawButtonIcon(dst *image.NRGBA, id string, r image.Rectangle, scale float64, c color.NRGBA) {
	cx := float64(r.Min.X+r.Max.X) * 0.5
	cy := float64(r.Min.Y+r.Max.Y) * 0.5
	u := math.Min(float64(r.Dx()), float64(r.Dy())) * 0.25
	lw := math.Max(0.75, 0.8*scale)

	switch id {
	case "copy":
		drawAAStrokeRect(dst, cx-u*0.25, cy-u*0.25, cx+u*0.95, cy+u*0.95, lw, c)
		drawAAStrokeRect(dst, cx-u*0.95, cy-u*0.95, cx+u*0.25, cy+u*0.25, lw, c)
	case "style":
		drawAAStrokeRect(dst, cx-u*0.95, cy-u*0.8, cx+u*0.95, cy+u*0.8, lw, c)
		drawAADot(dst, cx-u*0.3, cy-u*0.15, lw*1.15, c)
		drawAALine(dst, cx-u*0.55, cy+u*0.45, cx+u*0.05, cy-u*0.05, lw, c)
		drawAALine(dst, cx+u*0.05, cy-u*0.05, cx+u*0.6, cy+u*0.45, lw, c)
	case "blur":
		d := u * 0.48
		rad := lw * 1.1
		drawAADot(dst, cx-d, cy-d, rad, c)
		drawAADot(dst, cx+d, cy-d, rad, c)
		drawAADot(dst, cx-d, cy+d, rad, c)
		drawAADot(dst, cx+d, cy+d, rad, c)
	case "save":
		drawAALine(dst, cx, cy-u*0.9, cx, cy+u*0.35, lw, c)
		drawAALine(dst, cx-u*0.55, cy-u*0.15, cx, cy+u*0.4, lw, c)
		drawAALine(dst, cx+u*0.55, cy-u*0.15, cx, cy+u*0.4, lw, c)
		drawAALine(dst, cx-u*0.85, cy+u*0.8, cx+u*0.85, cy+u*0.8, lw, c)
	case "gif":
		// Compact looping film / GIF frame icon
		drawAAStrokeRect(dst, cx-u*0.95, cy-u*0.72, cx+u*0.95, cy+u*0.72, lw, c)
		drawAALine(dst, cx-u*0.35, cy-u*0.72, cx-u*0.35, cy+u*0.72, lw*0.85, c)
		drawAALine(dst, cx+u*0.35, cy-u*0.72, cx+u*0.35, cy+u*0.72, lw*0.85, c)
	case "open":
		// Crisp right-pointing Play triangle
		drawAALine(dst, cx-u*0.45, cy-u*0.75, cx-u*0.45, cy+u*0.75, lw, c)
		drawAALine(dst, cx-u*0.45, cy-u*0.75, cx+u*0.75, cy, lw, c)
		drawAALine(dst, cx-u*0.45, cy+u*0.75, cx+u*0.75, cy, lw, c)
	case "dock":
		drawAAStrokeRect(dst, cx-u*0.1, cy-u*0.1, cx+u*0.95, cy+u*0.95, lw, c)
		drawAALine(dst, cx-u*0.9, cy-u*0.9, cx+u*0.2, cy+u*0.2, lw, c)
		drawAALine(dst, cx-u*0.35, cy+u*0.25, cx+u*0.25, cy+u*0.25, lw, c)
		drawAALine(dst, cx+u*0.25, cy-u*0.35, cx+u*0.25, cy+u*0.25, lw, c)
	case "close":
		arm := u * 0.78
		drawAALine(dst, cx-arm, cy-arm, cx+arm, cy+arm, lw, c)
		drawAALine(dst, cx+arm, cy-arm, cx-arm, cy+arm, lw, c)
	}
}

func drawAAStrokeRect(dst *image.NRGBA, x0, y0, x1, y1, lw float64, c color.NRGBA) {
	drawAALine(dst, x0, y0, x1, y0, lw, c)
	drawAALine(dst, x1, y0, x1, y1, lw, c)
	drawAALine(dst, x1, y1, x0, y1, lw, c)
	drawAALine(dst, x0, y1, x0, y0, lw, c)
}

func drawAADot(dst *image.NRGBA, cx, cy, r float64, c color.NRGBA) {
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	minX := maxIntWin(0, int(math.Floor(cx-r-1.5)))
	minY := maxIntWin(0, int(math.Floor(cy-r-1.5)))
	maxX := minIntWin(dw-1, int(math.Ceil(cx+r+1.5)))
	maxY := minIntWin(dh-1, int(math.Ceil(cy+r+1.5)))
	baseA := float64(c.A) / 255.0
	for y := minY; y <= maxY; y++ {
		py := float64(y) + 0.5
		row := y * dst.Stride
		for x := minX; x <= maxX; x++ {
			px := float64(x) + 0.5
			d := math.Hypot(px-cx, py-cy) - r
			if d >= 0.8 {
				continue
			}
			cov := smoothStep01((0.8 - d) / 1.6)
			off := row + x*4
			blendPixel(dst.Pix[off:off+4], c.R, c.G, c.B, baseA*cov)
		}
	}
}

func drawAALine(dst *image.NRGBA, x0, y0, x1, y1, r float64, c color.NRGBA) {
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	minX := maxIntWin(0, int(math.Floor(math.Min(x0, x1)-r-1.5)))
	minY := maxIntWin(0, int(math.Floor(math.Min(y0, y1)-r-1.5)))
	maxX := minIntWin(dw-1, int(math.Ceil(math.Max(x0, x1)+r+1.5)))
	maxY := minIntWin(dh-1, int(math.Ceil(math.Max(y0, y1)+r+1.5)))

	dx := x1 - x0
	dy := y1 - y0
	lenSq := dx*dx + dy*dy
	baseA := float64(c.A) / 255.0

	for y := minY; y <= maxY; y++ {
		py := float64(y) + 0.5
		row := y * dst.Stride
		for x := minX; x <= maxX; x++ {
			px := float64(x) + 0.5
			var dist float64
			if lenSq < 0.0001 {
				dist = math.Hypot(px-x0, py-y0)
			} else {
				t := ((px-x0)*dx + (py-y0)*dy) / lenSq
				if t < 0 {
					t = 0
				} else if t > 1 {
					t = 1
				}
				projX := x0 + t*dx
				projY := y0 + t*dy
				dist = math.Hypot(px-projX, py-projY)
			}
			d := dist - r
			if d >= 0.75 {
				continue
			}
			cov := smoothStep01((0.75 - d) / 1.5)
			off := row + x*4
			blendPixel(dst.Pix[off:off+4], c.R, c.G, c.B, baseA*cov)
		}
	}
}

// renderDockBadgeBitmap renders the compact DekShot Ghost-capsule logo + count pill in the corner.
func renderDockBadgeBitmap(count int, expanded bool, hovered bool, closeHovered bool, scale float64) (bmp *image.NRGBA, w int, h int, closeRect image.Rectangle) {
	w = int(math.Round(94 * scale))
	h = int(math.Round(34 * scale))
	bmp = image.NewNRGBA(image.Rect(0, 0, w, h))

	drawGhostCapsule(bmp, image.Rect(1, 1, w-1, h-1), hovered && !closeHovered, 1.0)

	lx := float64(int(math.Round(17 * scale)))
	ly := float64(h) * 0.5
	u := 5.0 * scale
	lw := math.Max(0.75, 0.8*scale)
	iconCol := color.NRGBA{R: 235, G: 238, B: 245, A: 235}
	drawAAStrokeRect(bmp, lx-u*0.8, ly-u*0.45, lx+u*0.45, ly+u*0.8, lw, iconCol)
	drawAAStrokeRect(bmp, lx-u*0.3, ly-u*0.95, lx+u*0.95, ly+u*0.3, lw, iconCol)

	arrow := "▲"
	if expanded {
		arrow = "▼"
	}
	label := fmt.Sprintf("%d %s", count, arrow)
	txtR := image.Rect(int(math.Round(26*scale)), 1, w-int(math.Round(24*scale)), h-1)
	DrawTextNRGBA(bmp, label, txtR, int(math.Round(12*scale)), false, color.NRGBA{R: 245, G: 247, B: 252, A: 235}, true)

	cSz := int(math.Round(18 * scale))
	closeRect = image.Rect(w-cSz-int(math.Round(7*scale)), (h-cSz)/2, w-int(math.Round(7*scale)), (h+cSz)/2)
	drawGhostCapsule(bmp, closeRect, closeHovered, 0.96)
	cx := float64(closeRect.Min.X+closeRect.Max.X) * 0.5
	cy := float64(closeRect.Min.Y+closeRect.Max.Y) * 0.5
	arm := float64(cSz) * 0.21
	xCol := color.NRGBA{R: 235, G: 238, B: 245, A: 235}
	if closeHovered {
		xCol = color.NRGBA{R: 252, G: 165, B: 165, A: 255}
	}
	drawAALine(bmp, cx-arm, cy-arm, cx+arm, cy+arm, 0.85*scale, xCol)
	drawAALine(bmp, cx+arm, cy-arm, cx-arm, cy+arm, 0.85*scale, xCol)

	return bmp, w, h, closeRect
}

func blitNRGBA(dst, src *image.NRGBA, pos image.Point) {
	if dst == nil || src == nil {
		return
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	for y := 0; y < sh; y++ {
		dy := pos.Y + y
		if dy < 0 || dy >= dh {
			continue
		}
		sRow := y * src.Stride
		dRow := dy * dst.Stride
		for x := 0; x < sw; x++ {
			dx := pos.X + x
			if dx < 0 || dx >= dw {
				continue
			}
			so := sRow + x*4
			saByte := src.Pix[so+3]
			if saByte == 0 {
				continue
			}
			do := dRow + dx*4
			if saByte == 255 && dst.Pix[do+3] == 0 {
				dst.Pix[do] = src.Pix[so]
				dst.Pix[do+1] = src.Pix[so+1]
				dst.Pix[do+2] = src.Pix[so+2]
				dst.Pix[do+3] = 255
				continue
			}
			blendPixel(dst.Pix[do:do+4], src.Pix[so], src.Pix[so+1], src.Pix[so+2], float64(saByte)/255.0)
		}
	}
}

func blendPixel(dst []uint8, sr, sg, sb uint8, sa float64) {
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
	inv := 1.0 / outA
	dst[0] = uint8(math.Round((float64(sr)*sa + float64(dst[0])*da*(1-sa)) * inv))
	dst[1] = uint8(math.Round((float64(sg)*sa + float64(dst[1])*da*(1-sa)) * inv))
	dst[2] = uint8(math.Round((float64(sb)*sa + float64(dst[2])*da*(1-sa)) * inv))
	dst[3] = uint8(math.Round(outA * 255.0))
}

func smoothStep01(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	return t * t * (3.0 - 2.0*t)
}

func minIntWin(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxIntWin(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func clampIntWin(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

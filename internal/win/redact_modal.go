//go:build windows

package win

import (
	"fmt"
	"image"
	"math"
	"syscall"
	"unsafe"

	"github.com/DekrovDev/dekshot/internal/ocr"
	"github.com/DekrovDev/dekshot/internal/render"
)

type ocrBox struct {
	rect     image.Rectangle // source-image pixel coordinates
	text     string
	line     int
	selected bool
}

type redactModalState struct {
	raw        *image.NRGBA
	redacts    []render.RedactRect
	origCopy   []render.RedactRect
	mode       render.RedactMode
	imgRect    image.Rectangle
	winW       int
	winH       int
	scale      float64
	dragging   bool
	startPt    point
	curPt      point
	previewImg *image.NRGBA
	previewDC  uintptr
	previewClean func()
	backDC     uintptr
	backBmp    uintptr
	backOld    uintptr
	hwnd       uintptr
	btnMode    rect
	btnUndo    rect
	btnClear   rect
	btnOCR     rect
	btnAll     rect
	btnNone    rect
	btnSuspects rect
	btnApply   rect
	btnDiscard rect
	btnDone    rect
	btnCancel  rect
	btnDeleteOriginal rect
	btnKeepOriginal   rect
	promptRect        rect
	ocrActive  bool
	ocrBoxes   []ocrBox
	ocrDrag    bool
	ocrDragSelect bool
	ocrApplied int
	confirmDone bool
	askDelete   bool
	deleteOriginal bool
	hoverBox   int
	zoom       float64
	viewCX     float64
	viewCY     float64
	panning    bool
	panStart   point
	panCX      float64
	panCY      float64
	panDX      int32
	panDY      int32
	note       string
	done       bool
	canceled   bool
}

var (
	activeRedact    *redactModalState
	redactClassInit bool
)

// RunRedactModal opens an interactive window to pixelate/blur secrets on raw, returning updated RedactRects.
func RunRedactModal(raw *image.NRGBA, existing []render.RedactRect, nearPt point) ([]render.RedactRect, bool, bool) {
	if raw == nil {
		return existing, false, false
	}
	work, scale := MonitorWorkAreaFromPoint(nearPt)
	workW := int(work.Right - work.Left)
	workH := int(work.Bottom - work.Top)

	topBarH := int(math.Round(46 * scale))
	pad := int(math.Round(16 * scale))
	maxImgW := maxIntWin(320, int(float64(workW)*0.78)-pad*2)
	maxImgH := maxIntWin(240, int(float64(workH)*0.76)-topBarH-pad*2)

	sw, sh := raw.Bounds().Dx(), raw.Bounds().Dy()
	fit := math.Min(float64(maxImgW)/float64(sw), float64(maxImgH)/float64(sh))
	if fit > 2.0 {
		fit = 2.0
	}
	dispW := maxIntWin(160, int(math.Round(float64(sw)*fit)))
	dispH := maxIntWin(120, int(math.Round(float64(sh)*fit)))

	winW := maxIntWin(int(math.Round(620*scale)), dispW+pad*2)
	winH := topBarH + dispH + pad*2
	imgX := (winW - dispW) / 2
	imgY := topBarH + pad

	copied := make([]render.RedactRect, len(existing))
	copy(copied, existing)

	st := &redactModalState{
		raw:      raw,
		redacts:  copied,
		origCopy: append([]render.RedactRect(nil), existing...),
		mode:     render.RedactSolid,
		imgRect:  image.Rect(imgX, imgY, imgX+dispW, imgY+dispH),
		winW:     winW,
		winH:     winH,
		scale:    scale,
		hoverBox: -1,
		zoom:     1,
		viewCX:   float64(sw) / 2,
		viewCY:   float64(sh) / 2,
	}
	st.layoutButtons(pad, topBarH, scale)
	st.rebuildPreview()
	defer func() {
		if st.previewImg != nil {
			for i := range st.previewImg.Pix {
				st.previewImg.Pix[i] = 0
			}
		}
		if st.previewClean != nil {
			st.previewClean()
		}
	}()

	screenDC, _, _ := pGetDC.Call(0)
	st.backDC, _, _ = pCreateCompatibleDC.Call(screenDC)
	st.backBmp, _, _ = pCreateDIBSection.Call(st.backDC, uintptr(unsafe.Pointer(&bitmapInfo{
		BmiHeader: bitmapInfoHeader{
			BiSize:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			BiWidth:    int32(winW),
			BiHeight:   -int32(winH),
			BiPlanes:   1,
			BiBitCount: 32,
		},
	})), 0, uintptr(unsafe.Pointer(new(unsafe.Pointer))), 0, 0)
	_, _, _ = pReleaseDC.Call(0, screenDC)
	st.backOld, _, _ = pSelectObject.Call(st.backDC, st.backBmp)
	defer func() {
		_, _, _ = pSelectObject.Call(st.backDC, st.backOld)
		_, _, _ = pDeleteObject.Call(st.backBmp)
		_, _, _ = pDeleteDC.Call(st.backDC)
	}()

	activeRedact = st
	defer func() { activeRedact = nil }()

	defer TrimProcessMemory()

	hInst, _, _ := pGetModuleHandleW.Call(0)
	clsName := utf16Ptr("DekShotRedactClass")
	if !redactClassInit {
		redactClassInit = true
		hArrow, _, _ := pLoadCursorW.Call(0, idcArrow)
		wc := wndClassExW{
			CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			LpfnWndProc:   syscall.NewCallback(redactWndProc),
			HInstance:     hInst,
			HCursor:       hArrow,
			LpszClassName: clsName,
		}
		_, _, _ = pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	}

	wx := int(work.Left) + (workW-winW)/2
	wy := int(work.Top) + (workH-winH)/2
	hwnd, _, _ := pCreateWindowExW.Call(
		wsExTopmost|wsExToolWin,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(utf16Ptr("DekShot — Blur / Redact"))),
		wsPopup|wsVisible,
		uintptr(wx), uintptr(wy), uintptr(winW), uintptr(winH),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return existing, false, false
	}
	st.hwnd = hwnd
	_, _, _ = pSetForegroundWindow.Call(hwnd)
	_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)

	var m msg
	for !st.done && !st.canceled {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		_, _, _ = pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	_, _, _ = pDestroyWindow.Call(hwnd)

	if st.canceled {
		return st.origCopy, false, false
	}
	return st.redacts, st.deleteOriginal, true
}

// layoutButtons places the normal-mode and text-review toolbar buttons.
func (st *redactModalState) layoutButtons(pad, topBarH int, scale float64) {
	gap := int32(math.Round(8 * scale))
	bh := int32(math.Round(30 * scale))
	by := int32(math.Round((float64(topBarH) - float64(bh)) / 2))
	x := int32(pad)

	st.btnMode = rect{x, by, x + int32(math.Round(118*scale)), by + bh}
	x = st.btnMode.Right + gap
	st.btnUndo = rect{x, by, x + int32(math.Round(70*scale)), by + bh}
	x = st.btnUndo.Right + gap
	st.btnClear = rect{x, by, x + int32(math.Round(70*scale)), by + bh}
	x = st.btnClear.Right + gap
	st.btnOCR = rect{x, by, x + int32(math.Round(104*scale)), by + bh}

	x = int32(pad)
	st.btnAll = rect{x, by, x + int32(math.Round(46*scale)), by + bh}
	x = st.btnAll.Right + gap
	st.btnNone = rect{x, by, x + int32(math.Round(54*scale)), by + bh}
	x = st.btnNone.Right + gap
	st.btnSuspects = rect{x, by, x + int32(math.Round(76*scale)), by + bh}
	x = st.btnSuspects.Right + gap
	st.btnApply = rect{x, by, x + int32(math.Round(96*scale)), by + bh}
	x = st.btnApply.Right + gap
	st.btnDiscard = rect{x, by, x + int32(math.Round(86*scale)), by + bh}

	st.btnCancel = rect{int32(st.winW) - int32(pad) - int32(math.Round(78*scale)), by, int32(st.winW) - int32(pad), by + bh}
	st.btnDone = rect{st.btnCancel.Left - int32(math.Round(86*scale)) - gap, by, st.btnCancel.Left - gap, by + bh}

	panelW := int32(math.Min(float64(st.imgRect.Dx())-40*scale, 560*scale))
	if panelW < int32(math.Round(320*scale)) && st.imgRect.Dx() > 320 {
		panelW = int32(math.Round(320 * scale))
	}
	panelH := int32(math.Round(150 * scale))
	px := int32(st.imgRect.Min.X) + (int32(st.imgRect.Dx())-panelW)/2
	py := int32(st.imgRect.Min.Y) + (int32(st.imgRect.Dy())-panelH)/2
	st.promptRect = rect{px, py, px + panelW, py + panelH}
	bw := int32(math.Round(170 * scale))
	bh2 := int32(math.Round(32 * scale))
	gap2 := int32(math.Round(12 * scale))
	if maxBtn := (panelW - gap2 - int32(math.Round(24*scale))) / 2; bw > maxBtn {
		bw = maxBtn
	}
	bx := px + (panelW-(2*bw+gap2))/2
	byy := py + panelH - bh2 - int32(math.Round(18*scale))
	st.btnDeleteOriginal = rect{bx, byy, bx + bw, byy + bh2}
	st.btnKeepOriginal = rect{bx + bw + gap2, byy, bx + 2*bw + gap2, byy + bh2}
}

func (st *redactModalState) rebuildPreview() {
	if st.previewClean != nil {
		st.previewClean()
		st.previewClean = nil
	}
	src := st.viewSourceRect()
	crop := render.CropNRGBA(st.raw, src)
	fullW := float64(st.raw.Bounds().Dx())
	fullH := float64(st.raw.Bounds().Dy())
	mapRect := func(rr render.RedactRect) render.RedactRect {
		return render.RedactRect{
			X0:   (rr.X0*fullW - float64(src.Min.X)) / float64(src.Dx()),
			Y0:   (rr.Y0*fullH - float64(src.Min.Y)) / float64(src.Dy()),
			X1:   (rr.X1*fullW - float64(src.Min.X)) / float64(src.Dx()),
			Y1:   (rr.Y1*fullH - float64(src.Min.Y)) / float64(src.Dy()),
			Mode: rr.Mode,
		}
	}
	mapped := make([]render.RedactRect, 0, len(st.redacts)+8)
	for _, rr := range st.redacts {
		mapped = append(mapped, mapRect(rr))
	}
	if st.ocrActive {
		for _, rr := range st.ocrSelectedRects() {
			mapped = append(mapped, mapRect(rr))
		}
	}
	render.ApplyRedacts(crop, mapped)
	st.previewImg = render.ResizeNRGBA(crop, st.imgRect.Dx(), st.imgRect.Dy())
	st.previewDC, _, st.previewClean = CreateOpaqueDIBFromNRGBA(st.previewImg, 1.0)
}

// ocrSelectedRects converts the currently selected OCR words into tight,
// merged redaction rects.
func (st *redactModalState) ocrSelectedRects() []render.RedactRect {
	if !st.ocrActive {
		return nil
	}
	w, h := st.raw.Bounds().Dx(), st.raw.Bounds().Dy()
	words := make([]ocr.Word, 0, len(st.ocrBoxes))
	for _, b := range st.ocrBoxes {
		if b.selected {
			words = append(words, ocr.Word{Text: b.text, Rect: b.rect})
		}
	}
	return ocr.WordsToRedactRects(words, w, h, 3, render.RedactSolid)
}

// selectSensitive re-runs the sensitive-token heuristic per OCR line.
func (st *redactModalState) selectSensitive() {
	for i := 0; i < len(st.ocrBoxes); {
		j := i
		words := make([]ocr.Word, 0, 8)
		for j < len(st.ocrBoxes) && st.ocrBoxes[j].line == st.ocrBoxes[i].line {
			words = append(words, ocr.Word{Text: st.ocrBoxes[j].text, Rect: st.ocrBoxes[j].rect})
			j++
		}
		flags := ocr.FlagSensitive(words)
		for k, flag := range flags {
			st.ocrBoxes[i+k].selected = flag
		}
		i = j
	}
	st.propagateDuplicateSelection()
}

func (st *redactModalState) ocrBoxAt(x, y int32) int {
	best := -1
	bestDist := int32(math.MaxInt32)
	for i := len(st.ocrBoxes) - 1; i >= 0; i-- {
		r := st.displayRect(st.ocrBoxes[i].rect)
		if ptInRect(r, x, y) {
			return i
		}
		if d := rectDistance(r, x, y); d < bestDist {
			bestDist = d
			best = i
		}
	}
	tolerance := int32(math.Round(8 * st.scale))
	if best >= 0 && bestDist <= tolerance {
		return best
	}
	return -1
}

// rectDistance returns the Manhattan distance from a point to a rectangle (0 inside).
func rectDistance(r rect, x, y int32) int32 {
	var dx, dy int32
	if x < r.Left {
		dx = r.Left - x
	} else if x > r.Right {
		dx = x - r.Right
	}
	if y < r.Top {
		dy = r.Top - y
	} else if y > r.Bottom {
		dy = y - r.Bottom
	}
	return dx + dy
}

func (st *redactModalState) setOCRBoxSelected(idx int, selected bool) {
	if idx < 0 || idx >= len(st.ocrBoxes) {
		return
	}
	// Repeated text is matched as a group: the same value is normally the same
	// secret leaking in several places, so it is selected or cleared together.
	key := ocr.NormalizeWord(st.ocrBoxes[idx].text)
	changed := false
	for i := range st.ocrBoxes {
		if key != "" && ocr.NormalizeWord(st.ocrBoxes[i].text) != key {
			continue
		}
		if (key != "" || i == idx) && st.ocrBoxes[i].selected != selected {
			st.ocrBoxes[i].selected = selected
			changed = true
		}
	}
	if !changed {
		return
	}
	st.confirmDone = false
	st.rebuildPreview()
	_, _, _ = pInvalidateRect.Call(st.hwnd, 0, 0)
}

// duplicateCount reports how many OCR boxes share the same normalized text.
func (st *redactModalState) duplicateCount(text string) int {
	key := ocr.NormalizeWord(text)
	if key == "" {
		return 1
	}
	n := 0
	for _, b := range st.ocrBoxes {
		if ocr.NormalizeWord(b.text) == key {
			n++
		}
	}
	return n
}

// propagateDuplicateSelection selects every occurrence of any already-selected value.
func (st *redactModalState) propagateDuplicateSelection() {
	words := make([]ocr.Word, len(st.ocrBoxes))
	flags := make([]bool, len(st.ocrBoxes))
	for i, b := range st.ocrBoxes {
		words[i] = ocr.Word{Text: b.text}
		flags[i] = b.selected
	}
	ocr.PropagateDuplicates(words, flags)
	for i := range st.ocrBoxes {
		st.ocrBoxes[i].selected = flags[i]
	}
}

func (st *redactModalState) selectedCount() int {
	n := 0
	for _, b := range st.ocrBoxes {
		if b.selected {
			n++
		}
	}
	return n
}

// blitPreview draws the cached preview into the image area. While the user is
// panning, the same bitmap is shifted with GDI so dragging stays smooth; the
// exact view is rebuilt once on release.
func (st *redactModalState) blitPreview() {
	if !st.panning || (st.panDX == 0 && st.panDY == 0) {
		_, _, _ = pBitBlt.Call(
			st.backDC,
			uintptr(st.imgRect.Min.X), uintptr(st.imgRect.Min.Y),
			uintptr(st.imgRect.Dx()), uintptr(st.imgRect.Dy()),
			st.previewDC, 0, 0, srcCopy,
		)
		return
	}
	dst := image.Rect(
		st.imgRect.Min.X+int(st.panDX), st.imgRect.Min.Y+int(st.panDY),
		st.imgRect.Max.X+int(st.panDX), st.imgRect.Max.Y+int(st.panDY),
	).Intersect(st.imgRect)
	if dst.Empty() {
		return
	}
	srcX := dst.Min.X - st.imgRect.Min.X - int(st.panDX)
	srcY := dst.Min.Y - st.imgRect.Min.Y - int(st.panDY)
	_, _, _ = pBitBlt.Call(
		st.backDC, uintptr(dst.Min.X), uintptr(dst.Min.Y),
		uintptr(dst.Dx()), uintptr(dst.Dy()),
		st.previewDC, uintptr(srcX), uintptr(srcY), srcCopy,
	)
}

func (st *redactModalState) displayRect(r image.Rectangle) rect {
	src := st.viewSourceRect()
	sx := float64(st.imgRect.Dx()) / float64(src.Dx())
	sy := float64(st.imgRect.Dy()) / float64(src.Dy())
	return rect{
		Left:   int32(st.imgRect.Min.X) + int32(math.Round(float64(r.Min.X-src.Min.X)*sx)),
		Top:    int32(st.imgRect.Min.Y) + int32(math.Round(float64(r.Min.Y-src.Min.Y)*sy)),
		Right:  int32(st.imgRect.Min.X) + int32(math.Round(float64(r.Max.X-src.Min.X)*sx)),
		Bottom: int32(st.imgRect.Min.Y) + int32(math.Round(float64(r.Max.Y-src.Min.Y)*sy)),
	}
}

// baseScale is the fit-to-window scale of the raw image at zoom 1.
func (st *redactModalState) baseScale() float64 {
	return math.Min(
		float64(st.imgRect.Dx())/float64(st.raw.Bounds().Dx()),
		float64(st.imgRect.Dy())/float64(st.raw.Bounds().Dy()),
	)
}

// viewSize is the visible source area in raw pixels for the current zoom.
func (st *redactModalState) viewSize() (float64, float64) {
	w := float64(st.raw.Bounds().Dx())
	h := float64(st.raw.Bounds().Dy())
	scale := st.baseScale() * st.zoom
	return math.Min(w, float64(st.imgRect.Dx())/scale), math.Min(h, float64(st.imgRect.Dy())/scale)
}

// setViewCenter clamps the visible center so the view never leaves the image.
func (st *redactModalState) setViewCenter(cx, cy float64) {
	w := float64(st.raw.Bounds().Dx())
	h := float64(st.raw.Bounds().Dy())
	vw, vh := st.viewSize()
	if vw >= w {
		st.viewCX = w / 2
	} else {
		st.viewCX = math.Max(vw/2, math.Min(w-vw/2, cx))
	}
	if vh >= h {
		st.viewCY = h / 2
	} else {
		st.viewCY = math.Max(vh/2, math.Min(h-vh/2, cy))
	}
}

// viewSourceRect is the raw-pixel region currently visible through the zoom view.
func (st *redactModalState) viewSourceRect() image.Rectangle {
	vw, vh := st.viewSize()
	x0 := st.viewCX - vw/2
	y0 := st.viewCY - vh/2
	r := image.Rect(
		int(math.Round(x0)), int(math.Round(y0)),
		int(math.Round(x0+vw)), int(math.Round(y0+vh)),
	)
	if r.Dx() < 1 || r.Dy() < 1 {
		return st.raw.Bounds()
	}
	return r
}

// clientToRaw maps a client point back to raw-image pixels through the zoom view.
func (st *redactModalState) clientToRaw(x, y int32) image.Point {
	src := st.viewSourceRect()
	sx := float64(src.Dx()) / float64(st.imgRect.Dx())
	sy := float64(src.Dy()) / float64(st.imgRect.Dy())
	px := int(math.Round(float64(x-int32(st.imgRect.Min.X))*sx)) + src.Min.X
	py := int(math.Round(float64(y-int32(st.imgRect.Min.Y))*sy)) + src.Min.Y
	return image.Pt(
		clampInt(px, 0, st.raw.Bounds().Dx()),
		clampInt(py, 0, st.raw.Bounds().Dy()),
	)
}

func (st *redactModalState) detectText() {
	st.note = "Detecting text..."
	st.confirmDone = false
	st.ocrBoxes = nil
	st.ocrActive = false
	st.ocrDrag = false
	st.hoverBox = -1
	_, _, _ = pInvalidateRect.Call(st.hwnd, 0, 0)
	_, _, _ = pUpdateWindow.Call(st.hwnd)
	waitCur, _, _ := pLoadCursorW.Call(0, idcWait)
	_, _, _ = pSetCursor.Call(waitCur)

	lines, err := ocr.Recognize(st.raw)

	arrowCur, _, _ := pLoadCursorW.Call(0, idcArrow)
	_, _, _ = pSetCursor.Call(arrowCur)

	switch {
	case err != nil:
		st.note = err.Error()
	case len(lines) == 0:
		st.note = "No text found"
	default:
		st.note = ""
		for lineIdx, ln := range lines {
			words := ln.Words
			if len(words) == 0 && ln.Rect.Dx() > 0 && ln.Rect.Dy() > 0 {
				words = []ocr.Word{{Text: ln.Text, Rect: ln.Rect}}
			}
			for _, wd := range words {
				st.ocrBoxes = append(st.ocrBoxes, ocrBox{rect: wd.Rect, text: wd.Text, line: lineIdx})
			}
		}
		st.ocrActive = len(st.ocrBoxes) > 0
		st.selectSensitive()
		if st.ocrActive && st.selectedCount() == 0 {
			st.note = "No sensitive tokens found - click words to select"
		}
		st.rebuildPreview()
	}
	_, _, _ = pInvalidateRect.Call(st.hwnd, 0, 0)
}

func (st *redactModalState) applyOCR() (leaks int, checked bool) {
	selected := st.ocrSelectedRects()
	st.ocrApplied = 0
	st.confirmDone = false
	checked = true
	if len(selected) > 0 {
		st.redacts = append(st.redacts, selected...)
		st.ocrApplied = len(selected)
		leaks, checked = st.verifyRedaction(selected)
		switch {
		case !checked:
			st.note = "Applied - could not verify (OCR error)"
		case leaks > 0:
			st.note = fmt.Sprintf("Warning: %d word(s) still readable - draw a bigger box", leaks)
		default:
			st.note = "Verified: redacted text is unreadable"
		}
	}
	st.clearOCRState()
	st.rebuildPreview()
	return leaks, checked
}

// requestDone verifies all redactions once before closing and asks for a second
// confirmation when OCR can still read text inside a redacted area.
func (st *redactModalState) requestDone() {
	if st.ocrActive {
		leaks, checked := st.applyOCR()
		if checked && leaks > 0 && !st.confirmDone {
			st.confirmDone = true
			_, _, _ = pInvalidateRect.Call(st.hwnd, 0, 0)
			return
		}
	} else if len(st.redacts) > 0 {
		leaks, checked := st.verifyRedaction(st.redacts)
		if checked && leaks > 0 && !st.confirmDone {
			st.note = fmt.Sprintf("Warning: %d word(s) still readable inside redactions - Done again to apply anyway", leaks)
			st.confirmDone = true
			_, _, _ = pInvalidateRect.Call(st.hwnd, 0, 0)
			return
		}
	}
	if len(st.redacts) > 0 && !st.askDelete {
		st.askDelete = true
		_, _, _ = pInvalidateRect.Call(st.hwnd, 0, 0)
		return
	}
	st.done = true
}

// verifyRedaction re-OCRs the image with redactions applied and counts recognized
// words whose center still falls inside one of newRects.
func (st *redactModalState) verifyRedaction(newRects []render.RedactRect) (int, bool) {
	if len(newRects) == 0 {
		return 0, true
	}
	clone := render.CloneNRGBA(st.raw)
	render.ApplyRedacts(clone, st.redacts)
	lines, err := ocr.Recognize(clone)
	if err != nil {
		return 0, false
	}
	w := float64(st.raw.Bounds().Dx())
	h := float64(st.raw.Bounds().Dy())
	leaks := 0
	for _, ln := range lines {
		for _, wd := range ln.Words {
			cx := float64(wd.Rect.Min.X+wd.Rect.Max.X) / 2 / w
			cy := float64(wd.Rect.Min.Y+wd.Rect.Max.Y) / 2 / h
			for _, rr := range newRects {
				if cx >= math.Min(rr.X0, rr.X1) && cx <= math.Max(rr.X0, rr.X1) &&
					cy >= math.Min(rr.Y0, rr.Y1) && cy <= math.Max(rr.Y0, rr.Y1) {
					leaks++
					break
				}
			}
		}
	}
	return leaks, true
}

func (st *redactModalState) undoLast() {
	if len(st.redacts) == 0 {
		return
	}
	n := 1
	if st.ocrApplied > 0 {
		n = st.ocrApplied
	}
	if n > len(st.redacts) {
		n = len(st.redacts)
	}
	st.redacts = st.redacts[:len(st.redacts)-n]
	st.ocrApplied = 0
	st.confirmDone = false
	st.rebuildPreview()
}

func (st *redactModalState) discardOCR() {
	st.clearOCRState()
	st.rebuildPreview()
}

func (st *redactModalState) clearOCRState() {
	st.ocrBoxes = nil
	st.ocrActive = false
	st.ocrDrag = false
	st.hoverBox = -1
	st.confirmDone = false
}

func (st *redactModalState) setAllOCRSelected(selected bool) {
	for i := range st.ocrBoxes {
		st.ocrBoxes[i].selected = selected
	}
	st.confirmDone = false
	st.rebuildPreview()
	_, _, _ = pInvalidateRect.Call(st.hwnd, 0, 0)
}

func (st *redactModalState) paint(hdc uintptr) {
	full := rect{0, 0, int32(st.winW), int32(st.winH)}
	bgBr, _, _ := pCreateSolidBrush.Call(0x001B1717)
	_, _, _ = pFillRect.Call(st.backDC, uintptr(unsafe.Pointer(&full)), bgBr)
	_, _, _ = pDeleteObject.Call(bgBr)

	borderBr, _, _ := pCreateSolidBrush.Call(0x0045454C)
	_, _, _ = pFrameRect.Call(st.backDC, uintptr(unsafe.Pointer(&full)), borderBr)
	_, _, _ = pDeleteObject.Call(borderBr)

	if st.ocrActive {
		drawModalBtn(st.backDC, st.btnAll, "All", 0x002D2727, st.scale)
		drawModalBtn(st.backDC, st.btnNone, "None", 0x002D2727, st.scale)
		drawModalBtn(st.backDC, st.btnSuspects, "Suspects", 0x002D2727, st.scale)
		drawModalBtn(st.backDC, st.btnApply, fmt.Sprintf("Apply (%d)", st.selectedCount()), 0x003A3A42, st.scale)
		drawModalBtn(st.backDC, st.btnDiscard, "Discard", 0x002D2727, st.scale)
	} else {
		modeTxt := "Mode: " + redactModeLabel(st.mode)
		drawModalBtn(st.backDC, st.btnMode, modeTxt, 0x002D2727, st.scale)
		drawModalBtn(st.backDC, st.btnUndo, fmt.Sprintf("Undo (%d)", len(st.redacts)), 0x002D2727, st.scale)
		drawModalBtn(st.backDC, st.btnClear, "Clear", 0x002D2727, st.scale)
		drawModalBtn(st.backDC, st.btnOCR, "Detect Text", 0x002D2727, st.scale)
	}
	drawModalBtn(st.backDC, st.btnDone, "Done", 0x003A3A42, st.scale)
	drawModalBtn(st.backDC, st.btnCancel, "Cancel", 0x002D2727, st.scale)

	st.blitPreview()
	if st.ocrActive && !st.panning {
		viewport := rect{int32(st.imgRect.Min.X), int32(st.imgRect.Min.Y), int32(st.imgRect.Max.X), int32(st.imgRect.Max.Y)}
		for i, b := range st.ocrBoxes {
			dr := st.displayRect(b.rect)
			if !rectsOverlap(dr, viewport) {
				continue
			}
			drawOCRBoxOutline(st.backDC, dr, b.selected, i == st.hoverBox, st.scale)
		}
		if st.hoverBox >= 0 && st.hoverBox < len(st.ocrBoxes) {
			b := st.ocrBoxes[st.hoverBox]
			label := b.text
			if cat := ocr.ClassifyToken(b.text); cat != "" {
				label = cat + ": " + b.text
			}
			if n := st.duplicateCount(b.text); n > 1 {
				label = fmt.Sprintf("%s  ×%d", label, n)
			}
			drawHoverLabel(st.backDC, label, st.displayRect(b.rect), st.imgRect, st.scale)
		}
	}

	if st.dragging {
		sr := normalizedClientDragRect(st.startPt, st.curPt, st.imgRect)
		if sr.Right-sr.Left >= 3 && sr.Bottom-sr.Top >= 3 {
			br, _, _ := pCreateSolidBrush.Call(0x00EAEAEF)
			_, _, _ = pFrameRect.Call(st.backDC, uintptr(unsafe.Pointer(&sr)), br)
			_, _, _ = pDeleteObject.Call(br)
		}
	}

	if st.note != "" {
		drawModalNote(st.backDC, st.note, st.imgRect, st.scale)
	}

	if st.askDelete {
		st.drawDeletePrompt()
	}

	_, _, _ = pBitBlt.Call(hdc, 0, 0, uintptr(st.winW), uintptr(st.winH), st.backDC, 0, 0, srcCopy)
}

// drawDeletePrompt asks whether the unredacted original should be destroyed.
func (st *redactModalState) drawDeletePrompt() {
	pr := st.promptRect
	br, _, _ := pCreateSolidBrush.Call(0x00201F26)
	pen, _, _ := pCreatePen.Call(0, 1, 0x00606068)
	ob, _, _ := pSelectObject.Call(st.backDC, br)
	op, _, _ := pSelectObject.Call(st.backDC, pen)
	_, _, _ = pRoundRect.Call(st.backDC, uintptr(pr.Left), uintptr(pr.Top), uintptr(pr.Right), uintptr(pr.Bottom), 10, 10)
	_, _, _ = pSelectObject.Call(st.backDC, ob)
	_, _, _ = pSelectObject.Call(st.backDC, op)
	_, _, _ = pDeleteObject.Call(br)
	_, _, _ = pDeleteObject.Call(pen)

	title := rect{pr.Left + int32(20*st.scale), pr.Top + int32(16*st.scale), pr.Right - int32(20*st.scale), pr.Top + int32(44*st.scale)}
	drawModalText(st.backDC, title, "Delete the original screenshot?", 15, 0x00FFFFFF, st.scale, true)
	sub := rect{pr.Left + int32(20*st.scale), title.Bottom + int32(4*st.scale), pr.Right - int32(20*st.scale), st.btnDeleteOriginal.Top - int32(10*st.scale)}
	drawModalWrapText(st.backDC, sub, "The redacted card stays. DekShot wipes the unredacted pixels from memory and clears the clipboard copy if it is still there.", 12, 0x00C8C8D0, st.scale)

	drawModalBtn(st.backDC, st.btnDeleteOriginal, "Delete original", 0x00202060, st.scale)
	drawModalBtn(st.backDC, st.btnKeepOriginal, "Keep original", 0x002D2727, st.scale)
}

// drawModalWrapText draws centered word-wrapped text with a scaled Segoe UI font.
func drawModalWrapText(dc uintptr, r rect, text string, size float64, bgrColor uintptr, scale float64) {
	fnt, _, _ := pCreateFontW.Call(uintptr(math.Round(size*scale)), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(utf16Ptr("Segoe UI"))))
	oldF, _, _ := pSelectObject.Call(dc, fnt)
	_, _, _ = pSetBkMode.Call(dc, 1)
	_, _, _ = pSetTextColor.Call(dc, bgrColor)
	_, _, _ = pDrawTextW.Call(dc, uintptr(unsafe.Pointer(utf16Ptr(text))), ^uintptr(0), uintptr(unsafe.Pointer(&r)), 0x11) // DT_CENTER | DT_WORDBREAK
	_, _, _ = pSelectObject.Call(dc, oldF)
	_, _, _ = pDeleteObject.Call(fnt)
}

func drawModalBtn(dc uintptr, r rect, text string, bgrColor uintptr, scale float64) {
	br, _, _ := pCreateSolidBrush.Call(bgrColor)
	pen, _, _ := pCreatePen.Call(0, 1, 0x004D4D54)
	ob, _, _ := pSelectObject.Call(dc, br)
	op, _, _ := pSelectObject.Call(dc, pen)
	rad := uintptr(math.Round(float64(r.Bottom - r.Top)))
	_, _, _ = pRoundRect.Call(dc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom), rad, rad)
	_, _, _ = pSelectObject.Call(dc, ob)
	_, _, _ = pSelectObject.Call(dc, op)
	_, _, _ = pDeleteObject.Call(br)
	_, _, _ = pDeleteObject.Call(pen)

	fnt, _, _ := pCreateFontW.Call(uintptr(math.Round(13*scale)), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(utf16Ptr("Segoe UI"))))
	oldF, _, _ := pSelectObject.Call(dc, fnt)
	_, _, _ = pSetBkMode.Call(dc, 1)
	_, _, _ = pSetTextColor.Call(dc, 0x00FFFFFF)
	_, _, _ = pDrawTextW.Call(dc, uintptr(unsafe.Pointer(utf16Ptr(text))), ^uintptr(0), uintptr(unsafe.Pointer(&r)), 0x25)
	_, _, _ = pSelectObject.Call(dc, oldF)
	_, _, _ = pDeleteObject.Call(fnt)
}

// drawOCRBoxOutline marks a detected word: solid accent when selected, dotted
// grey otherwise, and a solid white outline while hovered.
func drawOCRBoxOutline(dc uintptr, r rect, selected, hovered bool, scale float64) {
	if r.Right-r.Left < 2 || r.Bottom-r.Top < 2 {
		return
	}
	style := uintptr(1) // PS_DOT
	width := uintptr(1)
	color := uintptr(0x00787878)
	if selected {
		style = 0 // PS_SOLID
		width = uintptr(math.Round(2 * scale))
		if width < 1 {
			width = 1
		}
		color = 0x00405AE0 // #E05A40
	}
	if hovered {
		style = 0
		width = uintptr(math.Max(1, math.Round(1*scale)))
		color = 0x00FFFFFF
	}
	pen, _, _ := pCreatePen.Call(style, width, color)
	oldPen, _, _ := pSelectObject.Call(dc, pen)
	hollow, _, _ := pGetStockObject.Call(hollowBrush)
	oldBr, _, _ := pSelectObject.Call(dc, hollow)
	_, _, _ = pRoundRect.Call(dc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom), 4, 4)
	_, _, _ = pSelectObject.Call(dc, oldBr)
	_, _, _ = pSelectObject.Call(dc, oldPen)
	_, _, _ = pDeleteObject.Call(pen)
}

func drawModalNote(dc uintptr, text string, imgRect image.Rectangle, scale float64) {
	maxChars := int(float64(imgRect.Dx()) / (7 * scale))
	if maxChars < 12 {
		maxChars = 12
	}
	if len(text) > maxChars {
		text = text[:maxChars-3] + "..."
	}
	w := int32(float64(len(text))*7*scale) + int32(math.Round(24*scale))
	if maxW := int32(imgRect.Dx()) - int32(math.Round(16*scale)); w > maxW {
		w = maxW
	}
	h := int32(math.Round(26 * scale))
	x := int32(imgRect.Min.X) + (int32(imgRect.Dx())-w)/2
	y := int32(imgRect.Min.Y) + int32(math.Round(10*scale))
	drawModalBtn(dc, rect{x, y, x + w, y + h}, text, 0x00201F26, scale)
}

func drawHoverLabel(dc uintptr, text string, box rect, imgRect image.Rectangle, scale float64) {
	if text == "" {
		text = "(no text)"
	}
	maxChars := int(float64(imgRect.Dx()) / (7 * scale))
	if maxChars < 12 {
		maxChars = 12
	}
	if len(text) > maxChars {
		text = text[:maxChars-3] + "..."
	}
	w := int32(float64(len(text))*7*scale) + int32(math.Round(20*scale))
	h := int32(math.Round(24 * scale))
	x := box.Left + (box.Right-box.Left)/2 - w/2
	if minX := int32(imgRect.Min.X) + 4; x < minX {
		x = minX
	}
	if maxX := int32(imgRect.Max.X) - w - 4; x > maxX {
		x = maxX
	}
	y := box.Top - h - int32(math.Round(4*scale))
	if y < int32(imgRect.Min.Y)+4 {
		y = box.Bottom + int32(math.Round(4*scale))
	}
	drawModalBtn(dc, rect{x, y, x + w, y + h}, text, 0x00201F26, scale)
}

func normalizedClientDragRect(a, b point, clamp image.Rectangle) rect {
	x0 := clampI32(minI32(a.X, b.X), int32(clamp.Min.X), int32(clamp.Max.X))
	y0 := clampI32(minI32(a.Y, b.Y), int32(clamp.Min.Y), int32(clamp.Max.Y))
	x1 := clampI32(maxI32(a.X, b.X), int32(clamp.Min.X), int32(clamp.Max.X))
	y1 := clampI32(maxI32(a.Y, b.Y), int32(clamp.Min.Y), int32(clamp.Max.Y))
	return rect{x0, y0, x1, y1}
}

func redactWndProc(hwnd, umsg, wParam, lParam uintptr) uintptr {
	st := activeRedact
	if st == nil {
		r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
		return r
	}
	switch umsg {
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		st.paint(hdc)
		_, _, _ = pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmKeyDown:
		if st.askDelete {
			switch wParam {
			case vkEscape:
				st.askDelete = false
				_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
			case vkReturn:
				st.done = true // default to keeping the original
			}
			return 0
		}
		switch wParam {
		case vkEscape:
			if st.ocrActive {
				st.discardOCR()
				_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
			} else {
				st.canceled = true
			}
			return 0
		case vkReturn:
			st.requestDone()
			return 0
		case 'Z':
			ctrlState, _, _ := pGetKeyState.Call(vkControl)
			if ctrlState&0x8000 != 0 {
				st.undoLast()
				_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
			}
			return 0
		case 'A':
			if st.ocrActive {
				ctrlState, _, _ := pGetKeyState.Call(vkControl)
				if ctrlState&0x8000 != 0 {
					shiftState, _, _ := pGetKeyState.Call(vkShift)
					st.setAllOCRSelected(shiftState&0x8000 == 0)
					return 0
				}
			}
		}
	case wmLButtonDown:
		x := loWord(lParam)
		y := hiWord(lParam)
		if st.askDelete {
			switch {
			case ptInRect(st.btnDeleteOriginal, x, y):
				st.deleteOriginal = true
				st.done = true
			case ptInRect(st.btnKeepOriginal, x, y):
				st.done = true
			}
			return 0
		}
		st.note = ""
		if st.ocrActive {
			switch {
			case ptInRect(st.btnAll, x, y):
				st.setAllOCRSelected(true)
			case ptInRect(st.btnNone, x, y):
				st.setAllOCRSelected(false)
			case ptInRect(st.btnSuspects, x, y):
				st.selectSensitive()
				st.confirmDone = false
				st.rebuildPreview()
				_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
			case ptInRect(st.btnApply, x, y):
				st.applyOCR()
				_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
			case ptInRect(st.btnDiscard, x, y):
				st.discardOCR()
				_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
			case ptInRect(st.btnDone, x, y):
				st.requestDone()
			case ptInRect(st.btnCancel, x, y):
				st.canceled = true
			case ptInImage(st.imgRect, x, y):
				if idx := st.ocrBoxAt(x, y); idx >= 0 {
					st.ocrDrag = true
					st.ocrDragSelect = !st.ocrBoxes[idx].selected
					st.setOCRBoxSelected(idx, st.ocrDragSelect)
					_, _, _ = pSetCapture.Call(hwnd)
				} else {
					// No word under the cursor: draw a manual box on top of the review.
					st.dragging = true
					st.startPt = point{X: x, Y: y}
					st.curPt = point{X: x, Y: y}
					_, _, _ = pSetCapture.Call(hwnd)
				}
			}
			return 0
		}
		switch {
		case ptInRect(st.btnMode, x, y):
			st.mode = nextRedactMode(st.mode)
			st.confirmDone = false
			if st.mode != render.RedactSolid {
				st.note = "Blur/Pixelate are reversible - use Solid for secrets"
			}
			_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
		case ptInRect(st.btnUndo, x, y):
			st.undoLast()
			_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
		case ptInRect(st.btnClear, x, y):
			st.redacts = nil
			st.ocrApplied = 0
			st.confirmDone = false
			st.rebuildPreview()
			_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
		case ptInRect(st.btnOCR, x, y):
			st.detectText()
		case ptInRect(st.btnDone, x, y):
			st.requestDone()
		case ptInRect(st.btnCancel, x, y):
			st.canceled = true
		case ptInImage(st.imgRect, x, y):
			st.dragging = true
			st.startPt = point{X: x, Y: y}
			st.curPt = point{X: x, Y: y}
			_, _, _ = pSetCapture.Call(hwnd)
		}
		return 0
	case wmMouseMove:
		x := loWord(lParam)
		y := hiWord(lParam)
		if st.panning {
			st.panDX = x - st.panStart.X
			st.panDY = y - st.panStart.Y
			_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
			return 0
		}
		if st.dragging {
			st.curPt = point{X: x, Y: y}
			_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
			return 0
		}
		if st.ocrActive {
			if st.ocrDrag {
				if idx := st.ocrBoxAt(x, y); idx >= 0 {
					st.setOCRBoxSelected(idx, st.ocrDragSelect)
				}
			} else {
				hover := st.ocrBoxAt(x, y)
				if hover != st.hoverBox {
					st.hoverBox = hover
					_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
				}
			}
			return 0
		}
		return 0
	case wmLButtonUp:
		if st.ocrDrag {
			st.ocrDrag = false
			_, _, _ = pReleaseCapture.Call()
			return 0
		}
		if st.dragging {
			_, _, _ = pReleaseCapture.Call()
			st.dragging = false
			st.curPt = point{X: loWord(lParam), Y: hiWord(lParam)}
			sr := normalizedClientDragRect(st.startPt, st.curPt, st.imgRect)
			if sr.Right-sr.Left >= 4 && sr.Bottom-sr.Top >= 4 {
				p0 := st.clientToRaw(sr.Left, sr.Top)
				p1 := st.clientToRaw(sr.Right, sr.Bottom)
				rw := float64(st.raw.Bounds().Dx())
				rh := float64(st.raw.Bounds().Dy())
				st.redacts = append(st.redacts, render.RedactRect{
					X0:   float64(p0.X) / rw,
					Y0:   float64(p0.Y) / rh,
					X1:   float64(p1.X) / rw,
					Y1:   float64(p1.Y) / rh,
					Mode: st.mode,
				})
				st.ocrApplied = 0
				st.confirmDone = false
				st.rebuildPreview()
			} else if st.ocrActive {
				st.note = "No word here - drag to draw a box"
			}
			_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmMouseWheel:
		if st.askDelete {
			return 0
		}
		var pt point
		_, _, _ = pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		_, _, _ = pScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		if !ptInImage(st.imgRect, pt.X, pt.Y) {
			return 0
		}
		delta := int32(int16(uint16(wParam >> 16)))
		if delta == 0 {
			return 0
		}
		// Keep the raw point under the cursor fixed while the zoom changes.
		src := st.viewSourceRect()
		sx := float64(src.Dx()) / float64(st.imgRect.Dx())
		sy := float64(src.Dy()) / float64(st.imgRect.Dy())
		rawX := float64(src.Min.X) + float64(pt.X-int32(st.imgRect.Min.X))*sx
		rawY := float64(src.Min.Y) + float64(pt.Y-int32(st.imgRect.Min.Y))*sy
		st.zoom = math.Max(1, math.Min(8, st.zoom*math.Pow(1.08, float64(delta)/120)))
		scale := st.baseScale() * st.zoom
		st.setViewCenter(
			rawX-(float64(pt.X-int32(st.imgRect.Min.X))-float64(st.imgRect.Dx())/2)/scale,
			rawY-(float64(pt.Y-int32(st.imgRect.Min.Y))-float64(st.imgRect.Dy())/2)/scale,
		)
		st.rebuildPreview()
		_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
		_, _, _ = pUpdateWindow.Call(hwnd)
		return 0
	case wmMButtonDown:
		x := loWord(lParam)
		y := hiWord(lParam)
		if ptInImage(st.imgRect, x, y) {
			st.panning = true
			st.panStart = point{X: x, Y: y}
			st.panCX = st.viewCX
			st.panCY = st.viewCY
			st.panDX = 0
			st.panDY = 0
			_, _, _ = pSetCapture.Call(hwnd)
		}
		return 0
	case wmMButtonUp:
		if st.panning {
			scale := st.baseScale() * st.zoom
			st.setViewCenter(st.panCX-float64(st.panDX)/scale, st.panCY-float64(st.panDY)/scale)
			st.panning = false
			st.panDX = 0
			st.panDY = 0
			_, _, _ = pReleaseCapture.Call()
			st.rebuildPreview()
			_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
			_, _, _ = pUpdateWindow.Call(hwnd)
		}
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
	return r
}

func ptInImage(r image.Rectangle, x, y int32) bool {
	return int(x) >= r.Min.X && int(x) < r.Max.X && int(y) >= r.Min.Y && int(y) < r.Max.Y
}

func redactModeLabel(m render.RedactMode) string {
	switch m {
	case render.RedactBlur:
		return "Blur"
	case render.RedactPixelate:
		return "Pixelate"
	default:
		return "Solid"
	}
}

func nextRedactMode(m render.RedactMode) render.RedactMode {
	switch m {
	case render.RedactSolid:
		return render.RedactPixelate
	case render.RedactPixelate:
		return render.RedactBlur
	default:
		return render.RedactSolid
	}
}

func rectsOverlap(a, b rect) bool {
	return a.Left < b.Right && a.Right > b.Left && a.Top < b.Bottom && a.Bottom > b.Top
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

func minI32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}

func maxI32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

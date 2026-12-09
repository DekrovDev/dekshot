//go:build windows

package win

import (
	"fmt"
	"image"
	"math"
	"syscall"
	"unsafe"

	"github.com/DekrovDev/dekshot/internal/render"
)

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
	btnDone    rect
	btnCancel  rect
	done       bool
	canceled   bool
}

var (
	activeRedact    *redactModalState
	redactClassInit bool
)

// RunRedactModal opens an interactive window to pixelate/blur secrets on raw, returning updated RedactRects.
func RunRedactModal(raw *image.NRGBA, existing []render.RedactRect, nearPt point) ([]render.RedactRect, bool) {
	if raw == nil {
		return existing, false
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

	winW := maxIntWin(int(math.Round(520*scale)), dispW+pad*2)
	winH := topBarH + dispH + pad*2
	imgX := (winW - dispW) / 2
	imgY := topBarH + pad

	copied := make([]render.RedactRect, len(existing))
	copy(copied, existing)

	st := &redactModalState{
		raw:      raw,
		redacts:  copied,
		origCopy: append([]render.RedactRect(nil), existing...),
		mode:     render.RedactPixelate,
		imgRect:  image.Rect(imgX, imgY, imgX+dispW, imgY+dispH),
		winW:     winW,
		winH:     winH,
		scale:    scale,
	}
	st.rebuildPreview()
	defer func() {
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

	bh := int32(math.Round(30 * scale))
	by := int32((topBarH - int(bh)) / 2)
	x := int32(pad)
	st.btnMode = rect{x, by, x + int32(math.Round(118*scale)), by + bh}
	x = st.btnMode.Right + int32(math.Round(8*scale))
	st.btnUndo = rect{x, by, x + int32(math.Round(70*scale)), by + bh}
	x = st.btnUndo.Right + int32(math.Round(8*scale))
	st.btnClear = rect{x, by, x + int32(math.Round(70*scale)), by + bh}

	st.btnCancel = rect{int32(winW - pad - int(math.Round(78*scale))), by, int32(winW - pad), by + bh}
	st.btnDone = rect{st.btnCancel.Left - int32(math.Round(86*scale)), by, st.btnCancel.Left - int32(math.Round(8*scale)), by + bh}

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
		return existing, false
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
		return st.origCopy, false
	}
	return st.redacts, true
}

func (st *redactModalState) rebuildPreview() {
	if st.previewClean != nil {
		st.previewClean()
		st.previewClean = nil
	}
	clone := render.CloneNRGBA(st.raw)
	render.ApplyRedacts(clone, st.redacts)
	st.previewImg = render.ResizeNRGBA(clone, st.imgRect.Dx(), st.imgRect.Dy())
	st.previewDC, _, st.previewClean = CreateOpaqueDIBFromNRGBA(st.previewImg, 1.0)
}

func (st *redactModalState) paint(hdc uintptr) {
	full := rect{0, 0, int32(st.winW), int32(st.winH)}
	bgBr, _, _ := pCreateSolidBrush.Call(0x001B1717)
	_, _, _ = pFillRect.Call(st.backDC, uintptr(unsafe.Pointer(&full)), bgBr)
	_, _, _ = pDeleteObject.Call(bgBr)

	borderBr, _, _ := pCreateSolidBrush.Call(0x0045454C)
	_, _, _ = pFrameRect.Call(st.backDC, uintptr(unsafe.Pointer(&full)), borderBr)
	_, _, _ = pDeleteObject.Call(borderBr)

	modeTxt := "Mode: Pixelate"
	if st.mode == render.RedactBlur {
		modeTxt = "Mode: Blur"
	}
	drawModalBtn(st.backDC, st.btnMode, modeTxt, 0x002D2727, st.scale)
	drawModalBtn(st.backDC, st.btnUndo, fmt.Sprintf("Undo (%d)", len(st.redacts)), 0x002D2727, st.scale)
	drawModalBtn(st.backDC, st.btnClear, "Clear", 0x002D2727, st.scale)
	drawModalBtn(st.backDC, st.btnDone, "Done", 0x003A3A42, st.scale)
	drawModalBtn(st.backDC, st.btnCancel, "Cancel", 0x002D2727, st.scale)

	_, _, _ = pBitBlt.Call(
		st.backDC,
		uintptr(st.imgRect.Min.X), uintptr(st.imgRect.Min.Y),
		uintptr(st.imgRect.Dx()), uintptr(st.imgRect.Dy()),
		st.previewDC, 0, 0, srcCopy,
	)

	if st.dragging {
		sr := normalizedClientDragRect(st.startPt, st.curPt, st.imgRect)
		if sr.Right-sr.Left >= 3 && sr.Bottom-sr.Top >= 3 {
			br, _, _ := pCreateSolidBrush.Call(0x00EAEAEF)
			_, _, _ = pFrameRect.Call(st.backDC, uintptr(unsafe.Pointer(&sr)), br)
			_, _, _ = pDeleteObject.Call(br)
		}
	}

	_, _, _ = pBitBlt.Call(hdc, 0, 0, uintptr(st.winW), uintptr(st.winH), st.backDC, 0, 0, srcCopy)
}

func drawModalBtn(dc uintptr, r rect, text string, bgrColor uintptr, scale float64) {
	br, _, _ := pCreateSolidBrush.Call(bgrColor)
	pen, _, _ := pCreatePen.Call(0, 1, 0x004D4D54)
	ob, _, _ := pSelectObject.Call(dc, br)
	op, _, _ := pSelectObject.Call(dc, pen)
	rad := uintptr(math.Round(float64(r.Bottom-r.Top)))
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
		switch wParam {
		case vkEscape:
			st.canceled = true
			return 0
		case vkReturn:
			st.done = true
			return 0
		case 'Z':
			ctrlState, _, _ := pGetKeyState.Call(vkControl)
			if ctrlState&0x8000 != 0 && len(st.redacts) > 0 {
				st.redacts = st.redacts[:len(st.redacts)-1]
				st.rebuildPreview()
				_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
			}
			return 0
		}
	case wmLButtonDown:
		x := loWord(lParam)
		y := hiWord(lParam)
		switch {
		case ptInRect(st.btnMode, x, y):
			if st.mode == render.RedactPixelate {
				st.mode = render.RedactBlur
			} else {
				st.mode = render.RedactPixelate
			}
			_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
		case ptInRect(st.btnUndo, x, y):
			if len(st.redacts) > 0 {
				st.redacts = st.redacts[:len(st.redacts)-1]
				st.rebuildPreview()
				_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
			}
		case ptInRect(st.btnClear, x, y):
			st.redacts = nil
			st.rebuildPreview()
			_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
		case ptInRect(st.btnDone, x, y):
			st.done = true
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
		if st.dragging {
			st.curPt = point{X: loWord(lParam), Y: hiWord(lParam)}
			_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmLButtonUp:
		if st.dragging {
			_, _, _ = pReleaseCapture.Call()
			st.dragging = false
			st.curPt = point{X: loWord(lParam), Y: hiWord(lParam)}
			sr := normalizedClientDragRect(st.startPt, st.curPt, st.imgRect)
			if sr.Right-sr.Left >= 4 && sr.Bottom-sr.Top >= 4 {
				iw := float64(st.imgRect.Dx())
				ih := float64(st.imgRect.Dy())
				st.redacts = append(st.redacts, render.RedactRect{
					X0:   float64(int(sr.Left)-st.imgRect.Min.X) / iw,
					Y0:   float64(int(sr.Top)-st.imgRect.Min.Y) / ih,
					X1:   float64(int(sr.Right)-st.imgRect.Min.X) / iw,
					Y1:   float64(int(sr.Bottom)-st.imgRect.Min.Y) / ih,
					Mode: st.mode,
				})
				st.rebuildPreview()
			}
			_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
	return r
}

func ptInImage(r image.Rectangle, x, y int32) bool {
	return int(x) >= r.Min.X && int(x) < r.Max.X && int(y) >= r.Min.Y && int(y) < r.Max.Y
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

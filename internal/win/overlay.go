//go:build windows

package win

import (
	"fmt"
	"image"
	"syscall"
	"unsafe"
)

type overlayState struct {
	screenImg *image.NRGBA
	vsRect    rect
	windows   []WindowTarget

	brightDC      uintptr
	brightCleanup func()
	dimDC         uintptr
	dimCleanup    func()
	backDC        uintptr
	backBmp       uintptr
	backOldBmp    uintptr

	hwnd       uintptr
	recordMode bool
	dragging   bool
	snapMode   bool
	startPt    point // client coords
	curPt      point // client coords
	selRect    rect  // client coords
	selHWND    uintptr
	confirmed  bool
	canceled   bool
}

var activeOverlay *overlayState

// RunSelectionOverlay captures the screen immediately and lets the user drag a region or click a window.
// Returns nil, nil if the user cancels with Esc or right-click.
func RunSelectionOverlay(excludeHWND uintptr) (*image.NRGBA, error) {
	shot, _, sr, _, ok, err := runOverlayInternal(excludeHWND, false)
	if err != nil || !ok {
		return nil, err
	}
	w, h := int(sr.Right-sr.Left), int(sr.Bottom-sr.Top)
	if w < 4 || h < 4 {
		return nil, nil
	}
	crop := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := int(sr.Top) + y
		srcOff := sy*shot.Stride + int(sr.Left)*4
		dstOff := y * crop.Stride
		copy(crop.Pix[dstOff:dstOff+crop.Stride], shot.Pix[srcOff:srcOff+crop.Stride])
	}
	return crop, nil
}

// RunRecordRegionOverlay lets the user select a screen recording region (drag, click window to follow it, or press F for full monitor).
// Returns the absolute screen coordinates, target window HWND (when snapped to a window, else 0), and ok=true.
func RunRecordRegionOverlay(excludeHWND uintptr) (rect, uintptr, bool, error) {
	_, vs, sr, targetHWND, ok, err := runOverlayInternal(excludeHWND, true)
	if err != nil || !ok {
		return rect{}, 0, false, err
	}
	abs := rect{
		Left:   vs.Left + sr.Left,
		Top:    vs.Top + sr.Top,
		Right:  vs.Left + sr.Right,
		Bottom: vs.Top + sr.Bottom,
	}
	if abs.Right-abs.Left < 16 || abs.Bottom-abs.Top < 16 {
		return rect{}, 0, false, nil
	}
	return abs, targetHWND, true, nil
}

func runOverlayInternal(excludeHWND uintptr, recordMode bool) (*image.NRGBA, rect, rect, uintptr, bool, error) {
	shot, vs, err := CaptureVirtualScreen()
	if err != nil {
		return nil, vs, rect{}, 0, false, err
	}
	w := int(vs.Right - vs.Left)
	h := int(vs.Bottom - vs.Top)

	brightDC, _, brightClean := CreateOpaqueDIBFromNRGBA(shot, 1.0)
	defer brightClean()
	dimDC, _, dimClean := CreateOpaqueDIBFromNRGBA(shot, 0.45)
	defer dimClean()

	screenDC, _, _ := pGetDC.Call(0)
	backDC, _, _ := pCreateCompatibleDC.Call(screenDC)
	backBmp, _, _ := pCreateDIBSection.Call(backDC, uintptr(unsafe.Pointer(&bitmapInfo{
		BmiHeader: bitmapInfoHeader{
			BiSize:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			BiWidth:    int32(w),
			BiHeight:   -int32(h),
			BiPlanes:   1,
			BiBitCount: 32,
		},
	})), 0, uintptr(unsafe.Pointer(new(unsafe.Pointer))), 0, 0)
	_, _, _ = pReleaseDC.Call(0, screenDC)
	if backBmp == 0 {
		_, _, _ = pDeleteDC.Call(backDC)
		return nil, vs, rect{}, 0, false, fmt.Errorf("overlay backbuffer creation failed")
	}
	backOld, _, _ := pSelectObject.Call(backDC, backBmp)
	defer func() {
		_, _, _ = pSelectObject.Call(backDC, backOld)
		_, _, _ = pDeleteObject.Call(backBmp)
		_, _, _ = pDeleteDC.Call(backDC)
	}()

	st := &overlayState{
		screenImg:     shot,
		vsRect:        vs,
		windows:       EnumVisibleWindows(excludeHWND),
		brightDC:      brightDC,
		brightCleanup: brightClean,
		dimDC:         dimDC,
		dimCleanup:    dimClean,
		backDC:        backDC,
		backBmp:       backBmp,
		backOldBmp:    backOld,
		recordMode:    recordMode,
		snapMode:      true,
	}
	activeOverlay = st
	defer func() { activeOverlay = nil }()

	hInst, _, _ := pGetModuleHandleW.Call(0)
	hCross, _, _ := pLoadCursorW.Call(0, idcCross)
	clsName := utf16Ptr("DekShotOverlayClass")
	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(overlayWndProc),
		HInstance:     hInst,
		HCursor:       hCross,
		LpszClassName: clsName,
	}
	_, _, _ = pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	title := "DekShot Capture"
	if recordMode {
		title = "DekShot Record Region"
	}
	hwnd, _, err := pCreateWindowExW.Call(
		wsExTopmost|wsExToolWin,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(utf16Ptr(title))),
		wsPopup|wsVisible,
		uintptr(vs.Left), uintptr(vs.Top), uintptr(w), uintptr(h),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return nil, vs, rect{}, 0, false, fmt.Errorf("overlay CreateWindowExW failed: %v", err)
	}
	st.hwnd = hwnd
	_, _, _ = pSetForegroundWindow.Call(hwnd)
	st.updateSnapAtCursor()
	_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)

	var m msg
	for !st.confirmed && !st.canceled {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		_, _, _ = pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}

	_, _, _ = pDestroyWindow.Call(hwnd)

	if st.canceled || !st.confirmed {
		return nil, vs, rect{}, 0, false, nil
	}
	return shot, vs, st.selRect, st.selHWND, true, nil
}

func (st *overlayState) updateSnapAtCursor() {
	pt := getCursorPos()
	st.curPt = point{X: pt.X - st.vsRect.Left, Y: pt.Y - st.vsRect.Top}
	if st.dragging {
		return
	}
	if !st.snapMode {
		st.selRect = rect{}
		st.selHWND = 0
		return
	}
	w := st.vsRect.Right - st.vsRect.Left
	h := st.vsRect.Bottom - st.vsRect.Top
	for _, winT := range st.windows {
		if ptInRect(winT.Rect, pt.X, pt.Y) {
			r := rect{
				Left:   clampI32(winT.Rect.Left-st.vsRect.Left, 0, w),
				Top:    clampI32(winT.Rect.Top-st.vsRect.Top, 0, h),
				Right:  clampI32(winT.Rect.Right-st.vsRect.Left, 0, w),
				Bottom: clampI32(winT.Rect.Bottom-st.vsRect.Top, 0, h),
			}
			if r.Right-r.Left >= 8 && r.Bottom-r.Top >= 8 {
				st.selRect = r
				st.selHWND = winT.HWND
				return
			}
		}
	}
	st.selRect = rect{}
	st.selHWND = 0
}

func (st *overlayState) paint(hdc uintptr) {
	w := int(st.vsRect.Right - st.vsRect.Left)
	h := int(st.vsRect.Bottom - st.vsRect.Top)

	// 1) Base dimmed screen
	_, _, _ = pBitBlt.Call(st.backDC, 0, 0, uintptr(w), uintptr(h), st.dimDC, 0, 0, srcCopy)

	// 2) Bright cutout for current selection / hovered window
	sr := st.selRect
	sw := int(sr.Right - sr.Left)
	sh := int(sr.Bottom - sr.Top)
	if sw > 0 && sh > 0 {
		_, _, _ = pBitBlt.Call(st.backDC, uintptr(sr.Left), uintptr(sr.Top), uintptr(sw), uintptr(sh), st.brightDC, uintptr(sr.Left), uintptr(sr.Top), srcCopy)

		// Crisp 1px Ghost-style white frame around selection
		brush, _, _ := pCreateSolidBrush.Call(0x00EAEAEF)
		outer := sr
		_, _, _ = pFrameRect.Call(st.backDC, uintptr(unsafe.Pointer(&outer)), brush)
		_, _, _ = pDeleteObject.Call(brush)

		// Resolution pill near selection corner (#17171b Ghost capsule look)
		label := fmt.Sprintf(" %d × %d ", sw, sh)
		if !st.dragging && st.snapMode && st.selHWND != 0 {
			if st.recordMode {
				label = fmt.Sprintf(" Follow Window  %d × %d ", sw, sh)
			} else {
				label = fmt.Sprintf(" Window  %d × %d ", sw, sh)
			}
		}
		pillW := int32(len(label)*7 + 18)
		pillH := int32(24)
		px := sr.Left
		py := sr.Top - pillH - 6
		if py < 6 {
			py = sr.Top + 6
		}
		if px+pillW > int32(w)-6 {
			px = int32(w) - pillW - 6
		}
		pillRect := rect{px, py, px + pillW, py + pillH}
		bgBr, _, _ := pCreateSolidBrush.Call(0x001B1717)
		_, _, _ = pFillRect.Call(st.backDC, uintptr(unsafe.Pointer(&pillRect)), bgBr)
		_, _, _ = pDeleteObject.Call(bgBr)
		rimBr, _, _ := pCreateSolidBrush.Call(0x004A4A52)
		_, _, _ = pFrameRect.Call(st.backDC, uintptr(unsafe.Pointer(&pillRect)), rimBr)
		_, _, _ = pDeleteObject.Call(rimBr)

		fnt, _, _ := pCreateFontW.Call(13, 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(utf16Ptr("Segoe UI"))))
		oldF, _, _ := pSelectObject.Call(st.backDC, fnt)
		_, _, _ = pSetBkMode.Call(st.backDC, 1)
		_, _, _ = pSetTextColor.Call(st.backDC, 0x00FFFFFF)
		_, _, _ = pDrawTextW.Call(st.backDC, uintptr(unsafe.Pointer(utf16Ptr(label))), ^uintptr(0), uintptr(unsafe.Pointer(&pillRect)), 0x25)
		_, _, _ = pSelectObject.Call(st.backDC, oldF)
		_, _, _ = pDeleteObject.Call(fnt)
	}

	if st.recordMode {
		mon := MonitorFullRectFromPoint(getCursorPos())
		hint := " Record Screen: Drag area  ·  Click window  ·  F = Full Screen  ·  Esc = Cancel "
		hw := int32(len(hint)*7 + 20)
		hh := int32(28)
		hx := (mon.Left - st.vsRect.Left) + ((mon.Right - mon.Left) - hw)/2
		hy := (mon.Top - st.vsRect.Top) + 16
		hr := rect{hx, hy, hx + hw, hy + hh}
		bgBr, _, _ := pCreateSolidBrush.Call(0x001B1717)
		_, _, _ = pFillRect.Call(st.backDC, uintptr(unsafe.Pointer(&hr)), bgBr)
		_, _, _ = pDeleteObject.Call(bgBr)
		rimBr, _, _ := pCreateSolidBrush.Call(0x0052525B)
		_, _, _ = pFrameRect.Call(st.backDC, uintptr(unsafe.Pointer(&hr)), rimBr)
		_, _, _ = pDeleteObject.Call(rimBr)
		fnt, _, _ := pCreateFontW.Call(13, 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(utf16Ptr("Segoe UI"))))
		oldF, _, _ := pSelectObject.Call(st.backDC, fnt)
		_, _, _ = pSetBkMode.Call(st.backDC, 1)
		_, _, _ = pSetTextColor.Call(st.backDC, 0x00F4F4F5)
		_, _, _ = pDrawTextW.Call(st.backDC, uintptr(unsafe.Pointer(utf16Ptr(hint))), ^uintptr(0), uintptr(unsafe.Pointer(&hr)), 0x25)
		_, _, _ = pSelectObject.Call(st.backDC, oldF)
		_, _, _ = pDeleteObject.Call(fnt)
	}

	_, _, _ = pBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), st.backDC, 0, 0, srcCopy)
}

func overlayWndProc(hwnd, umsg, wParam, lParam uintptr) uintptr {
	st := activeOverlay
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
		case vkSpace:
			if !st.dragging {
				st.snapMode = !st.snapMode
				st.updateSnapAtCursor()
				_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
			}
			return 0
		case vkF:
			if st.recordMode {
				mon := MonitorFullRectFromPoint(getCursorPos())
				st.selHWND = 0
				st.selRect = rect{
					Left:   mon.Left - st.vsRect.Left,
					Top:    mon.Top - st.vsRect.Top,
					Right:  mon.Right - st.vsRect.Left,
					Bottom: mon.Bottom - st.vsRect.Top,
				}
				st.confirmed = true
			}
			return 0
		case vkReturn:
			if st.selRect.Right-st.selRect.Left >= 4 && st.selRect.Bottom-st.selRect.Top >= 4 {
				st.confirmed = true
			}
			return 0
		}
	case wmRButtonDown:
		st.canceled = true
		return 0
	case wmLButtonDown:
		x := loWord(lParam)
		y := hiWord(lParam)
		st.dragging = true
		st.startPt = point{X: x, Y: y}
		st.curPt = point{X: x, Y: y}
		_, _, _ = pSetCapture.Call(hwnd)
		return 0
	case wmMouseMove:
		x := loWord(lParam)
		y := hiWord(lParam)
		st.curPt = point{X: x, Y: y}
		if st.dragging {
			if abs32(x-st.startPt.X) >= 6 || abs32(y-st.startPt.Y) >= 6 {
				left, right := st.startPt.X, x
				if left > right {
					left, right = right, left
				}
				top, bottom := st.startPt.Y, y
				if top > bottom {
					top, bottom = bottom, top
				}
				st.selRect = rect{Left: left, Top: top, Right: right, Bottom: bottom}
				st.selHWND = 0
			}
		} else {
			st.updateSnapAtCursor()
		}
		_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmLButtonUp:
		if st.dragging {
			_, _, _ = pReleaseCapture.Call()
			x := loWord(lParam)
			y := hiWord(lParam)
			if abs32(x-st.startPt.X) >= 6 || abs32(y-st.startPt.Y) >= 6 {
				left, right := st.startPt.X, x
				if left > right {
					left, right = right, left
				}
				top, bottom := st.startPt.Y, y
				if top > bottom {
					top, bottom = bottom, top
				}
				st.selRect = rect{Left: left, Top: top, Right: right, Bottom: bottom}
				st.selHWND = 0
			} else {
				// Click without drag: confirm window under cursor if snap mode highlighted one.
				st.dragging = false
				st.updateSnapAtCursor()
			}
			st.dragging = false
			if st.selRect.Right-st.selRect.Left >= 4 && st.selRect.Bottom-st.selRect.Top >= 4 {
				st.confirmed = true
			}
		}
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
	return r
}

func clampI32(v, lo, hi int32) int32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

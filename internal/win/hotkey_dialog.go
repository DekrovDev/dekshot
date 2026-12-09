//go:build windows

package win

import (
	"math"
	"syscall"
	"unsafe"

	"github.com/DekrovDev/dekshot/internal/config"
)

type hotkeyDialogState struct {
	hwnd      uintptr
	spec      string
	scale     float64
	winW      int
	winH      int
	btnSave   rect
	btnOff    rect
	btnCancel rect
	done      bool
	canceled  bool
}

var (
	activeHKDlg        *hotkeyDialogState
	hotkeyDlgClassInit bool
)

// RunHotkeyDialog shows a small native shortcut capture dialog and returns the chosen hotkey spec (or "none").
func RunHotkeyDialog(current string) (string, bool) {
	work, scale := MonitorWorkAreaFromPoint(getCursorPos())
	winW := int(math.Round(380 * scale))
	winH := int(math.Round(168 * scale))

	st := &hotkeyDialogState{
		spec:  current,
		scale: scale,
		winW:  winW,
		winH:  winH,
	}
	pad := int32(math.Round(16 * scale))
	bh := int32(math.Round(30 * scale))
	by := int32(winH) - pad - bh
	bw := int32(math.Round(96 * scale))
	st.btnSave = rect{pad, by, pad + bw, by + bh}
	st.btnOff = rect{st.btnSave.Right + int32(math.Round(8*scale)), by, st.btnSave.Right + int32(math.Round(8*scale)) + bw, by + bh}
	st.btnCancel = rect{int32(winW) - pad - bw, by, int32(winW) - pad, by + bh}

	activeHKDlg = st
	defer func() { activeHKDlg = nil }()

	hInst, _, _ := pGetModuleHandleW.Call(0)
	clsName := utf16Ptr("DekShotHotkeyDlg")
	if !hotkeyDlgClassInit {
		hotkeyDlgClassInit = true
		hArrow, _, _ := pLoadCursorW.Call(0, idcArrow)
		wc := wndClassExW{
			CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			LpfnWndProc:   syscall.NewCallback(hotkeyDlgWndProc),
			HInstance:     hInst,
			HCursor:       hArrow,
			LpszClassName: clsName,
		}
		_, _, _ = pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	}

	wx := int(work.Left) + (int(work.Right-work.Left)-winW)/2
	wy := int(work.Top) + (int(work.Bottom-work.Top)-winH)/2
	hwnd, _, _ := pCreateWindowExW.Call(
		wsExTopmost|wsExToolWin,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(utf16Ptr("DekShot — Change Hotkey"))),
		wsPopup|wsVisible,
		uintptr(wx), uintptr(wy), uintptr(winW), uintptr(winH),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return current, false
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
		return current, false
	}
	return st.spec, true
}

func (st *hotkeyDialogState) paint(hdc uintptr) {
	screenDC, _, _ := pGetDC.Call(0)
	memDC, _, _ := pCreateCompatibleDC.Call(screenDC)
	bmp, _, _ := pCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bitmapInfo{
		BmiHeader: bitmapInfoHeader{
			BiSize:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			BiWidth:    int32(st.winW),
			BiHeight:   -int32(st.winH),
			BiPlanes:   1,
			BiBitCount: 32,
		},
	})), 0, uintptr(unsafe.Pointer(new(unsafe.Pointer))), 0, 0)
	_, _, _ = pReleaseDC.Call(0, screenDC)
	old, _, _ := pSelectObject.Call(memDC, bmp)
	defer func() {
		_, _, _ = pSelectObject.Call(memDC, old)
		_, _, _ = pDeleteObject.Call(bmp)
		_, _, _ = pDeleteDC.Call(memDC)
	}()

	full := rect{0, 0, int32(st.winW), int32(st.winH)}
	bgBr, _, _ := pCreateSolidBrush.Call(0x001B1717)
	_, _, _ = pFillRect.Call(memDC, uintptr(unsafe.Pointer(&full)), bgBr)
	_, _, _ = pDeleteObject.Call(bgBr)

	bdBr, _, _ := pCreateSolidBrush.Call(0x0045454C)
	_, _, _ = pFrameRect.Call(memDC, uintptr(unsafe.Pointer(&full)), bdBr)
	_, _, _ = pDeleteObject.Call(bdBr)

	pad := int32(math.Round(16 * st.scale))
	titleR := rect{pad, pad, int32(st.winW) - pad, pad + int32(math.Round(24*st.scale))}
	drawModalText(memDC, titleR, "Press any shortcut (e.g. Ctrl+Shift+X, PrintScreen, F9):", 13, 0x00EAEAEF, st.scale, false)

	boxR := rect{pad, titleR.Bottom + int32(math.Round(10*st.scale)), int32(st.winW) - pad, titleR.Bottom + int32(math.Round(52*st.scale))}
	boxBr, _, _ := pCreateSolidBrush.Call(0x00252121)
	_, _, _ = pFillRect.Call(memDC, uintptr(unsafe.Pointer(&boxR)), boxBr)
	_, _, _ = pDeleteObject.Call(boxBr)
	boxBd, _, _ := pCreateSolidBrush.Call(0x005A5A64)
	_, _, _ = pFrameRect.Call(memDC, uintptr(unsafe.Pointer(&boxR)), boxBd)
	_, _, _ = pDeleteObject.Call(boxBd)

	disp := st.spec
	if config.IsHotkeyDisabled(disp) {
		disp = "Disabled (none)"
	}
	drawModalText(memDC, boxR, disp, 17, 0x00FFFFFF, st.scale, true)

	drawModalBtn(memDC, st.btnSave, "Save", 0x003A3A42, st.scale)
	drawModalBtn(memDC, st.btnOff, "Disable", 0x002D2727, st.scale)
	drawModalBtn(memDC, st.btnCancel, "Cancel", 0x002D2727, st.scale)

	_, _, _ = pBitBlt.Call(hdc, 0, 0, uintptr(st.winW), uintptr(st.winH), memDC, 0, 0, srcCopy)
}

func drawModalText(dc uintptr, r rect, text string, size float64, bgrColor uintptr, scale float64, center bool) {
	fnt, _, _ := pCreateFontW.Call(uintptr(math.Round(size*scale)), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(utf16Ptr("Segoe UI"))))
	oldF, _, _ := pSelectObject.Call(dc, fnt)
	_, _, _ = pSetBkMode.Call(dc, 1)
	_, _, _ = pSetTextColor.Call(dc, bgrColor)
	flags := uintptr(0x24)
	if center {
		flags |= 0x01
	}
	_, _, _ = pDrawTextW.Call(dc, uintptr(unsafe.Pointer(utf16Ptr(text))), ^uintptr(0), uintptr(unsafe.Pointer(&r)), flags)
	_, _, _ = pSelectObject.Call(dc, oldF)
	_, _, _ = pDeleteObject.Call(fnt)
}

func hotkeyDlgWndProc(hwnd, umsg, wParam, lParam uintptr) uintptr {
	st := activeHKDlg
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
	case wmKeyDown, wmSysKeyDown:
		vk := uint32(wParam)
		if vk == vkEscape {
			st.canceled = true
			return 0
		}
		if vk == vkControl || vk == vkShift || vk == vkMenu || vk == vkLWin || vk == vkRWin {
			return 0
		}
		var mods uint32
		if isKeyDown(vkControl) {
			mods |= config.ModControl
		}
		if isKeyDown(vkMenu) {
			mods |= config.ModAlt
		}
		if isKeyDown(vkShift) {
			mods |= config.ModShift
		}
		if isKeyDown(vkLWin) || isKeyDown(vkRWin) {
			mods |= config.ModWin
		}
		cand := config.FormatHotkey(mods, vk)
		if cand != "" {
			if _, _, err := config.ParseHotkey(cand); err == nil {
				st.spec = cand
				_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
			}
		}
		return 0
	case wmLButtonDown:
		x := loWord(lParam)
		y := hiWord(lParam)
		switch {
		case ptInRect(st.btnSave, x, y):
			st.done = true
		case ptInRect(st.btnOff, x, y):
			st.spec = "none"
			st.done = true
		case ptInRect(st.btnCancel, x, y):
			st.canceled = true
		}
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
	return r
}

func isKeyDown(vk uint32) bool {
	r, _, _ := pGetKeyState.Call(uintptr(vk))
	return r&0x8000 != 0
}

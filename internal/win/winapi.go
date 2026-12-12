//go:build windows

package win

import (
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")
	shcore   = syscall.NewLazyDLL("shcore.dll")

	pGetModuleHandleW        = kernel32.NewProc("GetModuleHandleW")
	pCreateMutexW            = kernel32.NewProc("CreateMutexW")
	pCloseHandle             = kernel32.NewProc("CloseHandle")
	pGlobalAlloc             = kernel32.NewProc("GlobalAlloc")
	pGlobalFree              = kernel32.NewProc("GlobalFree")
	pGlobalLock              = kernel32.NewProc("GlobalLock")
	pGlobalUnlock            = kernel32.NewProc("GlobalUnlock")
	pGlobalSize              = kernel32.NewProc("GlobalSize")
	pRtlMoveMemory           = kernel32.NewProc("RtlMoveMemory")
	pSetProcessWorkingSetSize = kernel32.NewProc("SetProcessWorkingSetSize")
	pSetProcessDpiCtx        = user32.NewProc("SetProcessDpiAwarenessContext")
	pSetProcessDPIAware      = user32.NewProc("SetProcessDPIAware")
	pGetDpiForMonitor        = shcore.NewProc("GetDpiForMonitor")
	pGetSystemMetrics        = user32.NewProc("GetSystemMetrics")
	pMonitorFromPoint        = user32.NewProc("MonitorFromPoint")
	pGetMonitorInfoW         = user32.NewProc("GetMonitorInfoW")
	pRegisterClassExW        = user32.NewProc("RegisterClassExW")
	pCreateWindowExW         = user32.NewProc("CreateWindowExW")
	pDestroyWindow           = user32.NewProc("DestroyWindow")
	pShowWindow              = user32.NewProc("ShowWindow")
	pSetWindowPos            = user32.NewProc("SetWindowPos")
	pMoveWindow              = user32.NewProc("MoveWindow")
	pGetWindowRect           = user32.NewProc("GetWindowRect")
	pGetClientRect           = user32.NewProc("GetClientRect")
	pInvalidateRect          = user32.NewProc("InvalidateRect")
	pUpdateWindow            = user32.NewProc("UpdateWindow")
	pUpdateLayeredWindow     = user32.NewProc("UpdateLayeredWindow")
	pSetLayeredWindowAttr    = user32.NewProc("SetLayeredWindowAttributes")
	pSetWindowRgn            = user32.NewProc("SetWindowRgn")
	pDefWindowProcW          = user32.NewProc("DefWindowProcW")
	pGetMessageW             = user32.NewProc("GetMessageW")
	pTranslateMessage        = user32.NewProc("TranslateMessage")
	pDispatchMessageW        = user32.NewProc("DispatchMessageW")
	pPostQuitMessage         = user32.NewProc("PostQuitMessage")
	pPostMessageW            = user32.NewProc("PostMessageW")
	pSendMessageW            = user32.NewProc("SendMessageW")
	pSetTimer                = user32.NewProc("SetTimer")
	pKillTimer               = user32.NewProc("KillTimer")
	pRegisterHotKey          = user32.NewProc("RegisterHotKey")
	pUnregisterHotKey        = user32.NewProc("UnregisterHotKey")
	pRegisterWindowMessageW  = user32.NewProc("RegisterWindowMessageW")
	pLoadIconW               = user32.NewProc("LoadIconW")
	pLoadCursorW             = user32.NewProc("LoadCursorW")
	pSetCursor               = user32.NewProc("SetCursor")
	pCreateIconIndirect      = user32.NewProc("CreateIconIndirect")
	pDestroyIcon             = user32.NewProc("DestroyIcon")
	pMessageBoxW             = user32.NewProc("MessageBoxW")
	pGetCursorPos            = user32.NewProc("GetCursorPos")
	pScreenToClient          = user32.NewProc("ScreenToClient")
	pClientToScreen          = user32.NewProc("ClientToScreen")
	pSetCapture              = user32.NewProc("SetCapture")
	pReleaseCapture          = user32.NewProc("ReleaseCapture")
	pTrackMouseEvent          = user32.NewProc("TrackMouseEvent")
	pSetWindowDisplayAffinity = user32.NewProc("SetWindowDisplayAffinity")
	pSetWinEventHook          = user32.NewProc("SetWinEventHook")
	pUnhookWinEvent           = user32.NewProc("UnhookWinEvent")
	pGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	pPrintWindow              = user32.NewProc("PrintWindow")
	pGetCursorInfo            = user32.NewProc("GetCursorInfo")
	pGetIconInfo             = user32.NewProc("GetIconInfo")
	pDrawIconEx              = user32.NewProc("DrawIconEx")
	pSetForegroundWindow     = user32.NewProc("SetForegroundWindow")
	pCreatePopupMenu         = user32.NewProc("CreatePopupMenu")
	pAppendMenuW             = user32.NewProc("AppendMenuW")
	pTrackPopupMenu          = user32.NewProc("TrackPopupMenu")
	pDestroyMenu             = user32.NewProc("DestroyMenu")
	pBeginPaint              = user32.NewProc("BeginPaint")
	pEndPaint                = user32.NewProc("EndPaint")
	pGetDC                   = user32.NewProc("GetDC")
	pReleaseDC               = user32.NewProc("ReleaseDC")
	pFillRect                = user32.NewProc("FillRect")
	pFrameRect               = user32.NewProc("FrameRect")
	pDrawTextW               = user32.NewProc("DrawTextW")
	pEnumWindows             = user32.NewProc("EnumWindows")
	pIsWindowVisible         = user32.NewProc("IsWindowVisible")
	pIsWindow                = user32.NewProc("IsWindow")
	pGetShellWindow          = user32.NewProc("GetShellWindow")
	pIsIconic                = user32.NewProc("IsIconic")
	pGetWindowLongPtrW       = user32.NewProc("GetWindowLongPtrW")
	pGetWindowTextW          = user32.NewProc("GetWindowTextW")
	pGetWindowTextLengthW    = user32.NewProc("GetWindowTextLengthW")
	pGetKeyState             = user32.NewProc("GetKeyState")
	pWindowFromPoint         = user32.NewProc("WindowFromPoint")
	pGetAncestor             = user32.NewProc("GetAncestor")
	pSetWindowTextW          = user32.NewProc("SetWindowTextW")
	pGetDlgItem              = user32.NewProc("GetDlgItem")
	pOpenClipboard           = user32.NewProc("OpenClipboard")
	pCloseClipboard          = user32.NewProc("CloseClipboard")
	pEmptyClipboard          = user32.NewProc("EmptyClipboard")
	pGetClipboardData        = user32.NewProc("GetClipboardData")
	pSetClipboardData        = user32.NewProc("SetClipboardData")
	pIsClipboardFormatAvail  = user32.NewProc("IsClipboardFormatAvailable")
	pRegisterClipboardFormat = user32.NewProc("RegisterClipboardFormatW")
	pGetClipboardSeqNum      = user32.NewProc("GetClipboardSequenceNumber")
	pGetClipboardOwner       = user32.NewProc("GetClipboardOwner")
	pAddClipboardListener    = user32.NewProc("AddClipboardFormatListener")
	pRemoveClipboardListener = user32.NewProc("RemoveClipboardFormatListener")

	pCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	pDeleteDC           = gdi32.NewProc("DeleteDC")
	pCreateDIBSection   = gdi32.NewProc("CreateDIBSection")
	pCreateBitmap       = gdi32.NewProc("CreateBitmap")
	pSelectObject       = gdi32.NewProc("SelectObject")
	pDeleteObject       = gdi32.NewProc("DeleteObject")
	pBitBlt             = gdi32.NewProc("BitBlt")
	pStretchBlt         = gdi32.NewProc("StretchBlt")
	pSetStretchBltMode  = gdi32.NewProc("SetStretchBltMode")
	pCreateSolidBrush   = gdi32.NewProc("CreateSolidBrush")
	pCreateRectRgn      = gdi32.NewProc("CreateRectRgn")
	pCombineRgn         = gdi32.NewProc("CombineRgn")
	pCreatePen          = gdi32.NewProc("CreatePen")
	pRoundRect          = gdi32.NewProc("RoundRect")
	pRectangle          = gdi32.NewProc("Rectangle")
	pGetStockObject     = gdi32.NewProc("GetStockObject")
	pCreateFontW        = gdi32.NewProc("CreateFontW")
	pSetBkMode          = gdi32.NewProc("SetBkMode")
	pSetTextColor       = gdi32.NewProc("SetTextColor")

	pShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	pShellExecuteW    = shell32.NewProc("ShellExecuteW")

	pDwmGetWindowAttribute = dwmapi.NewProc("DwmGetWindowAttribute")

	pOleInitialize   = ole32.NewProc("OleInitialize")
	pOleUninitialize = ole32.NewProc("OleUninitialize")
	pDoDragDrop      = ole32.NewProc("DoDragDrop")
	pReleaseStgMed   = ole32.NewProc("ReleaseStgMedium")
)

const (
	wsPopup        = 0x80000000
	wsVisible      = 0x10000000
	wsChild        = 0x40000000
	wsClipChildren = 0x02000000
	wsExTopmost    = 0x00000008
	wsExToolWin    = 0x00000080
	wsExLayered    = 0x00080000
	wsExTransparent = 0x00000020
	wsExNoActivate = 0x08000000
	wdaExcludeFromCapture     = 0x00000011
	lwaColorkey               = 0x00000001
	lwaAlpha                  = 0x00000002
	rgnXor                    = 3
	eventObjectLocationChange = 0x800B
	winEventOutOfContext      = 0x0000
	pwRenderFullContent       = 0x00000002
	cursorShowing             = 0x00000001
	diNormal              = 0x0003

	swHide       = 0
	swShow       = 5
	swShowNA     = 8
	swpNoSize    = 0x0001
	swpNoMove    = 0x0002
	swpNoZOrder  = 0x0004
	swpNoAct     = 0x0010
	swpShowWin   = 0x0040
	hwndTopmost  = ^uintptr(0) // (HWND)-1

	wmDestroy        = 0x0002
	wmSize           = 0x0005
	wmPaint          = 0x000F
	wmClose          = 0x0010
	wmEraseBkgnd     = 0x0014
	wmKeyDown        = 0x0100
	wmSysKeyDown     = 0x0104
	wmCommand        = 0x0111
	wmTimer          = 0x0113
	wmMouseMove      = 0x0200
	wmLButtonDown    = 0x0201
	wmLButtonUp      = 0x0202
	wmRButtonDown    = 0x0204
	wmRButtonUp      = 0x0205
	wmMButtonDown    = 0x0207
	wmMButtonUp      = 0x0208
	wmMouseLeave     = 0x02A3
	wmMouseWheel     = 0x020A
	wmHotKey         = 0x0312
	wmClipboardUpd   = 0x031D
	wmUser           = 0x0400

	vkEscape  = 0x1B
	vkReturn  = 0x0D
	vkSpace   = 0x20
	vkF       = 0x46
	vkControl = 0x11
	vkShift   = 0x10
	vkMenu    = 0x12
	vkLWin    = 0x5B
	vkRWin    = 0x5C

	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79

	srcCopy    = 0x00CC0020
	captureBlt = 0x40000000

	ulwAlpha = 0x00000002
	acSrcOver  = 0
	acSrcAlpha = 1

	gmemMoveable = 0x0002
	cfDIB        = 8
	cfHDrop      = 15
	hollowBrush  = 5 // GetStockObject(NULL_BRUSH)

	gwlExStyle = ^uintptr(19) // -20
	gwlStyle   = ^uintptr(15) // -16

	dwmwaExtendedFrameBounds = 9
	dwmwaCloaked             = 14

	idcArrow   = 32512
	idcWait    = 32514
	idcCross   = 32515
	idcHand     = 32649
	idcSizeAll  = 32646
	idcSizeNWSE = 32642
	idcSizeNESW = 32643

	tmeLeave = 0x00000002

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002
	nifMsg    = 0x00000001
	nifIcon   = 0x00000002
	nifTip    = 0x00000004
	mfString  = 0x0000
	mfSep     = 0x0800
	mfChecked = 0x0008
	tpmRightBtn = 0x0002
	tpmBottomAlign = 0x0020
)

type point struct {
	X int32
	Y int32
}

type sizeStruct struct {
	CX int32
	CY int32
}

type rect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type msg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type paintStruct struct {
	HDC         uintptr
	FErase      int32
	RcPaint     rect
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor rect
	RcWork    rect
	DwFlags   uint32
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type bitmapInfo struct {
	BmiHeader bitmapInfoHeader
	BmiColors [3]uint32
}

type blendFunction struct {
	BlendOp             byte
	BlendFlags          byte
	SourceConstantAlpha byte
	AlphaFormat         byte
}

type trackMouseEventStruct struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   uintptr
	DwHoverTime uint32
}

type notifyIconDataW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
}

func utf16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func showFatalErrorBox(title, body string) {
	_, _, _ = pMessageBoxW.Call(0, uintptr(unsafe.Pointer(utf16Ptr(body))), uintptr(unsafe.Pointer(utf16Ptr(title))), 0x10)
}

func getCursorPos() point {
	var pt point
	_, _, _ = pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	return pt
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func loWord(v uintptr) int32 {
	return int32(int16(uint16(v & 0xFFFF)))
}

func hiWord(v uintptr) int32 {
	return int32(int16(uint16((v >> 16) & 0xFFFF)))
}

func ptInRect(r rect, x, y int32) bool {
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}

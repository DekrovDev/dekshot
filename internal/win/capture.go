//go:build windows

package win

import (
	"fmt"
	"image"
	"sync"
	"syscall"
	"unsafe"
)

// WindowTarget stores a visible top-level window rectangle for smart window-snap capture.
type WindowTarget struct {
	HWND  uintptr
	Rect  rect
	Title string
}

// CaptureVirtualScreen captures all monitors immediately into an *image.NRGBA and returns its virtual bounds.
func CaptureVirtualScreen() (*image.NRGBA, rect, error) {
	vs := VirtualScreenRect()
	w := int(vs.Right - vs.Left)
	h := int(vs.Bottom - vs.Top)
	if w <= 0 || h <= 0 {
		return nil, vs, fmt.Errorf("invalid virtual screen bounds: %+v", vs)
	}

	screenDC, _, _ := pGetDC.Call(0)
	if screenDC == 0 {
		return nil, vs, fmt.Errorf("GetDC(0) failed")
	}
	defer pReleaseDC.Call(0, screenDC)

	memDC, _, _ := pCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, vs, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer pDeleteDC.Call(memDC)

	bmi := bitmapInfo{
		BmiHeader: bitmapInfoHeader{
			BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			BiWidth:       int32(w),
			BiHeight:      -int32(h), // top-down DIB
			BiPlanes:      1,
			BiBitCount:    32,
			BiCompression: 0,
		},
	}

	var bitsPtr unsafe.Pointer
	hbmp, _, _ := pCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&bitsPtr)), 0, 0)
	if hbmp == 0 || bitsPtr == nil {
		return nil, vs, fmt.Errorf("CreateDIBSection failed")
	}
	defer pDeleteObject.Call(hbmp)

	oldBmp, _, _ := pSelectObject.Call(memDC, hbmp)
	defer pSelectObject.Call(memDC, oldBmp)

	ok, _, err := pBitBlt.Call(
		memDC, 0, 0, uintptr(w), uintptr(h),
		screenDC, uintptr(vs.Left), uintptr(vs.Top),
		srcCopy|captureBlt,
	)
	if ok == 0 {
		ok, _, err = pBitBlt.Call(
			memDC, 0, 0, uintptr(w), uintptr(h),
			screenDC, uintptr(vs.Left), uintptr(vs.Top),
			srcCopy,
		)
	}
	if ok == 0 {
		return nil, vs, fmt.Errorf("BitBlt screen capture failed: %v", err)
	}

	srcBytes := unsafe.Slice((*byte)(bitsPtr), w*h*4)
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	// Convert BGRA (alpha ignored on screen DC -> 255) to straight NRGBA.
	for i := 0; i < len(srcBytes); i += 4 {
		img.Pix[i] = srcBytes[i+2]
		img.Pix[i+1] = srcBytes[i+1]
		img.Pix[i+2] = srcBytes[i]
		img.Pix[i+3] = 255
	}
	return img, vs, nil
}

var (
	enumWinMu      sync.Mutex
	enumWinExclude uintptr
	enumWinTargets []WindowTarget
	enumWindowsCB  = syscall.NewCallback(enumWindowsCallback)
)

func enumWindowsCallback(hwnd, lparam uintptr) uintptr {
	if hwnd == enumWinExclude {
		return 1
	}
	vis, _, _ := pIsWindowVisible.Call(hwnd)
	if vis == 0 {
		return 1
	}
	iconic, _, _ := pIsIconic.Call(hwnd)
	if iconic != 0 {
		return 1
	}
	var cloaked uint32
	_, _, _ = pDwmGetWindowAttribute.Call(hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
	if cloaked != 0 {
		return 1
	}
	exStyle, _, _ := pGetWindowLongPtrW.Call(hwnd, gwlExStyle)
	if exStyle&wsExToolWin != 0 {
		return 1
	}

	r, ok := getWindowExtendedBounds(hwnd)
	if !ok || r.Right-r.Left < 40 || r.Bottom-r.Top < 40 {
		return 1
	}
	title := readWindowTitle(hwnd)
	if title == "Program Manager" || title == "Windows Input Experience" {
		return 1
	}
	enumWinTargets = append(enumWinTargets, WindowTarget{
		HWND:  hwnd,
		Rect:  r,
		Title: title,
	})
	return 1
}

// EnumVisibleWindows returns non-minimized, non-cloaked top-level window bounds in Z-order.
func EnumVisibleWindows(excludeHWND uintptr) []WindowTarget {
	enumWinMu.Lock()
	defer enumWinMu.Unlock()
	enumWinExclude = excludeHWND
	enumWinTargets = enumWinTargets[:0]
	_, _, _ = pEnumWindows.Call(enumWindowsCB, 0)
	out := make([]WindowTarget, len(enumWinTargets))
	copy(out, enumWinTargets)
	enumWinTargets = nil
	return out
}

// getWindowExtendedBounds returns the visible frame rectangle of hwnd using DWM extended bounds (excluding Windows drop-shadow).
func getWindowExtendedBounds(hwnd uintptr) (rect, bool) {
	if hwnd == 0 {
		return rect{}, false
	}
	var r rect
	hr, _, _ := pDwmGetWindowAttribute.Call(hwnd, dwmwaExtendedFrameBounds, uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r))
	if hr != 0 {
		ok, _, _ := pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
		if ok == 0 {
			return rect{}, false
		}
	}
	return r, true
}

func readWindowTitle(hwnd uintptr) string {
	ln, _, _ := pGetWindowTextLengthW.Call(hwnd)
	if ln == 0 || ln > 256 {
		return ""
	}
	buf := make([]uint16, ln+1)
	_, _, _ = pGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(ln+1))
	return syscall.UTF16ToString(buf)
}

// CreatePremulDIBFromNRGBA allocates a GDI 32-bit DIB section pre-multiplied from straight NRGBA.
func CreatePremulDIBFromNRGBA(img *image.NRGBA) (memDC uintptr, hbmp uintptr, cleanup func()) {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	screenDC, _, _ := pGetDC.Call(0)
	memDC, _, _ = pCreateCompatibleDC.Call(screenDC)
	_, _, _ = pReleaseDC.Call(0, screenDC)

	bmi := bitmapInfo{
		BmiHeader: bitmapInfoHeader{
			BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			BiWidth:       int32(w),
			BiHeight:      -int32(h),
			BiPlanes:      1,
			BiBitCount:    32,
			BiCompression: 0,
		},
	}
	var bitsPtr unsafe.Pointer
	hbmp, _, _ = pCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&bitsPtr)), 0, 0)
	if hbmp == 0 || bitsPtr == nil {
		_, _, _ = pDeleteDC.Call(memDC)
		return 0, 0, func() {}
	}
	oldBmp, _, _ := pSelectObject.Call(memDC, hbmp)

	dst := unsafe.Slice((*byte)(bitsPtr), w*h*4)
	for y := 0; y < h; y++ {
		sRow := y * img.Stride
		dRow := y * w * 4
		for x := 0; x < w; x++ {
			so := sRow + x*4
			do := dRow + x*4
			a := uint32(img.Pix[so+3])
			if a == 255 {
				dst[do] = img.Pix[so+2]
				dst[do+1] = img.Pix[so+1]
				dst[do+2] = img.Pix[so]
				dst[do+3] = 255
			} else if a == 0 {
				dst[do], dst[do+1], dst[do+2], dst[do+3] = 0, 0, 0, 0
			} else {
				dst[do] = byte((uint32(img.Pix[so+2])*a + 127) / 255)
				dst[do+1] = byte((uint32(img.Pix[so+1])*a + 127) / 255)
				dst[do+2] = byte((uint32(img.Pix[so])*a + 127) / 255)
				dst[do+3] = byte(a)
			}
		}
	}

	cleanup = func() {
		_, _, _ = pSelectObject.Call(memDC, oldBmp)
		_, _, _ = pDeleteObject.Call(hbmp)
		_, _, _ = pDeleteDC.Call(memDC)
	}
	return memDC, hbmp, cleanup
}

// CreateOpaqueDIBFromNRGBA allocates a 32-bit DIB section composited over a dark/tinted backdrop for fast GDI BitBlt.
func CreateOpaqueDIBFromNRGBA(img *image.NRGBA, dimFactor float64) (memDC uintptr, hbmp uintptr, cleanup func()) {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	screenDC, _, _ := pGetDC.Call(0)
	memDC, _, _ = pCreateCompatibleDC.Call(screenDC)
	_, _, _ = pReleaseDC.Call(0, screenDC)

	bmi := bitmapInfo{
		BmiHeader: bitmapInfoHeader{
			BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			BiWidth:       int32(w),
			BiHeight:      -int32(h),
			BiPlanes:      1,
			BiBitCount:    32,
			BiCompression: 0,
		},
	}
	var bitsPtr unsafe.Pointer
	hbmp, _, _ = pCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&bitsPtr)), 0, 0)
	if hbmp == 0 || bitsPtr == nil {
		_, _, _ = pDeleteDC.Call(memDC)
		return 0, 0, func() {}
	}
	oldBmp, _, _ := pSelectObject.Call(memDC, hbmp)

	dst := unsafe.Slice((*byte)(bitsPtr), w*h*4)
	for y := 0; y < h; y++ {
		sRow := y * img.Stride
		dRow := y * w * 4
		for x := 0; x < w; x++ {
			so := sRow + x*4
			do := dRow + x*4
			dst[do] = byte(float64(img.Pix[so+2]) * dimFactor)
			dst[do+1] = byte(float64(img.Pix[so+1]) * dimFactor)
			dst[do+2] = byte(float64(img.Pix[so]) * dimFactor)
			dst[do+3] = 255
		}
	}

	cleanup = func() {
		_, _, _ = pSelectObject.Call(memDC, oldBmp)
		_, _, _ = pDeleteObject.Call(hbmp)
		_, _, _ = pDeleteDC.Call(memDC)
	}
	return memDC, hbmp, cleanup
}

// CaptureOverlayDIBs captures the virtual screen directly into GDI DIB sections (bright + dimmed)
// with zero full-screen Go heap allocations.
func CaptureOverlayDIBs(vs rect) (brightDC, dimDC uintptr, brightBits unsafe.Pointer, cleanup func(), err error) {
	w := int(vs.Right - vs.Left)
	h := int(vs.Bottom - vs.Top)
	if w <= 0 || h <= 0 {
		return 0, 0, nil, func() {}, fmt.Errorf("invalid virtual screen bounds: %+v", vs)
	}

	screenDC, _, _ := pGetDC.Call(0)
	if screenDC == 0 {
		return 0, 0, nil, func() {}, fmt.Errorf("GetDC(0) failed")
	}

	makeDIB := func() (dc, bmp, old uintptr, ptr unsafe.Pointer) {
		dc, _, _ = pCreateCompatibleDC.Call(screenDC)
		if dc == 0 {
			return 0, 0, 0, nil
		}
		bmi := bitmapInfo{
			BmiHeader: bitmapInfoHeader{
				BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
				BiWidth:       int32(w),
				BiHeight:      -int32(h),
				BiPlanes:      1,
				BiBitCount:    32,
				BiCompression: 0,
			},
		}
		bmp, _, _ = pCreateDIBSection.Call(dc, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&ptr)), 0, 0)
		if bmp == 0 || ptr == nil {
			_, _, _ = pDeleteDC.Call(dc)
			return 0, 0, 0, nil
		}
		old, _, _ = pSelectObject.Call(dc, bmp)
		return dc, bmp, old, ptr
	}

	var bBmp, bOld, dBmp, dOld uintptr
	var dimBits unsafe.Pointer
	brightDC, bBmp, bOld, brightBits = makeDIB()
	if brightDC == 0 {
		_, _, _ = pReleaseDC.Call(0, screenDC)
		return 0, 0, nil, func() {}, fmt.Errorf("CreateDIBSection bright failed")
	}

	ok, _, berr := pBitBlt.Call(
		brightDC, 0, 0, uintptr(w), uintptr(h),
		screenDC, uintptr(vs.Left), uintptr(vs.Top),
		srcCopy|captureBlt,
	)
	if ok == 0 {
		ok, _, berr = pBitBlt.Call(
			brightDC, 0, 0, uintptr(w), uintptr(h),
			screenDC, uintptr(vs.Left), uintptr(vs.Top),
			srcCopy,
		)
	}
	_, _, _ = pReleaseDC.Call(0, screenDC)
	if ok == 0 {
		_, _, _ = pSelectObject.Call(brightDC, bOld)
		_, _, _ = pDeleteObject.Call(bBmp)
		_, _, _ = pDeleteDC.Call(brightDC)
		return 0, 0, nil, func() {}, fmt.Errorf("BitBlt screen capture failed: %v", berr)
	}

	dimDC, dBmp, dOld, dimBits = makeDIB()
	if dimDC == 0 {
		_, _, _ = pSelectObject.Call(brightDC, bOld)
		_, _, _ = pDeleteObject.Call(bBmp)
		_, _, _ = pDeleteDC.Call(brightDC)
		return 0, 0, nil, func() {}, fmt.Errorf("CreateDIBSection dim failed")
	}

	n := w * h * 4
	src := unsafe.Slice((*byte)(brightBits), n)
	dst := unsafe.Slice((*byte)(dimBits), n)
	for i := 0; i < n; i += 4 {
		src[i+3] = 255
		dst[i] = byte((uint16(src[i]) * 45) / 100)
		dst[i+1] = byte((uint16(src[i+1]) * 45) / 100)
		dst[i+2] = byte((uint16(src[i+2]) * 45) / 100)
		dst[i+3] = 255
	}

	cleanup = func() {
		_, _, _ = pSelectObject.Call(dimDC, dOld)
		_, _, _ = pDeleteObject.Call(dBmp)
		_, _, _ = pDeleteDC.Call(dimDC)
		_, _, _ = pSelectObject.Call(brightDC, bOld)
		_, _, _ = pDeleteObject.Call(bBmp)
		_, _, _ = pDeleteDC.Call(brightDC)
	}
	return brightDC, dimDC, brightBits, cleanup, nil
}

// CropDIBRegionToNRGBA extracts only the selected rectangle from a top-down BGRA DIB into a straight *image.NRGBA.
func CropDIBRegionToNRGBA(bits unsafe.Pointer, fullW, fullH int, sr rect) *image.NRGBA {
	if bits == nil || fullW <= 0 || fullH <= 0 {
		return nil
	}
	w, h := int(sr.Right-sr.Left), int(sr.Bottom-sr.Top)
	if w < 4 || h < 4 || sr.Left < 0 || sr.Top < 0 || int(sr.Right) > fullW || int(sr.Bottom) > fullH {
		return nil
	}
	src := unsafe.Slice((*byte)(bits), fullW*fullH*4)
	crop := image.NewNRGBA(image.Rect(0, 0, w, h))
	srcStride := fullW * 4
	for y := 0; y < h; y++ {
		sRow := (int(sr.Top)+y)*srcStride + int(sr.Left)*4
		dRow := y * crop.Stride
		for x := 0; x < w; x++ {
			so := sRow + x*4
			do := dRow + x*4
			crop.Pix[do] = src[so+2]
			crop.Pix[do+1] = src[so+1]
			crop.Pix[do+2] = src[so]
			crop.Pix[do+3] = 255
		}
	}
	return crop
}

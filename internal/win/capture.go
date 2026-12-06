//go:build windows

package win

import (
	"fmt"
	"image"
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

// EnumVisibleWindows returns non-minimized, non-cloaked top-level window bounds in Z-order.
func EnumVisibleWindows(excludeHWND uintptr) []WindowTarget {
	var targets []WindowTarget
	cb := syscall.NewCallback(func(hwnd, lparam uintptr) uintptr {
		if hwnd == excludeHWND {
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
		// Skip full-screen invisible hosts like Program Manager if desired; keep named windows or sizable ones.
		title := readWindowTitle(hwnd)
		if title == "Program Manager" || title == "Windows Input Experience" {
			return 1
		}
		targets = append(targets, WindowTarget{
			HWND:  hwnd,
			Rect:  r,
			Title: title,
		})
		return 1
	})
	_, _, _ = pEnumWindows.Call(cb, 0)
	return targets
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

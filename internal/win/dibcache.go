//go:build windows

package win

import (
	"image"
	"unsafe"
)

// dibCache keeps a persistent 32-bit premultiplied DIB section to eliminate per-frame GDI allocations.
type dibCache struct {
	memDC  uintptr
	hbmp   uintptr
	oldBmp uintptr
	bits   unsafe.Pointer
	w      int
	h      int
}

func (c *dibCache) upload(img *image.NRGBA) uintptr {
	if img == nil {
		return 0
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return 0
	}
	if c.memDC == 0 || c.w != w || c.h != h {
		c.free()
		screenDC, _, _ := pGetDC.Call(0)
		memDC, _, _ := pCreateCompatibleDC.Call(screenDC)
		_, _, _ = pReleaseDC.Call(0, screenDC)
		if memDC == 0 {
			return 0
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
		var bitsPtr unsafe.Pointer
		hbmp, _, _ := pCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&bitsPtr)), 0, 0)
		if hbmp == 0 || bitsPtr == nil {
			_, _, _ = pDeleteDC.Call(memDC)
			return 0
		}
		oldBmp, _, _ := pSelectObject.Call(memDC, hbmp)
		c.memDC = memDC
		c.hbmp = hbmp
		c.oldBmp = oldBmp
		c.bits = bitsPtr
		c.w = w
		c.h = h
	}

	dst := unsafe.Slice((*byte)(c.bits), w*h*4)
	for y := 0; y < h; y++ {
		sRow := y * img.Stride
		dRow := y * w * 4
		for x := 0; x < w; x++ {
			so := sRow + x*4
			do := dRow + x*4
			a := uint32(img.Pix[so+3])
			switch a {
			case 255:
				dst[do] = img.Pix[so+2]
				dst[do+1] = img.Pix[so+1]
				dst[do+2] = img.Pix[so]
				dst[do+3] = 255
			case 0:
				dst[do], dst[do+1], dst[do+2], dst[do+3] = 0, 0, 0, 0
			default:
				dst[do] = byte((uint32(img.Pix[so+2])*a + 127) / 255)
				dst[do+1] = byte((uint32(img.Pix[so+1])*a + 127) / 255)
				dst[do+2] = byte((uint32(img.Pix[so])*a + 127) / 255)
				dst[do+3] = byte(a)
			}
		}
	}
	return c.memDC
}

func (c *dibCache) free() {
	if c.memDC != 0 {
		_, _, _ = pSelectObject.Call(c.memDC, c.oldBmp)
		_, _, _ = pDeleteObject.Call(c.hbmp)
		_, _, _ = pDeleteDC.Call(c.memDC)
		c.memDC = 0
		c.hbmp = 0
		c.oldBmp = 0
		c.bits = nil
		c.w = 0
		c.h = 0
	}
}

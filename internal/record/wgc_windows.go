//go:build windows

package record

import (
	"fmt"
	"math"
	"syscall"
	"time"
	"unsafe"
)

const (
	roInitMultithreaded           = 1
	d3dDriverTypeHardware         = 1
	d3dDriverTypeWarp             = 5
	d3dCreateDeviceBgraSupport    = 0x20
	d3d11SDKVersion               = 7
	d3d11UsageStaging             = 3
	d3d11CPUAccessRead            = 0x20000
	d3d11MapRead                  = 1
	directXPixelFormatB8G8R8A8    = 87
)

var (
	combaseMod = syscall.NewLazyDLL("combase.dll")
	d3d11Mod   = syscall.NewLazyDLL("d3d11.dll")

	pRoInitialize                        = combaseMod.NewProc("RoInitialize")
	pRoUninitialize                      = combaseMod.NewProc("RoUninitialize")
	pRoGetActivationFactory              = combaseMod.NewProc("RoGetActivationFactory")
	pWindowsCreateString                 = combaseMod.NewProc("WindowsCreateString")
	pWindowsDeleteString                 = combaseMod.NewProc("WindowsDeleteString")
	pD3D11CreateDevice                   = d3d11Mod.NewProc("D3D11CreateDevice")
	pCreateDirect3D11DeviceFromDXGIDev  = d3d11Mod.NewProc("CreateDirect3D11DeviceFromDXGIDevice")
)

// GUIDs verified directly against Windows SDK 10.0.26100.0 (d3d11.h, dxgi.h, windows.foundation.h,
// Windows.Graphics.Capture.Interop.h, windows.graphics.capture.h, windows.graphics.directx.direct3d11.interop.h).
var (
	guidIDXGIDevice                        = comGUID{0x54ec77fa, 0x1377, 0x44e6, [8]byte{0x8c, 0x32, 0x88, 0xfd, 0x5f, 0x44, 0xc8, 0x4c}}
	guidIDirect3DDevice                    = comGUID{0xa37624ab, 0x8d5f, 0x4650, [8]byte{0x9d, 0x3e, 0x9e, 0xae, 0x3d, 0x9b, 0xc6, 0x70}}
	guidID3D11Texture2D                    = comGUID{0x6f15aaf2, 0xd208, 0x4e89, [8]byte{0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}}
	guidIDirect3DDxgiInterfaceAccess       = comGUID{0xA9B3D012, 0x3DF2, 0x4EE3, [8]byte{0xB8, 0xD1, 0x86, 0x95, 0xF4, 0x57, 0xD3, 0xC1}}
	guidIGraphicsCaptureItemInterop        = comGUID{0x3628E81B, 0x3CAC, 0x4C60, [8]byte{0xB7, 0xF4, 0x23, 0xCE, 0x0E, 0x0C, 0x33, 0x56}}
	guidIGraphicsCaptureItem               = comGUID{0x79c3f95b, 0x31f7, 0x4ec2, [8]byte{0xa4, 0x64, 0x63, 0x2e, 0xf5, 0xd3, 0x07, 0x60}}
	guidIDirect3D11CaptureFramePoolStatics = comGUID{0x7784056a, 0x67aa, 0x4d53, [8]byte{0xae, 0x54, 0x10, 0x88, 0xd5, 0xa8, 0xca, 0x21}}
	guidIDirect3D11CaptureFramePoolStat2   = comGUID{0x589b103f, 0x6bbc, 0x5df5, [8]byte{0xa9, 0x91, 0x02, 0xe2, 0x8b, 0x3b, 0x66, 0xd5}}
	guidIGraphicsCaptureSession2           = comGUID{0x2c39ae40, 0x7d2e, 0x5044, [8]byte{0x80, 0x4e, 0x8b, 0x67, 0x99, 0xd4, 0xcf, 0x9e}}
	guidIGraphicsCaptureSession3           = comGUID{0xf2cdd966, 0x22ae, 0x5ea1, [8]byte{0x95, 0x96, 0x3a, 0x28, 0x93, 0x44, 0xc3, 0xbe}}
	guidIClosable                          = comGUID{0x30d5a829, 0x7fa4, 0x4026, [8]byte{0x83, 0xbb, 0xd7, 0x5b, 0xae, 0x4e, 0xa9, 0x9e}}
)

type sizeInt32 struct {
	Width  int32
	Height int32
}

type d3d11Texture2DDesc struct {
	Width          uint32
	Height         uint32
	MipLevels      uint32
	ArraySize      uint32
	Format         uint32
	SampleCount    uint32
	SampleQuality  uint32
	Usage          uint32
	BindFlags      uint32
	CPUAccessFlags uint32
	MiscFlags      uint32
}

type d3d11MappedSubresource struct {
	PData      uintptr
	RowPitch   uint32
	DepthPitch uint32
}

// WindowCapturer isolates and captures a live Win32 HWND via Windows.Graphics.Capture (D3D11),
// tracking moves and resizes cleanly with zero overlap bleed from other windows or desktop overlays.
type WindowCapturer struct {
	roInited       bool
	d3dDev         uintptr
	d3dCtx         uintptr
	winrtDev       uintptr
	item           uintptr
	framePool      uintptr
	session        uintptr
	stagingTex     uintptr
	stagingW       int
	stagingH       int
	poolW          int32
	poolH          int32
	hasFrame       bool
	cursorInStream bool
	closed         bool
}

func makeHString(s string) (uintptr, error) {
	u16, err := syscall.UTF16FromString(s)
	if err != nil {
		return 0, err
	}
	charLen := uint32(len(u16) - 1)
	var hs uintptr
	hr, _, _ := pWindowsCreateString.Call(uintptr(unsafe.Pointer(&u16[0])), uintptr(charLen), uintptr(unsafe.Pointer(&hs)))
	if int32(hr) < 0 {
		return 0, fmt.Errorf("WindowsCreateString(%q) failed: 0x%08x", s, uint32(hr))
	}
	return hs, nil
}

func freeHString(hs uintptr) {
	if hs != 0 {
		_, _, _ = pWindowsDeleteString.Call(hs)
	}
}

func comQueryInterface(obj uintptr, iid *comGUID) (uintptr, bool) {
	if obj == 0 {
		return 0, false
	}
	var out uintptr
	hr, _, _ := syscall.SyscallN(comSlot(obj, 0), obj, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if int32(hr) < 0 || out == 0 {
		return 0, false
	}
	return out, true
}

func comCloseAndRelease(obj uintptr) {
	if obj == 0 {
		return
	}
	if closable, ok := comQueryInterface(obj, &guidIClosable); ok {
		_, _, _ = syscall.SyscallN(comSlot(closable, 6), closable)
		comRelease(closable)
	}
	comRelease(obj)
}

func roGetActivationFactory(className string, iid *comGUID) (uintptr, error) {
	hs, err := makeHString(className)
	if err != nil {
		return 0, err
	}
	defer freeHString(hs)

	var factory uintptr
	hr, _, _ := pRoGetActivationFactory.Call(hs, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&factory)))
	if int32(hr) < 0 || factory == 0 {
		return 0, fmt.Errorf("RoGetActivationFactory(%q) failed: 0x%08x", className, uint32(hr))
	}
	return factory, nil
}

// StartWindowCapture attaches Windows.Graphics.Capture to targetHWND.
// Must be stopped via Stop() on the same goroutine or after stopping ReadFrameBGRA calls.
func StartWindowCapture(hwnd uintptr, showCursor bool) (*WindowCapturer, error) {
	if hwnd == 0 {
		return nil, fmt.Errorf("wgc: zero hwnd")
	}
	if err := combaseMod.Load(); err != nil {
		return nil, fmt.Errorf("wgc: combase unavailable: %w", err)
	}
	if err := d3d11Mod.Load(); err != nil {
		return nil, fmt.Errorf("wgc: d3d11 unavailable: %w", err)
	}
	if pRoInitialize.Find() != nil || pCreateDirect3D11DeviceFromDXGIDev.Find() != nil {
		return nil, fmt.Errorf("wgc: required WinRT/D3D11 entrypoints unavailable")
	}

	c := &WindowCapturer{}
	hrRo, _, _ := pRoInitialize.Call(roInitMultithreaded)
	if hrRo == 0 || hrRo == 1 {
		c.roInited = true
	} else if uint32(hrRo) != rpcEChangedMode {
		return nil, fmt.Errorf("RoInitialize failed: 0x%08x", uint32(hrRo))
	}

	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			c.Stop()
		}
	}()

	var hr uintptr
	for _, drv := range []uintptr{d3dDriverTypeHardware, d3dDriverTypeWarp} {
		hr, _, _ = pD3D11CreateDevice.Call(
			0, drv, 0, d3dCreateDeviceBgraSupport,
			0, 0, d3d11SDKVersion,
			uintptr(unsafe.Pointer(&c.d3dDev)),
			0,
			uintptr(unsafe.Pointer(&c.d3dCtx)),
		)
		if int32(hr) >= 0 && c.d3dDev != 0 && c.d3dCtx != 0 {
			break
		}
	}
	if int32(hr) < 0 || c.d3dDev == 0 || c.d3dCtx == 0 {
		return nil, fmt.Errorf("D3D11CreateDevice failed: 0x%08x", uint32(hr))
	}

	dxgiDev, ok := comQueryInterface(c.d3dDev, &guidIDXGIDevice)
	if !ok {
		return nil, fmt.Errorf("QueryInterface(IDXGIDevice) failed")
	}
	var inspDev uintptr
	hr, _, _ = pCreateDirect3D11DeviceFromDXGIDev.Call(dxgiDev, uintptr(unsafe.Pointer(&inspDev)))
	comRelease(dxgiDev)
	if int32(hr) < 0 || inspDev == 0 {
		return nil, fmt.Errorf("CreateDirect3D11DeviceFromDXGIDevice failed: 0x%08x", uint32(hr))
	}
	c.winrtDev, ok = comQueryInterface(inspDev, &guidIDirect3DDevice)
	comRelease(inspDev)
	if !ok {
		return nil, fmt.Errorf("QueryInterface(IDirect3DDevice) failed")
	}

	interop, err := roGetActivationFactory("Windows.Graphics.Capture.GraphicsCaptureItem", &guidIGraphicsCaptureItemInterop)
	if err != nil {
		return nil, err
	}
	hr, _, _ = syscall.SyscallN(
		comSlot(interop, 3), // IGraphicsCaptureItemInterop::CreateForWindow
		interop,
		hwnd,
		uintptr(unsafe.Pointer(&guidIGraphicsCaptureItem)),
		uintptr(unsafe.Pointer(&c.item)),
	)
	comRelease(interop)
	if int32(hr) < 0 || c.item == 0 {
		return nil, fmt.Errorf("CreateForWindow failed: 0x%08x", uint32(hr))
	}

	var sz sizeInt32
	hr, _, _ = syscall.SyscallN(comSlot(c.item, 7), c.item, uintptr(unsafe.Pointer(&sz))) // IGraphicsCaptureItem::get_Size
	if int32(hr) < 0 || sz.Width < 16 || sz.Height < 16 {
		return nil, fmt.Errorf("wgc item invalid size: %dx%d (hr=0x%08x)", sz.Width, sz.Height, uint32(hr))
	}
	c.poolW, c.poolH = sz.Width, sz.Height
	packedSize := uintptr(packTwoU32(uint32(sz.Height), uint32(sz.Width)))

	if stat2, err2 := roGetActivationFactory("Windows.Graphics.Capture.Direct3D11CaptureFramePool", &guidIDirect3D11CaptureFramePoolStat2); err2 == nil {
		hr, _, _ = syscall.SyscallN(
			comSlot(stat2, 6), // CreateFreeThreaded
			stat2,
			c.winrtDev,
			directXPixelFormatB8G8R8A8,
			2,
			packedSize,
			uintptr(unsafe.Pointer(&c.framePool)),
		)
		comRelease(stat2)
	} else if stat1, err1 := roGetActivationFactory("Windows.Graphics.Capture.Direct3D11CaptureFramePool", &guidIDirect3D11CaptureFramePoolStatics); err1 == nil {
		hr, _, _ = syscall.SyscallN(
			comSlot(stat1, 6), // Create
			stat1,
			c.winrtDev,
			directXPixelFormatB8G8R8A8,
			2,
			packedSize,
			uintptr(unsafe.Pointer(&c.framePool)),
		)
		comRelease(stat1)
	} else {
		return nil, err1
	}
	if int32(hr) < 0 || c.framePool == 0 {
		return nil, fmt.Errorf("CreateFreeThreaded failed: 0x%08x", uint32(hr))
	}

	hr, _, _ = syscall.SyscallN(
		comSlot(c.framePool, 10), // CreateCaptureSession
		c.framePool,
		c.item,
		uintptr(unsafe.Pointer(&c.session)),
	)
	if int32(hr) < 0 || c.session == 0 {
		return nil, fmt.Errorf("CreateCaptureSession failed: 0x%08x", uint32(hr))
	}

	if sess2, ok := comQueryInterface(c.session, &guidIGraphicsCaptureSession2); ok {
		var curVal uintptr
		if showCursor {
			curVal = 1
		}
		hrCur, _, _ := syscall.SyscallN(comSlot(sess2, 7), sess2, curVal) // put_IsCursorCaptureEnabled
		if int32(hrCur) >= 0 {
			c.cursorInStream = true
		}
		comRelease(sess2)
	}
	if sess3, ok := comQueryInterface(c.session, &guidIGraphicsCaptureSession3); ok {
		// Disable the yellow Windows capture outline since DekShot renders its own crisp border.
		_, _, _ = syscall.SyscallN(comSlot(sess3, 7), sess3, 0) // put_IsBorderRequired(false)
		comRelease(sess3)
	}

	hr, _, _ = syscall.SyscallN(comSlot(c.session, 6), c.session) // StartCapture
	if int32(hr) < 0 {
		return nil, fmt.Errorf("StartCapture failed: 0x%08x", uint32(hr))
	}

	cleanupOnErr = false
	return c, nil
}

// CursorInStream reports whether Windows.Graphics.Capture itself renders the mouse cursor into frames.
func (c *WindowCapturer) CursorInStream() bool {
	return c != nil && c.cursorInStream
}

// HasFrame reports whether at least one DWM frame has been copied into the output buffer.
func (c *WindowCapturer) HasFrame() bool {
	return c != nil && c.hasFrame
}

func (c *WindowCapturer) ensureStagingTexture(w, h int) error {
	if c.stagingTex != 0 && c.stagingW == w && c.stagingH == h {
		return nil
	}
	if c.stagingTex != 0 {
		comRelease(c.stagingTex)
		c.stagingTex = 0
		c.stagingW = 0
		c.stagingH = 0
	}
	desc := d3d11Texture2DDesc{
		Width:          uint32(w),
		Height:         uint32(h),
		MipLevels:      1,
		ArraySize:      1,
		Format:         directXPixelFormatB8G8R8A8,
		SampleCount:    1,
		SampleQuality:  0,
		Usage:          d3d11UsageStaging,
		BindFlags:      0,
		CPUAccessFlags: d3d11CPUAccessRead,
		MiscFlags:      0,
	}
	hr, _, _ := syscall.SyscallN(
		comSlot(c.d3dDev, 5), // ID3D11Device::CreateTexture2D
		c.d3dDev,
		uintptr(unsafe.Pointer(&desc)),
		0,
		uintptr(unsafe.Pointer(&c.stagingTex)),
	)
	if int32(hr) < 0 || c.stagingTex == 0 {
		return fmt.Errorf("CreateTexture2D staging failed: 0x%08x", uint32(hr))
	}
	c.stagingW = w
	c.stagingH = h
	return nil
}

func (c *WindowCapturer) tryGetLatestFrame() (uintptr, error) {
	var latest uintptr
	for {
		var next uintptr
		hr, _, _ := syscall.SyscallN(comSlot(c.framePool, 7), c.framePool, uintptr(unsafe.Pointer(&next)))
		if int32(hr) < 0 {
			if latest != 0 {
				return latest, nil
			}
			return 0, fmt.Errorf("TryGetNextFrame failed: 0x%08x", uint32(hr))
		}
		if next == 0 {
			break
		}
		if latest != 0 {
			comCloseAndRelease(latest)
		}
		latest = next
	}
	return latest, nil
}

// ReadFrameBGRA drains queued WGC frames up to the newest frame and writes top-down BGRA into dst.
// When waitFirst is true and no frame has arrived yet, waits briefly for DWM's initial frame.
func (c *WindowCapturer) ReadFrameBGRA(dst []byte, dstW, dstH int, waitFirst bool) (bool, error) {
	if c == nil || c.closed {
		return false, fmt.Errorf("wgc: closed")
	}
	if len(dst) < dstW*dstH*4 {
		return false, fmt.Errorf("wgc: dst buffer too small")
	}

	frame, err := c.tryGetLatestFrame()
	if err != nil {
		return false, err
	}
	if frame == 0 && waitFirst && !c.hasFrame {
		for i := 0; i < 15; i++ {
			time.Sleep(10 * time.Millisecond)
			frame, err = c.tryGetLatestFrame()
			if err != nil {
				return false, err
			}
			if frame != 0 {
				break
			}
		}
	}
	if frame == 0 {
		return false, nil
	}
	defer comCloseAndRelease(frame)

	var contentSz sizeInt32
	hr, _, _ := syscall.SyscallN(comSlot(frame, 8), frame, uintptr(unsafe.Pointer(&contentSz))) // get_ContentSize
	if int32(hr) < 0 || contentSz.Width <= 0 || contentSz.Height <= 0 {
		return false, nil
	}

	var surf uintptr
	hr, _, _ = syscall.SyscallN(comSlot(frame, 6), frame, uintptr(unsafe.Pointer(&surf))) // get_Surface
	if int32(hr) < 0 || surf == 0 {
		return false, fmt.Errorf("frame get_Surface failed: 0x%08x", uint32(hr))
	}
	defer comRelease(surf)

	access, ok := comQueryInterface(surf, &guidIDirect3DDxgiInterfaceAccess)
	if !ok {
		return false, fmt.Errorf("QueryInterface(IDirect3DDxgiInterfaceAccess) failed")
	}
	defer comRelease(access)

	var tex uintptr
	hr, _, _ = syscall.SyscallN(
		comSlot(access, 3), // GetInterface
		access,
		uintptr(unsafe.Pointer(&guidID3D11Texture2D)),
		uintptr(unsafe.Pointer(&tex)),
	)
	if int32(hr) < 0 || tex == 0 {
		return false, fmt.Errorf("GetInterface(ID3D11Texture2D) failed: 0x%08x", uint32(hr))
	}
	defer comRelease(tex)

	var desc d3d11Texture2DDesc
	_, _, _ = syscall.SyscallN(comSlot(tex, 10), tex, uintptr(unsafe.Pointer(&desc))) // GetDesc
	if desc.Width == 0 || desc.Height == 0 {
		return false, nil
	}

	if err := c.ensureStagingTexture(int(desc.Width), int(desc.Height)); err != nil {
		return false, err
	}
	_, _, _ = syscall.SyscallN(comSlot(c.d3dCtx, 47), c.d3dCtx, c.stagingTex, tex) // CopyResource

	var mapped d3d11MappedSubresource
	hr, _, _ = syscall.SyscallN(
		comSlot(c.d3dCtx, 14), // Map
		c.d3dCtx,
		c.stagingTex,
		0,
		d3d11MapRead,
		0,
		uintptr(unsafe.Pointer(&mapped)),
	)
	if int32(hr) < 0 || mapped.PData == 0 {
		return false, fmt.Errorf("Map staging texture failed: 0x%08x", uint32(hr))
	}
	srcW := int(contentSz.Width)
	if int(desc.Width) < srcW {
		srcW = int(desc.Width)
	}
	srcH := int(contentSz.Height)
	if int(desc.Height) < srcH {
		srcH = int(desc.Height)
	}
	if srcW > 0 && srcH > 0 {
		srcTotal := int(mapped.RowPitch) * srcH
		srcSlice := unsafe.Slice((*byte)(asCOMPtr(mapped.PData)), srcTotal)
		// Skip transient unrendered/transparent DWM swapchain buffers (e.g., during fast window shake)
		// when we already hold a valid frame in dst so dark flashes never appear in the recording.
		if !c.hasFrame || !IsBlankBGRA(srcSlice, srcW, srcH, int(mapped.RowPitch)) {
			WriteBGRADarkFit(dst, dstW, dstH, srcSlice, srcW, srcH, int(mapped.RowPitch))
			c.hasFrame = true
		}
	}
	_, _, _ = syscall.SyscallN(comSlot(c.d3dCtx, 15), c.d3dCtx, c.stagingTex, 0) // Unmap

	// If window dimensions changed, recreate the frame pool for subsequent frames.
	if contentSz.Width != c.poolW || contentSz.Height != c.poolH {
		c.poolW = contentSz.Width
		c.poolH = contentSz.Height
		packed := uintptr(packTwoU32(uint32(contentSz.Height), uint32(contentSz.Width)))
		_, _, _ = syscall.SyscallN(
			comSlot(c.framePool, 6), // Recreate
			c.framePool,
			c.winrtDev,
			directXPixelFormatB8G8R8A8,
			2,
			packed,
		)
	}
	return c.hasFrame, nil
}

// Stop closes the WGC session/framePool and releases all D3D11/WinRT COM interfaces.
func (c *WindowCapturer) Stop() {
	if c == nil || c.closed {
		return
	}
	c.closed = true
	comCloseAndRelease(c.session)
	c.session = 0
	comCloseAndRelease(c.framePool)
	c.framePool = 0
	comRelease(c.item)
	c.item = 0
	comRelease(c.stagingTex)
	c.stagingTex = 0
	comRelease(c.winrtDev)
	c.winrtDev = 0
	comRelease(c.d3dCtx)
	c.d3dCtx = 0
	comRelease(c.d3dDev)
	c.d3dDev = 0
	if c.roInited {
		_, _, _ = pRoUninitialize.Call()
		c.roInited = false
	}
}

// IsBlankBGRA samples an 8x8 grid across a top-down BGRA surface and returns true if
// every sampled pixel is fully transparent or zeroed (unrendered intermediate DWM frame).
func IsBlankBGRA(src []byte, w, h, stride int) bool {
	if w <= 0 || h <= 0 || stride < w*4 || len(src) < stride*(h-1)+w*4 {
		return true
	}
	const steps = 8
	for sy := 0; sy < steps; sy++ {
		y := (sy*2 + 1) * h / (steps * 2)
		if y >= h {
			y = h - 1
		}
		row := y * stride
		for sx := 0; sx < steps; sx++ {
			x := (sx*2 + 1) * w / (steps * 2)
			if x >= w {
				x = w - 1
			}
			off := row + x*4
			if src[off+3] != 0 || src[off] != 0 || src[off+1] != 0 || src[off+2] != 0 {
				return false
			}
		}
	}
	return true
}

// WriteBGRADarkFit copies a top-down BGRA source buffer into dst (dstW x dstH BGRA).
// Exact or +/-2px sizes copy 1:1 with alpha-premult composition over #000000; resized frames
// aspect-fit cleanly onto a pure black #000000 backdrop so letterbox bars blend into media players.
func WriteBGRADarkFit(dst []byte, dstW, dstH int, src []byte, srcW, srcH, srcStride int) {
	if dstW <= 0 || dstH <= 0 || srcW <= 0 || srcH <= 0 || srcStride < srcW*4 {
		return
	}
	const bgB, bgG, bgR = byte(0x00), byte(0x00), byte(0x00)
	fillBG := func() {
		for i := 0; i < dstW*dstH*4; i += 4 {
			dst[i] = bgB
			dst[i+1] = bgG
			dst[i+2] = bgR
			dst[i+3] = 255
		}
	}

	dw := srcW - dstW
	if dw < 0 {
		dw = -dw
	}
	dh := srcH - dstH
	if dh < 0 {
		dh = -dh
	}
	if dw <= 2 && dh <= 2 {
		if srcW != dstW || srcH != dstH {
			fillBG()
		}
		copyW := srcW
		if dstW < copyW {
			copyW = dstW
		}
		copyH := srcH
		if dstH < copyH {
			copyH = dstH
		}
		dstStride := dstW * 4
		for y := 0; y < copyH; y++ {
			sRow := src[y*srcStride : y*srcStride+copyW*4]
			dRow := dst[y*dstStride : y*dstStride+copyW*4]
			copy(dRow, sRow)
			// Clean any transparent Win11 rounded corners onto dark backdrop.
			for x := 0; x < copyW*4; x += 4 {
				a := dRow[x+3]
				if a == 255 {
					continue
				}
				inv := uint16(255 - a)
				dRow[x] = byte(uint16(dRow[x]) + (uint16(bgB)*inv)/255)
				dRow[x+1] = byte(uint16(dRow[x+1]) + (uint16(bgG)*inv)/255)
				dRow[x+2] = byte(uint16(dRow[x+2]) + (uint16(bgR)*inv)/255)
				dRow[x+3] = 255
			}
		}
		return
	}

	fillBG()
	scale := math.Min(float64(dstW)/float64(srcW), float64(dstH)/float64(srcH))
	outW := int(math.Round(float64(srcW) * scale))
	outH := int(math.Round(float64(srcH) * scale))
	if outW < 1 {
		outW = 1
	}
	if outH < 1 {
		outH = 1
	}
	offX := (dstW - outW) / 2
	offY := (dstH - outH) / 2
	dstStride := dstW * 4

	for dy := 0; dy < outH; dy++ {
		syF := (float64(dy) + 0.5)*float64(srcH)/float64(outH) - 0.5
		if syF < 0 {
			syF = 0
		}
		y0 := int(syF)
		if y0 >= srcH-1 {
			y0 = srcH - 1
		}
		y1 := y0 + 1
		if y1 >= srcH {
			y1 = srcH - 1
		}
		fy := uint32((syF - float64(y0)) * 256)
		ify := 256 - fy
		dOff := (offY+dy)*dstStride + offX*4
		sRow0 := y0 * srcStride
		sRow1 := y1 * srcStride

		for dx := 0; dx < outW; dx++ {
			sxF := (float64(dx) + 0.5)*float64(srcW)/float64(outW) - 0.5
			if sxF < 0 {
				sxF = 0
			}
			x0 := int(sxF)
			if x0 >= srcW-1 {
				x0 = srcW - 1
			}
			x1 := x0 + 1
			if x1 >= srcW {
				x1 = srcW - 1
			}
			fx := uint32((sxF - float64(x0)) * 256)
			ifx := 256 - fx

			w00 := ifx * ify
			w10 := fx * ify
			w01 := ifx * fy
			w11 := fx * fy

			i00 := sRow0 + x0*4
			i10 := sRow0 + x1*4
			i01 := sRow1 + x0*4
			i11 := sRow1 + x1*4

			b := (uint32(src[i00])*w00 + uint32(src[i10])*w10 + uint32(src[i01])*w01 + uint32(src[i11])*w11) >> 16
			g := (uint32(src[i00+1])*w00 + uint32(src[i10+1])*w10 + uint32(src[i01+1])*w01 + uint32(src[i11+1])*w11) >> 16
			r := (uint32(src[i00+2])*w00 + uint32(src[i10+2])*w10 + uint32(src[i01+2])*w01 + uint32(src[i11+2])*w11) >> 16
			a := (uint32(src[i00+3])*w00 + uint32(src[i10+3])*w10 + uint32(src[i01+3])*w01 + uint32(src[i11+3])*w11) >> 16

			if a < 255 {
				inv := 255 - a
				b += (uint32(bgB) * inv) / 255
				g += (uint32(bgG) * inv) / 255
				r += (uint32(bgR) * inv) / 255
			}
			do := dOff + dx*4
			dst[do] = byte(b)
			dst[do+1] = byte(g)
			dst[do+2] = byte(r)
			dst[do+3] = 255
		}
	}
}

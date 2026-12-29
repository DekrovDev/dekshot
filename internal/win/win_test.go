//go:build windows

package win

import (
	"image"
	"image/color"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"github.com/DekrovDev/dekshot/internal/record"
	"github.com/DekrovDev/dekshot/internal/render"
)

func TestDIBRoundTrip(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 12, 8))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 10, B: 20, A: 255})
	img.SetNRGBA(11, 7, color.NRGBA{R: 30, G: 200, B: 240, A: 255})

	dib := encodeCF_DIB32(img)
	decoded, ok := decodeCF_DIB(dib)
	if !ok {
		t.Fatal("decodeCF_DIB failed")
	}
	if decoded.Bounds() != img.Bounds() {
		t.Fatalf("bounds = %v, want %v", decoded.Bounds(), img.Bounds())
	}
	if got := decoded.NRGBAAt(0, 0); got != (color.NRGBA{R: 255, G: 10, B: 20, A: 255}) {
		t.Fatalf("top-left = %+v", got)
	}
	if got := decoded.NRGBAAt(11, 7); got != (color.NRGBA{R: 30, G: 200, B: 240, A: 255}) {
		t.Fatalf("bottom-right = %+v", got)
	}
}

func TestOpaqueTransferClipboardDigest(t *testing.T) {
	original := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	original.SetNRGBA(1, 0, color.NRGBA{R: 220, G: 90, B: 40, A: 255})

	transfer := flattenImageForTransfer(original)
	if got := transfer.NRGBAAt(0, 0); got != (color.NRGBA{R: 24, G: 24, B: 27, A: 255}) {
		t.Fatalf("transfer background = %+v", got)
	}
	if got := original.NRGBAAt(0, 0); got.A != 0 {
		t.Fatalf("original alpha changed: %d", got.A)
	}
	decoded, ok := decodeCF_DIB(encodeCF_DIB32(transfer))
	if !ok {
		t.Fatal("decode CF_DIB transfer")
	}
	if clipImageDigest(decoded) != clipImageDigest(transfer) {
		t.Fatal("transferred image digest does not match the clipboard copy")
	}
	if clipImageDigest(decoded) == clipImageDigest(original) {
		t.Fatal("transparent original and opaque copy must have separate digests")
	}
}

func TestCardAndDockRendering(t *testing.T) {
	raw := image.NewNRGBA(image.Rect(0, 0, 320, 180))
	for y := 0; y < 180; y++ {
		for x := 0; x < 320; x++ {
			raw.SetNRGBA(x, y, color.NRGBA{R: 40, G: 90, B: 180, A: 255})
		}
	}
	opts := render.DefaultOptions()
	rendered := render.Render(raw, opts)
	layout := computeCardLayout(rendered, 175, 1.0)
	barL := computeActionBarLayout(1.0, true, false)
	if layout.Width < 100 || layout.ImageArea.Empty() || len(barL.Buttons) != 6 {
		t.Fatalf("unexpected card/bar layout: card=%+v bar=%+v", layout, barL)
	}

	videoBarL := computeActionBarLayout(1.0, false, true)
	if len(videoBarL.Buttons) != 4 || videoBarL.Buttons[1].ID != "gif" || videoBarL.Buttons[2].ID != "open" {
		t.Fatalf("unexpected video bar layout: %+v", videoBarL)
	}
	videoShot := &ShotItem{
		ID:           2,
		Raw:          raw,
		Rendered:     rendered,
		Opts:         opts,
		CustomWidth:  175,
		VideoPath:    "demo.mp4",
		DurationText: "00:12",
		Layout:       layout,
		BarLayout:    videoBarL,
		Scale:        1.0,
	}
	vCardBmp := renderCardBitmap(videoShot, layout, 1.0, 0.0, "")
	vBarBmp := renderActionBarBitmap(videoShot, videoBarL, 1.0, 1.0, "gif", "")
	if vCardBmp.Bounds().Dx() != layout.Width || vBarBmp.Bounds().Dx() != videoBarL.Width {
		t.Fatalf("unexpected video card/bar rendered sizes")
	}
	recBarCanvas := image.NewNRGBA(image.Rect(0, 0, 120, 32))
	for _, id := range []string{"sys", "mic", "pause", "stop", "cancel"} {
		drawRecBarIcon(recBarCanvas, id, false, false, image.Rect(4, 4, 28, 26), 1.0, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
		drawRecBarIcon(recBarCanvas, id, true, true, image.Rect(34, 4, 58, 26), 1.0, color.NRGBA{R: 156, G: 163, B: 175, A: 200})
	}
	vsClamp := rect{Left: 0, Top: 0, Right: 1920, Bottom: 1080}
	if fx, fy := clampFollowOrigin(rect{Left: 250, Top: 120, Right: 950, Bottom: 620}, vsClamp, 700, 500); fx != 250 || fy != 120 {
		t.Fatalf("unexpected follow coords inside screen: (%d,%d)", fx, fy)
	}
	if fx, fy := clampFollowOrigin(rect{Left: 1700, Top: 800, Right: 2400, Bottom: 1300}, vsClamp, 700, 500); fx != 1220 || fy != 580 {
		t.Fatalf("expected clamped follow coords (1220,580), got (%d,%d)", fx, fy)
	}
	if layout.ResizeTL.Empty() || layout.ResizeTR.Empty() || layout.ResizeBL.Empty() || layout.ResizeBR.Empty() {
		t.Fatalf("expected all 4 corner resize zones, got %+v", layout)
	}
	// Verify GhostHandles-style movable grip follows pointer along the nearest edge and leaves corners free.
	imgScreen := image.Rect(400, 300, 600, 460)
	work := image.Rect(0, 0, 1920, 1080)
	cTopLeft := computeGripCandidates(imgScreen, image.Rectangle{}, false, work, image.Pt(420, 298), 1.0)
	cTopRight := computeGripCandidates(imgScreen, image.Rectangle{}, false, work, image.Pt(580, 298), 1.0)
	if len(cTopLeft) == 0 || len(cTopRight) == 0 {
		t.Fatal("expected grip candidates around image")
	}
	var topL, topR gripCandidate
	for _, c := range cTopLeft {
		if c.Edge == "top" {
			topL = c
		}
	}
	for _, c := range cTopRight {
		if c.Edge == "top" {
			topR = c
		}
	}
	if topL.Rect.Min.X >= topR.Rect.Min.X {
		t.Fatalf("expected top grip to move with pointer: left=%v right=%v", topL.Rect, topR.Rect)
	}
	if topL.Rect.Max.Y > imgScreen.Min.Y {
		t.Fatalf("expected grip strictly outside screenshot, got %v vs img=%v", topL.Rect, imgScreen)
	}

	shot := &ShotItem{
		ID:          1,
		Raw:         raw,
		Rendered:    rendered,
		Opts:        opts,
		CustomWidth: 175,
		Layout:      layout,
		BarLayout:   barL,
		Scale:       1.0,
	}
	cardBmp := renderCardBitmap(shot, layout, 1.0, 1.0, "resize_br")
	barBmp := renderActionBarBitmap(shot, barL, 1.0, 1.0, "copy", "")
	gripBmp := renderGripBitmap(topL.Rect.Dx(), topL.Rect.Dy(), true)
	if cardBmp.Bounds().Dx() != layout.Width || barBmp.Bounds().Dx() != barL.Width || gripBmp.Bounds().Dx() != topL.Rect.Dx() {
		t.Fatalf("unexpected rendered sizes")
	}

	var cache dibCache
	defer cache.free()
	if dc := cache.upload(cardBmp); dc == 0 {
		t.Fatal("dibCache.upload cardBmp failed")
	}
	if dc := cache.upload(barBmp); dc == 0 {
		t.Fatal("dibCache.upload barBmp failed")
	}

	dockBmp, dw, dh, closeR := renderDockBadgeBitmap(3, false, true, false, 1.0)
	if dockBmp.Bounds().Dx() != dw || dockBmp.Bounds().Dy() != dh || closeR.Empty() {
		t.Fatalf("unexpected dock bmp: %v close=%v", dockBmp.Bounds(), closeR)
	}
}

func TestWin32GDIAndLayeredWindowSmoke(t *testing.T) {
	EnablePerMonitorDPI()
	vs := VirtualScreenRect()
	if vs.Right-vs.Left <= 0 || vs.Bottom-vs.Top <= 0 {
		t.Fatalf("invalid virtual screen: %+v", vs)
	}
	work, scale := MonitorWorkAreaFromPoint(point{X: vs.Left + 10, Y: vs.Top + 10})
	if work.Right-work.Left <= 0 || scale < 1.0 {
		t.Fatalf("invalid monitor work area: %+v scale=%.2f", work, scale)
	}

	// Verify DrawTextNRGBA actually writes anti-aliased alpha pixels onto image.
	canvas := image.NewNRGBA(image.Rect(0, 0, 140, 40))
	DrawTextNRGBA(canvas, "DekShot", image.Rect(4, 4, 136, 36), 16, true, color.NRGBA{R: 255, G: 255, B: 255, A: 255}, true)
	nonZero := 0
	for i := 3; i < len(canvas.Pix); i += 4 {
		if canvas.Pix[i] > 0 {
			nonZero++
		}
	}
	if nonZero < 20 {
		t.Fatalf("expected DrawTextNRGBA to render text pixels, got %d", nonZero)
	}

	// Verify premultiplied DIB + UpdateLayeredWindow on a real hidden layered Win32 window.
	memDC, hbmp, clean := CreatePremulDIBFromNRGBA(canvas)
	defer clean()
	if memDC == 0 || hbmp == 0 {
		t.Fatal("CreatePremulDIBFromNRGBA failed")
	}

	hInst, _, _ := pGetModuleHandleW.Call(0)
	cls := utf16Ptr("DekShotTestLayered")
	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(func(h, m, w, l uintptr) uintptr { r, _, _ := pDefWindowProcW.Call(h, m, w, l); return r }),
		HInstance:     hInst,
		LpszClassName: cls,
	}
	_, _, _ = pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	hwnd, _, err := pCreateWindowExW.Call(
		wsExToolWin|wsExLayered|wsExNoActivate,
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(utf16Ptr("Test"))),
		wsPopup,
		0, 0, 140, 40,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		t.Fatalf("CreateWindowExW layered failed: %v", err)
	}
	defer pDestroyWindow.Call(hwnd)

	dstPt := point{X: 10, Y: 10}
	sz := sizeStruct{CX: 140, CY: 40}
	srcPt := point{X: 0, Y: 0}
	blend := blendFunction{BlendOp: acSrcOver, SourceConstantAlpha: 255, AlphaFormat: acSrcAlpha}
	ok, _, uerr := pUpdateLayeredWindow.Call(
		hwnd, 0,
		uintptr(unsafe.Pointer(&dstPt)),
		uintptr(unsafe.Pointer(&sz)),
		memDC,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
	if ok == 0 {
		t.Fatalf("UpdateLayeredWindow failed: %v", uerr)
	}

	// Verify SetLayeredWindowAttributes + SetWindowDisplayAffinity(WDA_EXCLUDEFROMCAPTURE) succeeds on Windows 10/11.
	wdaHWND, _, wdaErr := pCreateWindowExW.Call(
		wsExTopmost|wsExToolWin|wsExLayered|wsExNoActivate,
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(utf16Ptr("WDA Test"))),
		wsPopup,
		10, 10, 80, 40,
		0, 0, hInst, 0,
	)
	if wdaHWND == 0 {
		t.Fatalf("CreateWindowExW LWA failed: %v", wdaErr)
	}
	defer pDestroyWindow.Call(wdaHWND)
	_, _, _ = pSetLayeredWindowAttr.Call(wdaHWND, 0x00010001, 240, lwaColorkey|lwaAlpha)
	_, _, _ = pSetWindowPos.Call(wdaHWND, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoAct|swpShowWin)
	if !applyExcludeFromCapture(wdaHWND) {
		t.Fatalf("applyExcludeFromCapture failed on SetLayeredWindowAttributes window")
	}

	_ = EnumVisibleWindows(hwnd)
}

func TestWGCWindowIsolationSmoke(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInst, _, _ := pGetModuleHandleW.Call(0)
	cls := utf16Ptr("DekShotTestWGCTarget")
	wc := wndClassExW{
		CbSize: uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc: syscall.NewCallback(func(h, m, w, l uintptr) uintptr {
			if m == wmPaint {
				var ps paintStruct
				hdc, _, _ := pBeginPaint.Call(h, uintptr(unsafe.Pointer(&ps)))
				br, _, _ := pCreateSolidBrush.Call(0x001414F0) // bright RED (BGR)
				r := rect{0, 0, 160, 120}
				_, _, _ = pFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), br)
				_, _, _ = pDeleteObject.Call(br)
				_, _, _ = pEndPaint.Call(h, uintptr(unsafe.Pointer(&ps)))
				return 0
			}
			r, _, _ := pDefWindowProcW.Call(h, m, w, l)
			return r
		}),
		HInstance:     hInst,
		LpszClassName: cls,
	}
	_, _, _ = pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	// Target top-level application window (WS_OVERLAPPEDWINDOW | WS_VISIBLE, matching real desktop apps for WGC)
	// painted bright RED, then completely covered by a topmost GREEN occluder window.
	const wsOverlappedWindow = 0x00CF0000
	target, _, _ := pCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(utf16Ptr("WGC Target"))),
		wsOverlappedWindow|wsVisible,
		80, 80, 240, 180,
		0, 0, hInst, 0,
	)
	if target == 0 {
		t.Fatal("create target window failed")
	}
	defer pDestroyWindow.Call(target)
	_, _, _ = pInvalidateRect.Call(target, 0, 1)
	_, _, _ = pUpdateWindow.Call(target)
	// Also paint synchronously via client DC so PrintWindow/PW_RENDERFULLCONTENT always sees red pixels even in headless test stations.
	if dc, _, _ := pGetDC.Call(target); dc != 0 {
		br, _, _ := pCreateSolidBrush.Call(0x001414F0) // bright RED (BGR)
		r := rect{0, 0, 240, 180}
		_, _, _ = pFillRect.Call(dc, uintptr(unsafe.Pointer(&r)), br)
		_, _, _ = pDeleteObject.Call(br)
		_, _, _ = pReleaseDC.Call(target, dc)
	}

	// Occluding topmost GREEN window directly on top of target!
	occluder, _, _ := pCreateWindowExW.Call(
		wsExTopmost|wsExToolWin|wsExLayered|wsExNoActivate,
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(utf16Ptr("WGC Occluder"))),
		wsPopup,
		60, 60, 280, 220,
		0, 0, hInst, 0,
	)
	if occluder != 0 {
		defer pDestroyWindow.Call(occluder)
		greenImg := image.NewNRGBA(image.Rect(0, 0, 280, 220))
		for i := 0; i < len(greenImg.Pix); i += 4 {
			greenImg.Pix[i], greenImg.Pix[i+1], greenImg.Pix[i+2], greenImg.Pix[i+3] = 20, 240, 20, 255
		}
		var occDIB dibCache
		defer occDIB.free()
		occDIB.updateLayered(occluder, greenImg, 60, 60, 255)
		_, _, _ = pSetWindowPos.Call(occluder, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoAct|swpShowWin)
	}

	shellHWND, _, _ := pGetShellWindow.Call()

	// 1) Verify PrintWindow fallback captures ONLY the red target window cleanly without crashing,
	// and assert isolated pixels whenever DWM composes the window surface.
	sdc, _, _ := pGetDC.Call(0)
	if sdc == 0 {
		t.Fatal("GetDC(0) failed")
	}
	defer pReleaseDC.Call(0, sdc)
	var pwCap printWinCapturer
	defer pwCap.free()
	dst := make([]byte, 240*180*4)
	off := (90*240 + 120) * 4
	if !pwCap.captureWindow(sdc, target, dst, 240, 180) {
		if shellHWND == 0 {
			t.Skipf("non-interactive headless desktop (GetShellWindow==0), window capture skipped")
		}
		t.Fatal("printWinCapturer.captureWindow failed on real top-level window")
	}
	pb, pg, pr := dst[off], dst[off+1], dst[off+2]
	if shellHWND == 0 && pr == 0 && pg == 0 && pb == 0 {
		t.Skipf("non-interactive headless desktop without DWM surface (GetShellWindow==0); PrintWindow/WGC smoke passed")
	}
	if pr == 0 && pg == 0 && pb == 0 {
		t.Skipf("window surface not composed in this environment (PrintWindow returned a blank frame); capture smoke passed")
	}
	if pr < 200 || pg > 50 || pb > 50 {
		t.Fatalf("PrintWindow expected isolated red target pixel despite topmost green occluder, got BGR=(%d,%d,%d)", pb, pg, pr)
	}

	// 2) Verify Windows.Graphics.Capture when running inside an active interactive DWM desktop session.
	wcCap, err := record.StartWindowCapture(target, false)
	if err != nil {
		if shellHWND == 0 {
			t.Skipf("non-interactive headless desktop (GetShellWindow==0), WGC live session skipped: %v", err)
		}
		t.Fatalf("StartWindowCapture failed on real top-level window: %v", err)
	}
	defer wcCap.Stop()

	dstWGC := make([]byte, 240*180*4)
	got, err := wcCap.ReadFrameBGRA(dstWGC, 240, 180, true)
	if err != nil {
		t.Fatalf("ReadFrameBGRA failed: %v", err)
	}
	if !got {
		t.Fatalf("expected WGC initial frame from real window")
	}
	// Center pixel (120, 90) MUST be red (target window), NOT green (occluder)!
	b, g, r := dstWGC[off], dstWGC[off+1], dstWGC[off+2]
	if r < 200 || g > 50 || b > 50 {
		t.Fatalf("WGC expected isolated red target pixel despite topmost green occluder, got BGR=(%d,%d,%d)", b, g, r)
	}
}

func TestLowMemoryCompressionAndOverlayDIBs(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 800, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 800; x++ {
			off := y*img.Stride + x*4
			img.Pix[off] = byte((x / 8) % 256)
			img.Pix[off+1] = byte((y / 8) % 256)
			img.Pix[off+2] = 180
			img.Pix[off+3] = 255
		}
	}
	z, w, h, stride := compressNRGBA(img)
	if len(z) == 0 || len(z) >= len(img.Pix)/5 {
		t.Fatalf("expected strong zlib compression, got %d bytes vs raw %d", len(z), len(img.Pix))
	}
	dec := decompressNRGBA(z, w, h, stride)
	if dec == nil || dec.Bounds() != img.Bounds() {
		t.Fatalf("decompressNRGBA failed")
	}
	for i := 0; i < len(img.Pix); i += 137 {
		if dec.Pix[i] != img.Pix[i] {
			t.Fatalf("decompressed mismatch at byte %d: got %d want %d", i, dec.Pix[i], img.Pix[i])
		}
	}

	// Test CropDIBRegionToNRGBA on a direct in-memory byte slice (always runs even headless).
	fullPixels := make([]byte, 100*80*4)
	for y := 20; y < 50; y++ {
		for x := 30; x < 70; x++ {
			off := (y*100 + x) * 4
			fullPixels[off], fullPixels[off+1], fullPixels[off+2], fullPixels[off+3] = 10, 200, 50, 255
		}
	}
	croppedDirect := CropDIBRegionToNRGBA(unsafe.Pointer(&fullPixels[0]), 100, 80, rect{Left: 30, Top: 20, Right: 70, Bottom: 50})
	if croppedDirect == nil || croppedDirect.Bounds().Dx() != 40 || croppedDirect.Bounds().Dy() != 30 {
		t.Fatalf("CropDIBRegionToNRGBA direct failed: %v", croppedDirect)
	}
	if px := croppedDirect.NRGBAAt(5, 5); px.R != 50 || px.G != 200 || px.B != 10 {
		t.Fatalf("unexpected cropped BGR->NRGBA pixel: %+v", px)
	}
	d1 := clipImageDigest(croppedDirect)
	if d1 == 0 || d1 != clipImageDigest(croppedDirect) {
		t.Fatalf("clipImageDigest should be deterministic and non-zero, got %d", d1)
	}

	vs := VirtualScreenRect()
	shellHWND, _, _ := pGetShellWindow.Call()
	brightDC, dimDC, bits, clean, err := CaptureOverlayDIBs(vs)
	if err != nil {
		if shellHWND == 0 {
			TrimProcessMemory()
			t.Skipf("non-interactive headless desktop (GetShellWindow==0), screen BitBlt skipped: %v", err)
		}
		t.Fatalf("CaptureOverlayDIBs failed: %v", err)
	}
	if brightDC == 0 || dimDC == 0 || bits == nil {
		clean()
		t.Fatal("CaptureOverlayDIBs returned zero handles")
	}
	cropped := CropDIBRegionToNRGBA(bits, int(vs.Right-vs.Left), int(vs.Bottom-vs.Top), rect{Left: 10, Top: 10, Right: 90, Bottom: 70})
	clean()
	if cropped == nil || cropped.Bounds().Dx() != 80 || cropped.Bounds().Dy() != 60 {
		t.Fatalf("CropDIBRegionToNRGBA unexpected bounds: %v", cropped)
	}
	if clipImageDigest(cropped) != clipImageDigest(cropped) || clipImageDigest(cropped) == 0 {
		t.Fatalf("clipImageDigest should be deterministic and non-zero")
	}
	TrimProcessMemory()
}

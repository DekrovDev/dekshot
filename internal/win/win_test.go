//go:build windows

package win

import (
	"image"
	"image/color"
	"syscall"
	"testing"
	"unsafe"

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
	barL := computeActionBarLayout(1.0, true)
	if layout.Width < 100 || layout.ImageArea.Empty() || len(barL.Buttons) != 6 {
		t.Fatalf("unexpected card/bar layout: card=%+v bar=%+v", layout, barL)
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

	_ = EnumVisibleWindows(hwnd)
}

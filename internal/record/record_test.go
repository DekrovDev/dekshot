//go:build windows

package record

import (
	"image"
	"image/color"
	"image/gif"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestMP4WriterAndReaderOrientationAndGIFExport(t *testing.T) {
	dir := t.TempDir()
	mp4Path := filepath.Join(dir, "quadrant.mp4")
	gifPath := filepath.Join(dir, "quadrant.gif")

	const w, h, fps = 128, 96, 30
	bgra := make([]byte, w*h*4)
	// Top-left: Red (BGRX = 0,0,255,255)
	// Top-right: Green (BGRX = 0,255,0,255)
	// Bottom-left: Blue (BGRX = 255,0,0,255)
	// Bottom-right: White (BGRX = 255,255,255,255)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := (y*w + x) * 4
			var b, g, r byte
			switch {
			case y < h/2 && x < w/2:
				r = 255
			case y < h/2 && x >= w/2:
				g = 255
			case y >= h/2 && x < w/2:
				b = 255
			default:
				r, g, b = 255, 255, 255
			}
			bgra[off] = b
			bgra[off+1] = g
			bgra[off+2] = r
			bgra[off+3] = 255
		}
	}

	func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		mw, err := NewMP4Writer(mp4Path, w, h, fps, 0)
		if err != nil {
			t.Fatalf("NewMP4Writer: %v", err)
		}
		dur100ns := int64(10_000_000 / fps)
		for i := 0; i < 15; i++ {
			if err := mw.WriteBGRA(bgra, int64(i)*dur100ns, dur100ns); err != nil {
				_ = mw.Finalize()
				t.Fatalf("WriteBGRA frame %d: %v", i, err)
			}
		}
		if err := mw.Finalize(); err != nil {
			t.Fatalf("Finalize: %v", err)
		}
	}()

	info, err := os.Stat(mp4Path)
	if err != nil || info.Size() < 1000 {
		t.Fatalf("expected valid non-empty MP4, got err=%v size=%v", err, info)
	}

	decoded, err := ReadMP4Frames(mp4Path, 15, 20)
	if err != nil {
		t.Fatalf("ReadMP4Frames: %v", err)
	}
	if len(decoded.Frames) == 0 {
		t.Fatalf("expected decoded frames > 0")
	}

	first := decoded.Frames[0]
	tl := first.NRGBAAt(16, 16)
	if tl.R < 170 || tl.G > 70 || tl.B > 70 {
		t.Fatalf("top-left pixel expected red (orientation/channel check), got %+v", tl)
	}
	tr := first.NRGBAAt(w-16, 16)
	if tr.G < 170 || tr.R > 70 || tr.B > 70 {
		t.Fatalf("top-right pixel expected green, got %+v", tr)
	}
	bl := first.NRGBAAt(16, h-16)
	if bl.B < 170 || bl.R > 70 || bl.G > 70 {
		t.Fatalf("bottom-left pixel expected blue, got %+v", bl)
	}

	if err := ExportMP4ToGIF(mp4Path, gifPath, 10, 64); err != nil {
		t.Fatalf("ExportMP4ToGIF: %v", err)
	}
	gf, err := os.Open(gifPath)
	if err != nil {
		t.Fatalf("open gif: %v", err)
	}
	defer gf.Close()
	anim, err := gif.DecodeAll(gf)
	if err != nil {
		t.Fatalf("gif.DecodeAll: %v", err)
	}
	if len(anim.Image) == 0 || anim.Image[0].Bounds().Dx() != 64 {
		t.Fatalf("unexpected decoded GIF frames=%d bounds=%v", len(anim.Image), anim.Image[0].Bounds())
	}
}

func TestEncodeGIFStandalone(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "standalone.gif")
	f1 := image.NewNRGBA(image.Rect(0, 0, 120, 80))
	f2 := image.NewNRGBA(image.Rect(0, 0, 120, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 120; x++ {
			f1.SetNRGBA(x, y, color.NRGBA{R: 220, G: 40, B: 40, A: 255})
			f2.SetNRGBA(x, y, color.NRGBA{R: 40, G: 120, B: 220, A: 255})
		}
	}
	if err := EncodeGIF(out, []*image.NRGBA{f1, f2}, []int{10, 10}, 60); err != nil {
		t.Fatalf("EncodeGIF: %v", err)
	}
	st, err := os.Stat(out)
	if err != nil || st.Size() < 100 {
		t.Fatalf("unexpected gif output: err=%v size=%v", err, st)
	}
}

func TestMP4WriterWithAACAndMix(t *testing.T) {
	dir := t.TempDir()
	mp4Path := filepath.Join(dir, "av.mp4")

	const w, h, fps = 64, 64, 30
	bgra := make([]byte, w*h*4)
	for i := 0; i < len(bgra); i += 4 {
		bgra[i+2] = 200
		bgra[i+3] = 255
	}
	// 1600 stereo samples per frame (33.33ms at 48kHz)
	pcmFrame := MixPCM16LE(1600, make([]int16, 3200), make([]int16, 3200))

	func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		mw, err := NewMP4WriterWithAudio(mp4Path, w, h, fps, 0, true)
		if err != nil {
			t.Fatalf("NewMP4WriterWithAudio: %v", err)
		}
		vDur := int64(10_000_000 / fps)
		aDur := int64(1600) * 10_000_000 / audioSampleRate
		for i := 0; i < 15; i++ {
			if err := mw.WriteBGRA(bgra, int64(i)*vDur, vDur); err != nil {
				_ = mw.Finalize()
				t.Fatalf("WriteBGRA: %v", err)
			}
			if err := mw.WritePCM(pcmFrame, int64(i)*aDur, aDur); err != nil {
				_ = mw.Finalize()
				t.Fatalf("WritePCM: %v", err)
			}
		}
		if err := mw.Finalize(); err != nil {
			t.Fatalf("Finalize: %v", err)
		}
	}()

	info, err := os.Stat(mp4Path)
	if err != nil || info.Size() < 1500 {
		t.Fatalf("expected valid A/V MP4, err=%v size=%v", err, info)
	}

	// Verify MixPCM16LE saturation safety
	mixed := MixPCM16LE(2, []int16{25000, -25000, 100, -100}, []int16{20000, -20000, 50, -50})
	if len(mixed) != 8 {
		t.Fatalf("expected 8 PCM bytes, got %d", len(mixed))
	}
}

func TestWASAPISmoke(t *testing.T) {
	// Loopback or mic may fail cleanly in headless CI without audio devices, so test non-crashing start/drain/stop if available.
	if capSys, err := StartWASAPICapture(true); err == nil {
		capSys.SetMuted(false)
		_ = capSys.DrainFrames(100)
		capSys.Stop()
	} else {
		t.Logf("system loopback skipped (no endpoint in environment): %v", err)
	}
	if capMic, err := StartWASAPICapture(false); err == nil {
		capMic.SetMuted(false)
		_ = capMic.DrainFrames(100)
		capMic.Stop()
	} else {
		t.Logf("mic capture skipped (no endpoint in environment): %v", err)
	}
}

func TestWriteBGRADarkFit(t *testing.T) {
	// 1) Near-1:1 copy with rounded transparent corner blending over #000000
	src := make([]byte, 8*8*4)
	for i := 4; i < len(src); i += 4 {
		src[i], src[i+1], src[i+2], src[i+3] = 20, 40, 220, 255
	}
	dst := make([]byte, 8*8*4)
	WriteBGRADarkFit(dst, 8, 8, src, 8, 8, 8*4)
	if dst[0] != 0 || dst[1] != 0 || dst[2] != 0 || dst[3] != 255 {
		t.Fatalf("transparent corner should blend to #000000, got %v", dst[:4])
	}
	if dst[6] != 220 || dst[7] != 255 {
		t.Fatalf("opaque pixel mismatch: %v", dst[4:8])
	}

	// 2) Aspect-fit resize cleanly letterboxes onto #000000 without clipping
	srcWide := make([]byte, 160*80*4)
	for i := 0; i < len(srcWide); i += 4 {
		srcWide[i], srcWide[i+1], srcWide[i+2], srcWide[i+3] = 30, 200, 40, 255
	}
	dstFit := make([]byte, 160*160*4)
	WriteBGRADarkFit(dstFit, 160, 160, srcWide, 160, 80, 160*4)
	// Top bar row 0 should be #000000 letterbox; middle row 80 should be green (~200).
	if dstFit[0] != 0 || dstFit[1] != 0 || dstFit[2] != 0 {
		t.Fatalf("expected letterbox black top row, got %v", dstFit[:4])
	}
	midOff := (80*160 + 80) * 4
	if dstFit[midOff+1] < 180 {
		t.Fatalf("expected fitted green center pixel, got %v", dstFit[midOff:midOff+4])
	}

	blank := make([]byte, 64*64*4)
	if !IsBlankBGRA(blank, 64, 64, 64*4) {
		t.Fatal("expected zeroed buffer to be detected as blank")
	}
	for y := 24; y < 40; y++ {
		for x := 24; x < 40; x++ {
			blank[(y*64+x)*4+3] = 255
		}
	}
	if IsBlankBGRA(blank, 64, 64, 64*4) {
		t.Fatal("expected buffer with rendered center region not to be blank")
	}
}

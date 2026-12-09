//go:build windows

package win

import (
	"bytes"
	"compress/zlib"
	"image"
	"io"
	"runtime"
	"runtime/debug"
)

// ConfigureLowMemoryRuntime tunes the Go garbage collector for a small long-lived tray footprint
// while still giving active screenshot and video bursts fast throughput.
func ConfigureLowMemoryRuntime() {
	debug.SetGCPercent(25)
	debug.SetMemoryLimit(48 << 20)
}

// TrimProcessMemory collects dead Go objects, returns unused spans via VirtualFree(MEM_DECOMMIT),
// and asks Windows to trim inactive pages from the process working set.
func TrimProcessMemory() {
	runtime.GC()
	debug.FreeOSMemory()
	_, _, _ = pSetProcessWorkingSetSize.Call(^uintptr(0), ^uintptr(0), ^uintptr(0))
}

func compressNRGBA(img *image.NRGBA) (data []byte, w, h, stride int) {
	if img == nil {
		return nil, 0, 0, 0
	}
	b := img.Bounds()
	w, h = b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, 0, 0, 0
	}
	stride = img.Stride
	var buf bytes.Buffer
	buf.Grow(len(img.Pix) / 8)
	zw, err := zlib.NewWriterLevel(&buf, zlib.BestSpeed)
	if err != nil {
		return nil, 0, 0, 0
	}
	if _, err := zw.Write(img.Pix); err != nil {
		_ = zw.Close()
		return nil, 0, 0, 0
	}
	if err := zw.Close(); err != nil {
		return nil, 0, 0, 0
	}
	return buf.Bytes(), w, h, stride
}

func decompressNRGBA(data []byte, w, h, stride int) *image.NRGBA {
	if len(data) == 0 || w <= 0 || h <= 0 || stride < w*4 {
		return nil
	}
	zr, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	defer zr.Close()

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	// Fast path when stride matches tightly packed image.NewNRGBA.
	if img.Stride == stride {
		if _, err := io.ReadFull(zr, img.Pix); err != nil {
			return nil
		}
		return img
	}
	raw := make([]byte, stride*h)
	if _, err := io.ReadFull(zr, raw); err != nil {
		return nil
	}
	for y := 0; y < h; y++ {
		copy(img.Pix[y*img.Stride:y*img.Stride+w*4], raw[y*stride:y*stride+w*4])
	}
	return img
}

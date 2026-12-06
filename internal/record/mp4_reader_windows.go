//go:build windows

package record

import (
	"fmt"
	"image"
	"runtime"
	"syscall"
	"unsafe"
)

// DecodedFrames holds sampled video frames from an MP4 file together with per-frame GIF centisecond delays.
type DecodedFrames struct {
	Frames  []*image.NRGBA
	DelayCs []int
	Width   int
	Height  int
}

// ReadMP4Frames decodes an MP4 video via Windows Media Foundation IMFSourceReader,
// sampling evenly up to targetFPS and capping at maxFrames to keep GIF exports fast and compact.
func ReadMP4Frames(mp4Path string, targetFPS, maxFrames int) (*DecodedFrames, error) {
	if targetFPS <= 0 {
		targetFPS = 12
	}
	if maxFrames <= 0 {
		maxFrames = 420
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	needCo, err := initCOMAndMF()
	if err != nil {
		return nil, err
	}
	defer shutdownCOMAndMF(needCo)

	var attrs uintptr
	hr, _, _ := pMFCreateAttributes.Call(uintptr(unsafe.Pointer(&attrs)), 1)
	if int32(hr) >= 0 && attrs != 0 {
		_ = attrSetUINT32(attrs, &guidMFSREnableVideoProc, 1)
		defer comRelease(attrs)
	}

	u16Path, err := syscall.UTF16PtrFromString(mp4Path)
	if err != nil {
		return nil, err
	}

	var reader uintptr
	hr, _, _ = pMFCreateSourceReaderFromURL.Call(
		uintptr(unsafe.Pointer(u16Path)),
		attrs,
		uintptr(unsafe.Pointer(&reader)),
	)
	if int32(hr) < 0 || reader == 0 {
		return nil, fmt.Errorf("MFCreateSourceReaderFromURL(%s) failed: 0x%08x", mp4Path, uint32(hr))
	}
	defer comRelease(reader)

	var reqType uintptr
	hr, _, _ = pMFCreateMediaType.Call(uintptr(unsafe.Pointer(&reqType)))
	if int32(hr) < 0 || reqType == 0 {
		return nil, fmt.Errorf("MFCreateMediaType failed: 0x%08x", uint32(hr))
	}
	defer comRelease(reqType)

	if err := attrSetGUID(reqType, &guidMFMTMajorType, &guidMFMediaTypeVideo); err != nil {
		return nil, err
	}
	if err := attrSetGUID(reqType, &guidMFMTSubtype, &guidMFVideoFormatRGB32); err != nil {
		return nil, err
	}

	hr, _, _ = syscall.SyscallN(comSlot(reader, 7), reader, mfFirstVideoStream, 0, reqType) // SetCurrentMediaType
	if int32(hr) < 0 {
		return nil, fmt.Errorf("IMFSourceReader::SetCurrentMediaType(RGB32) failed: 0x%08x", uint32(hr))
	}

	var curType uintptr
	hr, _, _ = syscall.SyscallN(comSlot(reader, 6), reader, mfFirstVideoStream, uintptr(unsafe.Pointer(&curType))) // GetCurrentMediaType
	if int32(hr) < 0 || curType == 0 {
		return nil, fmt.Errorf("IMFSourceReader::GetCurrentMediaType failed: 0x%08x", uint32(hr))
	}
	defer comRelease(curType)

	fSize, err := attrGetUINT64(curType, &guidMFMTFrameSize)
	if err != nil {
		return nil, err
	}
	wu, hu := unpackTwoU32(fSize)
	w, h := int(wu), int(hu)
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("invalid video frame size %dx%d", w, h)
	}

	stride := int32(w * 4)
	if sVal, err := attrGetUINT32(curType, &guidMFMTDefaultStride); err == nil && sVal != 0 {
		stride = int32(sVal)
	}

	out := &DecodedFrames{Width: w, Height: h}
	minStep100ns := int64(10_000_000 / targetFPS)
	lastKeptTs := int64(-1)
	var keptTimestamps []int64

	for len(out.Frames) < maxFrames {
		var actualStream, flags uint32
		var ts int64
		var sample uintptr
		hr, _, _ = syscall.SyscallN(
			comSlot(reader, 9), // ReadSample
			reader,
			mfFirstVideoStream,
			0,
			uintptr(unsafe.Pointer(&actualStream)),
			uintptr(unsafe.Pointer(&flags)),
			uintptr(unsafe.Pointer(&ts)),
			uintptr(unsafe.Pointer(&sample)),
		)
		if int32(hr) < 0 {
			return nil, fmt.Errorf("IMFSourceReader::ReadSample failed: 0x%08x", uint32(hr))
		}
		if flags&mfSourceReaderError != 0 {
			if sample != 0 {
				comRelease(sample)
			}
			return nil, fmt.Errorf("IMFSourceReader stream error")
		}
		if sample != 0 {
			if lastKeptTs < 0 || ts-lastKeptTs >= minStep100ns {
				if img := sampleToNRGBA(sample, w, h, stride); img != nil {
					out.Frames = append(out.Frames, img)
					keptTimestamps = append(keptTimestamps, ts)
					lastKeptTs = ts
				}
			}
			comRelease(sample)
		}
		if flags&mfSourceReaderEndOfStream != 0 {
			break
		}
	}

	defaultDelayCs := 100 / targetFPS
	if defaultDelayCs < 3 {
		defaultDelayCs = 3
	}
	out.DelayCs = make([]int, len(out.Frames))
	for i := range out.Frames {
		d := defaultDelayCs
		if i+1 < len(keptTimestamps) {
			deltaCs := int((keptTimestamps[i+1] - keptTimestamps[i] + 50_000) / 100_000)
			if deltaCs >= 2 && deltaCs <= 200 {
				d = deltaCs
			}
		}
		out.DelayCs[i] = d
	}
	return out, nil
}

// ExportMP4ToGIF converts a recorded H.264 MP4 file to a looping animated GIF with zero external tools.
func ExportMP4ToGIF(mp4Path, gifPath string, fps, maxWidth int) error {
	decoded, err := ReadMP4Frames(mp4Path, fps, 420)
	if err != nil {
		return err
	}
	return EncodeGIF(gifPath, decoded.Frames, decoded.DelayCs, maxWidth)
}

func sampleToNRGBA(sample uintptr, w, h int, stride int32) *image.NRGBA {
	var buf uintptr
	hr, _, _ := syscall.SyscallN(comSlot(sample, 41), sample, uintptr(unsafe.Pointer(&buf))) // ConvertToContiguousBuffer
	if int32(hr) < 0 || buf == 0 {
		return nil
	}
	defer comRelease(buf)

	var ptr unsafe.Pointer
	var maxLen, curLen uint32
	hr, _, _ = syscall.SyscallN(comSlot(buf, 3), buf, uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&curLen))) // Lock
	if int32(hr) < 0 || ptr == nil {
		return nil
	}
	defer syscall.SyscallN(comSlot(buf, 4), buf) // Unlock

	absStride := int(stride)
	bottomUp := false
	if absStride < 0 {
		bottomUp = true
		absStride = -absStride
	}
	if absStride < w*4 {
		absStride = w * 4
	}
	need := absStride * h
	if int(curLen) < need {
		return nil
	}
	src := unsafe.Slice((*byte)(ptr), need)
	img := image.NewNRGBA(image.Rect(0, 0, w, h))

	for y := 0; y < h; y++ {
		srcY := y
		if bottomUp {
			srcY = h - 1 - y
		}
		srcRow := srcY * absStride
		dstRow := y * img.Stride
		for x := 0; x < w; x++ {
			so := srcRow + x*4
			do := dstRow + x*4
			img.Pix[do] = src[so+2]   // R
			img.Pix[do+1] = src[so+1] // G
			img.Pix[do+2] = src[so]   // B
			img.Pix[do+3] = 255
		}
	}
	return img
}

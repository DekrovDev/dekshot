//go:build windows

package ocr

import (
	"fmt"
	"image"
	"math"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/DekrovDev/dekshot/internal/render"
)

// All GUIDs, vtable slots and enum values below were verified against the
// Windows SDK 10.0.26100.0 headers: windows.media.ocr.h, windows.graphics.imaging.h,
// windows.storage.streams.h, robuffer.h, asyncinfo.h and windows.globalization.h.
const (
	roInitMultithreaded = 1
	rpcEChangedMode     = 0x80010106

	bitmapPixelFormatBgra8 = 87 // BitmapPixelFormat_Bgra8
	asyncStatusStarted     = 0
	asyncStatusCompleted   = 1
	asyncStatusCanceled    = 2
	asyncStatusError       = 3

	ocrTimeout = 15 * time.Second
)

type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	iidIOcrEngineStatics       = comGUID{0x5bffa85a, 0x3384, 0x3540, [8]byte{0x99, 0x40, 0x69, 0x91, 0x20, 0xd4, 0x28, 0xa8}}
	iidIOcrEngine              = comGUID{0x5a14bc41, 0x5b76, 0x3140, [8]byte{0xb6, 0x80, 0x88, 0x25, 0x56, 0x26, 0x83, 0xac}}
	iidIOcrResult              = comGUID{0x9bd235b2, 0x175b, 0x3d6a, [8]byte{0x92, 0xe2, 0x38, 0x8c, 0x20, 0x6e, 0x2f, 0x63}}
	iidIOcrLine                = comGUID{0x0043a16f, 0xe31f, 0x3a24, [8]byte{0x89, 0x9c, 0xd4, 0x44, 0xbd, 0x08, 0x81, 0x24}}
	iidISoftwareBitmapStatics  = comGUID{0xdf0385db, 0x672f, 0x4a9d, [8]byte{0x80, 0x6e, 0xc2, 0x44, 0x2f, 0x34, 0x3e, 0x86}}
	iidIBufferFactory          = comGUID{0x71af914d, 0xc10f, 0x484b, [8]byte{0xbc, 0x50, 0x14, 0xbc, 0x62, 0x3b, 0x3a, 0x27}}
	iidIBufferByteAccess       = comGUID{0x905a0fef, 0xbc53, 0x11df, [8]byte{0x8c, 0x49, 0x00, 0x1e, 0x4f, 0xc6, 0x86, 0xda}}
	iidIAsyncInfo              = comGUID{0x00000036, 0x0000, 0x0000, [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
)

var (
	combaseMod = syscall.NewLazyDLL("combase.dll")

	pRoInitialize              = combaseMod.NewProc("RoInitialize")
	pRoUninitialize            = combaseMod.NewProc("RoUninitialize")
	pRoGetActivationFactory    = combaseMod.NewProc("RoGetActivationFactory")
	pWindowsCreateString       = combaseMod.NewProc("WindowsCreateString")
	pWindowsDeleteString       = combaseMod.NewProc("WindowsDeleteString")
	pWindowsGetStringRawBuffer = combaseMod.NewProc("WindowsGetStringRawBuffer")
)

// rectF mirrors Windows.Foundation.Rect (X, Y, Width, Height float32).
type rectF struct {
	X      float32
	Y      float32
	Width  float32
	Height float32
}

// Recognize runs the installed Windows OCR engine over img and returns
// recognized text lines in img's pixel coordinates.
func Recognize(img *image.NRGBA) ([]Line, error) {
	if img == nil {
		return nil, fmt.Errorf("ocr: nil image")
	}
	origW, origH := img.Bounds().Dx(), img.Bounds().Dy()
	if origW <= 0 || origH <= 0 {
		return nil, fmt.Errorf("ocr: empty image")
	}

	inited, err := ensureRoInitialized()
	if err != nil {
		return nil, err
	}
	if inited {
		defer func() { _, _, _ = pRoUninitialize.Call() }()
	}

	statics, err := roGetActivationFactory("Windows.Media.Ocr.OcrEngine", &iidIOcrEngineStatics)
	if err != nil {
		return nil, err
	}
	defer comRelease(statics)

	engine, err := createEngine(statics)
	if err != nil {
		return nil, err
	}
	defer comRelease(engine)

	// OcrEngine rejects images above MaxImageDimension: OCR a scaled copy and
	// map the boxes back to the original coordinates.
	work := img
	fx, fy := 1.0, 1.0
	var maxDim uint32
	if hr, _, _ := syscall.SyscallN(comSlot(statics, 6), statics, uintptr(unsafe.Pointer(&maxDim))); int32(hr) >= 0 && maxDim > 0 {
		if origW > int(maxDim) || origH > int(maxDim) {
			f := math.Min(float64(maxDim)/float64(origW), float64(maxDim)/float64(origH))
			nw := maxInt(1, int(math.Floor(float64(origW)*f)))
			nh := maxInt(1, int(math.Floor(float64(origH)*f)))
			work = render.ResizeNRGBA(img, nw, nh)
			fx = float64(origW) / float64(nw)
			fy = float64(origH) / float64(nh)
		}
	}

	bitmap, err := createSoftwareBitmap(work)
	if err != nil {
		return nil, err
	}
	defer comRelease(bitmap)

	var op uintptr
	if hr, _, _ := syscall.SyscallN(comSlot(engine, 6), engine, bitmap, uintptr(unsafe.Pointer(&op))); int32(hr) < 0 || op == 0 {
		return nil, hresultError("IOcrEngine.RecognizeAsync", hr)
	}
	defer comRelease(op)

	if err := waitAsync(op); err != nil {
		return nil, err
	}

	var result uintptr
	if hr, _, _ := syscall.SyscallN(comSlot(op, 8), op, uintptr(unsafe.Pointer(&result))); int32(hr) < 0 || result == 0 {
		return nil, hresultError("IAsyncOperation.GetResults", hr)
	}
	defer comRelease(result)

	var linesVec uintptr
	if hr, _, _ := syscall.SyscallN(comSlot(result, 6), result, uintptr(unsafe.Pointer(&linesVec))); int32(hr) < 0 || linesVec == 0 {
		return nil, hresultError("IOcrResult.get_Lines", hr)
	}
	defer comRelease(linesVec)

	var count uint32
	_, _, _ = syscall.SyscallN(comSlot(linesVec, 7), linesVec, uintptr(unsafe.Pointer(&count)))

	lines := make([]Line, 0, count)
	for i := uint32(0); i < count; i++ {
		var lineObj uintptr
		if hr, _, _ := syscall.SyscallN(comSlot(linesVec, 6), linesVec, uintptr(i), uintptr(unsafe.Pointer(&lineObj))); int32(hr) < 0 || lineObj == 0 {
			continue
		}
		if ln, ok := readLine(lineObj); ok {
			ln.Rect = image.Rect(
				clampInt(int(math.Floor(float64(ln.Rect.Min.X)*fx)), 0, origW),
				clampInt(int(math.Floor(float64(ln.Rect.Min.Y)*fy)), 0, origH),
				clampInt(int(math.Ceil(float64(ln.Rect.Max.X)*fx)), 0, origW),
				clampInt(int(math.Ceil(float64(ln.Rect.Max.Y)*fy)), 0, origH),
			)
			if ln.Rect.Dx() >= 2 && ln.Rect.Dy() >= 2 {
				lines = append(lines, ln)
			}
		}
		comRelease(lineObj)
	}
	return lines, nil
}

func ensureRoInitialized() (bool, error) {
	hr, _, _ := pRoInitialize.Call(roInitMultithreaded)
	switch {
	case hr == 0 || hr == 1: // S_OK or S_FALSE
		return true, nil
	case uint32(hr) == rpcEChangedMode:
		// COM is already initialized on this thread with another model (STA in the GUI).
		return false, nil
	default:
		return false, fmt.Errorf("ocr: RoInitialize failed: 0x%08x", uint32(hr))
	}
}

func createEngine(statics uintptr) (uintptr, error) {
	var engine uintptr
	hr, _, _ := syscall.SyscallN(comSlot(statics, 10), statics, uintptr(unsafe.Pointer(&engine)))
	if int32(hr) < 0 {
		return 0, hresultError("TryCreateFromUserProfileLanguages", hr)
	}
	if engine != 0 {
		return engine, nil
	}

	// Fall back to any installed recognizer language, preferring en-US/en-*.
	var langs uintptr
	hr, _, _ = syscall.SyscallN(comSlot(statics, 7), statics, uintptr(unsafe.Pointer(&langs)))
	if int32(hr) >= 0 && langs != 0 {
		defer comRelease(langs)
		var count uint32
		_, _, _ = syscall.SyscallN(comSlot(langs, 7), langs, uintptr(unsafe.Pointer(&count)))
		var chosen uintptr
		bestScore := -1
		for i := uint32(0); i < count; i++ {
			var lang uintptr
			if hr, _, _ := syscall.SyscallN(comSlot(langs, 6), langs, uintptr(i), uintptr(unsafe.Pointer(&lang))); int32(hr) < 0 || lang == 0 {
				continue
			}
			tag := ""
			var hs uintptr
			if hr, _, _ := syscall.SyscallN(comSlot(lang, 6), lang, uintptr(unsafe.Pointer(&hs))); int32(hr) >= 0 {
				tag = takeHString(hs)
			}
			score := 0
			if strings.HasPrefix(tag, "en") {
				score = 1
			}
			if tag == "en-US" {
				score = 2
			}
			if score > bestScore {
				if chosen != 0 {
					comRelease(chosen)
				}
				chosen = lang
				bestScore = score
			} else {
				comRelease(lang)
			}
		}
		if chosen != 0 {
			hr, _, _ = syscall.SyscallN(comSlot(statics, 9), statics, chosen, uintptr(unsafe.Pointer(&engine)))
			comRelease(chosen)
			if int32(hr) < 0 {
				return 0, hresultError("TryCreateFromLanguage", hr)
			}
		}
	}
	if engine == 0 {
		return 0, fmt.Errorf("ocr: no OCR language installed; add one in Windows Settings > Time & language > Language & region")
	}
	return engine, nil
}

func createSoftwareBitmap(img *image.NRGBA) (uintptr, error) {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	bgra := toBGRA(img)

	bufFactory, err := roGetActivationFactory("Windows.Storage.Streams.Buffer", &iidIBufferFactory)
	if err != nil {
		return 0, err
	}
	defer comRelease(bufFactory)

	var buf uintptr
	if hr, _, _ := syscall.SyscallN(comSlot(bufFactory, 6), bufFactory, uintptr(len(bgra)), uintptr(unsafe.Pointer(&buf))); int32(hr) < 0 || buf == 0 {
		return 0, hresultError("IBufferFactory.Create", hr)
	}
	defer comRelease(buf)

	if hr, _, _ := syscall.SyscallN(comSlot(buf, 8), buf, uintptr(len(bgra))); int32(hr) < 0 {
		return 0, hresultError("IBuffer.put_Length", hr)
	}

	byteAccess, ok := comQueryInterface(buf, &iidIBufferByteAccess)
	if !ok {
		return 0, fmt.Errorf("ocr: IBufferByteAccess unavailable")
	}
	defer comRelease(byteAccess)

	var data uintptr
	if hr, _, _ := syscall.SyscallN(comSlot(byteAccess, 3), byteAccess, uintptr(unsafe.Pointer(&data))); int32(hr) < 0 || data == 0 {
		return 0, hresultError("IBufferByteAccess.Buffer", hr)
	}
	copy(unsafe.Slice((*byte)(asPtr(data)), len(bgra)), bgra)

	sbStatics, err := roGetActivationFactory("Windows.Graphics.Imaging.SoftwareBitmap", &iidISoftwareBitmapStatics)
	if err != nil {
		return 0, err
	}
	defer comRelease(sbStatics)

	var sb uintptr
	if hr, _, _ := syscall.SyscallN(comSlot(sbStatics, 9), sbStatics, buf, bitmapPixelFormatBgra8, uintptr(w), uintptr(h), uintptr(unsafe.Pointer(&sb))); int32(hr) < 0 || sb == 0 {
		return 0, hresultError("SoftwareBitmap.CreateCopyFromBuffer", hr)
	}
	return sb, nil
}

func waitAsync(op uintptr) error {
	info, ok := comQueryInterface(op, &iidIAsyncInfo)
	if !ok {
		return fmt.Errorf("ocr: IAsyncInfo unavailable")
	}
	defer comRelease(info)

	deadline := time.Now().Add(ocrTimeout)
	for {
		var status int32
		if hr, _, _ := syscall.SyscallN(comSlot(info, 7), info, uintptr(unsafe.Pointer(&status))); int32(hr) < 0 {
			return hresultError("IAsyncInfo.get_Status", hr)
		}
		switch status {
		case asyncStatusCompleted:
			return nil
		case asyncStatusCanceled:
			return fmt.Errorf("ocr: recognition was canceled")
		case asyncStatusError:
			var code uintptr
			_, _, _ = syscall.SyscallN(comSlot(info, 8), info, uintptr(unsafe.Pointer(&code)))
			return fmt.Errorf("ocr: recognition failed: 0x%08x", uint32(code))
		case asyncStatusStarted:
			// keep polling
		default:
			return fmt.Errorf("ocr: unexpected async status %d", status)
		}
		if time.Now().After(deadline) {
			_, _, _ = syscall.SyscallN(comSlot(info, 9), info) // IAsyncInfo.Cancel
			return fmt.Errorf("ocr: recognition timed out")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func readLine(lineObj uintptr) (Line, bool) {
	var wordsVec uintptr
	hr, _, _ := syscall.SyscallN(comSlot(lineObj, 6), lineObj, uintptr(unsafe.Pointer(&wordsVec)))
	if int32(hr) < 0 || wordsVec == 0 {
		return Line{}, false
	}
	defer comRelease(wordsVec)

	var count uint32
	_, _, _ = syscall.SyscallN(comSlot(wordsVec, 7), wordsVec, uintptr(unsafe.Pointer(&count)))

	var r image.Rectangle
	words := make([]Word, 0, count)
	for i := uint32(0); i < count; i++ {
		var word uintptr
		if hr, _, _ := syscall.SyscallN(comSlot(wordsVec, 6), wordsVec, uintptr(i), uintptr(unsafe.Pointer(&word))); int32(hr) < 0 || word == 0 {
			continue
		}
		var rf rectF
		if hr, _, _ := syscall.SyscallN(comSlot(word, 6), word, uintptr(unsafe.Pointer(&rf))); int32(hr) >= 0 {
			wr := RasterizeRect(float64(rf.X), float64(rf.Y), float64(rf.Width), float64(rf.Height), 1<<30, 1<<30)
			if wr.Dx() > 0 && wr.Dy() > 0 {
				text := ""
				var hs uintptr
				if hrText, _, _ := syscall.SyscallN(comSlot(word, 7), word, uintptr(unsafe.Pointer(&hs))); int32(hrText) >= 0 {
					text = takeHString(hs)
				}
				words = append(words, Word{Text: text, Rect: wr})
				r = UnionRect(r, wr)
			}
		}
		comRelease(word)
	}
	if r.Dx() <= 0 || r.Dy() <= 0 {
		return Line{}, false
	}

	text := ""
	var hs uintptr
	if hr, _, _ := syscall.SyscallN(comSlot(lineObj, 7), lineObj, uintptr(unsafe.Pointer(&hs))); int32(hr) >= 0 {
		text = takeHString(hs)
	}
	return Line{Text: text, Rect: r, Words: words}, true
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
		return 0, hresultError("RoGetActivationFactory("+className+")", hr)
	}
	return factory, nil
}

func makeHString(s string) (uintptr, error) {
	u16, err := syscall.UTF16FromString(s)
	if err != nil {
		return 0, err
	}
	var hs uintptr
	hr, _, _ := pWindowsCreateString.Call(uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1), uintptr(unsafe.Pointer(&hs)))
	if int32(hr) < 0 {
		return 0, hresultError("WindowsCreateString", hr)
	}
	return hs, nil
}

func freeHString(hs uintptr) {
	if hs != 0 {
		_, _, _ = pWindowsDeleteString.Call(hs)
	}
}

// takeHString copies an HSTRING into a Go string and releases the HSTRING.
func takeHString(hs uintptr) string {
	if hs == 0 {
		return ""
	}
	var length uint32
	ptr, _, _ := pWindowsGetStringRawBuffer.Call(hs, uintptr(unsafe.Pointer(&length)))
	s := ""
	if ptr != 0 && length > 0 {
		s = string(utf16.Decode(unsafe.Slice((*uint16)(asPtr(ptr)), int(length))))
	}
	_, _, _ = pWindowsDeleteString.Call(hs)
	return s
}

func asCOMPtr(u uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}

// asPtr converts a native pointer held in uintptr into unsafe.Pointer for
// slices over COM-owned memory (same keep-alive pattern as asCOMPtr).
func asPtr(u uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}

func comSlot(obj uintptr, slot int) uintptr {
	vtbl := *(*uintptr)(asCOMPtr(obj))
	return *(*uintptr)(asCOMPtr(vtbl + uintptr(slot)*unsafe.Sizeof(uintptr(0))))
}

func comRelease(obj uintptr) {
	if obj != 0 {
		_, _, _ = syscall.SyscallN(comSlot(obj, 2), obj)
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

func hresultError(op string, hr uintptr) error {
	return fmt.Errorf("ocr: %s failed: 0x%08x", op, uint32(hr))
}

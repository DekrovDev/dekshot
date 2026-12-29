//go:build windows

package win

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"syscall"
	"unsafe"

	"github.com/DekrovDev/dekshot/internal/render"
)

var cfPNG uint32

func ensurePNGFormat() uint32 {
	if cfPNG == 0 {
		r, _, _ := pRegisterClipboardFormat.Call(uintptr(unsafe.Pointer(utf16Ptr("PNG"))))
		cfPNG = uint32(r)
	}
	return cfPNG
}

// GetClipboardSeq returns the current Windows clipboard sequence number.
func GetClipboardSeq() uint32 {
	r, _, _ := pGetClipboardSeqNum.Call()
	return uint32(r)
}

// flattenImageForTransfer gives photo destinations a dark background for transparent pixels.
func flattenImageForTransfer(img *image.NRGBA) *image.NRGBA {
	return render.CompositeOpaque(img, color.NRGBA{R: 24, G: 24, B: 27, A: 255})
}

// WriteClipboardImage writes PNG and CF_DIB and returns the clipboard sequence
// number and a digest of the image written.
func WriteClipboardImage(hwnd uintptr, img *image.NRGBA) (uint32, uint64, error) {
	if img == nil {
		return 0, 0, fmt.Errorf("nil image")
	}
	flat := flattenImageForTransfer(img)
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, flat); err != nil {
		return 0, 0, err
	}

	dibBytes := encodeCF_DIB32(flat)

	ok, _, _ := pOpenClipboard.Call(hwnd)
	if ok == 0 {
		return 0, 0, fmt.Errorf("OpenClipboard failed")
	}
	_, _, _ = pEmptyClipboard.Call()

	pngFmt := ensurePNGFormat()
	if pngFmt != 0 {
		if h := allocGlobalBytes(pngBuf.Bytes()); h != 0 {
			r, _, _ := pSetClipboardData.Call(uintptr(pngFmt), h)
			if r == 0 {
				_, _, _ = pGlobalFree.Call(h)
			}
		}
	}
	if h := allocGlobalBytes(dibBytes); h != 0 {
		r, _, _ := pSetClipboardData.Call(cfDIB, h)
		if r == 0 {
			_, _, _ = pGlobalFree.Call(h)
		}
	}
	// CloseClipboard BEFORE reading GetClipboardSeq so the returned sequence includes
	// any clipboard close/delayed-format increment triggered by Windows.
	_, _, _ = pCloseClipboard.Call()
	return GetClipboardSeq(), clipImageDigest(flat), nil
}

// WriteClipboardFile places a single file path as CF_HDROP onto the Windows clipboard so Ctrl+V pastes the file in Telegram, Explorer, or browsers.
func WriteClipboardFile(hwnd uintptr, filePath string) (uint32, error) {
	if filePath == "" {
		return 0, fmt.Errorf("empty file path")
	}
	u16, err := syscall.UTF16FromString(filePath)
	if err != nil {
		return 0, err
	}
	hdrSize := 20 // sizeof(DROPFILES)
	total := hdrSize + (len(u16)+1)*2
	buf := make([]byte, total)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(hdrSize)) // pFiles
	binary.LittleEndian.PutUint32(buf[16:20], 1)             // fWide = TRUE
	for i, ch := range u16 {
		binary.LittleEndian.PutUint16(buf[hdrSize+i*2:hdrSize+i*2+2], ch)
	}

	ok, _, _ := pOpenClipboard.Call(hwnd)
	if ok == 0 {
		return 0, fmt.Errorf("OpenClipboard failed")
	}
	_, _, _ = pEmptyClipboard.Call()

	h := allocGlobalBytes(buf)
	if h == 0 {
		_, _, _ = pCloseClipboard.Call()
		return 0, fmt.Errorf("GlobalAlloc failed")
	}
	r, _, _ := pSetClipboardData.Call(uintptr(cfHDrop), h)
	if r == 0 {
		_, _, _ = pGlobalFree.Call(h)
		_, _, _ = pCloseClipboard.Call()
		return 0, fmt.Errorf("SetClipboardData(CF_HDROP) failed")
	}
	_, _, _ = pCloseClipboard.Call()
	return GetClipboardSeq(), nil
}

// clipImageDigest returns a fast FNV-64a fingerprint of dimensions and sampled pixels to suppress duplicate clipboard updates.
func clipImageDigest(img *image.NRGBA) uint64 {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || len(img.Pix) == 0 {
		return 0
	}
	const offset64 = uint64(14695981039346656037)
	const prime64 = uint64(1099511628211)
	mix := func(hVal, v uint64) uint64 {
		hVal ^= v
		return hVal * prime64
	}
	hash := mix(offset64, uint64(w))
	hash = mix(hash, uint64(h))
	step := len(img.Pix) / 256
	if step < 4 {
		step = 4
	}
	step &^= 3
	for i := 0; i+3 < len(img.Pix); i += step {
		px := uint64(img.Pix[i]) | uint64(img.Pix[i+1])<<8 | uint64(img.Pix[i+2])<<16 | uint64(img.Pix[i+3])<<24
		hash = mix(hash, px)
	}
	if hash == 0 {
		return 1
	}
	return hash
}

// ClearClipboardImageIfMatches empties the clipboard when it still holds an
// image whose sampled digest matches the original or its opaque transfer copy.
func ClearClipboardImageIfMatches(hwnd uintptr, originalSig, transferSig uint64) bool {
	if originalSig == 0 {
		return false
	}
	sequence := GetClipboardSeq()
	img, ok := ReadClipboardImage(hwnd)
	digest := clipImageDigest(img)
	if !ok || (digest != originalSig && digest != transferSig) {
		return false
	}
	opened, _, _ := pOpenClipboard.Call(hwnd)
	if opened == 0 {
		return false
	}
	defer pCloseClipboard.Call()
	if GetClipboardSeq() != sequence {
		return false
	}
	cleared, _, _ := pEmptyClipboard.Call()
	return cleared != 0
}

// ReadClipboardImage reads PNG or CF_DIB from the Windows clipboard if an image is present.
func ReadClipboardImage(hwnd uintptr) (*image.NRGBA, bool) {
	pngFmt := ensurePNGFormat()
	hasPNG := false
	if pngFmt != 0 {
		avail, _, _ := pIsClipboardFormatAvail.Call(uintptr(pngFmt))
		hasPNG = avail != 0
	}
	availDIB, _, _ := pIsClipboardFormatAvail.Call(cfDIB)
	if !hasPNG && availDIB == 0 {
		return nil, false
	}

	ok, _, _ := pOpenClipboard.Call(hwnd)
	if ok == 0 {
		return nil, false
	}
	defer pCloseClipboard.Call()

	if hasPNG {
		h, _, _ := pGetClipboardData.Call(uintptr(pngFmt))
		if data, ok := readGlobalBytes(h); ok {
			if decoded, err := png.Decode(bytes.NewReader(data)); err == nil {
				return render.CloneNRGBA(decoded), true
			}
		}
	}
	if availDIB != 0 {
		h, _, _ := pGetClipboardData.Call(cfDIB)
		if data, ok := readGlobalBytes(h); ok {
			if img, ok := decodeCF_DIB(data); ok {
				return img, true
			}
		}
	}
	return nil, false
}

func allocGlobalBytes(b []byte) uintptr {
	if len(b) == 0 {
		return 0
	}
	h, _, _ := pGlobalAlloc.Call(gmemMoveable, uintptr(len(b)))
	if h == 0 {
		return 0
	}
	ptr, _, _ := pGlobalLock.Call(h)
	if ptr == 0 {
		_, _, _ = pGlobalFree.Call(h)
		return 0
	}
	_, _, _ = pRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	_, _, _ = pGlobalUnlock.Call(h)
	return h
}

func readGlobalBytes(h uintptr) ([]byte, bool) {
	if h == 0 {
		return nil, false
	}
	sz, _, _ := pGlobalSize.Call(h)
	if sz == 0 || sz > 128*1024*1024 {
		return nil, false
	}
	ptr, _, _ := pGlobalLock.Call(h)
	if ptr == 0 {
		return nil, false
	}
	defer pGlobalUnlock.Call(h)
	out := make([]byte, sz)
	_, _, _ = pRtlMoveMemory.Call(uintptr(unsafe.Pointer(&out[0])), ptr, sz)
	return out, true
}

func encodeCF_DIB32(img *image.NRGBA) []byte {
	w := img.Bounds().Dx()
	h := img.Bounds().Dy()
	hdrSize := 40
	out := make([]byte, hdrSize+w*h*4)
	binary.LittleEndian.PutUint32(out[0:4], uint32(hdrSize))
	binary.LittleEndian.PutUint32(out[4:8], uint32(w))
	binary.LittleEndian.PutUint32(out[8:12], uint32(h)) // bottom-up DIB for maximum app compatibility
	binary.LittleEndian.PutUint16(out[12:14], 1)
	binary.LittleEndian.PutUint16(out[14:16], 32)
	binary.LittleEndian.PutUint32(out[16:20], 0) // BI_RGB
	binary.LittleEndian.PutUint32(out[20:24], uint32(w*h*4))

	pix := out[hdrSize:]
	for y := 0; y < h; y++ {
		srcY := h - 1 - y
		sRow := srcY * img.Stride
		dRow := y * w * 4
		for x := 0; x < w; x++ {
			so := sRow + x*4
			do := dRow + x*4
			pix[do] = img.Pix[so+2]
			pix[do+1] = img.Pix[so+1]
			pix[do+2] = img.Pix[so]
			pix[do+3] = 255
		}
	}
	return out
}

func decodeCF_DIB(data []byte) (*image.NRGBA, bool) {
	if len(data) < 40 {
		return nil, false
	}
	hdrSize := int(binary.LittleEndian.Uint32(data[0:4]))
	if hdrSize < 40 || hdrSize > len(data) {
		return nil, false
	}
	w := int(int32(binary.LittleEndian.Uint32(data[4:8])))
	rawH := int(int32(binary.LittleEndian.Uint32(data[8:12])))
	bpp := int(binary.LittleEndian.Uint16(data[14:16]))
	comp := binary.LittleEndian.Uint32(data[16:20])
	if w <= 0 || rawH == 0 || w > 16384 {
		return nil, false
	}
	topDown := false
	h := rawH
	if rawH < 0 {
		topDown = true
		h = -rawH
	}
	if h > 16384 || (bpp != 24 && bpp != 32) {
		return nil, false
	}

	pixOff := hdrSize
	if comp == 3 && hdrSize == 40 && len(data) >= hdrSize+12 {
		// BITMAPINFOHEADER + BI_BITFIELDS has 3 DWORD color masks after header.
		pixOff += 12
	}
	if pixOff >= len(data) {
		return nil, false
	}

	rowStride := ((w*bpp + 31) / 32) * 4
	if pixOff+rowStride*h > len(data) {
		return nil, false
	}

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	srcPix := data[pixOff:]
	for y := 0; y < h; y++ {
		srcY := y
		if !topDown {
			srcY = h - 1 - y
		}
		sRow := srcY * rowStride
		dRow := y * img.Stride
		if bpp == 32 {
			for x := 0; x < w; x++ {
				so := sRow + x*4
				do := dRow + x*4
				img.Pix[do] = srcPix[so+2]
				img.Pix[do+1] = srcPix[so+1]
				img.Pix[do+2] = srcPix[so]
				img.Pix[do+3] = 255
			}
		} else {
			for x := 0; x < w; x++ {
				so := sRow + x*3
				do := dRow + x*4
				img.Pix[do] = srcPix[so+2]
				img.Pix[do+1] = srcPix[so+1]
				img.Pix[do+2] = srcPix[so]
				img.Pix[do+3] = 255
			}
		}
	}
	return img, true
}

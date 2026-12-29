//go:build windows

package win

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	sOK                   = 0
	sFalse                = 1
	eNoInterface          = 0x80004002
	eNotImpl              = 0x80004001
	eInvalidArg           = 0x80070057
	dvEFormatEtc          = 0x80040064
	oleEAdviseNotSup      = 0x80040003
	dataSSameFormatEtc    = 0x00040130
	dragdropSDrop         = 0x00040100
	dragdropSCancel       = 0x00040101
	dragdropSUseDefault   = 0x00040102
	dropEffectNone        = 0
	dropEffectCopy        = 1
	tymedHGlobal          = 1
	dvaspectContent       = 1
	mkLButton             = 0x0001
	dataDirGet            = 1
)

type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	iidIUnknown       = comGUID{0x00000000, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIDataObject    = comGUID{0x0000010E, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIDropSource    = comGUID{0x00000121, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIEnumFORMATETC = comGUID{0x00000103, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
)

type formatEtc struct {
	CfFormat uint16
	_        [6]byte
	Ptd      uintptr
	DwAspect uint32
	Lindex   int32
	Tymed    uint32
	_        [4]byte
}

type stgMedium struct {
	Tymed          uint32
	_              [4]byte
	HGlobal        uintptr
	PUnkForRelease uintptr
}

type dropFilesHdr struct {
	PFiles uint32
	Pt     point
	FNC    int32
	FWide  int32
}

type dropSourceVtbl struct {
	QueryInterface    uintptr
	AddRef            uintptr
	Release           uintptr
	QueryContinueDrag uintptr
	GiveFeedback      uintptr
}

type comDropSource struct {
	vtbl   *dropSourceVtbl
	refCnt int32
}

type enumFmtVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	Next           uintptr
	Skip           uintptr
	Reset          uintptr
	Clone          uintptr
}

type comEnumFmt struct {
	vtbl   *enumFmtVtbl
	refCnt int32
	index  uint32
	fmt    formatEtc
}

type dataObjectVtbl struct {
	QueryInterface        uintptr
	AddRef                uintptr
	Release               uintptr
	GetData               uintptr
	GetDataHere           uintptr
	QueryGetData          uintptr
	GetCanonicalFormatEtc uintptr
	SetData               uintptr
	EnumFormatEtc         uintptr
	DAdvise               uintptr
	DUnadvise             uintptr
	EnumDAdvise           uintptr
}

type comDataObject struct {
	vtbl     *dataObjectVtbl
	refCnt   int32
	filePath string
	fmt      formatEtc
	pinner   *runtime.Pinner
}

var (
	dsVtbl  dropSourceVtbl
	efVtbl  enumFmtVtbl
	doVtbl  dataObjectVtbl
	vtInit  bool
)

func initCOMVtables() {
	if vtInit {
		return
	}
	vtInit = true

	dsVtbl = dropSourceVtbl{
		QueryInterface:    syscall.NewCallback(dsQueryInterface),
		AddRef:            syscall.NewCallback(dsAddRef),
		Release:           syscall.NewCallback(dsRelease),
		QueryContinueDrag: syscall.NewCallback(dsQueryContinueDrag),
		GiveFeedback:      syscall.NewCallback(dsGiveFeedback),
	}
	efVtbl = enumFmtVtbl{
		QueryInterface: syscall.NewCallback(efQueryInterface),
		AddRef:         syscall.NewCallback(efAddRef),
		Release:        syscall.NewCallback(efRelease),
		Next:           syscall.NewCallback(efNext),
		Skip:           syscall.NewCallback(efSkip),
		Reset:          syscall.NewCallback(efReset),
		Clone:          syscall.NewCallback(efClone),
	}
	doVtbl = dataObjectVtbl{
		QueryInterface:        syscall.NewCallback(doQueryInterface),
		AddRef:                syscall.NewCallback(doAddRef),
		Release:               syscall.NewCallback(doRelease),
		GetData:               syscall.NewCallback(doGetData),
		GetDataHere:           syscall.NewCallback(retENotImpl),
		QueryGetData:          syscall.NewCallback(doQueryGetData),
		GetCanonicalFormatEtc: syscall.NewCallback(doGetCanonical),
		SetData:               syscall.NewCallback(retENotImpl),
		EnumFormatEtc:         syscall.NewCallback(doEnumFormatEtc),
		DAdvise:               syscall.NewCallback(retAdviseNotSup),
		DUnadvise:             syscall.NewCallback(retAdviseNotSup),
		EnumDAdvise:           syscall.NewCallback(retAdviseNotSup),
	}
}

// asPtr converts a Win32/COM address passed as uintptr into an unsafe.Pointer.
// Only valid for non-Go-heap (pinned or native C/COM) addresses.
func asPtr(u uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}

func guidEqual(ptr uintptr, target comGUID) bool {
	if ptr == 0 {
		return false
	}
	g := *(*comGUID)(asPtr(ptr))
	return g == target
}

func retENotImpl(_, _, _, _ uintptr) uintptr { return eNotImpl }
func retAdviseNotSup(_, _, _, _ uintptr) uintptr { return oleEAdviseNotSup }

// IDropSource callbacks
func dsQueryInterface(this, riid, ppv uintptr) uintptr {
	if ppv == 0 {
		return eInvalidArg
	}
	if guidEqual(riid, iidIUnknown) || guidEqual(riid, iidIDropSource) {
		*(*uintptr)(asPtr(ppv)) = this
		dsAddRef(this)
		return sOK
	}
	*(*uintptr)(asPtr(ppv)) = 0
	return eNoInterface
}
func dsAddRef(this uintptr) uintptr {
	obj := (*comDropSource)(asPtr(this))
	return uintptr(atomic.AddInt32(&obj.refCnt, 1))
}
func dsRelease(this uintptr) uintptr {
	obj := (*comDropSource)(asPtr(this))
	return uintptr(atomic.AddInt32(&obj.refCnt, -1))
}
func dsQueryContinueDrag(_ uintptr, fEscapePressed, grfKeyState uintptr) uintptr {
	if fEscapePressed != 0 {
		return dragdropSCancel
	}
	if grfKeyState&mkLButton == 0 {
		return dragdropSDrop
	}
	return sOK
}
func dsGiveFeedback(_, _ uintptr) uintptr {
	return dragdropSUseDefault
}

// IEnumFORMATETC callbacks
func efQueryInterface(this, riid, ppv uintptr) uintptr {
	if ppv == 0 {
		return eInvalidArg
	}
	if guidEqual(riid, iidIUnknown) || guidEqual(riid, iidIEnumFORMATETC) {
		*(*uintptr)(asPtr(ppv)) = this
		efAddRef(this)
		return sOK
	}
	*(*uintptr)(asPtr(ppv)) = 0
	return eNoInterface
}
func efAddRef(this uintptr) uintptr {
	obj := (*comEnumFmt)(asPtr(this))
	return uintptr(atomic.AddInt32(&obj.refCnt, 1))
}
func efRelease(this uintptr) uintptr {
	obj := (*comEnumFmt)(asPtr(this))
	return uintptr(atomic.AddInt32(&obj.refCnt, -1))
}
func efNext(this, celt, rgelt, pceltFetched uintptr) uintptr {
	obj := (*comEnumFmt)(asPtr(this))
	if celt == 0 || rgelt == 0 {
		return eInvalidArg
	}
	var fetched uint32
	if obj.index == 0 && celt >= 1 {
		*(*formatEtc)(asPtr(rgelt)) = obj.fmt
		obj.index = 1
		fetched = 1
	}
	if pceltFetched != 0 {
		*(*uint32)(asPtr(pceltFetched)) = fetched
	}
	if fetched == uint32(celt) {
		return sOK
	}
	return sFalse
}
func efSkip(this, celt uintptr) uintptr {
	obj := (*comEnumFmt)(asPtr(this))
	obj.index += uint32(celt)
	if obj.index <= 1 {
		return sOK
	}
	obj.index = 1
	return sFalse
}
func efReset(this uintptr) uintptr {
	obj := (*comEnumFmt)(asPtr(this))
	obj.index = 0
	return sOK
}
func efClone(this, ppenum uintptr) uintptr {
	if ppenum == 0 {
		return eInvalidArg
	}
	src := (*comEnumFmt)(asPtr(this))
	clone := &comEnumFmt{vtbl: &efVtbl, refCnt: 1, index: src.index, fmt: src.fmt}
	*(*uintptr)(asPtr(ppenum)) = uintptr(unsafe.Pointer(clone))
	return sOK
}

// IDataObject callbacks
func doQueryInterface(this, riid, ppv uintptr) uintptr {
	if ppv == 0 {
		return eInvalidArg
	}
	if guidEqual(riid, iidIUnknown) || guidEqual(riid, iidIDataObject) {
		*(*uintptr)(asPtr(ppv)) = this
		doAddRef(this)
		return sOK
	}
	*(*uintptr)(asPtr(ppv)) = 0
	return eNoInterface
}
func doAddRef(this uintptr) uintptr {
	obj := (*comDataObject)(asPtr(this))
	return uintptr(atomic.AddInt32(&obj.refCnt, 1))
}
func doRelease(this uintptr) uintptr {
	obj := (*comDataObject)(asPtr(this))
	return uintptr(atomic.AddInt32(&obj.refCnt, -1))
}
func doQueryGetData(this, pfmt uintptr) uintptr {
	if pfmt == 0 {
		return eInvalidArg
	}
	f := *(*formatEtc)(asPtr(pfmt))
	if f.CfFormat == cfHDrop && (f.Tymed&tymedHGlobal) != 0 && f.DwAspect == dvaspectContent {
		return sOK
	}
	return dvEFormatEtc
}
func doGetCanonical(_, _, pfmtOut uintptr) uintptr {
	if pfmtOut != 0 {
		(*formatEtc)(asPtr(pfmtOut)).Ptd = 0
	}
	return dataSSameFormatEtc
}
func doGetData(this, pfmtIn, pmed uintptr) uintptr {
	if pfmtIn == 0 || pmed == 0 {
		return eInvalidArg
	}
	if doQueryGetData(this, pfmtIn) != sOK {
		return dvEFormatEtc
	}
	obj := (*comDataObject)(asPtr(this))
	h := buildHDropGlobal(obj.filePath)
	if h == 0 {
		return dvEFormatEtc
	}
	med := (*stgMedium)(asPtr(pmed))
	med.Tymed = tymedHGlobal
	med.HGlobal = h
	med.PUnkForRelease = 0
	return sOK
}
func doEnumFormatEtc(this, dwDirection, ppenum uintptr) uintptr {
	if ppenum == 0 {
		return eInvalidArg
	}
	if dwDirection != dataDirGet {
		*(*uintptr)(asPtr(ppenum)) = 0
		return eNotImpl
	}
	obj := (*comDataObject)(asPtr(this))
	ef := &comEnumFmt{vtbl: &efVtbl, refCnt: 1, fmt: obj.fmt}
	if obj.pinner != nil {
		obj.pinner.Pin(ef)
	}
	*(*uintptr)(asPtr(ppenum)) = uintptr(unsafe.Pointer(ef))
	return sOK
}

func buildHDropGlobal(path string) uintptr {
	u16, err := syscall.UTF16FromString(path)
	if err != nil {
		return 0
	}
	hdrSize := int(unsafe.Sizeof(dropFilesHdr{}))
	// Double null-terminated UTF-16 path list
	totalBytes := hdrSize + len(u16)*2 + 2
	buf := make([]byte, totalBytes)
	hdr := (*dropFilesHdr)(unsafe.Pointer(&buf[0]))
	hdr.PFiles = uint32(hdrSize)
	hdr.FWide = 1
	dstU16 := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[hdrSize])), len(u16)+1)
	copy(dstU16, u16)
	dstU16[len(u16)] = 0

	h, _, _ := pGlobalAlloc.Call(gmemMoveable, uintptr(totalBytes))
	if h == 0 {
		return 0
	}
	ptr, _, _ := pGlobalLock.Call(h)
	if ptr == 0 {
		_, _, _ = pGlobalFree.Call(h)
		return 0
	}
	_, _, _ = pRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&buf[0])), uintptr(totalBytes))
	_, _, _ = pGlobalUnlock.Call(h)
	return h
}

// StartImageDrag writes img to a temporary PNG and runs OLE DoDragDrop (CF_HDROP) into any external app.
func StartImageDrag(img *image.NRGBA, prefix string) bool {
	if img == nil {
		return false
	}
	tmpDir := filepath.Join(os.TempDir(), "DekShotDrag")
	_ = os.MkdirAll(tmpDir, 0o755)
	cleanupOldTempFiles(tmpDir)

	name := fmtName(prefix)
	path := filepath.Join(tmpDir, name)
	f, err := os.Create(path)
	if err != nil {
		return false
	}
	flat := flattenImageForTransfer(img)
	if err := png.Encode(f, flat); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return false
	}
	_ = f.Close()

	return StartFileDrag(path)
}

// StartFileDrag initiates a synchronous OLE DoDragDrop carrying an existing file on disk via CF_HDROP.
func StartFileDrag(filePath string) bool {
	if filePath == "" {
		return false
	}
	initCOMVtables()
	var pinner runtime.Pinner
	defer pinner.Unpin()

	fmtEtc := formatEtc{
		CfFormat: cfHDrop,
		DwAspect: dvaspectContent,
		Lindex:   -1,
		Tymed:    tymedHGlobal,
	}
	ds := &comDropSource{vtbl: &dsVtbl, refCnt: 1}
	do := &comDataObject{vtbl: &doVtbl, refCnt: 1, filePath: filePath, fmt: fmtEtc, pinner: &pinner}

	pinner.Pin(&dsVtbl)
	pinner.Pin(&efVtbl)
	pinner.Pin(&doVtbl)
	pinner.Pin(ds)
	pinner.Pin(do)

	var effect uint32
	hr, _, _ := pDoDragDrop.Call(
		uintptr(unsafe.Pointer(do)),
		uintptr(unsafe.Pointer(ds)),
		dropEffectCopy,
		uintptr(unsafe.Pointer(&effect)),
	)
	return hr == dragdropSDrop
}

func fmtName(prefix string) string {
	if prefix == "" {
		prefix = "DekShot"
	}
	return prefix + "_" + time.Now().Format("20060102_150405_000") + ".png"
}

func cleanupOldTempFiles(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-30 * time.Minute)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

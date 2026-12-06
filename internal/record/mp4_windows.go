//go:build windows

package record

import (
	"fmt"
	"syscall"
	"unsafe"
)

const (
	mfVersion                   = 0x00020070 // MF_SDK_VERSION(2) << 16 | MF_API_VERSION(0x70)
	mfStartupFull               = 0
	mfVideoInterlaceProgressive = 2
	mfFirstVideoStream          = 0xFFFFFFFC // MF_SOURCE_READER_FIRST_VIDEO_STREAM
	mfSourceReaderEndOfStream   = 0x00000002 // MF_SOURCE_READERF_ENDOFSTREAM
	mfSourceReaderError         = 0x00000001
	coinitMultithreaded         = 0x0
	rpcEChangedMode             = 0x80010106
)

type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// GUIDs verified directly against Windows SDK 10.0.26100.0 mfapi.h & mfreadwrite.h.
var (
	guidMFMediaTypeVideo     = comGUID{0x73646976, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}}
	guidMFVideoFormatH264    = comGUID{0x34363248, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}} // FCC('H264')
	guidMFVideoFormatRGB32   = comGUID{0x00000016, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}} // D3DFMT_X8R8G8B8
	guidMFMTMajorType        = comGUID{0x48eba18e, 0xf8c9, 0x4687, [8]byte{0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f}}
	guidMFMTSubtype          = comGUID{0xf7e34c9a, 0x42e8, 0x4714, [8]byte{0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5}}
	guidMFMTFrameSize        = comGUID{0x1652c33d, 0xd6b2, 0x4012, [8]byte{0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d}}
	guidMFMTFrameRate        = comGUID{0xc459a2e8, 0x3d2c, 0x4e44, [8]byte{0xb1, 0x32, 0xfe, 0xe5, 0x15, 0x6c, 0x7b, 0xb0}}
	guidMFMTPixelAspectRatio = comGUID{0xc6376a1e, 0x8d0a, 0x4027, [8]byte{0xbe, 0x45, 0x6d, 0x9a, 0x0a, 0xd3, 0x9b, 0xb6}}
	guidMFMTInterlaceMode    = comGUID{0xe2724bb8, 0xe676, 0x4806, [8]byte{0xb4, 0xb2, 0xa8, 0xd6, 0xef, 0xb4, 0x4c, 0xcd}}
	guidMFMTAvgBitrate       = comGUID{0x20332624, 0xfb0d, 0x4d9e, [8]byte{0xbd, 0x0d, 0xcb, 0xf6, 0x78, 0x6c, 0x10, 0x2e}}
	guidMFMTDefaultStride    = comGUID{0x644b4e48, 0x1e02, 0x4516, [8]byte{0xb0, 0xeb, 0xc0, 0x1c, 0xa9, 0xd4, 0x9a, 0xc6}}
	guidMFMediaTypeAudio     = comGUID{0x73647561, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}}
	guidMFAudioFormatAAC     = comGUID{0x00001610, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}} // WAVE_FORMAT_MPEG_HEAAC
	guidMFAudioFormatPCM     = comGUID{0x00000001, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}} // WAVE_FORMAT_PCM
	guidMFMTAudioNumChannels = comGUID{0x37e48bf5, 0x645e, 0x4c5b, [8]byte{0x89, 0xde, 0xad, 0xa9, 0xe2, 0x9b, 0x69, 0x6a}}
	guidMFMTAudioSampleRate  = comGUID{0x5faeeae7, 0x0290, 0x4c31, [8]byte{0x9e, 0x8a, 0xc5, 0x34, 0xf6, 0x8d, 0x9d, 0xba}}
	guidMFMTAudioAvgBytesSec = comGUID{0x1aab75c8, 0xcfef, 0x451c, [8]byte{0xab, 0x95, 0xac, 0x03, 0x4b, 0x8e, 0x17, 0x31}}
	guidMFMTAudioBlockAlign  = comGUID{0x322de230, 0x9eeb, 0x43bd, [8]byte{0xab, 0x7a, 0xff, 0x41, 0x22, 0x51, 0x54, 0x1d}}
	guidMFMTAudioBitsSample  = comGUID{0xf2deb57f, 0x40fa, 0x4764, [8]byte{0xaa, 0x33, 0xed, 0x4f, 0x2d, 0x1f, 0xf6, 0x69}}
	guidMFMTAACPayloadType   = comGUID{0xbfbabe79, 0x7434, 0x4d1c, [8]byte{0x94, 0xf0, 0x72, 0xa3, 0xb9, 0xe1, 0x71, 0x88}}
	guidMFMTAACProfileLevel  = comGUID{0x7632f0e6, 0x9538, 0x4d61, [8]byte{0xac, 0xda, 0xea, 0x29, 0xc8, 0xc1, 0x44, 0x56}}
	guidMFEnableHWTransforms = comGUID{0xa634a91c, 0x822b, 0x41b9, [8]byte{0xa4, 0x94, 0x4d, 0xe4, 0x64, 0x36, 0x12, 0xb0}}
	guidMFSREnableVideoProc  = comGUID{0xfb394f3d, 0xccf1, 0x42ee, [8]byte{0xbb, 0xb3, 0xf9, 0xb8, 0x45, 0xd5, 0x68, 0x1d}}
)

var (
	ole32Mod       = syscall.NewLazyDLL("ole32.dll")
	mfplatMod      = syscall.NewLazyDLL("mfplat.dll")
	mfreadwriteMod = syscall.NewLazyDLL("mfreadwrite.dll")

	pCoInitializeEx             = ole32Mod.NewProc("CoInitializeEx")
	pCoUninitialize             = ole32Mod.NewProc("CoUninitialize")
	pMFStartup                  = mfplatMod.NewProc("MFStartup")
	pMFShutdown                 = mfplatMod.NewProc("MFShutdown")
	pMFCreateAttributes         = mfplatMod.NewProc("MFCreateAttributes")
	pMFCreateMediaType          = mfplatMod.NewProc("MFCreateMediaType")
	pMFCreateMemoryBuffer       = mfplatMod.NewProc("MFCreateMemoryBuffer")
	pMFCreateSample             = mfplatMod.NewProc("MFCreateSample")
	pMFCreateSinkWriterFromURL  = mfreadwriteMod.NewProc("MFCreateSinkWriterFromURL")
	pMFCreateSourceReaderFromURL = mfreadwriteMod.NewProc("MFCreateSourceReaderFromURL")
)

func packTwoU32(hi, lo uint32) uint64 {
	return (uint64(hi) << 32) | uint64(lo)
}

func unpackTwoU32(v uint64) (hi, lo uint32) {
	return uint32(v >> 32), uint32(v & 0xFFFFFFFF)
}

// asCOMPtr converts a native Windows/COM pointer held in uintptr into unsafe.Pointer cleanly for vtable dispatch.
func asCOMPtr(u uintptr) unsafe.Pointer {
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

func attrGetUINT32(attr uintptr, key *comGUID) (uint32, error) {
	var val uint32
	hr, _, _ := syscall.SyscallN(comSlot(attr, 7), attr, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&val)))
	if int32(hr) < 0 {
		return 0, fmt.Errorf("IMFAttributes::GetUINT32 failed: 0x%08x", uint32(hr))
	}
	return val, nil
}

func attrGetUINT64(attr uintptr, key *comGUID) (uint64, error) {
	var val uint64
	hr, _, _ := syscall.SyscallN(comSlot(attr, 8), attr, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&val)))
	if int32(hr) < 0 {
		return 0, fmt.Errorf("IMFAttributes::GetUINT64 failed: 0x%08x", uint32(hr))
	}
	return val, nil
}

func attrSetUINT32(attr uintptr, key *comGUID, val uint32) error {
	hr, _, _ := syscall.SyscallN(comSlot(attr, 21), attr, uintptr(unsafe.Pointer(key)), uintptr(val))
	if int32(hr) < 0 {
		return fmt.Errorf("IMFAttributes::SetUINT32 failed: 0x%08x", uint32(hr))
	}
	return nil
}

func attrSetUINT64(attr uintptr, key *comGUID, val uint64) error {
	hr, _, _ := syscall.SyscallN(comSlot(attr, 22), attr, uintptr(unsafe.Pointer(key)), uintptr(val))
	if int32(hr) < 0 {
		return fmt.Errorf("IMFAttributes::SetUINT64 failed: 0x%08x", uint32(hr))
	}
	return nil
}

func attrSetGUID(attr uintptr, key, val *comGUID) error {
	hr, _, _ := syscall.SyscallN(comSlot(attr, 24), attr, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(val)))
	if int32(hr) < 0 {
		return fmt.Errorf("IMFAttributes::SetGUID failed: 0x%08x", uint32(hr))
	}
	return nil
}

func initCOMAndMF() (needCoUninit bool, err error) {
	hrCom, _, _ := pCoInitializeEx.Call(0, coinitMultithreaded)
	if uint32(hrCom) == 0 || uint32(hrCom) == 1 {
		needCoUninit = true
	} else if uint32(hrCom) != rpcEChangedMode {
		return false, fmt.Errorf("CoInitializeEx failed: 0x%08x", uint32(hrCom))
	}
	hrMF, _, _ := pMFStartup.Call(mfVersion, mfStartupFull)
	if int32(hrMF) < 0 {
		if needCoUninit {
			_, _, _ = pCoUninitialize.Call()
		}
		return false, fmt.Errorf("MFStartup failed: 0x%08x", uint32(hrMF))
	}
	return needCoUninit, nil
}

func shutdownCOMAndMF(needCoUninit bool) {
	_, _, _ = pMFShutdown.Call()
	if needCoUninit {
		_, _, _ = pCoUninitialize.Call()
	}
}

// AlignEven rounds width/height down to an even number (>= 16) required by H.264 encoders.
func AlignEven(v int) int {
	if v < 16 {
		return 16
	}
	return v &^ 1
}

// MP4Writer writes top-down 32-bit BGRA frames and optional 48kHz stereo 16-bit PCM audio into an H.264 + AAC MP4 container.
// Callers should confine a single MP4Writer instance to one OS thread (via runtime.LockOSThread) or serialize all calls on it.
type MP4Writer struct {
	width         int
	height        int
	fps           int
	hasAudio      bool
	sinkWriter    uintptr
	streamIdx     uint32
	audioStreamIx uint32
	needCoUninit  bool
	closed        bool
}

// NewMP4Writer initializes a Media Foundation H.264 MP4 writer at outPath (video only).
func NewMP4Writer(outPath string, width, height, fps, bitrate int) (*MP4Writer, error) {
	return NewMP4WriterWithAudio(outPath, width, height, fps, bitrate, false)
}

// NewMP4WriterWithAudio initializes a Media Foundation H.264 MP4 writer with an optional 48kHz stereo AAC audio track.
func NewMP4WriterWithAudio(outPath string, width, height, fps, bitrate int, withAudio bool) (*MP4Writer, error) {
	w := AlignEven(width)
	h := AlignEven(height)
	if fps <= 0 {
		fps = 30
	}
	if bitrate <= 0 {
		bitrate = w * h * fps / 8
		if bitrate < 2_000_000 {
			bitrate = 2_000_000
		}
		if bitrate > 8_000_000 {
			bitrate = 8_000_000
		}
	}

	needCo, err := initCOMAndMF()
	if err != nil {
		return nil, err
	}

	var attrs uintptr
	hr, _, _ := pMFCreateAttributes.Call(uintptr(unsafe.Pointer(&attrs)), 1)
	if int32(hr) >= 0 && attrs != 0 {
		_ = attrSetUINT32(attrs, &guidMFEnableHWTransforms, 1)
		defer comRelease(attrs)
	}

	u16Path, err := syscall.UTF16PtrFromString(outPath)
	if err != nil {
		shutdownCOMAndMF(needCo)
		return nil, err
	}

	var writer uintptr
	hr, _, _ = pMFCreateSinkWriterFromURL.Call(
		uintptr(unsafe.Pointer(u16Path)),
		0,
		attrs,
		uintptr(unsafe.Pointer(&writer)),
	)
	if int32(hr) < 0 || writer == 0 {
		shutdownCOMAndMF(needCo)
		return nil, fmt.Errorf("MFCreateSinkWriterFromURL(%s) failed: 0x%08x", outPath, uint32(hr))
	}

	mw := &MP4Writer{
		width:        w,
		height:       h,
		fps:          fps,
		hasAudio:     withAudio,
		sinkWriter:   writer,
		needCoUninit: needCo,
	}

	if err := mw.configureStreams(bitrate); err != nil {
		comRelease(writer)
		shutdownCOMAndMF(needCo)
		return nil, err
	}
	if withAudio {
		if err := mw.configureAudioStream(); err != nil {
			comRelease(writer)
			shutdownCOMAndMF(needCo)
			return nil, err
		}
	}

	hr, _, _ = syscall.SyscallN(comSlot(writer, 5), writer) // BeginWriting
	if int32(hr) < 0 {
		comRelease(writer)
		shutdownCOMAndMF(needCo)
		return nil, fmt.Errorf("IMFSinkWriter::BeginWriting failed: 0x%08x", uint32(hr))
	}

	return mw, nil
}

func (m *MP4Writer) configureStreams(bitrate int) error {
	var outType uintptr
	hr, _, _ := pMFCreateMediaType.Call(uintptr(unsafe.Pointer(&outType)))
	if int32(hr) < 0 || outType == 0 {
		return fmt.Errorf("MFCreateMediaType(out) failed: 0x%08x", uint32(hr))
	}
	defer comRelease(outType)

	frameSize := packTwoU32(uint32(m.width), uint32(m.height))
	frameRate := packTwoU32(uint32(m.fps), 1)
	par := packTwoU32(1, 1)

	for _, step := range []error{
		attrSetGUID(outType, &guidMFMTMajorType, &guidMFMediaTypeVideo),
		attrSetGUID(outType, &guidMFMTSubtype, &guidMFVideoFormatH264),
		attrSetUINT32(outType, &guidMFMTAvgBitrate, uint32(bitrate)),
		attrSetUINT32(outType, &guidMFMTInterlaceMode, mfVideoInterlaceProgressive),
		attrSetUINT64(outType, &guidMFMTFrameSize, frameSize),
		attrSetUINT64(outType, &guidMFMTFrameRate, frameRate),
		attrSetUINT64(outType, &guidMFMTPixelAspectRatio, par),
	} {
		if step != nil {
			return step
		}
	}

	hr, _, _ = syscall.SyscallN(comSlot(m.sinkWriter, 3), m.sinkWriter, outType, uintptr(unsafe.Pointer(&m.streamIdx))) // AddStream
	if int32(hr) < 0 {
		return fmt.Errorf("IMFSinkWriter::AddStream failed: 0x%08x", uint32(hr))
	}

	var inType uintptr
	hr, _, _ = pMFCreateMediaType.Call(uintptr(unsafe.Pointer(&inType)))
	if int32(hr) < 0 || inType == 0 {
		return fmt.Errorf("MFCreateMediaType(in) failed: 0x%08x", uint32(hr))
	}
	defer comRelease(inType)

	stride := uint32(m.width * 4) // Positive stride: top-down DIB bytes match display order cleanly.
	for _, step := range []error{
		attrSetGUID(inType, &guidMFMTMajorType, &guidMFMediaTypeVideo),
		attrSetGUID(inType, &guidMFMTSubtype, &guidMFVideoFormatRGB32),
		attrSetUINT32(inType, &guidMFMTInterlaceMode, mfVideoInterlaceProgressive),
		attrSetUINT64(inType, &guidMFMTFrameSize, frameSize),
		attrSetUINT64(inType, &guidMFMTFrameRate, frameRate),
		attrSetUINT64(inType, &guidMFMTPixelAspectRatio, par),
		attrSetUINT32(inType, &guidMFMTDefaultStride, stride),
	} {
		if step != nil {
			return step
		}
	}

	hr, _, _ = syscall.SyscallN(comSlot(m.sinkWriter, 4), m.sinkWriter, uintptr(m.streamIdx), inType, 0) // SetInputMediaType
	if int32(hr) < 0 {
		return fmt.Errorf("IMFSinkWriter::SetInputMediaType failed: 0x%08x", uint32(hr))
	}
	return nil
}

func (m *MP4Writer) configureAudioStream() error {
	var outType uintptr
	hr, _, _ := pMFCreateMediaType.Call(uintptr(unsafe.Pointer(&outType)))
	if int32(hr) < 0 || outType == 0 {
		return fmt.Errorf("MFCreateMediaType(audio out) failed: 0x%08x", uint32(hr))
	}
	defer comRelease(outType)

	for _, step := range []error{
		attrSetGUID(outType, &guidMFMTMajorType, &guidMFMediaTypeAudio),
		attrSetGUID(outType, &guidMFMTSubtype, &guidMFAudioFormatAAC),
		attrSetUINT32(outType, &guidMFMTAudioBitsSample, audioBitsPerSample),
		attrSetUINT32(outType, &guidMFMTAudioSampleRate, audioSampleRate),
		attrSetUINT32(outType, &guidMFMTAudioNumChannels, audioChannels),
		attrSetUINT32(outType, &guidMFMTAudioAvgBytesSec, 24000), // 192 kbps AAC
		attrSetUINT32(outType, &guidMFMTAACPayloadType, 0),
		attrSetUINT32(outType, &guidMFMTAACProfileLevel, 0x29),
	} {
		if step != nil {
			return step
		}
	}

	hr, _, _ = syscall.SyscallN(comSlot(m.sinkWriter, 3), m.sinkWriter, outType, uintptr(unsafe.Pointer(&m.audioStreamIx))) // AddStream
	if int32(hr) < 0 {
		return fmt.Errorf("IMFSinkWriter::AddStream(AAC) failed: 0x%08x", uint32(hr))
	}

	var inType uintptr
	hr, _, _ = pMFCreateMediaType.Call(uintptr(unsafe.Pointer(&inType)))
	if int32(hr) < 0 || inType == 0 {
		return fmt.Errorf("MFCreateMediaType(audio in) failed: 0x%08x", uint32(hr))
	}
	defer comRelease(inType)

	for _, step := range []error{
		attrSetGUID(inType, &guidMFMTMajorType, &guidMFMediaTypeAudio),
		attrSetGUID(inType, &guidMFMTSubtype, &guidMFAudioFormatPCM),
		attrSetUINT32(inType, &guidMFMTAudioBitsSample, audioBitsPerSample),
		attrSetUINT32(inType, &guidMFMTAudioSampleRate, audioSampleRate),
		attrSetUINT32(inType, &guidMFMTAudioNumChannels, audioChannels),
		attrSetUINT32(inType, &guidMFMTAudioBlockAlign, audioBlockAlign),
		attrSetUINT32(inType, &guidMFMTAudioAvgBytesSec, audioSampleRate*audioBlockAlign),
	} {
		if step != nil {
			return step
		}
	}

	hr, _, _ = syscall.SyscallN(comSlot(m.sinkWriter, 4), m.sinkWriter, uintptr(m.audioStreamIx), inType, 0) // SetInputMediaType
	if int32(hr) < 0 {
		return fmt.Errorf("IMFSinkWriter::SetInputMediaType(PCM) failed: 0x%08x", uint32(hr))
	}
	return nil
}

// WriteBGRA writes a single top-down BGRA frame of size width*height*4 bytes with explicit timestamp and duration in 100ns units.
func (m *MP4Writer) WriteBGRA(bgra []byte, timestamp100ns, duration100ns int64) error {
	expected := m.width * m.height * 4
	if len(bgra) < expected {
		return fmt.Errorf("short BGRA buffer: got %d, want %d", len(bgra), expected)
	}
	return m.writeSampleBytes(m.streamIdx, bgra[:expected], timestamp100ns, duration100ns)
}

// WritePCM writes 48kHz stereo 16-bit PCM bytes into the AAC audio stream.
func (m *MP4Writer) WritePCM(pcm []byte, timestamp100ns, duration100ns int64) error {
	if !m.hasAudio || len(pcm) == 0 {
		return nil
	}
	return m.writeSampleBytes(m.audioStreamIx, pcm, timestamp100ns, duration100ns)
}

func (m *MP4Writer) writeSampleBytes(stream uint32, raw []byte, timestamp100ns, duration100ns int64) error {
	if m.closed {
		return fmt.Errorf("writer closed")
	}
	expected := len(raw)

	var buf uintptr
	hr, _, _ := pMFCreateMemoryBuffer.Call(uintptr(expected), uintptr(unsafe.Pointer(&buf)))
	if int32(hr) < 0 || buf == 0 {
		return fmt.Errorf("MFCreateMemoryBuffer failed: 0x%08x", uint32(hr))
	}
	defer comRelease(buf)

	var dstPtr unsafe.Pointer
	hr, _, _ = syscall.SyscallN(comSlot(buf, 3), buf, uintptr(unsafe.Pointer(&dstPtr)), 0, 0) // Lock
	if int32(hr) < 0 || dstPtr == nil {
		return fmt.Errorf("IMFMediaBuffer::Lock failed: 0x%08x", uint32(hr))
	}
	dst := unsafe.Slice((*byte)(dstPtr), expected)
	copy(dst, raw)
	_, _, _ = syscall.SyscallN(comSlot(buf, 4), buf) // Unlock
	_, _, _ = syscall.SyscallN(comSlot(buf, 6), buf, uintptr(expected)) // SetCurrentLength

	var sample uintptr
	hr, _, _ = pMFCreateSample.Call(uintptr(unsafe.Pointer(&sample)))
	if int32(hr) < 0 || sample == 0 {
		return fmt.Errorf("MFCreateSample failed: 0x%08x", uint32(hr))
	}
	defer comRelease(sample)

	hr, _, _ = syscall.SyscallN(comSlot(sample, 42), sample, buf) // AddBuffer
	if int32(hr) < 0 {
		return fmt.Errorf("IMFSample::AddBuffer failed: 0x%08x", uint32(hr))
	}
	hr, _, _ = syscall.SyscallN(comSlot(sample, 36), sample, uintptr(timestamp100ns)) // SetSampleTime
	if int32(hr) < 0 {
		return fmt.Errorf("IMFSample::SetSampleTime failed: 0x%08x", uint32(hr))
	}
	hr, _, _ = syscall.SyscallN(comSlot(sample, 38), sample, uintptr(duration100ns)) // SetSampleDuration
	if int32(hr) < 0 {
		return fmt.Errorf("IMFSample::SetSampleDuration failed: 0x%08x", uint32(hr))
	}

	hr, _, _ = syscall.SyscallN(comSlot(m.sinkWriter, 6), m.sinkWriter, uintptr(stream), sample) // WriteSample
	if int32(hr) < 0 {
		return fmt.Errorf("IMFSinkWriter::WriteSample failed: 0x%08x", uint32(hr))
	}
	return nil
}

// Finalize flushes pending H.264 frames and seals the MP4 container cleanly.
func (m *MP4Writer) Finalize() error {
	if m.closed {
		return nil
	}
	m.closed = true
	var finErr error
	if m.sinkWriter != 0 {
		hr, _, _ := syscall.SyscallN(comSlot(m.sinkWriter, 11), m.sinkWriter) // Finalize
		if int32(hr) < 0 {
			finErr = fmt.Errorf("IMFSinkWriter::Finalize failed: 0x%08x", uint32(hr))
		}
		comRelease(m.sinkWriter)
		m.sinkWriter = 0
	}
	shutdownCOMAndMF(m.needCoUninit)
	return finErr
}

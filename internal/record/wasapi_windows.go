//go:build windows

package record

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	clsctxAll                      = 0x17
	eDataFlowRender                = 0
	eDataFlowCapture               = 1
	eRoleConsole                   = 0
	audclntShareModeShared         = 0
	audclntStreamFlagsLoopback     = 0x00020000
	audclntStreamFlagsSrcDefault   = 0x08000000
	audclntStreamFlagsAutoConvert  = 0x80000000
	audclntBufferFlagsSilent       = 0x2
	waveFormatPCM                  = 1
	audioSampleRate                = 48000
	audioChannels                  = 2
	audioBitsPerSample             = 16
	audioBlockAlign                = audioChannels * (audioBitsPerSample / 8)
)

var (
	clsidMMDeviceEnumerator = comGUID{0xBCDE0395, 0xE52F, 0x467C, [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = comGUID{0xA95664D2, 0x9614, 0x4F35, [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioClient         = comGUID{0x1CB9AD4C, 0xDBFA, 0x4C32, [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}}
	iidIAudioCaptureClient  = comGUID{0xC8ADBD64, 0xE71E, 0x48A0, [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}}

	pCoCreateInstance = ole32Mod.NewProc("CoCreateInstance")
)

type waveFormatEx struct {
	WFormatTag      uint16
	NChannels       uint16
	NSamplesPerSec  uint32
	NAvgBytesPerSec uint32
	NBlockAlign     uint16
	WBitsPerSample  uint16
	CbSize          uint16
}

// WASAPICapture captures 48kHz stereo 16-bit PCM frames from either the default output (loopback) or input (microphone) device.
type WASAPICapture struct {
	loopback bool
	stopCh   chan struct{}
	doneCh   chan struct{}

	mu      sync.Mutex
	samples []int16 // interleaved stereo int16 samples at 48kHz
	muted   bool
	paused  bool
}

// StartWASAPICapture opens the requested default endpoint in a background locked COM thread and begins capturing 48kHz stereo PCM.
func StartWASAPICapture(loopback bool) (*WASAPICapture, error) {
	cap := &WASAPICapture{
		loopback: loopback,
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	initErr := make(chan error, 1)
	go cap.run(initErr)
	if err := <-initErr; err != nil {
		return nil, err
	}
	return cap, nil
}

// SetMuted controls whether incoming audio frames are kept or silenced.
func (c *WASAPICapture) SetMuted(m bool) {
	c.mu.Lock()
	c.muted = m
	if m {
		c.samples = c.samples[:0]
	}
	c.mu.Unlock()
}

// SetPaused discards buffered and incoming frames while paused.
func (c *WASAPICapture) SetPaused(p bool) {
	c.mu.Lock()
	c.paused = p
	if p {
		c.samples = c.samples[:0]
	}
	c.mu.Unlock()
}

// DrainFrames pops up to maxFrames stereo sample pairs (2 * int16 per frame) queued so far.
func (c *WASAPICapture) DrainFrames(maxFrames int) []int16 {
	if maxFrames <= 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	availFrames := len(c.samples) / audioChannels
	if availFrames == 0 {
		return nil
	}
	take := availFrames
	if take > maxFrames {
		take = maxFrames
	}
	n := take * audioChannels
	out := make([]int16, n)
	copy(out, c.samples[:n])
	remain := copy(c.samples, c.samples[n:])
	c.samples = c.samples[:remain]
	return out
}

// Stop halts WASAPI capture and waits for clean COM teardown.
func (c *WASAPICapture) Stop() {
	select {
	case <-c.stopCh:
	default:
		close(c.stopCh)
	}
	<-c.doneCh
}

func (c *WASAPICapture) run(initErr chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(c.doneCh)

	hrCom, _, _ := pCoInitializeEx.Call(0, coinitMultithreaded)
	needUninit := uint32(hrCom) == 0 || uint32(hrCom) == 1
	if uint32(hrCom) != 0 && uint32(hrCom) != 1 && uint32(hrCom) != rpcEChangedMode {
		initErr <- fmt.Errorf("CoInitializeEx failed: 0x%08x", uint32(hrCom))
		return
	}
	if needUninit {
		defer pCoUninitialize.Call()
	}

	var enumPtr uintptr
	hr, _, _ := pCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
		0,
		clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
		uintptr(unsafe.Pointer(&enumPtr)),
	)
	if int32(hr) < 0 || enumPtr == 0 {
		initErr <- fmt.Errorf("CoCreateInstance(MMDeviceEnumerator) failed: 0x%08x", uint32(hr))
		return
	}
	defer comRelease(enumPtr)

	dataFlow := uintptr(eDataFlowCapture)
	flags := uint32(audclntStreamFlagsAutoConvert | audclntStreamFlagsSrcDefault)
	if c.loopback {
		dataFlow = uintptr(eDataFlowRender)
		flags |= audclntStreamFlagsLoopback
	}

	var devPtr uintptr
	hr, _, _ = syscall.SyscallN(comSlot(enumPtr, 4), enumPtr, dataFlow, eRoleConsole, uintptr(unsafe.Pointer(&devPtr))) // GetDefaultAudioEndpoint
	if int32(hr) < 0 || devPtr == 0 {
		initErr <- fmt.Errorf("GetDefaultAudioEndpoint failed: 0x%08x", uint32(hr))
		return
	}
	defer comRelease(devPtr)

	var clientPtr uintptr
	hr, _, _ = syscall.SyscallN(comSlot(devPtr, 3), devPtr, uintptr(unsafe.Pointer(&iidIAudioClient)), clsctxAll, 0, uintptr(unsafe.Pointer(&clientPtr))) // Activate
	if int32(hr) < 0 || clientPtr == 0 {
		initErr <- fmt.Errorf("IMMDevice::Activate(IAudioClient) failed: 0x%08x", uint32(hr))
		return
	}
	defer comRelease(clientPtr)

	wfx := waveFormatEx{
		WFormatTag:      waveFormatPCM,
		NChannels:       audioChannels,
		NSamplesPerSec:  audioSampleRate,
		NAvgBytesPerSec: audioSampleRate * audioBlockAlign,
		NBlockAlign:     audioBlockAlign,
		WBitsPerSample:  audioBitsPerSample,
		CbSize:          0,
	}

	// 200ms buffer duration in 100ns units; AUTOCONVERTPCM converts device rate/channels -> 48kHz stereo 16-bit PCM automatically.
	const bufDur100ns uintptr = 2_000_000
	hr, _, _ = syscall.SyscallN(
		comSlot(clientPtr, 3), // IAudioClient::Initialize
		clientPtr,
		audclntShareModeShared,
		uintptr(flags),
		bufDur100ns,
		0,
		uintptr(unsafe.Pointer(&wfx)),
		0,
	)
	if int32(hr) < 0 {
		initErr <- fmt.Errorf("IAudioClient::Initialize failed: 0x%08x", uint32(hr))
		return
	}

	var capPtr uintptr
	hr, _, _ = syscall.SyscallN(comSlot(clientPtr, 14), clientPtr, uintptr(unsafe.Pointer(&iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&capPtr))) // GetService
	if int32(hr) < 0 || capPtr == 0 {
		initErr <- fmt.Errorf("IAudioClient::GetService(IAudioCaptureClient) failed: 0x%08x", uint32(hr))
		return
	}
	defer comRelease(capPtr)

	hr, _, _ = syscall.SyscallN(comSlot(clientPtr, 10), clientPtr) // Start
	if int32(hr) < 0 {
		initErr <- fmt.Errorf("IAudioClient::Start failed: 0x%08x", uint32(hr))
		return
	}
	defer syscall.SyscallN(comSlot(clientPtr, 11), clientPtr) // Stop

	initErr <- nil

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-c.stopCh:
			return
		case <-ticker.C:
			c.readAvailablePackets(capPtr)
		}
	}
}

func (c *WASAPICapture) readAvailablePackets(capPtr uintptr) {
	for {
		var pktFrames uint32
		hr, _, _ := syscall.SyscallN(comSlot(capPtr, 5), capPtr, uintptr(unsafe.Pointer(&pktFrames))) // GetNextPacketSize
		if int32(hr) < 0 || pktFrames == 0 {
			return
		}

		var dataPtr unsafe.Pointer
		var framesRead, dwFlags uint32
		hr, _, _ = syscall.SyscallN(
			comSlot(capPtr, 3), // GetBuffer
			capPtr,
			uintptr(unsafe.Pointer(&dataPtr)),
			uintptr(unsafe.Pointer(&framesRead)),
			uintptr(unsafe.Pointer(&dwFlags)),
			0,
			0,
		)
		if int32(hr) < 0 {
			return
		}

		if framesRead > 0 {
			c.mu.Lock()
			drop := c.muted || c.paused
			if !drop {
				sampleCount := int(framesRead) * audioChannels
				// Cap buffered backlog at 1.5s to prevent unbounded lag if system stalls.
				maxCap := audioSampleRate * audioChannels * 3 / 2
				if len(c.samples)+sampleCount > maxCap {
					trim := len(c.samples) + sampleCount - maxCap
					trim &^= 1
					if trim > 0 && trim < len(c.samples) {
						remain := copy(c.samples, c.samples[trim:])
						c.samples = c.samples[:remain]
					}
				}
				if dwFlags&audclntBufferFlagsSilent != 0 || dataPtr == nil {
					start := len(c.samples)
					c.samples = append(c.samples, make([]int16, sampleCount)...)
					_ = start
				} else {
					raw := unsafe.Slice((*byte)(dataPtr), sampleCount*2)
					for i := 0; i < sampleCount; i++ {
						c.samples = append(c.samples, int16(binary.LittleEndian.Uint16(raw[i*2:i*2+2])))
					}
				}
			}
			c.mu.Unlock()
		}

		_, _, _ = syscall.SyscallN(comSlot(capPtr, 4), capPtr, uintptr(framesRead)) // ReleaseBuffer
	}
}

// MixPCM16LE mixes two optional interleaved int16 stereo buffers of up to frameCount frames into little-endian 16-bit PCM bytes.
func MixPCM16LE(frameCount int, a, b []int16) []byte {
	if frameCount <= 0 {
		return nil
	}
	out := make([]byte, frameCount*audioBlockAlign)
	totalSamples := frameCount * audioChannels
	for i := 0; i < totalSamples; i++ {
		var sum int32
		if i < len(a) {
			sum += int32(a[i])
		}
		if i < len(b) {
			sum += int32(b[i])
		}
		if sum > 32767 {
			sum = 32767
		} else if sum < -32768 {
			sum = -32768
		}
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(int16(sum)))
	}
	return out
}

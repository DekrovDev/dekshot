//go:build windows

package win

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/DekrovDev/dekshot/internal/config"
	"github.com/DekrovDev/dekshot/internal/record"
)

const (
	timerRecUIID = 201
	recColorKey  = 0x00010001 // BGR RGB(1,0,1) — never matches Ghost palette colors
)

type recDonePayload struct {
	OutPath    string
	FirstFrame *image.NRGBA
	Duration   time.Duration
	Canceled   bool
	Err        error
}

type cursorInfoStruct struct {
	CbSize      uint32
	Flags       uint32
	HCursor     uintptr
	PtScreenPos point
}

type iconInfoCursor struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

// RecorderSession owns the live GDI -> H.264 screen recording loop, optional window tracking, boundary frame, and Ghost control bar.
type RecorderSession struct {
	app         *App
	recRect     rect
	vsRect      rect
	targetHWND  uintptr
	width       int
	height      int
	fps         int
	bitrate     int
	showCursor  bool
	outPath     string
	barHWND       uintptr
	borderHWND    uintptr
	winEventHook  uintptr
	borderX       int32
	borderY       int32
	borderW       int
	borderH       int
	borderVisible bool
	scale       float64
	barW        int
	barH        int
	barX        int
	barY        int
	barDrag     bool
	barHovered  bool
	dragStart   point
	winStart    point
	hoverBtn    string
	btnRects    []hitRegion
	pillHitRect image.Rectangle
	borderDIB   dibCache
	barDIB      dibCache

	trackX      atomic.Int32
	trackY      atomic.Int32
	uiTickCount int
	paused      atomic.Bool
	sysMuted    atomic.Bool
	micMuted    atomic.Bool
	sysAvail    atomic.Bool
	micAvail    atomic.Bool
	stopping    atomic.Bool
	canceled    atomic.Bool
	finalizing  atomic.Bool
	elapsedNs   atomic.Int64
	stopCh      chan struct{}
	resultReady chan recDonePayload

	capMu  sync.Mutex
	sysCap *record.WASAPICapture
	micCap *record.WASAPICapture

	classInit bool
	hInst     uintptr
}

var activeRecorder *RecorderSession

func newRecorderSession(app *App, absRect rect, targetHWND uintptr) (*RecorderSession, error) {
	rawW := int(absRect.Right - absRect.Left)
	rawH := int(absRect.Bottom - absRect.Top)
	w := record.AlignEven(rawW)
	h := record.AlignEven(rawH)
	if w < 16 || h < 16 {
		return nil, fmt.Errorf("recording region too small (%dx%d)", rawW, rawH)
	}
	normRect := rect{
		Left:   absRect.Left,
		Top:    absRect.Top,
		Right:  absRect.Left + int32(w),
		Bottom: absRect.Top + int32(h),
	}

	dir := app.cfg.RecordSaveDir
	if dir == "" {
		dir = app.cfg.SaveDir
	}
	if dir == "" {
		dir = "DekShot"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	outPath := filepath.Join(dir, fmt.Sprintf("DekShot_%s.mp4", time.Now().Format("2006-01-02_15-04-05")))

	work, scale := MonitorWorkAreaFromPoint(point{X: normRect.Left + int32(w/2), Y: normRect.Top + int32(h/2)})
	hInst, _, _ := pGetModuleHandleW.Call(0)

	fps := app.cfg.RecordFPS
	if fps < 10 || fps > 60 {
		fps = 30
	}

	r := &RecorderSession{
		app:         app,
		recRect:     normRect,
		vsRect:      VirtualScreenRect(),
		targetHWND:  targetHWND,
		width:       w,
		height:      h,
		fps:         fps,
		bitrate:     app.cfg.RecordBitrateKbps * 1000,
		showCursor:  app.cfg.RecordShowCursor,
		outPath:     outPath,
		borderX:       normRect.Left - 2,
		borderY:       normRect.Top - 2,
		borderW:       w + 4,
		borderH:       h + 4,
		borderVisible: true,
		scale:         scale,
		stopCh:        make(chan struct{}),
		resultReady:   make(chan recDonePayload, 1),
		hInst:         hInst,
	}
	r.trackX.Store(normRect.Left)
	r.trackY.Store(normRect.Top)

	r.ensureClasses()
	r.sysMuted.Store(!app.cfg.RecordSystemAudio)
	r.micMuted.Store(!app.cfg.RecordMicAudio)
	r.sysAvail.Store(true)
	r.micAvail.Store(true)
	r.createBorderWindow()
	r.createControlBar(work)
	r.renderBar()
	if r.barHWND != 0 {
		_, _, _ = pSetWindowPos.Call(r.barHWND, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoAct|swpShowWin)
		applyExcludeFromCapture(r.barHWND)
	}
	r.installFollowHook()
	timerMs := uintptr(200)
	if targetHWND != 0 {
		timerMs = 50 // Fallback safety tick; live movement/resizing is pushed via SetWinEventHook.
	}
	_, _, _ = pSetTimer.Call(r.barHWND, timerRecUIID, timerMs, 0)

	activeRecorder = r
	go r.captureLoop()
	return r, nil
}

var recClassInit bool

func (r *RecorderSession) ensureClasses() {
	if recClassInit {
		return
	}
	recClassInit = true
	hArrow, _, _ := pLoadCursorW.Call(0, idcArrow)

	wcBorder := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(recBorderWndProc),
		HInstance:     r.hInst,
		HCursor:       hArrow,
		LpszClassName: utf16Ptr("DekShotRecBorderClass"),
	}
	_, _, _ = pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wcBorder)))

	wcBar := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(recBarWndProc),
		HInstance:     r.hInst,
		HCursor:       hArrow,
		LpszClassName: utf16Ptr("DekShotRecBarClass"),
	}
	_, _, _ = pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wcBar)))
}

func applyExcludeFromCapture(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	ret, _, _ := pSetWindowDisplayAffinity.Call(hwnd, wdaExcludeFromCapture)
	return ret != 0
}

func applyBorderRegion(hwnd uintptr, bw, bh int) {
	if hwnd == 0 || bw < 6 || bh < 6 {
		return
	}
	outer, _, _ := pCreateRectRgn.Call(0, 0, uintptr(bw), uintptr(bh))
	inner, _, _ := pCreateRectRgn.Call(2, 2, uintptr(bw-2), uintptr(bh-2))
	rgn, _, _ := pCreateRectRgn.Call(0, 0, 0, 0)
	if outer != 0 && inner != 0 && rgn != 0 {
		_, _, _ = pCombineRgn.Call(rgn, outer, inner, rgnXor)
		// SetWindowRgn takes ownership of rgn on success.
		ret, _, _ := pSetWindowRgn.Call(hwnd, rgn, 1)
		if ret == 0 {
			_, _, _ = pDeleteObject.Call(rgn)
		}
	} else if rgn != 0 {
		_, _, _ = pDeleteObject.Call(rgn)
	}
	if outer != 0 {
		_, _, _ = pDeleteObject.Call(outer)
	}
	if inner != 0 {
		_, _, _ = pDeleteObject.Call(inner)
	}
}

func (r *RecorderSession) createBorderWindow() {
	bw := r.width + 4
	bh := r.height + 4
	hwnd, _, _ := pCreateWindowExW.Call(
		wsExTopmost|wsExToolWin|wsExLayered|wsExTransparent|wsExNoActivate,
		uintptr(unsafe.Pointer(utf16Ptr("DekShotRecBorderClass"))),
		uintptr(unsafe.Pointer(utf16Ptr("DekShot Recording Region"))),
		wsPopup,
		uintptr(r.recRect.Left-2), uintptr(r.recRect.Top-2), uintptr(bw), uintptr(bh),
		0, 0, r.hInst, 0,
	)
	if hwnd == 0 {
		return
	}
	r.borderHWND = hwnd
	r.borderW = bw
	r.borderH = bh
	r.borderVisible = true

	// Use SetLayeredWindowAttributes + SetWindowRgn instead of UpdateLayeredWindow so WDA_EXCLUDEFROMCAPTURE succeeds on Windows 10/11.
	_, _, _ = pSetLayeredWindowAttr.Call(hwnd, 0, 215, lwaAlpha)
	applyBorderRegion(hwnd, bw, bh)
	_, _, _ = pSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoAct|swpShowWin)
	_, _, _ = pUpdateWindow.Call(hwnd)
	applyExcludeFromCapture(hwnd)
}

func (r *RecorderSession) createControlBar(work rect) {
	sc := r.scale
	timerW := int(math.Round(66 * sc))
	btnW := int(math.Round(24 * sc))
	btnH := int(math.Round(22 * sc))
	gap := int(math.Round(4 * sc))
	padX := int(math.Round(8 * sc))
	padY := int(math.Round(6 * sc))
	tipReserve := int(math.Round(18 * sc))

	ids := []string{"sys", "mic", "pause", "stop", "cancel"}
	pillW := padX*2 + timerW + gap + btnW*len(ids) + gap*(len(ids)-1)
	pillH := padY*2 + btnH
	r.barW = pillW + 6
	r.barH = pillH + 6 + tipReserve
	r.pillHitRect = image.Rect(3, 3, 3+pillW, 3+pillH)

	bx := r.pillHitRect.Min.X + padX + timerW + gap
	by := r.pillHitRect.Min.Y + padY
	r.btnRects = make([]hitRegion, 0, len(ids))
	for _, id := range ids {
		r.btnRects = append(r.btnRects, hitRegion{
			ID:   id,
			Rect: image.Rect(bx, by, bx+btnW, by+btnH),
		})
		bx += btnW + gap
	}

	cx := int(r.recRect.Left) + (r.width-r.barW)/2
	cy := int(r.recRect.Bottom) + int(math.Round(8*sc))
	if cy+pillH+6 > int(work.Bottom)-6 {
		cy = int(r.recRect.Top) - pillH - 6 - int(math.Round(8*sc))
	}
	if cy < int(work.Top)+6 {
		// Full-screen recording fallback: pin cleanly to top-center work area (WDA_EXCLUDEFROMCAPTURE hides it from MP4).
		cy = int(work.Top) + int(math.Round(12*sc))
	}
	cx = clampIntWin(cx, int(work.Left)+8, int(work.Right)-r.barW-8)
	r.barX = cx
	r.barY = cy

	hwnd, _, _ := pCreateWindowExW.Call(
		wsExTopmost|wsExToolWin|wsExLayered|wsExNoActivate,
		uintptr(unsafe.Pointer(utf16Ptr("DekShotRecBarClass"))),
		uintptr(unsafe.Pointer(utf16Ptr("DekShot Recording Controls"))),
		wsPopup,
		uintptr(cx), uintptr(cy), uintptr(r.barW), uintptr(r.barH),
		0, 0, r.hInst, 0,
	)
	if hwnd != 0 {
		r.barHWND = hwnd
		_, _, _ = pSetLayeredWindowAttr.Call(hwnd, recColorKey, 245, lwaColorkey|lwaAlpha)
	}
}

func (r *RecorderSession) renderBar() {
	if r.barHWND == 0 {
		return
	}
	sc := r.scale
	img := image.NewNRGBA(image.Rect(0, 0, r.barW, r.barH))
	drawGhostCapsule(img, r.pillHitRect, false, 0.96)

	dotX := float64(r.pillHitRect.Min.X) + 14*sc
	dotY := float64(r.pillHitRect.Min.Y+r.pillHitRect.Max.Y) * 0.5
	dotCol := color.NRGBA{R: 239, G: 68, B: 68, A: 255}
	if r.paused.Load() {
		dotCol = color.NRGBA{R: 250, G: 204, B: 21, A: 255}
	} else if r.finalizing.Load() {
		dotCol = color.NRGBA{R: 161, G: 161, B: 170, A: 255}
	}
	drawAADot(img, dotX, dotY, 4.0*sc, dotCol)

	label := formatRecDuration(time.Duration(r.elapsedNs.Load()))
	if r.finalizing.Load() {
		label = "Saving"
	}
	firstBtnX := r.barW
	if len(r.btnRects) > 0 {
		firstBtnX = r.btnRects[0].Rect.Min.X - 4
	}
	txtR := image.Rect(int(math.Round(dotX+8*sc)), r.pillHitRect.Min.Y, firstBtnX, r.pillHitRect.Max.Y)
	DrawTextNRGBA(img, label, txtR, int(math.Round(12*sc)), true, color.NRGBA{R: 244, G: 244, B: 245, A: 255}, false)

	sysOff := r.sysMuted.Load() || !r.sysAvail.Load()
	micOff := r.micMuted.Load() || !r.micAvail.Load()

	for _, b := range r.btnRects {
		hov := r.hoverBtn == b.ID
		drawGhostCapsule(img, b.Rect, hov, 1.0)
		col := color.NRGBA{R: 235, G: 238, B: 245, A: 240}
		muted := false
		if b.ID == "sys" && sysOff {
			muted = true
			col = color.NRGBA{R: 156, G: 163, B: 175, A: 200}
		} else if b.ID == "mic" && micOff {
			muted = true
			col = color.NRGBA{R: 156, G: 163, B: 175, A: 200}
		}
		if hov {
			col = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
		}
		if b.ID == "cancel" && hov {
			col = color.NRGBA{R: 252, G: 165, B: 165, A: 255}
		}
		drawRecBarIcon(img, b.ID, r.paused.Load(), muted, b.Rect, sc, col)
	}

	if tip := r.hoverTooltip(); tip != "" {
		tipW := clampIntWin(int(math.Round(float64(len(tip)*6+14)*sc)), int(math.Round(46*sc)), r.barW-6)
		tipH := int(math.Round(16 * sc))
		tx := (r.barW - tipW) / 2
		ty := r.pillHitRect.Max.Y + int(math.Round(2*sc))
		tipR := image.Rect(tx, ty, tx+tipW, ty+tipH)
		drawGhostCapsule(img, tipR, false, 0.96)
		DrawTextNRGBA(img, tip, tipR, maxIntWin(9, int(math.Round(10*sc))), false, color.NRGBA{R: 245, G: 247, B: 252, A: 245}, true)
	}

	if r.barDIB.uploadColorKeyed(img, 0x17, 0x17, 0x1b, 0x01, 0x00, 0x01, 24) != 0 {
		_, _, _ = pInvalidateRect.Call(r.barHWND, 0, 0)
		_, _, _ = pUpdateWindow.Call(r.barHWND)
	}
}

func (r *RecorderSession) hoverTooltip() string {
	switch r.hoverBtn {
	case "sys":
		if !r.sysAvail.Load() {
			return "No Audio"
		}
		if r.sysMuted.Load() {
			return "Audio Off"
		}
		return "Audio On"
	case "mic":
		if !r.micAvail.Load() {
			return "No Mic"
		}
		if r.micMuted.Load() {
			return "Mic Off"
		}
		return "Mic On"
	case "pause":
		if r.paused.Load() {
			return "Resume"
		}
		return "Pause"
	case "stop":
		return "Stop"
	case "cancel":
		return "Cancel"
	}
	return ""
}

func drawRecBarIcon(dst *image.NRGBA, id string, paused bool, muted bool, r image.Rectangle, scale float64, c color.NRGBA) {
	cx := float64(r.Min.X+r.Max.X) * 0.5
	cy := float64(r.Min.Y+r.Max.Y) * 0.5
	u := math.Min(float64(r.Dx()), float64(r.Dy())) * 0.23
	lw := math.Max(0.85, 0.9*scale)

	switch id {
	case "sys":
		// Crisp speaker cone + sound waves (or mute slash)
		drawAALine(dst, cx-u*0.85, cy-u*0.35, cx-u*0.42, cy-u*0.35, lw, c)
		drawAALine(dst, cx-u*0.85, cy+u*0.35, cx-u*0.42, cy+u*0.35, lw, c)
		drawAALine(dst, cx-u*0.85, cy-u*0.35, cx-u*0.85, cy+u*0.35, lw, c)
		drawAALine(dst, cx-u*0.42, cy-u*0.35, cx+u*0.12, cy-u*0.82, lw, c)
		drawAALine(dst, cx-u*0.42, cy+u*0.35, cx+u*0.12, cy+u*0.82, lw, c)
		drawAALine(dst, cx+u*0.12, cy-u*0.82, cx+u*0.12, cy+u*0.82, lw, c)
		if !muted {
			drawAALine(dst, cx+u*0.48, cy-u*0.38, cx+u*0.58, cy, lw*0.95, c)
			drawAALine(dst, cx+u*0.58, cy, cx+u*0.48, cy+u*0.38, lw*0.95, c)
			drawAALine(dst, cx+u*0.78, cy-u*0.66, cx+u*0.95, cy, lw*0.95, c)
			drawAALine(dst, cx+u*0.95, cy, cx+u*0.78, cy+u*0.66, lw*0.95, c)
		} else {
			slash := color.NRGBA{R: 248, G: 113, B: 113, A: 245}
			drawAALine(dst, cx-u*0.85, cy+u*0.85, cx+u*0.85, cy-u*0.85, lw*1.15, slash)
		}
	case "mic":
		// Crisp capsule microphone + base stem (or mute slash)
		drawRoundedPanel(dst, image.Rect(int(math.Round(cx-u*0.38)), int(math.Round(cy-u*0.92)), int(math.Round(cx+u*0.38)), int(math.Round(cy+u*0.18))), u*0.36, color.NRGBA{}, c)
		drawAALine(dst, cx-u*0.65, cy-u*0.08, cx-u*0.55, cy+u*0.42, lw*0.95, c)
		drawAALine(dst, cx-u*0.55, cy+u*0.42, cx+u*0.55, cy+u*0.42, lw*0.95, c)
		drawAALine(dst, cx+u*0.65, cy-u*0.08, cx+u*0.55, cy+u*0.42, lw*0.95, c)
		drawAALine(dst, cx, cy+u*0.42, cx, cy+u*0.88, lw, c)
		drawAALine(dst, cx-u*0.42, cy+u*0.88, cx+u*0.42, cy+u*0.88, lw, c)
		if muted {
			slash := color.NRGBA{R: 248, G: 113, B: 113, A: 245}
			drawAALine(dst, cx-u*0.85, cy+u*0.85, cx+u*0.85, cy-u*0.85, lw*1.15, slash)
		}
	case "pause":
		if paused {
			// Triangle Play icon
			drawAALine(dst, cx-u*0.45, cy-u*0.75, cx-u*0.45, cy+u*0.75, lw, c)
			drawAALine(dst, cx-u*0.45, cy-u*0.75, cx+u*0.75, cy, lw, c)
			drawAALine(dst, cx-u*0.45, cy+u*0.75, cx+u*0.75, cy, lw, c)
		} else {
			drawAALine(dst, cx-u*0.42, cy-u*0.65, cx-u*0.42, cy+u*0.65, lw*1.1, c)
			drawAALine(dst, cx+u*0.42, cy-u*0.65, cx+u*0.42, cy+u*0.65, lw*1.1, c)
		}
	case "stop":
		// Crisp rounded Stop square
		s := u * 0.65
		drawRoundedPanel(dst, image.Rect(int(math.Round(cx-s)), int(math.Round(cy-s)), int(math.Round(cx+s)), int(math.Round(cy+s))), 2*scale, color.NRGBA{R: 248, G: 113, B: 113, A: c.A}, color.NRGBA{})
	case "cancel":
		arm := u * 0.72
		drawAALine(dst, cx-arm, cy-arm, cx+arm, cy+arm, lw, c)
		drawAALine(dst, cx+arm, cy-arm, cx-arm, cy+arm, lw, c)
	}
}

func formatRecDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d", secs/60, secs%60)
}

func (r *RecorderSession) togglePause() {
	if r.finalizing.Load() {
		return
	}
	next := !r.paused.Load()
	r.paused.Store(next)
	r.capMu.Lock()
	if r.sysCap != nil {
		r.sysCap.SetPaused(next)
	}
	if r.micCap != nil {
		r.micCap.SetPaused(next)
	}
	r.capMu.Unlock()
	r.renderBar()
}

func (r *RecorderSession) toggleSysAudio() {
	if r.finalizing.Load() || !r.sysAvail.Load() {
		return
	}
	nextMuted := !r.sysMuted.Load()
	r.sysMuted.Store(nextMuted)
	r.capMu.Lock()
	if r.sysCap != nil {
		r.sysCap.SetMuted(nextMuted)
	}
	r.capMu.Unlock()
	r.app.cfg.RecordSystemAudio = !nextMuted
	_ = config.Save(r.app.cfgPath, r.app.cfg)
	r.renderBar()
}

func (r *RecorderSession) toggleMicAudio() {
	if r.finalizing.Load() || !r.micAvail.Load() {
		return
	}
	nextMuted := !r.micMuted.Load()
	r.micMuted.Store(nextMuted)
	r.capMu.Lock()
	if r.micCap != nil {
		r.micCap.SetMuted(nextMuted)
	}
	r.capMu.Unlock()
	r.app.cfg.RecordMicAudio = !nextMuted
	_ = config.Save(r.app.cfgPath, r.app.cfg)
	r.renderBar()
}

func (r *RecorderSession) requestStop(cancel bool) {
	if r.stopping.Swap(true) {
		return
	}
	if cancel {
		r.canceled.Store(true)
	}
	r.finalizing.Store(true)
	r.renderBar()
	close(r.stopCh)
}

func (r *RecorderSession) destroyWindows() {
	if r.winEventHook != 0 {
		_, _, _ = pUnhookWinEvent.Call(r.winEventHook)
		r.winEventHook = 0
	}
	if r.barHWND != 0 {
		_, _, _ = pKillTimer.Call(r.barHWND, timerRecUIID)
		_, _, _ = pDestroyWindow.Call(r.barHWND)
		r.barHWND = 0
	}
	if r.borderHWND != 0 {
		_, _, _ = pDestroyWindow.Call(r.borderHWND)
		r.borderHWND = 0
	}
	r.barDIB.free()
	r.borderDIB.free()
	if activeRecorder == r {
		activeRecorder = nil
	}
}

func (r *RecorderSession) captureLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	payload := recDonePayload{OutPath: r.outPath}
	defer func() {
		r.resultReady <- payload
		_, _, _ = pPostMessageW.Call(r.app.hostHWND, wmRecordDone, 0, 0)
	}()

	sysCap, sysErr := record.StartWASAPICapture(true)
	if sysErr != nil {
		r.sysAvail.Store(false)
		sysCap = nil
	} else {
		sysCap.SetMuted(r.sysMuted.Load())
	}
	micCap, micErr := record.StartWASAPICapture(false)
	if micErr != nil {
		r.micAvail.Store(false)
		micCap = nil
	} else {
		micCap.SetMuted(r.micMuted.Load())
	}
	r.capMu.Lock()
	r.sysCap = sysCap
	r.micCap = micCap
	r.capMu.Unlock()

	withAudio := sysCap != nil || micCap != nil
	mw, err := record.NewMP4WriterWithAudio(r.outPath, r.width, r.height, r.fps, r.bitrate, withAudio)
	if err != nil {
		if sysCap != nil {
			sysCap.Stop()
		}
		if micCap != nil {
			micCap.Stop()
		}
		payload.Err = err
		return
	}
	finalized := false
	defer func() {
		r.capMu.Lock()
		r.sysCap = nil
		r.micCap = nil
		r.capMu.Unlock()
		if sysCap != nil {
			sysCap.Stop()
		}
		if micCap != nil {
			micCap.Stop()
		}
		if !finalized {
			_ = mw.Finalize()
		}
		if payload.Canceled || payload.Err != nil {
			_ = os.Remove(r.outPath)
		}
	}()

	screenDC, _, _ := pGetDC.Call(0)
	if screenDC == 0 {
		payload.Err = fmt.Errorf("GetDC(0) failed")
		return
	}
	defer pReleaseDC.Call(0, screenDC)

	memDC, _, _ := pCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		payload.Err = fmt.Errorf("CreateCompatibleDC failed")
		return
	}
	defer pDeleteDC.Call(memDC)

	bmi := bitmapInfo{
		BmiHeader: bitmapInfoHeader{
			BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			BiWidth:       int32(r.width),
			BiHeight:      -int32(r.height),
			BiPlanes:      1,
			BiBitCount:    32,
			BiCompression: 0,
		},
	}
	var bitsPtr unsafe.Pointer
	hbmp, _, _ := pCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&bitsPtr)), 0, 0)
	if hbmp == 0 || bitsPtr == nil {
		payload.Err = fmt.Errorf("CreateDIBSection failed")
		return
	}
	defer pDeleteObject.Call(hbmp)

	oldBmp, _, _ := pSelectObject.Call(memDC, hbmp)
	defer pSelectObject.Call(memDC, oldBmp)

	bufSize := r.width * r.height * 4
	srcBytes := unsafe.Slice((*byte)(bitsPtr), bufSize)
	frameDur100ns := int64(10_000_000 / r.fps)
	ticker := time.NewTicker(time.Second / time.Duration(r.fps))
	defer ticker.Stop()

	var activeDur time.Duration
	lastTick := time.Now()
	framesWritten := 0
	var audioFramesWritten int64

	var wgcCap *record.WindowCapturer
	var pwCap *printWinCapturer
	if r.targetHWND != 0 {
		if wc, werr := record.StartWindowCapture(r.targetHWND, r.showCursor); werr == nil {
			wgcCap = wc
			defer wgcCap.Stop()
		} else {
			pwCap = &printWinCapturer{}
			defer pwCap.free()
		}
	}

	flushAudio := func(forceTail bool) error {
		if !withAudio {
			return nil
		}
		targetAudioFrames := int64(activeDur.Seconds() * 48000)
		need := int(targetAudioFrames - audioFramesWritten)
		minChunk := 480 // >=10ms chunks keep AAC framing efficient
		if forceTail {
			minChunk = 1
		}
		if need < minChunk {
			return nil
		}
		var sysPCM, micPCM []int16
		if sysCap != nil && !r.sysMuted.Load() {
			sysPCM = sysCap.DrainFrames(need)
		}
		if micCap != nil && !r.micMuted.Load() {
			micPCM = micCap.DrainFrames(need)
		}
		pcm := record.MixPCM16LE(need, sysPCM, micPCM)
		pts100ns := audioFramesWritten * 10_000_000 / 48000
		dur100ns := int64(need) * 10_000_000 / 48000
		audioFramesWritten += int64(need)
		return mw.WritePCM(pcm, pts100ns, dur100ns)
	}

	captureOne := func(tickNow time.Time) error {
		dt := tickNow.Sub(lastTick)
		lastTick = tickNow
		if r.paused.Load() {
			return nil
		}
		activeDur += dt
		r.elapsedNs.Store(int64(activeDur))

		if r.targetHWND != 0 {
			isWin, _, _ := pIsWindow.Call(r.targetHWND)
			iconic := uintptr(0)
			if isWin != 0 {
				iconic, _, _ = pIsIconic.Call(r.targetHWND)
			}
			if isWin != 0 && iconic == 0 {
				if wgcCap != nil {
					gotNew, werr := wgcCap.ReadFrameBGRA(srcBytes, r.width, r.height, !wgcCap.HasFrame())
					if werr != nil {
						wgcCap.Stop()
						wgcCap = nil
						if pwCap == nil {
							pwCap = &printWinCapturer{}
						}
					} else if gotNew && r.showCursor && !wgcCap.CursorInStream() {
						if wr, ok := getWindowExtendedBounds(r.targetHWND); ok {
							drawCursorFitOnBGRA(memDC, srcBytes, r.width, r.height, wr)
						}
					}
				}
				if wgcCap == nil && pwCap != nil {
					if pwCap.captureWindow(screenDC, r.targetHWND, srcBytes, r.width, r.height) && r.showCursor {
						if wr, ok := getWindowExtendedBounds(r.targetHWND); ok {
							drawCursorFitOnBGRA(memDC, srcBytes, r.width, r.height, wr)
						}
					}
				}
			}
		} else {
			curX := r.trackX.Load()
			curY := r.trackY.Load()
			ok, _, _ := pBitBlt.Call(
				memDC, 0, 0, uintptr(r.width), uintptr(r.height),
				screenDC, uintptr(curX), uintptr(curY),
				srcCopy,
			)
			if ok != 0 && r.showCursor {
				drawCursorOnDC(memDC, rect{Left: curX, Top: curY, Right: curX + int32(r.width), Bottom: curY + int32(r.height)})
			}
		}
		if payload.FirstFrame == nil {
			img := image.NewNRGBA(image.Rect(0, 0, r.width, r.height))
			for i := 0; i < bufSize; i += 4 {
				img.Pix[i] = srcBytes[i+2]
				img.Pix[i+1] = srcBytes[i+1]
				img.Pix[i+2] = srcBytes[i]
				img.Pix[i+3] = 255
			}
			payload.FirstFrame = img
		}
		pts100ns := int64(activeDur / 100)
		if err := mw.WriteBGRA(srcBytes, pts100ns, frameDur100ns); err != nil {
			return err
		}
		if err := flushAudio(false); err != nil {
			return err
		}
		framesWritten++
		return nil
	}

	// Capture frame 0 immediately so even very quick 0.3s recordings have a frame.
	if err := captureOne(lastTick); err != nil {
		payload.Err = err
		return
	}

	for {
		select {
		case <-r.stopCh:
			payload.Canceled = r.canceled.Load()
			payload.Duration = activeDur
			if !payload.Canceled {
				_ = flushAudio(true)
			}
			if framesWritten == 0 && !payload.Canceled {
				payload.Err = fmt.Errorf("no video frames captured")
			}
			finalized = true
			if err := mw.Finalize(); err != nil && payload.Err == nil && !payload.Canceled {
				payload.Err = err
			}
			return
		case now := <-ticker.C:
			if err := captureOne(now); err != nil {
				payload.Err = err
				return
			}
		}
	}
}

func drawCursorOnDC(memDC uintptr, recRect rect) {
	ci := cursorInfoStruct{CbSize: uint32(unsafe.Sizeof(cursorInfoStruct{}))}
	ok, _, _ := pGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci)))
	if ok == 0 || ci.Flags&cursorShowing == 0 || ci.HCursor == 0 {
		return
	}
	if !ptInRect(recRect, ci.PtScreenPos.X, ci.PtScreenPos.Y) {
		return
	}
	var xHot, yHot int32
	var ii iconInfoCursor
	gotII, _, _ := pGetIconInfo.Call(ci.HCursor, uintptr(unsafe.Pointer(&ii)))
	if gotII != 0 {
		xHot = int32(ii.XHotspot)
		yHot = int32(ii.YHotspot)
		if ii.HbmMask != 0 {
			_, _, _ = pDeleteObject.Call(ii.HbmMask)
		}
		if ii.HbmColor != 0 {
			_, _, _ = pDeleteObject.Call(ii.HbmColor)
		}
	}
	dx := ci.PtScreenPos.X - recRect.Left - xHot
	dy := ci.PtScreenPos.Y - recRect.Top - yHot
	_, _, _ = pDrawIconEx.Call(memDC, uintptr(dx), uintptr(dy), ci.HCursor, 0, 0, 0, 0, diNormal)
}

func clampFollowOrigin(winRect, vsRect rect, recW, recH int) (int32, int32) {
	maxX := vsRect.Right - int32(recW)
	maxY := vsRect.Bottom - int32(recH)
	if maxX < vsRect.Left {
		maxX = vsRect.Left
	}
	if maxY < vsRect.Top {
		maxY = vsRect.Top
	}
	return clampI32(winRect.Left, vsRect.Left, maxX), clampI32(winRect.Top, vsRect.Top, maxY)
}

type printWinCapturer struct {
	memDC uintptr
	hbmp  uintptr
	old   uintptr
	bits  unsafe.Pointer
	w     int
	h     int
}

func (p *printWinCapturer) ensure(screenDC uintptr, w, h int) bool {
	if p.memDC != 0 && p.w == w && p.h == h {
		return true
	}
	p.free()
	memDC, _, _ := pCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return false
	}
	bmi := bitmapInfo{
		BmiHeader: bitmapInfoHeader{
			BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			BiWidth:       int32(w),
			BiHeight:      -int32(h),
			BiPlanes:      1,
			BiBitCount:    32,
			BiCompression: 0,
		},
	}
	var bits unsafe.Pointer
	hbmp, _, _ := pCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbmp == 0 || bits == nil {
		_, _, _ = pDeleteDC.Call(memDC)
		return false
	}
	old, _, _ := pSelectObject.Call(memDC, hbmp)
	p.memDC = memDC
	p.hbmp = hbmp
	p.old = old
	p.bits = bits
	p.w = w
	p.h = h
	return true
}

func (p *printWinCapturer) captureWindow(screenDC, hwnd uintptr, dst []byte, dstW, dstH int) bool {
	var raw rect
	okRect, _, _ := pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&raw)))
	if okRect == 0 {
		return false
	}
	rawW := int(raw.Right - raw.Left)
	rawH := int(raw.Bottom - raw.Top)
	if rawW < 16 || rawH < 16 {
		return false
	}
	if !p.ensure(screenDC, rawW, rawH) {
		return false
	}
	okPW, _, _ := pPrintWindow.Call(hwnd, p.memDC, pwRenderFullContent)
	if okPW == 0 {
		okPW, _, _ = pPrintWindow.Call(hwnd, p.memDC, 0)
	}
	if okPW == 0 {
		return false
	}
	ext, okExt := getWindowExtendedBounds(hwnd)
	cropX, cropY, cropW, cropH := 0, 0, rawW, rawH
	if okExt {
		lx := int(ext.Left - raw.Left)
		ty := int(ext.Top - raw.Top)
		ew := int(ext.Right - ext.Left)
		eh := int(ext.Bottom - ext.Top)
		if lx >= 0 && ty >= 0 && lx+ew <= rawW && ty+eh <= rawH && ew >= 16 && eh >= 16 {
			cropX, cropY, cropW, cropH = lx, ty, ew, eh
		}
	}
	rawStride := rawW * 4
	rawSlice := unsafe.Slice((*byte)(p.bits), rawH*rawStride)
	croppedStart := cropY*rawStride + cropX*4
	record.WriteBGRADarkFit(dst, dstW, dstH, rawSlice[croppedStart:], cropW, cropH, rawStride)
	return true
}

func (p *printWinCapturer) free() {
	if p.memDC != 0 {
		if p.old != 0 {
			_, _, _ = pSelectObject.Call(p.memDC, p.old)
		}
		if p.hbmp != 0 {
			_, _, _ = pDeleteObject.Call(p.hbmp)
		}
		_, _, _ = pDeleteDC.Call(p.memDC)
	}
	p.memDC = 0
	p.hbmp = 0
	p.old = 0
	p.bits = nil
	p.w = 0
	p.h = 0
}

func drawCursorFitOnBGRA(memDC uintptr, dst []byte, dstW, dstH int, wr rect) {
	winW := int(wr.Right - wr.Left)
	winH := int(wr.Bottom - wr.Top)
	if winW <= 0 || winH <= 0 {
		return
	}
	dw := winW - dstW
	if dw < 0 {
		dw = -dw
	}
	dh := winH - dstH
	if dh < 0 {
		dh = -dh
	}
	if dw <= 2 && dh <= 2 {
		drawCursorOnDC(memDC, wr)
		return
	}
	// If resized, cursor drawing on GDI memDC isn't matched 1:1 to DWM surface; skip double-offset distortion.
	_ = dst
}

var recWinEventCB = syscall.NewCallback(recWinEventCallback)

func recWinEventCallback(hHook, event, hwnd, idObject, idChild, idEventThread, dwmsEventTime uintptr) uintptr {
	if rec := activeRecorder; rec != nil && hwnd == rec.targetHWND && int32(idObject) == 0 && int32(idChild) == 0 {
		rec.syncBorderPosition()
	}
	return 0
}

func (r *RecorderSession) installFollowHook() {
	if r.targetHWND == 0 || r.winEventHook != 0 {
		return
	}
	var pid uint32
	tid, _, _ := pGetWindowThreadProcessId.Call(r.targetHWND, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return
	}
	h, _, _ := pSetWinEventHook.Call(
		eventObjectLocationChange, eventObjectLocationChange,
		0, recWinEventCB, uintptr(pid), tid, winEventOutOfContext,
	)
	r.winEventHook = h
}

func (r *RecorderSession) syncBorderPosition() {
	if r.borderHWND == 0 || r.targetHWND == 0 {
		return
	}
	isWin, _, _ := pIsWindow.Call(r.targetHWND)
	iconic := uintptr(0)
	if isWin != 0 {
		iconic, _, _ = pIsIconic.Call(r.targetHWND)
	}
	if isWin == 0 || iconic != 0 {
		if r.borderVisible {
			r.borderVisible = false
			_, _, _ = pShowWindow.Call(r.borderHWND, swHide)
		}
		return
	}

	wr, ok := getWindowExtendedBounds(r.targetHWND)
	if !ok || wr.Right-wr.Left < 16 || wr.Bottom-wr.Top < 16 {
		return
	}
	nx := wr.Left - 2
	ny := wr.Top - 2
	bw := int(wr.Right-wr.Left) + 4
	bh := int(wr.Bottom-wr.Top) + 4

	if bw != r.borderW || bh != r.borderH {
		r.borderW = bw
		r.borderH = bh
		r.borderX = nx
		r.borderY = ny
		r.borderVisible = true
		applyBorderRegion(r.borderHWND, bw, bh)
		_, _, _ = pSetWindowPos.Call(r.borderHWND, hwndTopmost, uintptr(nx), uintptr(ny), uintptr(bw), uintptr(bh), swpNoAct|swpShowWin)
		_, _, _ = pInvalidateRect.Call(r.borderHWND, 0, 0)
		return
	}

	if !r.borderVisible || nx != r.borderX || ny != r.borderY {
		r.borderX = nx
		r.borderY = ny
		flags := uintptr(swpNoSize | swpNoAct)
		if !r.borderVisible {
			flags |= swpShowWin
			r.borderVisible = true
		}
		_, _, _ = pSetWindowPos.Call(r.borderHWND, hwndTopmost, uintptr(nx), uintptr(ny), 0, 0, flags)
	}
}

func recBorderWndProc(hwnd, umsg, wParam, lParam uintptr) uintptr {
	switch umsg {
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		var cr rect
		_, _, _ = pGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
		br, _, _ := pCreateSolidBrush.Call(0x004444EF) // #EF4444
		_, _, _ = pFillRect.Call(hdc, uintptr(unsafe.Pointer(&cr)), br)
		_, _, _ = pDeleteObject.Call(br)
		_, _, _ = pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
	return r
}

func recBarWndProc(hwnd, umsg, wParam, lParam uintptr) uintptr {
	rec := activeRecorder
	if rec == nil || rec.barHWND != hwnd {
		r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
		return r
	}

	switch umsg {
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if rec.barDIB.memDC != 0 {
			_, _, _ = pBitBlt.Call(hdc, 0, 0, uintptr(rec.barDIB.w), uintptr(rec.barDIB.h), rec.barDIB.memDC, 0, 0, srcCopy)
		}
		_, _, _ = pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmTimer:
		if wParam == timerRecUIID {
			rec.syncBorderPosition()
			rec.uiTickCount++
			if rec.targetHWND == 0 || rec.uiTickCount%4 == 0 {
				rec.renderBar()
			}
		}
		return 0

	case wmMouseMove:
		if rec.barDrag {
			cur := getCursorPos()
			rec.barX = int(rec.winStart.X + (cur.X - rec.dragStart.X))
			rec.barY = int(rec.winStart.Y + (cur.Y - rec.dragStart.Y))
			_, _, _ = pSetWindowPos.Call(hwnd, hwndTopmost, uintptr(rec.barX), uintptr(rec.barY), 0, 0, swpNoSize|swpNoAct)
			return 0
		}
		if !rec.barHovered {
			rec.barHovered = true
			tme := trackMouseEventStruct{
				CbSize:    uint32(unsafe.Sizeof(trackMouseEventStruct{})),
				DwFlags:   tmeLeave,
				HwndTrack: hwnd,
			}
			_, _, _ = pTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
		}
		pt := image.Pt(int(loWord(lParam)), int(hiWord(lParam)))
		hov := ""
		for _, b := range rec.btnRects {
			if pt.In(b.Rect) {
				hov = b.ID
				break
			}
		}
		if hov != rec.hoverBtn {
			rec.hoverBtn = hov
			rec.renderBar()
		}
		if hov != "" {
			_, _, _ = pSetCursor.Call(rec.app.deck.hHand)
		} else {
			_, _, _ = pSetCursor.Call(rec.app.deck.hMove)
		}
		return 0

	case wmMouseLeave:
		rec.barHovered = false
		if rec.hoverBtn != "" {
			rec.hoverBtn = ""
			rec.renderBar()
		}
		return 0

	case wmLButtonDown:
		if !rec.barHovered {
			rec.barHovered = true
			tme := trackMouseEventStruct{
				CbSize:    uint32(unsafe.Sizeof(trackMouseEventStruct{})),
				DwFlags:   tmeLeave,
				HwndTrack: hwnd,
			}
			_, _, _ = pTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
		}
		pt := image.Pt(int(loWord(lParam)), int(hiWord(lParam)))
		for _, b := range rec.btnRects {
			if pt.In(b.Rect) {
				switch b.ID {
				case "sys":
					rec.toggleSysAudio()
				case "mic":
					rec.toggleMicAudio()
				case "pause":
					rec.togglePause()
				case "stop":
					rec.requestStop(false)
				case "cancel":
					rec.requestStop(true)
				}
				return 0
			}
		}
		rec.barDrag = true
		rec.dragStart = getCursorPos()
		rec.winStart = point{X: int32(rec.barX), Y: int32(rec.barY)}
		_, _, _ = pSetCapture.Call(hwnd)
		return 0

	case wmLButtonUp:
		if rec.barDrag {
			rec.barDrag = false
			_, _, _ = pReleaseCapture.Call()
		}
		return 0
	}

	r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
	return r
}

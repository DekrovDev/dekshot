//go:build windows

package win

import (
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/DekrovDev/dekshot/internal/config"
	"github.com/DekrovDev/dekshot/internal/record"
	"github.com/DekrovDev/dekshot/internal/render"
)

const (
	timerAnimID = 101
	animFastMs  = 16 // 60 FPS during active slide/fade animations
	animIdleMs  = 50 // lightweight proximity check when cards are stationary

	ghostApproachMs = 110 * time.Millisecond
	ghostGraceMs    = 220 * time.Millisecond
	ghostRevealMs   = 210.0
	ghostHideMs     = 180.0
)

type cardRenderKey struct {
	W           int
	H           int
	RimBucket   int // quantized rim alpha (0..16) to keep fades fast and crisp
	HoverCorner string
	PreviewPtr  uintptr
	MediaBadge  string
}

type barRenderKey struct {
	W            int
	H            int
	HoverBtn     string
	ToastText    string
	Detached     bool
	Preset       render.Preset
	PreferGIF    bool
	GIFExporting bool
}

type dockRenderKey struct {
	Count        int
	Expanded     bool
	Hovered      bool
	CloseHovered bool
	W            int
	H            int
}

type gripRenderKey struct {
	W       int
	H       int
	Hovered bool
}

// ShotItem represents a single sticky screenshot or video recording card with cached GDI surfaces.
type ShotItem struct {
	ID           int
	Raw          *image.NRGBA
	RawZ         []byte // zlib-compressed straight NRGBA backing when Raw is evicted
	RawW         int
	RawH         int
	RawStride    int
	Rendered     *image.NRGBA
	RenderW      int
	RenderH      int
	ThumbBase    *image.NRGBA // capped <=720px so live resize & preview stay sub-millisecond
	Preview      *image.NRGBA
	Opts         render.Options
	CustomWidth  int
	VideoPath    string
	GIFPath      string
	PreferGIF    bool
	GIFExporting bool
	DurationText string

	HWND       uintptr
	BarHWND    uintptr
	Layout     cardLayout
	BarLayout  barLayout
	Scale      float64
	Detached   bool
	Visible    bool
	BarVisible bool

	CurX     float64
	CurY     float64
	TargetX  float64
	TargetY  float64
	CurAlpha float64
	TargetA  float64

	Hovered       bool
	BarHovered    bool
	ApproachAt    time.Time
	LastHoverAt   time.Time
	HoverAmt      float64
	RevealFrom    float64
	RevealGoal    float64
	RevealStarted time.Time
	HoverCorner   string
	HoverBtn      string
	ToastText     string
	ToastUntil    time.Time

	DragKind     string
	DragStart    point
	WinStart     point
	WidthStart   int
	AnchorRight  float64
	AnchorBottom float64

	CardDIB       dibCache
	CardKey       cardRenderKey
	LastCardState [4]int32 // x, y, alpha, dibVersion

	BarDIB       dibCache
	BarKey       barRenderKey
	LastBarState [4]int32
}

func (s *ShotItem) freeVisualCaches() {
	s.CardDIB.free()
	s.BarDIB.free()
	s.Preview = nil
	if len(s.RawZ) > 0 {
		s.ThumbBase = nil
		s.Rendered = nil
	}
}

func (s *ShotItem) freeResources() {
	s.freeVisualCaches()
	s.Raw = nil
	s.RawZ = nil
	s.ThumbBase = nil
	s.Rendered = nil
	s.Preview = nil
}

func (s *ShotItem) renderedDims() (int, int) {
	if s.RenderW > 0 && s.RenderH > 0 {
		return s.RenderW, s.RenderH
	}
	if s.Rendered != nil && s.Rendered.Bounds().Dx() > 0 && s.Rendered.Bounds().Dy() > 0 {
		return s.Rendered.Bounds().Dx(), s.Rendered.Bounds().Dy()
	}
	if s.ThumbBase != nil && s.ThumbBase.Bounds().Dx() > 0 && s.ThumbBase.Bounds().Dy() > 0 {
		return s.ThumbBase.Bounds().Dx(), s.ThumbBase.Bounds().Dy()
	}
	return 160, 100
}

// ActiveMediaPath returns the active recorded file (.gif if exported & selected, otherwise .mp4).
func (s *ShotItem) ActiveMediaPath() string {
	if s.PreferGIF && s.GIFPath != "" {
		return s.GIFPath
	}
	return s.VideoPath
}

func (s *ShotItem) mediaBadge() string {
	if s.VideoPath == "" {
		return ""
	}
	tag := "MP4"
	if s.PreferGIF && s.GIFPath != "" {
		tag = "GIF"
	}
	if s.DurationText != "" {
		return tag + " " + s.DurationText
	}
	return tag
}

// DeckManager manages all sticky screenshots, the corner dock badge, and the movable Ghost drag grip.
type DeckManager struct {
	app          *App
	nextID       int
	shots        []*ShotItem
	byHWND       map[uintptr]*ShotItem
	byBarHWND    map[uintptr]*ShotItem
	expanded     bool
	dockHWND     uintptr
	dockVisible  bool
	dockCurX     float64
	dockCurY     float64
	dockTargetX  float64
	dockTargetY  float64
	dockCurA     float64
	dockTargetA  float64
	dockW        int
	dockH        int
	dockCloseR   image.Rectangle
	dockHovered  bool
	dockCloseHov bool
	dockDIB      dibCache
	dockKey      dockRenderKey
	lastDockPos  [3]int32

	gripHWND         uintptr
	gripVisible      bool
	gripCard         *ShotItem
	gripRect         image.Rectangle
	gripEdge         string
	gripHovered      bool
	gripDragging     bool
	gripApproachEdge string
	gripApproachCard *ShotItem
	gripApproachAt   time.Time
	gripLastNear     time.Time
	gripAlpha        float64
	gripFrom         float64
	gripGoal         float64
	gripStarted      time.Time
	gripDIB          dibCache
	gripKey          gripRenderKey
	gripDragStart    point
	gripWinStart     point

	timerInterval uint32
	classInit     bool
	hInst         uintptr
	hArrow        uintptr
	hHand         uintptr
	hMove         uintptr
	hResizeNWSE   uintptr
	hResizeNESW   uintptr
}

func newDeckManager(app *App) *DeckManager {
	hInst, _, _ := pGetModuleHandleW.Call(0)
	hArrow, _, _ := pLoadCursorW.Call(0, idcArrow)
	hHand, _, _ := pLoadCursorW.Call(0, idcHand)
	hMove, _, _ := pLoadCursorW.Call(0, idcSizeAll)
	hResizeNWSE, _, _ := pLoadCursorW.Call(0, idcSizeNWSE)
	hResizeNESW, _, _ := pLoadCursorW.Call(0, idcSizeNESW)
	return &DeckManager{
		app:         app,
		nextID:      1,
		byHWND:      make(map[uintptr]*ShotItem),
		byBarHWND:   make(map[uintptr]*ShotItem),
		hInst:       hInst,
		hArrow:      hArrow,
		hHand:       hHand,
		hMove:       hMove,
		hResizeNWSE: hResizeNWSE,
		hResizeNESW: hResizeNESW,
	}
}

func (dm *DeckManager) defaultCardWidth() int {
	w := dm.app.cfg.CardWidth
	if w < 100 || w > 680 {
		return 175
	}
	return w
}

var deckClassInit bool

func (dm *DeckManager) ensureClasses() {
	if deckClassInit {
		return
	}
	deckClassInit = true
	cwc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(cardWndProc),
		HInstance:     dm.hInst,
		HCursor:       dm.hArrow,
		LpszClassName: utf16Ptr("DekShotCardClass"),
	}
	_, _, _ = pRegisterClassExW.Call(uintptr(unsafe.Pointer(&cwc)))

	bwc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(barWndProc),
		HInstance:     dm.hInst,
		HCursor:       dm.hArrow,
		LpszClassName: utf16Ptr("DekShotBarClass"),
	}
	_, _, _ = pRegisterClassExW.Call(uintptr(unsafe.Pointer(&bwc)))

	gwc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(gripWndProc),
		HInstance:     dm.hInst,
		HCursor:       dm.hMove,
		LpszClassName: utf16Ptr("DekShotGripClass"),
	}
	_, _, _ = pRegisterClassExW.Call(uintptr(unsafe.Pointer(&gwc)))

	dwc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(dockWndProc),
		HInstance:     dm.hInst,
		HCursor:       dm.hHand,
		LpszClassName: utf16Ptr("DekShotDockClass"),
	}
	_, _, _ = pRegisterClassExW.Call(uintptr(unsafe.Pointer(&dwc)))
}

func (dm *DeckManager) defaultRenderOpts() render.Options {
	cfg := dm.app.cfg
	opts := render.DefaultOptions()
	opts.Preset = render.ParsePreset(cfg.DefaultPreset)
	opts.Padding = cfg.Padding
	opts.BorderRadius = cfg.BorderRadius
	opts.BorderWidth = cfg.BorderWidth
	opts.BorderColor = render.ParseHexColor(cfg.BorderColor, opts.BorderColor)
	opts.GradientStart = render.ParseHexColor(cfg.GradientStart, opts.GradientStart)
	opts.GradientEnd = render.ParseHexColor(cfg.GradientEnd, opts.GradientEnd)
	opts.AspectRatio = cfg.AspectRatio
	return opts
}

func buildThumbBase(rendered *image.NRGBA) *image.NRGBA {
	if rendered == nil {
		return nil
	}
	if rendered.Bounds().Dx() <= 720 && rendered.Bounds().Dy() <= 720 {
		return rendered
	}
	return render.ScaleToFit(rendered, 720, 720)
}

// AddShot registers a new screenshot and triggers the single-card or corner-dock transition.
func (dm *DeckManager) AddShot(raw *image.NRGBA) {
	dm.addCardItem(raw, "", 0)
}

// AddVideoRecording pins a completed MP4 screen recording (with first-frame thumbnail) onto the DekShot deck.
func (dm *DeckManager) AddVideoRecording(videoPath string, thumb *image.NRGBA, dur time.Duration) {
	if videoPath == "" || thumb == nil {
		return
	}
	dm.addCardItem(thumb, videoPath, dur)
}

func (dm *DeckManager) ensureRaw(s *ShotItem) *image.NRGBA {
	if s.Raw != nil {
		return s.Raw
	}
	if len(s.RawZ) > 0 {
		return decompressNRGBA(s.RawZ, s.RawW, s.RawH, s.RawStride)
	}
	return nil
}

func (dm *DeckManager) ensureRendered(s *ShotItem) *image.NRGBA {
	if s.Rendered != nil {
		return s.Rendered
	}
	raw := dm.ensureRaw(s)
	if raw == nil {
		return nil
	}
	return render.Render(raw, s.Opts)
}

func (dm *DeckManager) ensureThumbBase(s *ShotItem) *image.NRGBA {
	if s.ThumbBase != nil {
		return s.ThumbBase
	}
	if s.Rendered != nil {
		s.ThumbBase = buildThumbBase(s.Rendered)
		return s.ThumbBase
	}
	rendered := dm.ensureRendered(s)
	if rendered != nil {
		s.ThumbBase = buildThumbBase(rendered)
	}
	return s.ThumbBase
}

func (dm *DeckManager) addCardItem(raw *image.NRGBA, videoPath string, dur time.Duration) {
	if raw == nil {
		return
	}
	dm.ensureClasses()

	isVideo := videoPath != ""
	if isVideo {
		// Video cards only need a <=720px thumbnail in RAM since playback/sharing uses VideoPath on disk.
		raw = buildThumbBase(raw)
	}

	work, scale := MonitorWorkAreaFromPoint(getCursorPos())
	opts := dm.defaultRenderOpts()
	rendered := render.Render(raw, opts)
	rw, rh := rendered.Bounds().Dx(), rendered.Bounds().Dy()
	thumb := buildThumbBase(rendered)
	cardW := dm.defaultCardWidth()
	layout := computeCardLayoutDims(rw, rh, cardW, scale)
	bLayout := computeActionBarLayout(scale, false, isVideo)

	rawZ, rawW, rawH, rawStride := compressNRGBA(raw)
	var keepRaw *image.NRGBA
	if len(rawZ) == 0 {
		keepRaw = raw
	}

	hwnd, _, _ := pCreateWindowExW.Call(
		wsExTopmost|wsExToolWin|wsExLayered|wsExNoActivate,
		uintptr(unsafe.Pointer(utf16Ptr("DekShotCardClass"))),
		uintptr(unsafe.Pointer(utf16Ptr("DekShot Card"))),
		wsPopup,
		0, 0, uintptr(layout.Width), uintptr(layout.Height),
		0, 0, dm.hInst, 0,
	)
	if hwnd == 0 {
		return
	}

	barHWND, _, _ := pCreateWindowExW.Call(
		wsExTopmost|wsExToolWin|wsExLayered|wsExNoActivate,
		uintptr(unsafe.Pointer(utf16Ptr("DekShotBarClass"))),
		uintptr(unsafe.Pointer(utf16Ptr("DekShot Bar"))),
		wsPopup,
		0, 0, uintptr(bLayout.Width), uintptr(bLayout.Height),
		0, 0, dm.hInst, 0,
	)

	margin := int(math.Round(16 * scale))
	barReserve := int(math.Round(34 * scale))
	startX := float64(int(work.Right) - layout.Width - margin)
	startY := float64(int(work.Bottom) - layout.Height - margin - barReserve + int(math.Round(20*scale)))

	durText := ""
	toast := ""
	var toastUntil time.Time
	if isVideo {
		durText = formatRecDuration(dur)
		toast = "Saved MP4"
		toastUntil = time.Now().Add(1500 * time.Millisecond)
	}

	item := &ShotItem{
		ID:           dm.nextID,
		Raw:          keepRaw,
		RawZ:         rawZ,
		RawW:         rawW,
		RawH:         rawH,
		RawStride:    rawStride,
		RenderW:      rw,
		RenderH:      rh,
		ThumbBase:    thumb,
		Opts:         opts,
		CustomWidth:  cardW,
		VideoPath:    videoPath,
		DurationText: durText,
		ToastText:    toast,
		ToastUntil:   toastUntil,
		HWND:         hwnd,
		BarHWND:      barHWND,
		Layout:       layout,
		BarLayout:    bLayout,
		Scale:        scale,
		CurX:         startX,
		CurY:         startY,
		TargetX:      startX,
		TargetY:      startY - float64(int(math.Round(20*scale))),
		CurAlpha:     0,
		TargetA:      255,
	}
	dm.nextID++
	dm.shots = append(dm.shots, item)
	dm.byHWND[hwnd] = item
	if barHWND != 0 {
		dm.byBarHWND[barHWND] = item
	}

	dm.expanded = false
	dm.hideGripImmediate()
	dm.relayout()
	dm.setAnimRate(animFastMs)
}

func (dm *DeckManager) stackedShots() []*ShotItem {
	var out []*ShotItem
	for _, s := range dm.shots {
		if !s.Detached {
			out = append(out, s)
		}
	}
	return out
}

func (dm *DeckManager) detachedCount() int {
	c := 0
	for _, s := range dm.shots {
		if s.Detached {
			c++
		}
	}
	return c
}

func (dm *DeckManager) ensureDockWindow() {
	if dm.dockHWND != 0 {
		return
	}
	dm.ensureClasses()
	_, scale := MonitorWorkAreaFromPoint(getCursorPos())
	_, w, h, _ := renderDockBadgeBitmap(2, false, false, false, scale)
	dm.dockW, dm.dockH = w, h
	dm.dockHWND, _, _ = pCreateWindowExW.Call(
		wsExTopmost|wsExToolWin|wsExLayered|wsExNoActivate,
		uintptr(unsafe.Pointer(utf16Ptr("DekShotDockClass"))),
		uintptr(unsafe.Pointer(utf16Ptr("DekShot Dock"))),
		wsPopup,
		0, 0, uintptr(w), uintptr(h),
		0, 0, dm.hInst, 0,
	)
}

func (dm *DeckManager) ensureGripWindow() {
	if dm.gripHWND != 0 {
		return
	}
	dm.ensureClasses()
	dm.gripHWND, _, _ = pCreateWindowExW.Call(
		wsExTopmost|wsExToolWin|wsExLayered|wsExNoActivate,
		uintptr(unsafe.Pointer(utf16Ptr("DekShotGripClass"))),
		uintptr(unsafe.Pointer(utf16Ptr("DekShot Grip"))),
		wsPopup,
		0, 0, 48, 12,
		0, 0, dm.hInst, 0,
	)
}

func (dm *DeckManager) relayout() {
	work, scale := MonitorWorkAreaFromPoint(getCursorPos())
	margin := int(math.Round(16 * scale))
	barReserve := int(math.Round(34 * scale))
	gap := int(math.Round(18 * scale))

	stacked := dm.stackedShots()
	n := len(stacked)

	for _, s := range dm.shots {
		rw, rh := s.renderedDims()
		s.Layout = computeCardLayoutDims(rw, rh, s.CustomWidth, s.Scale)
		s.BarLayout = computeActionBarLayout(s.Scale, s.Detached, s.VideoPath != "")
		if s.Detached {
			s.TargetA = 255
		}
	}

	if n == 0 {
		dm.expanded = false
		dm.dockTargetA = 0
		return
	}

	if n == 1 {
		s := stacked[0]
		dm.expanded = false
		dm.dockTargetA = 0
		s.TargetX = float64(int(work.Right) - s.Layout.Width - margin)
		s.TargetY = float64(int(work.Bottom) - s.Layout.Height - margin - barReserve)
		s.TargetA = 255
		return
	}

	dm.ensureDockWindow()
	_, bw, bh, closeR := renderDockBadgeBitmap(n, dm.expanded, dm.dockHovered, dm.dockCloseHov, scale)
	dm.dockW, dm.dockH = bw, bh
	dm.dockCloseR = closeR
	dockX := float64(int(work.Right) - bw - margin)
	dockY := float64(int(work.Bottom) - bh - margin)
	if !dm.dockVisible && dm.dockCurA == 0 {
		dm.dockCurX = dockX
		dm.dockCurY = dockY + float64(int(math.Round(12*scale)))
	}
	dm.dockTargetX = dockX
	dm.dockTargetY = dockY
	dm.dockTargetA = 255

	if !dm.expanded {
		for _, s := range stacked {
			s.TargetX = float64(int(work.Right) - s.Layout.Width - margin)
			s.TargetY = dockY - float64(s.Layout.Height/2)
			s.TargetA = 0
		}
		return
	}

	colX := int(work.Right) - margin
	curY := int(dockY) - barReserve
	workTop := int(work.Top) + margin
	maxColW := 0

	for i := n - 1; i >= 0; i-- {
		s := stacked[i]
		if curY-s.Layout.Height < workTop && maxColW > 0 {
			colX -= maxColW + gap
			curY = int(dockY) - barReserve
			maxColW = 0
		}
		tx := float64(colX - s.Layout.Width)
		ty := float64(curY - s.Layout.Height)
		if !s.Visible && s.CurAlpha == 0 {
			s.CurX = tx
			s.CurY = ty + float64(int(math.Round(10*scale)))
		}
		s.TargetX = tx
		s.TargetY = ty
		s.TargetA = 255
		curY = int(ty) - barReserve - int(math.Round(6*scale))
		if s.Layout.Width > maxColW {
			maxColW = s.Layout.Width
		}
	}
}

func (dm *DeckManager) setAnimRate(ms uint32) {
	if dm.app.hostHWND == 0 {
		return
	}
	prev := dm.timerInterval
	if ms == 0 {
		if dm.timerInterval != 0 {
			_, _, _ = pKillTimer.Call(dm.app.hostHWND, timerAnimID)
			dm.timerInterval = 0
		}
		if prev == animFastMs {
			TrimProcessMemory()
		}
		return
	}
	if dm.timerInterval != ms {
		_, _, _ = pSetTimer.Call(dm.app.hostHWND, timerAnimID, uintptr(ms), 0)
		dm.timerInterval = ms
		if prev == animFastMs && ms == animIdleMs {
			TrimProcessMemory()
		}
	}
}

func (dm *DeckManager) ensureAnimTimer() {
	dm.setAnimRate(animFastMs)
}

func (dm *DeckManager) stepAnimations() {
	const ease = 0.28
	now := time.Now()
	curPt := getCursorPos()
	anyVisibleCard := false
	animActive := false

	for _, s := range dm.shots {
		if s.ToastText != "" && now.After(s.ToastUntil) {
			s.ToastText = ""
		}

		if s.Visible && s.CurAlpha > 200 && s.DragKind == "" && !dm.gripDragging {
			overCard, overBar := dm.pointerOverCardOrBar(s, curPt)
			if overCard || overBar {
				if !s.Hovered && !s.BarHovered {
					if s.HoverAmt < 0.05 && (s.LastHoverAt.IsZero() || now.Sub(s.LastHoverAt) >= ghostGraceMs) {
						s.ApproachAt = now
					}
				}
				s.Hovered = overCard
				s.BarHovered = overBar
				s.LastHoverAt = now
			} else {
				s.Hovered = false
				s.BarHovered = false
			}
		} else if !s.Visible || s.CurAlpha <= 200 {
			s.Hovered = false
			s.BarHovered = false
		}

		wantReveal := 0.0
		if s.Hovered || s.BarHovered || (dm.gripHovered && dm.gripCard == s) {
			if s.BarHovered || s.HoverCorner != "" || now.Sub(s.ApproachAt) >= ghostApproachMs {
				wantReveal = 1.0
			} else {
				animActive = true
			}
		} else if !s.LastHoverAt.IsZero() && now.Sub(s.LastHoverAt) < ghostGraceMs {
			wantReveal = 1.0
			animActive = true
		}

		if wantReveal != s.RevealGoal {
			s.RevealFrom = s.HoverAmt
			s.RevealGoal = wantReveal
			s.RevealStarted = now
		}

		if math.Abs(s.HoverAmt-s.RevealGoal) > 0.005 {
			dur := ghostHideMs
			if s.RevealGoal > s.RevealFrom {
				dur = ghostRevealMs
			}
			elapsed := float64(now.Sub(s.RevealStarted).Milliseconds())
			t := clampFloatWin(elapsed/dur, 0, 1)
			t = t * t * (3.0 - 2.0*t)
			s.HoverAmt = s.RevealFrom + (s.RevealGoal-s.RevealFrom)*t
			if math.Abs(s.HoverAmt-s.RevealGoal) <= 0.005 {
				s.HoverAmt = s.RevealGoal
			} else {
				animActive = true
			}
		}

		if s.DragKind == "" || s.DragKind == "ole_pending" {
			dx := s.TargetX - s.CurX
			dy := s.TargetY - s.CurY
			da := s.TargetA - s.CurAlpha
			if math.Abs(dx) > 0.6 || math.Abs(dy) > 0.6 {
				s.CurX += dx * ease
				s.CurY += dy * ease
				animActive = true
			} else {
				s.CurX = s.TargetX
				s.CurY = s.TargetY
			}
			if math.Abs(da) > 1.5 {
				s.CurAlpha += da * ease
				animActive = true
			} else {
				s.CurAlpha = s.TargetA
			}
		}

		if s.ToastText != "" {
			animActive = true
		}

		dm.applyCardWindow(s)
		dm.applyBarWindow(s)
		if s.Visible {
			anyVisibleCard = true
		}
	}

	if dm.updateAdaptiveGrip(now, curPt) {
		animActive = true
	}

	if dm.dockHWND != 0 {
		dx := dm.dockTargetX - dm.dockCurX
		dy := dm.dockTargetY - dm.dockCurY
		da := dm.dockTargetA - dm.dockCurA
		if math.Abs(dx) > 0.6 || math.Abs(dy) > 0.6 {
			dm.dockCurX += dx * ease
			dm.dockCurY += dy * ease
			animActive = true
		} else {
			dm.dockCurX = dm.dockTargetX
			dm.dockCurY = dm.dockTargetY
		}
		if math.Abs(da) > 1.5 {
			dm.dockCurA += da * ease
			animActive = true
		} else {
			dm.dockCurA = dm.dockTargetA
		}
		dm.applyDockWindow()
	}

	switch {
	case animActive:
		dm.setAnimRate(animFastMs)
	case anyVisibleCard:
		dm.setAnimRate(animIdleMs)
	default:
		dm.setAnimRate(0)
	}
}

func (dm *DeckManager) pointerOverCardOrBar(s *ShotItem, pt point) (overCard, overBar bool) {
	packed := (uintptr(uint32(pt.Y)) << 32) | uintptr(uint32(pt.X))
	under, _, _ := pWindowFromPoint.Call(packed)
	if under != 0 {
		root, _, _ := pGetAncestor.Call(under, 2)
		if root != 0 {
			under = root
		}
	}
	if under == s.HWND {
		overCard = true
	}
	if s.BarVisible && under == s.BarHWND {
		overBar = true
	}
	return overCard, overBar
}

func (dm *DeckManager) cardImageScreenRect(s *ShotItem) image.Rectangle {
	x := int(math.Round(s.CurX))
	y := int(math.Round(s.CurY))
	return image.Rect(
		x+s.Layout.ImageArea.Min.X,
		y+s.Layout.ImageArea.Min.Y,
		x+s.Layout.ImageArea.Max.X,
		y+s.Layout.ImageArea.Max.Y,
	)
}

func (dm *DeckManager) barPillScreenRect(s *ShotItem) image.Rectangle {
	bx, by := dm.barPosition(s)
	return image.Rect(
		bx+s.BarLayout.PillRect.Min.X,
		by+s.BarLayout.PillRect.Min.Y,
		bx+s.BarLayout.PillRect.Max.X,
		by+s.BarLayout.PillRect.Max.Y,
	)
}

func (dm *DeckManager) barPosition(s *ShotItem) (int, int) {
	imgR := dm.cardImageScreenRect(s)
	bx := (imgR.Min.X+imgR.Max.X)/2 - s.BarLayout.Width/2
	by := imgR.Max.Y + int(math.Round(4*s.Scale))
	return bx, by
}

// updateAdaptiveGrip updates the movable GhostHandles capsule and returns true if an animation/approach is active.
func (dm *DeckManager) updateAdaptiveGrip(now time.Time, curPt point) bool {
	if dm.gripDragging {
		return true
	}
	if isKeyDown(0x01) {
		dm.hideGripImmediate()
		return false
	}
	for _, s := range dm.shots {
		if s.DragKind != "" {
			dm.hideGripImmediate()
			return false
		}
	}

	p := image.Pt(int(curPt.X), int(curPt.Y))
	packed := (uintptr(uint32(curPt.Y)) << 32) | uintptr(uint32(curPt.X))
	under, _, _ := pWindowFromPoint.Call(packed)
	if under != 0 {
		root, _, _ := pGetAncestor.Call(under, 2)
		if root != 0 {
			under = root
		}
	}

	var bestCard *ShotItem
	var bestCand gripCandidate
	bestCand.Dist = 1e9

	if dm.gripVisible && dm.gripCard != nil && dm.gripCard.Visible && dm.gripCard.CurAlpha > 200 {
		s := dm.gripCard
		bestCard = s
		bestCand = gripCandidate{
			Edge: dm.gripEdge,
			Rect: dm.gripRect,
			Dist: rectPointDistance(dm.gripRect, p),
		}
	} else {
		for _, s := range dm.shots {
			if !s.Visible || s.CurAlpha <= 200 {
				continue
			}
			work, _ := MonitorWorkAreaFromPoint(curPt)
			workRect := image.Rect(int(work.Left), int(work.Top), int(work.Right), int(work.Bottom))
			imgR := dm.cardImageScreenRect(s)
			barR := dm.barPillScreenRect(s)
			if s.BarVisible && p.In(barR) {
				continue
			}
			lx := p.X - int(math.Round(s.CurX))
			ly := p.Y - int(math.Round(s.CurY))
			lpt := image.Pt(lx, ly)
			if lpt.In(s.Layout.ResizeTL) || lpt.In(s.Layout.ResizeTR) || lpt.In(s.Layout.ResizeBL) || lpt.In(s.Layout.ResizeBR) {
				continue
			}

			cands := computeGripCandidates(imgR, barR, s.BarVisible && s.HoverAmt > 0.1, workRect, p, s.Scale)
			for _, c := range cands {
				if c.Dist < bestCand.Dist {
					bestCand = c
					bestCard = s
				}
			}
		}
	}

	var requested bool
	var hoverGrip bool
	approaching := false
	if bestCard != nil {
		threshold := 18.0 * bestCard.Scale
		near := bestCand.Dist <= threshold
		hoverGrip = dm.gripVisible && p.In(dm.gripRect) && (under == dm.gripHWND || under == 0)

		isCardOrGrip := under == bestCard.HWND || under == dm.gripHWND || (bestCard.BarVisible && under == bestCard.BarHWND)
		if !isCardOrGrip && p.In(dm.cardImageScreenRect(bestCard)) {
			near = false
		}

		if hoverGrip || near {
			if dm.gripApproachCard != bestCard || dm.gripApproachEdge != bestCand.Edge {
				dm.gripApproachCard = bestCard
				dm.gripApproachEdge = bestCand.Edge
				dm.gripApproachAt = now
			}
			if hoverGrip || now.Sub(dm.gripApproachAt) >= ghostApproachMs {
				requested = true
				dm.gripLastNear = now
				if !dm.gripVisible {
					dm.ensureGripWindow()
					dm.gripCard = bestCard
					dm.gripEdge = bestCand.Edge
					dm.gripRect = bestCand.Rect
					dm.gripAlpha = 0.01
					dm.gripFrom = 0.01
					dm.gripGoal = 0.87
					dm.gripStarted = now
					dm.gripVisible = true
				}
			} else {
				approaching = true
			}
		} else {
			dm.gripApproachCard = nil
			dm.gripApproachEdge = ""
		}
	} else {
		dm.gripApproachCard = nil
		dm.gripApproachEdge = ""
	}

	dm.gripHovered = hoverGrip
	if !dm.gripVisible {
		return approaching
	}

	show := requested || (!dm.gripLastNear.IsZero() && now.Sub(dm.gripLastNear) < ghostGraceMs)
	goal := 0.0
	if show {
		if hoverGrip {
			goal = 0.96
		} else {
			goal = 0.87
		}
	}
	if goal != dm.gripGoal {
		dm.gripFrom = dm.gripAlpha
		dm.gripGoal = goal
		dm.gripStarted = now
	}

	dur := ghostHideMs
	if dm.gripGoal > dm.gripFrom {
		dur = ghostRevealMs
	}
	elapsed := float64(now.Sub(dm.gripStarted).Milliseconds())
	t := clampFloatWin(elapsed/dur, 0, 1)
	t = t * t * (3.0 - 2.0*t)
	nextAlpha := dm.gripFrom + (dm.gripGoal-dm.gripFrom)*t

	if !show && nextAlpha <= 0.01 {
		dm.hideGripImmediate()
		return false
	}

	moving := math.Abs(nextAlpha-dm.gripAlpha) > 0.002 || (!show && nextAlpha > 0.01) || (show && !requested)
	gk := gripRenderKey{W: dm.gripRect.Dx(), H: dm.gripRect.Dy(), Hovered: hoverGrip}
	if moving || gk != dm.gripKey || dm.gripAlpha <= 0.02 {
		dm.gripAlpha = nextAlpha
		dm.applyGripWindow()
	}
	return moving || approaching
}

func (dm *DeckManager) hideGripImmediate() {
	dm.gripVisible = false
	dm.gripCard = nil
	dm.gripHovered = false
	dm.gripAlpha = 0
	dm.gripGoal = 0
	dm.gripApproachCard = nil
	dm.gripApproachEdge = ""
	dm.gripDIB.free()
	if dm.gripHWND != 0 {
		_, _, _ = pShowWindow.Call(dm.gripHWND, swHide)
	}
}

func (dm *DeckManager) applyGripWindow() {
	if dm.gripHWND == 0 || !dm.gripVisible {
		return
	}
	w := dm.gripRect.Dx()
	h := dm.gripRect.Dy()
	if w <= 0 || h <= 0 {
		return
	}
	_, _, _ = pShowWindow.Call(dm.gripHWND, swShowNA)
	_, _, _ = pSetWindowPos.Call(dm.gripHWND, hwndTopmost, uintptr(dm.gripRect.Min.X), uintptr(dm.gripRect.Min.Y), uintptr(w), uintptr(h), swpNoAct|swpShowWin)

	gk := gripRenderKey{W: w, H: h, Hovered: dm.gripHovered}
	if gk != dm.gripKey || dm.gripDIB.memDC == 0 {
		bmp := renderGripBitmap(w, h, dm.gripHovered)
		dm.gripDIB.upload(bmp)
		dm.gripKey = gk
	}
	if dm.gripDIB.memDC == 0 {
		return
	}

	dstPt := point{X: int32(dm.gripRect.Min.X), Y: int32(dm.gripRect.Min.Y)}
	sz := sizeStruct{CX: int32(w), CY: int32(h)}
	srcPt := point{X: 0, Y: 0}
	alphaByte := byte(clampFloatWin(dm.gripAlpha*255.0, 0, 255))
	blend := blendFunction{BlendOp: acSrcOver, SourceConstantAlpha: alphaByte, AlphaFormat: acSrcAlpha}
	_, _, _ = pUpdateLayeredWindow.Call(
		dm.gripHWND, 0,
		uintptr(unsafe.Pointer(&dstPt)),
		uintptr(unsafe.Pointer(&sz)),
		dm.gripDIB.memDC,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
}

func (dm *DeckManager) applyCardWindow(s *ShotItem) {
	alphaByte := byte(clampFloatWin(s.CurAlpha, 0, 255))
	if alphaByte <= 1 && s.TargetA == 0 {
		if s.Visible {
			_, _, _ = pShowWindow.Call(s.HWND, swHide)
			s.Visible = false
		}
		s.freeVisualCaches()
		return
	}
	if !s.Visible {
		_, _, _ = pShowWindow.Call(s.HWND, swShowNA)
		_, _, _ = pSetWindowPos.Call(s.HWND, hwndTopmost, uintptr(int32(math.Round(s.CurX))), uintptr(int32(math.Round(s.CurY))), uintptr(s.Layout.Width), uintptr(s.Layout.Height), swpNoAct|swpShowWin)
		s.Visible = true
		s.LastCardState = [4]int32{-999999, -999999, -1, -1}
	}
	dm.ensureThumbBase(s)

	// Quantize rim reveal into 0..10 buckets (and 0 / 10 exact) so position/alpha animations NEVER rebuild the DIB!
	rimBucket := int(math.Round(s.HoverAmt * 8.0))
	var previewPtr uintptr
	if s.Preview != nil {
		previewPtr = uintptr(unsafe.Pointer(&s.Preview.Pix[0]))
	}
	ck := cardRenderKey{
		W:           s.Layout.Width,
		H:           s.Layout.Height,
		RimBucket:   rimBucket,
		HoverCorner: s.HoverCorner,
		PreviewPtr:  previewPtr,
		MediaBadge:  s.mediaBadge(),
	}

	dibUpdated := false
	if ck != s.CardKey || dm.cardNeedsPreview(s) {
		bmp := renderCardBitmap(s, s.Layout, s.Scale, float64(rimBucket)/8.0, s.HoverCorner)
		dm.uploadCardDIB(s, bmp)
		if s.Preview != nil {
			ck.PreviewPtr = uintptr(unsafe.Pointer(&s.Preview.Pix[0]))
		}
		s.CardKey = ck
		dibUpdated = true
	}
	if s.CardDIB.memDC == 0 {
		return
	}

	ix := int32(math.Round(s.CurX))
	iy := int32(math.Round(s.CurY))
	curState := [4]int32{ix, iy, int32(alphaByte), 0}
	if !dibUpdated && curState[0] == s.LastCardState[0] && curState[1] == s.LastCardState[1] && curState[2] == s.LastCardState[2] {
		return
	}
	s.LastCardState = curState

	dstPt := point{X: ix, Y: iy}
	sz := sizeStruct{CX: int32(s.Layout.Width), CY: int32(s.Layout.Height)}
	srcPt := point{X: 0, Y: 0}
	blend := blendFunction{BlendOp: acSrcOver, SourceConstantAlpha: alphaByte, AlphaFormat: acSrcAlpha}
	_, _, _ = pUpdateLayeredWindow.Call(
		s.HWND, 0,
		uintptr(unsafe.Pointer(&dstPt)),
		uintptr(unsafe.Pointer(&sz)),
		s.CardDIB.memDC,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
}

func (dm *DeckManager) cardNeedsPreview(s *ShotItem) bool {
	return s.Preview == nil || s.Preview.Bounds().Dx() != s.Layout.ImageArea.Dx() || s.Preview.Bounds().Dy() != s.Layout.ImageArea.Dy()
}

func (dm *DeckManager) uploadCardDIB(s *ShotItem, bmp *image.NRGBA) {
	s.CardDIB.upload(bmp)
}

func (dm *DeckManager) applyBarWindow(s *ShotItem) {
	if s.BarHWND == 0 {
		return
	}
	cardAlphaFactor := clampFloatWin(s.CurAlpha/255.0, 0, 1)
	barOpacity := s.HoverAmt
	if s.ToastText != "" && barOpacity < 1.0 {
		barOpacity = 1.0
	}
	showBar := s.Visible && cardAlphaFactor > 0.1 && (s.HoverAmt > 0.02 || s.ToastText != "")
	if !showBar {
		if s.BarVisible {
			_, _, _ = pShowWindow.Call(s.BarHWND, swHide)
			s.BarVisible = false
		}
		return
	}
	bx, by := dm.barPosition(s)
	if !s.BarVisible {
		_, _, _ = pShowWindow.Call(s.BarHWND, swShowNA)
		_, _, _ = pSetWindowPos.Call(s.BarHWND, hwndTopmost, uintptr(bx), uintptr(by), uintptr(s.BarLayout.Width), uintptr(s.BarLayout.Height), swpNoAct|swpShowWin)
		s.BarVisible = true
		s.LastBarState = [4]int32{-999999, -999999, -1, -1}
	}

	bk := barRenderKey{
		W:            s.BarLayout.Width,
		H:            s.BarLayout.Height,
		HoverBtn:     s.HoverBtn,
		ToastText:    s.ToastText,
		Detached:     s.Detached,
		Preset:       s.Opts.Preset,
		PreferGIF:    s.PreferGIF,
		GIFExporting: s.GIFExporting,
	}
	dibUpdated := false
	if bk != s.BarKey || s.BarDIB.memDC == 0 {
		// Render action bar at 100% alpha once; hardware DWM SourceConstantAlpha handles smooth fade!
		bmp := renderActionBarBitmap(s, s.BarLayout, s.Scale, 1.0, s.HoverBtn, s.ToastText)
		s.BarDIB.upload(bmp)
		s.BarKey = bk
		dibUpdated = true
	}
	if s.BarDIB.memDC == 0 {
		return
	}

	alphaByte := byte(clampFloatWin(cardAlphaFactor*barOpacity*255.0, 0, 255))
	curState := [4]int32{int32(bx), int32(by), int32(alphaByte), 0}
	if !dibUpdated && curState[0] == s.LastBarState[0] && curState[1] == s.LastBarState[1] && curState[2] == s.LastBarState[2] {
		return
	}
	s.LastBarState = curState

	dstPt := point{X: int32(bx), Y: int32(by)}
	sz := sizeStruct{CX: int32(s.BarLayout.Width), CY: int32(s.BarLayout.Height)}
	srcPt := point{X: 0, Y: 0}
	blend := blendFunction{BlendOp: acSrcOver, SourceConstantAlpha: alphaByte, AlphaFormat: acSrcAlpha}
	_, _, _ = pUpdateLayeredWindow.Call(
		s.BarHWND, 0,
		uintptr(unsafe.Pointer(&dstPt)),
		uintptr(unsafe.Pointer(&sz)),
		s.BarDIB.memDC,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
}

func (dm *DeckManager) applyDockWindow() {
	alphaByte := byte(clampFloatWin(dm.dockCurA, 0, 255))
	if alphaByte <= 1 && dm.dockTargetA == 0 {
		if dm.dockVisible {
			_, _, _ = pShowWindow.Call(dm.dockHWND, swHide)
			dm.dockVisible = false
		}
		dm.dockDIB.free()
		return
	}
	if !dm.dockVisible {
		_, _, _ = pShowWindow.Call(dm.dockHWND, swShowNA)
		_, _, _ = pSetWindowPos.Call(dm.dockHWND, hwndTopmost, uintptr(int32(math.Round(dm.dockCurX))), uintptr(int32(math.Round(dm.dockCurY))), uintptr(dm.dockW), uintptr(dm.dockH), swpNoAct|swpShowWin)
		dm.dockVisible = true
		dm.lastDockPos = [3]int32{-999999, -999999, -1}
	}

	cnt := len(dm.stackedShots())
	_, scale := MonitorWorkAreaFromPoint(getCursorPos())
	dk := dockRenderKey{
		Count:        cnt,
		Expanded:     dm.expanded,
		Hovered:      dm.dockHovered,
		CloseHovered: dm.dockCloseHov,
		W:            dm.dockW,
		H:            dm.dockH,
	}
	dibUpdated := false
	if dk != dm.dockKey || dm.dockDIB.memDC == 0 {
		bmp, w, h, closeR := renderDockBadgeBitmap(cnt, dm.expanded, dm.dockHovered, dm.dockCloseHov, scale)
		dm.dockW, dm.dockH, dm.dockCloseR = w, h, closeR
		dm.dockDIB.upload(bmp)
		dk.W, dk.H = w, h
		dm.dockKey = dk
		dibUpdated = true
	}
	if dm.dockDIB.memDC == 0 {
		return
	}

	ix := int32(math.Round(dm.dockCurX))
	iy := int32(math.Round(dm.dockCurY))
	curPos := [3]int32{ix, iy, int32(alphaByte)}
	if !dibUpdated && curPos == dm.lastDockPos {
		return
	}
	dm.lastDockPos = curPos

	dstPt := point{X: ix, Y: iy}
	sz := sizeStruct{CX: int32(dm.dockW), CY: int32(dm.dockH)}
	srcPt := point{X: 0, Y: 0}
	blend := blendFunction{BlendOp: acSrcOver, SourceConstantAlpha: alphaByte, AlphaFormat: acSrcAlpha}
	_, _, _ = pUpdateLayeredWindow.Call(
		dm.dockHWND, 0,
		uintptr(unsafe.Pointer(&dstPt)),
		uintptr(unsafe.Pointer(&sz)),
		dm.dockDIB.memDC,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
}

func (dm *DeckManager) resizeShot(s *ShotItem, newWidth int, corner string, showSizeToast bool) {
	if newWidth < 100 {
		newWidth = 100
	}
	if newWidth > 680 {
		newWidth = 680
	}
	if newWidth == s.CustomWidth && corner == "" {
		return
	}
	dm.hideGripImmediate()
	s.CustomWidth = newWidth
	s.Preview = nil
	rw, rh := s.renderedDims()
	s.Layout = computeCardLayoutDims(rw, rh, s.CustomWidth, s.Scale)

	switch corner {
	case "resize_tl":
		s.CurX = s.AnchorRight - float64(s.Layout.ImageArea.Max.X)
		s.CurY = s.AnchorBottom - float64(s.Layout.ImageArea.Max.Y)
		s.TargetX, s.TargetY = s.CurX, s.CurY
	case "resize_tr":
		s.CurY = s.AnchorBottom - float64(s.Layout.ImageArea.Max.Y)
		s.TargetY = s.CurY
	case "resize_bl":
		s.CurX = s.AnchorRight - float64(s.Layout.ImageArea.Max.X)
		s.TargetX = s.CurX
	case "resize_br":
		// Top-left remains pinned
	default:
		if !s.Detached {
			dm.relayout()
		}
	}

	if showSizeToast {
		s.ToastText = fmt.Sprintf("%dpx", newWidth)
		s.ToastUntil = time.Now().Add(750 * time.Millisecond)
	}
	dm.applyCardWindow(s)
	dm.applyBarWindow(s)
	dm.ensureAnimTimer()
}

// burnRedactions permanently replaces the card's source pixels with the
// redacted result, wipes previous buffers from memory and clears a matching
// clipboard copy. It reports whether the clipboard was cleared.
func (dm *DeckManager) burnRedactions(s *ShotItem, raw *image.NRGBA, rects []render.RedactRect) bool {
	clipSig := clipImageDigest(raw)
	transfer := flattenImageForTransfer(raw)
	transferSig := clipImageDigest(transfer)
	clear(transfer.Pix)
	burned := render.CloneNRGBA(raw)
	render.ApplyRedacts(burned, rects)
	for i := range raw.Pix {
		raw.Pix[i] = 0
	}
	for i := range s.RawZ {
		s.RawZ[i] = 0
	}
	for _, img := range []*image.NRGBA{s.Rendered, s.ThumbBase, s.Preview} {
		if img == nil {
			continue
		}
		for i := range img.Pix {
			img.Pix[i] = 0
		}
	}
	s.RawZ = nil
	s.Raw = burned
	s.RawW = burned.Bounds().Dx()
	s.RawH = burned.Bounds().Dy()
	s.RawStride = burned.Stride
	s.Opts.Redacts = nil
	return ClearClipboardImageIfMatches(dm.app.hostHWND, clipSig, transferSig)
}

func (dm *DeckManager) rerenderShot(s *ShotItem) {
	raw := dm.ensureRaw(s)
	if raw == nil {
		return
	}
	rendered := render.Render(raw, s.Opts)
	rw, rh := rendered.Bounds().Dx(), rendered.Bounds().Dy()
	s.RenderW = rw
	s.RenderH = rh
	s.ThumbBase = buildThumbBase(rendered)
	if len(s.RawZ) > 0 {
		s.Rendered = nil
	} else {
		s.Rendered = rendered
	}
	s.Preview = nil
	s.Layout = computeCardLayoutDims(rw, rh, s.CustomWidth, s.Scale)
	s.BarLayout = computeActionBarLayout(s.Scale, s.Detached, s.VideoPath != "")
	if !s.Detached {
		dm.relayout()
	}
	dm.applyCardWindow(s)
	dm.applyBarWindow(s)
	dm.ensureAnimTimer()
	TrimProcessMemory()
}

func (dm *DeckManager) removeShot(s *ShotItem) {
	if dm.gripCard == s {
		dm.hideGripImmediate()
	}
	delete(dm.byHWND, s.HWND)
	if s.BarHWND != 0 {
		delete(dm.byBarHWND, s.BarHWND)
		_, _, _ = pDestroyWindow.Call(s.BarHWND)
	}
	for i, it := range dm.shots {
		if it == s {
			dm.shots = append(dm.shots[:i], dm.shots[i+1:]...)
			break
		}
	}
	s.freeResources()
	if s.HWND != 0 {
		_, _, _ = pDestroyWindow.Call(s.HWND)
	}
	dm.relayout()
	dm.ensureAnimTimer()
	TrimProcessMemory()
}

func (dm *DeckManager) dockShotBack(s *ShotItem) {
	if dm.gripCard == s {
		dm.hideGripImmediate()
	}
	s.Detached = false
	// Return to the initial compact stack width when docking back.
	defW := dm.defaultCardWidth()
	if s.CustomWidth != defW {
		s.CustomWidth = defW
		s.Preview = nil
	}
	if len(dm.stackedShots()) >= 2 {
		dm.expanded = false
	}
	dm.relayout()
	dm.ensureAnimTimer()
}

// GatherAll merges all detached cards smoothly back into the corner stack at initial size.
func (dm *DeckManager) GatherAll() {
	if len(dm.shots) == 0 {
		return
	}
	dm.hideGripImmediate()
	defW := dm.defaultCardWidth()
	for _, s := range dm.shots {
		s.Detached = false
		if s.CustomWidth != defW {
			s.CustomWidth = defW
			s.Preview = nil
		}
	}
	if len(dm.shots) >= 2 {
		dm.expanded = false
	}
	dm.relayout()
	dm.ensureAnimTimer()
}

func (dm *DeckManager) trySnapShotOnDrop(s *ShotItem) {
	if !s.Detached {
		return
	}
	cardR := dm.cardImageScreenRect(s)

	if dm.dockVisible {
		pad := int(math.Round(24 * s.Scale))
		dockR := image.Rect(
			int(math.Round(dm.dockCurX))-pad,
			int(math.Round(dm.dockCurY))-pad,
			int(math.Round(dm.dockCurX))+dm.dockW+pad,
			int(math.Round(dm.dockCurY))+dm.dockH+pad,
		)
		if !cardR.Intersect(dockR).Empty() {
			dm.dockShotBack(s)
			return
		}
	}

	for _, other := range dm.shots {
		if other == s || !other.Visible {
			continue
		}
		otherR := dm.cardImageScreenRect(other)
		inter := cardR.Intersect(otherR)
		if inter.Empty() {
			continue
		}
		minArea := minIntWin(cardR.Dx()*cardR.Dy(), otherR.Dx()*otherR.Dy())
		if minArea > 0 && float64(inter.Dx()*inter.Dy())/float64(minArea) >= 0.38 {
			defW := dm.defaultCardWidth()
			s.Detached = false
			other.Detached = false
			if s.CustomWidth != defW {
				s.CustomWidth = defW
				s.Preview = nil
			}
			if other.CustomWidth != defW {
				other.CustomWidth = defW
				other.Preview = nil
			}
			dm.expanded = false
			dm.relayout()
			dm.ensureAnimTimer()
			return
		}
	}
}

func (dm *DeckManager) clearStackedShots() {
	dm.hideGripImmediate()
	var keep []*ShotItem
	for _, s := range dm.shots {
		if s.Detached {
			keep = append(keep, s)
			continue
		}
		delete(dm.byHWND, s.HWND)
		if s.BarHWND != 0 {
			delete(dm.byBarHWND, s.BarHWND)
			_, _, _ = pDestroyWindow.Call(s.BarHWND)
		}
		s.freeResources()
		if s.HWND != 0 {
			_, _, _ = pDestroyWindow.Call(s.HWND)
		}
	}
	dm.shots = keep
	dm.expanded = false
	dm.relayout()
	dm.ensureAnimTimer()
	TrimProcessMemory()
}

func (dm *DeckManager) toggleExpand() {
	if len(dm.stackedShots()) < 2 {
		return
	}
	dm.hideGripImmediate()
	dm.expanded = !dm.expanded
	dm.relayout()
	dm.ensureAnimTimer()
}

func (dm *DeckManager) setDefaultPreset(preset render.Preset) {
	dm.app.cfg.DefaultPreset = string(preset)
	_ = config.Save(dm.app.cfgPath, dm.app.cfg)
}

func (dm *DeckManager) copyShot(s *ShotItem) {
	if s.VideoPath != "" {
		media := s.ActiveMediaPath()
		seq, err := WriteClipboardFile(dm.app.hostHWND, media)
		if err == nil {
			dm.app.ignoreClipSeq = seq
			if s.PreferGIF && s.GIFPath != "" {
				s.ToastText = "Copied GIF"
			} else {
				s.ToastText = "Copied MP4"
			}
			s.ToastUntil = time.Now().Add(1300 * time.Millisecond)
			dm.applyBarWindow(s)
			dm.ensureAnimTimer()
		}
		return
	}
	rendered := dm.ensureRendered(s)
	if rendered == nil {
		return
	}
	seq, digest, err := WriteClipboardImage(dm.app.hostHWND, rendered)
	if err == nil {
		dm.app.ignoreClipSeq = seq
		dm.app.lastClipSig = digest
		dm.app.lastClipAt = time.Now()
		s.ToastText = "Copied!"
		s.ToastUntil = time.Now().Add(1200 * time.Millisecond)
		dm.applyBarWindow(s)
		dm.ensureAnimTimer()
	}
}

func (dm *DeckManager) saveShot(s *ShotItem) {
	dir := dm.app.cfg.SaveDir
	if dir == "" {
		dir = config.DefaultConfig().SaveDir
	}
	_ = os.MkdirAll(dir, 0o755)
	name := fmt.Sprintf("DekShot_%s_%02d.png", time.Now().Format("2006-01-02_15-04-05"), s.ID)
	outPath := filepath.Join(dir, name)
	rendered := dm.ensureRendered(s)
	if rendered == nil {
		return
	}
	f, err := os.Create(outPath)
	if err != nil {
		return
	}
	if err := png.Encode(f, rendered); err != nil {
		_ = f.Close()
		return
	}
	_ = f.Close()
	s.ToastText = "Saved!"
	s.ToastUntil = time.Now().Add(1400 * time.Millisecond)
	dm.applyBarWindow(s)
	dm.ensureAnimTimer()
}

func (dm *DeckManager) handleAction(s *ShotItem, btnID string) {
	switch btnID {
	case "close":
		dm.removeShot(s)
	case "copy":
		dm.copyShot(s)
	case "style":
		s.Opts.Preset = render.NextPreset(s.Opts.Preset)
		dm.rerenderShot(s)
		s.ToastText = s.Opts.Preset.Label()
		s.ToastUntil = time.Now().Add(1000 * time.Millisecond)
		dm.applyBarWindow(s)
	case "blur":
		near := point{X: int32(s.CurX), Y: int32(s.CurY)}
		raw := dm.ensureRaw(s)
		updated, burn, ok := RunRedactModal(raw, s.Opts.Redacts, near)
		if ok {
			if burn {
				dm.burnRedactions(s, raw, updated)
			} else {
				s.Opts.Redacts = updated
			}
			dm.rerenderShot(s)
			if burn {
				s.ToastText = "Original deleted"
			} else {
				s.ToastText = "Blurred"
			}
			s.ToastUntil = time.Now().Add(1000 * time.Millisecond)
			dm.applyBarWindow(s)
		}
	case "save":
		dm.saveShot(s)
	case "gif":
		dm.exportOrToggleGIF(s)
	case "open":
		if p := s.ActiveMediaPath(); p != "" {
			_, _, _ = pShellExecuteW.Call(0, uintptr(unsafe.Pointer(utf16Ptr("open"))), uintptr(unsafe.Pointer(utf16Ptr(p))), 0, 0, swShow)
		}
	case "dock":
		dm.dockShotBack(s)
	}
}

func (dm *DeckManager) exportOrToggleGIF(s *ShotItem) {
	if s.VideoPath == "" || s.GIFExporting {
		return
	}
	if s.GIFPath != "" {
		s.PreferGIF = !s.PreferGIF
		if s.PreferGIF {
			s.ToastText = "GIF Mode"
		} else {
			s.ToastText = "MP4 Mode"
		}
		s.ToastUntil = time.Now().Add(1100 * time.Millisecond)
		dm.applyCardWindow(s)
		dm.applyBarWindow(s)
		dm.ensureAnimTimer()
		return
	}

	s.GIFExporting = true
	s.ToastText = "Saving GIF"
	s.ToastUntil = time.Now().Add(60 * time.Second)
	dm.applyBarWindow(s)
	dm.ensureAnimTimer()

	mp4 := s.VideoPath
	fps := dm.app.cfg.RecordGIFFPS
	maxW := dm.app.cfg.RecordGIFWidth
	gifPath := strings.TrimSuffix(mp4, filepath.Ext(mp4)) + ".gif"
	go func() {
		err := record.ExportMP4ToGIF(mp4, gifPath, fps, maxW)
		dm.app.enqueueGIFResult(gifDoneResult{Shot: s, GIFPath: gifPath, Err: err})
	}()
}

func hitTestCorner(s *ShotItem, x, y int) string {
	pt := image.Pt(x, y)
	if pt.In(s.Layout.ResizeTL) {
		return "resize_tl"
	}
	if pt.In(s.Layout.ResizeTR) {
		return "resize_tr"
	}
	if pt.In(s.Layout.ResizeBL) {
		return "resize_bl"
	}
	if pt.In(s.Layout.ResizeBR) {
		return "resize_br"
	}
	return ""
}

func cardWndProc(hwnd, umsg, wParam, lParam uintptr) uintptr {
	dm := activeDeck
	if dm == nil {
		r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
		return r
	}
	s := dm.byHWND[hwnd]
	if s == nil {
		r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
		return r
	}

	switch umsg {
	case wmMouseWheel:
		delta := int16(uint16((wParam >> 16) & 0xFFFF))
		step := 24
		if delta < 0 {
			step = -24
		}
		dm.resizeShot(s, s.CustomWidth+step, "", true)
		return 0

	case wmMouseMove:
		x := int(loWord(lParam))
		y := int(hiWord(lParam))

		if s.DragKind == "move" {
			cur := getCursorPos()
			nx := float64(s.WinStart.X + (cur.X - s.DragStart.X))
			ny := float64(s.WinStart.Y + (cur.Y - s.DragStart.Y))
			s.CurX, s.CurY = nx, ny
			s.TargetX, s.TargetY = nx, ny
			if !s.Detached && (abs32(cur.X-s.DragStart.X) > 6 || abs32(cur.Y-s.DragStart.Y) > 6) {
				s.Detached = true
				dm.relayout()
			}
			dm.applyCardWindow(s)
			dm.applyBarWindow(s)
			return 0
		}

		if strings.HasPrefix(s.DragKind, "resize_") {
			cur := getCursorPos()
			dx := float64(cur.X-s.DragStart.X) / math.Max(1.0, s.Scale)
			dy := float64(cur.Y-s.DragStart.Y) / math.Max(1.0, s.Scale)
			rw, rh := s.renderedDims()
			aspect := float64(maxIntWin(1, rw)) / float64(maxIntWin(1, rh))

			var deltaW float64
			switch s.DragKind {
			case "resize_br":
				if math.Abs(dx) >= math.Abs(dy) {
					deltaW = dx
				} else {
					deltaW = dy * aspect
				}
			case "resize_tr":
				if math.Abs(dx) >= math.Abs(dy) {
					deltaW = dx
				} else {
					deltaW = -dy * aspect
				}
			case "resize_bl":
				if math.Abs(dx) >= math.Abs(dy) {
					deltaW = -dx
				} else {
					deltaW = dy * aspect
				}
			case "resize_tl":
				if math.Abs(dx) >= math.Abs(dy) {
					deltaW = -dx
				} else {
					deltaW = -dy * aspect
				}
			}
			dm.resizeShot(s, s.WidthStart+int(math.Round(deltaW)), s.DragKind, true)
			return 0
		}

		if s.DragKind == "ole_pending" {
			cur := getCursorPos()
			if abs32(cur.X-s.DragStart.X) >= 6 || abs32(cur.Y-s.DragStart.Y) >= 6 {
				s.DragKind = ""
				_, _, _ = pReleaseCapture.Call()
				dm.hideGripImmediate()
				if s.VideoPath != "" {
					StartFileDrag(s.ActiveMediaPath())
				} else if rendered := dm.ensureRendered(s); rendered != nil {
					StartImageDrag(rendered, "DekShot")
				}
				return 0
			}
		}

		if !s.Hovered {
			s.Hovered = true
			now := time.Now()
			if s.HoverAmt < 0.05 && (s.LastHoverAt.IsZero() || now.Sub(s.LastHoverAt) >= ghostGraceMs) {
				s.ApproachAt = now
			}
			s.LastHoverAt = now
			dm.ensureAnimTimer()
		}

		corner := hitTestCorner(s, x, y)
		if corner != s.HoverCorner {
			s.HoverCorner = corner
			if s.HoverAmt > 0.05 {
				dm.applyCardWindow(s)
			}
		}
		switch corner {
		case "resize_tl", "resize_br":
			_, _, _ = pSetCursor.Call(dm.hResizeNWSE)
		case "resize_tr", "resize_bl":
			_, _, _ = pSetCursor.Call(dm.hResizeNESW)
		default:
			_, _, _ = pSetCursor.Call(dm.hArrow)
		}
		return 0

	case wmLButtonDown:
		x := int(loWord(lParam))
		y := int(hiWord(lParam))
		corner := hitTestCorner(s, x, y)
		if corner != "" {
			s.DragKind = corner
			s.DragStart = getCursorPos()
			s.WidthStart = s.CustomWidth
			s.AnchorRight = s.CurX + float64(s.Layout.ImageArea.Max.X)
			s.AnchorBottom = s.CurY + float64(s.Layout.ImageArea.Max.Y)
			if corner == "resize_tl" || corner == "resize_br" {
				_, _, _ = pSetCursor.Call(dm.hResizeNWSE)
			} else {
				_, _, _ = pSetCursor.Call(dm.hResizeNESW)
			}
			_, _, _ = pSetCapture.Call(hwnd)
			return 0
		}
		cur := getCursorPos()
		s.DragStart = cur
		s.WinStart = point{X: int32(math.Round(s.CurX)), Y: int32(math.Round(s.CurY))}
		s.DragKind = "ole_pending"
		_, _, _ = pSetCapture.Call(hwnd)
		return 0

	case wmLButtonUp:
		if s.DragKind != "" {
			kind := s.DragKind
			s.DragKind = ""
			_, _, _ = pReleaseCapture.Call()
			if kind == "move" {
				dm.trySnapShotOnDrop(s)
			} else if strings.HasPrefix(kind, "resize_") && !s.Detached {
				dm.relayout()
			}
		}
		return 0

	case wmRButtonDown:
		cur := getCursorPos()
		s.DragStart = cur
		s.WinStart = point{X: int32(math.Round(s.CurX)), Y: int32(math.Round(s.CurY))}
		s.DragKind = "move"
		_, _, _ = pSetCursor.Call(dm.hMove)
		_, _, _ = pSetCapture.Call(hwnd)
		return 0

	case wmRButtonUp:
		if s.DragKind == "move" {
			s.DragKind = ""
			_, _, _ = pReleaseCapture.Call()
			dm.trySnapShotOnDrop(s)
		}
		return 0
	}

	r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
	return r
}

func barWndProc(hwnd, umsg, wParam, lParam uintptr) uintptr {
	dm := activeDeck
	if dm == nil {
		r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
		return r
	}
	s := dm.byBarHWND[hwnd]
	if s == nil {
		r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
		return r
	}

	switch umsg {
	case wmMouseMove:
		x := int(loWord(lParam))
		y := int(hiWord(lParam))
		s.BarHovered = true
		s.LastHoverAt = time.Now()
		var hitBtn string
		pt := image.Pt(x, y)
		for _, b := range s.BarLayout.Buttons {
			if pt.In(b.Rect) {
				hitBtn = b.ID
				break
			}
		}
		if hitBtn != s.HoverBtn {
			s.HoverBtn = hitBtn
			dm.applyBarWindow(s)
		}
		if hitBtn != "" {
			_, _, _ = pSetCursor.Call(dm.hHand)
		} else {
			_, _, _ = pSetCursor.Call(dm.hArrow)
		}
		return 0

	case wmMouseLeave:
		s.BarHovered = false
		s.HoverBtn = ""
		s.LastHoverAt = time.Now()
		dm.ensureAnimTimer()
		return 0

	case wmLButtonDown:
		x := int(loWord(lParam))
		y := int(hiWord(lParam))
		pt := image.Pt(x, y)
		for _, b := range s.BarLayout.Buttons {
			if pt.In(b.Rect) {
				dm.handleAction(s, b.ID)
				return 0
			}
		}
		return 0
	}

	r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
	return r
}

func gripWndProc(hwnd, umsg, wParam, lParam uintptr) uintptr {
	dm := activeDeck
	if dm == nil {
		r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
		return r
	}

	switch umsg {
	case wmLButtonDown:
		if dm.gripCard == nil {
			return 0
		}
		s := dm.gripCard
		dm.gripDragging = true
		dm.gripDragStart = getCursorPos()
		dm.gripWinStart = point{X: int32(math.Round(s.CurX)), Y: int32(math.Round(s.CurY))}
		dm.gripVisible = false
		dm.gripAlpha = 0
		_, _, _ = pShowWindow.Call(hwnd, swHide)
		s.DragKind = "move"
		_, _, _ = pSetCapture.Call(hwnd)
		_, _, _ = pSetCursor.Call(dm.hMove)
		return 0

	case wmMouseMove:
		if dm.gripDragging && dm.gripCard != nil {
			s := dm.gripCard
			cur := getCursorPos()
			nx := float64(dm.gripWinStart.X + (cur.X - dm.gripDragStart.X))
			ny := float64(dm.gripWinStart.Y + (cur.Y - dm.gripDragStart.Y))
			s.CurX, s.CurY = nx, ny
			s.TargetX, s.TargetY = nx, ny
			if !s.Detached && (abs32(cur.X-dm.gripDragStart.X) > 6 || abs32(cur.Y-dm.gripDragStart.Y) > 6) {
				s.Detached = true
				dm.relayout()
			}
			dm.applyCardWindow(s)
			dm.applyBarWindow(s)
			return 0
		}
		_, _, _ = pSetCursor.Call(dm.hMove)
		return 0

	case wmLButtonUp:
		if dm.gripDragging {
			s := dm.gripCard
			dm.gripDragging = false
			dm.gripCard = nil
			_, _, _ = pReleaseCapture.Call()
			if s != nil {
				s.DragKind = ""
				dm.trySnapShotOnDrop(s)
				dm.ensureAnimTimer()
			}
		}
		return 0
	}

	r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
	return r
}

func dockWndProc(hwnd, umsg, wParam, lParam uintptr) uintptr {
	dm := activeDeck
	if dm == nil {
		r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
		return r
	}
	switch umsg {
	case wmMouseMove:
		x := int(loWord(lParam))
		y := int(hiWord(lParam))
		if !dm.dockHovered {
			dm.dockHovered = true
			tme := trackMouseEventStruct{
				CbSize:    uint32(unsafe.Sizeof(trackMouseEventStruct{})),
				DwFlags:   tmeLeave,
				HwndTrack: hwnd,
			}
			_, _, _ = pTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
		}
		closeHov := image.Pt(x, y).In(dm.dockCloseR)
		if closeHov != dm.dockCloseHov {
			dm.dockCloseHov = closeHov
			dm.applyDockWindow()
		}
		return 0

	case wmMouseLeave:
		dm.dockHovered = false
		dm.dockCloseHov = false
		dm.applyDockWindow()
		return 0

	case wmLButtonDown:
		x := int(loWord(lParam))
		y := int(hiWord(lParam))
		if image.Pt(x, y).In(dm.dockCloseR) {
			dm.clearStackedShots()
		} else {
			dm.toggleExpand()
		}
		return 0
	}

	r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
	return r
}

func clampFloatWin(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

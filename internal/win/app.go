//go:build windows

package win

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/DekrovDev/dekshot/internal/config"
	"github.com/DekrovDev/dekshot/internal/render"
)

const (
	wmTrayIcon      = wmUser + 10
	wmStartCap      = wmUser + 11
	wmStartRec      = wmUser + 12
	wmRecordDone    = wmUser + 13
	wmGifDone       = wmUser + 14
	hotkeyID        = 1
	recHotkeyID     = 2
	trayIconID      = 1
	timerTrayID     = 102
	menuCapture     = 1001
	menuToggle      = 1002
	menuGather      = 1010
	menuClearAll    = 1003
	menuWatchClip   = 1004
	menuChangeHK    = 1005
	menuOpenDir     = 1006
	menuOpenCfg     = 1007
	menuAutostart   = 1008
	menuExit        = 1009
	menuRecord      = 1011
	menuChangeRecHK = 1012
	menuOpenRecDir  = 1013
	menuPresetBase  = 1100
)

var (
	advapi32        = syscall.NewLazyDLL("advapi32.dll")
	pRegOpenKeyExW  = advapi32.NewProc("RegOpenKeyExW")
	pRegQueryValueW = advapi32.NewProc("RegQueryValueExW")
	pRegSetValueExW = advapi32.NewProc("RegSetValueExW")
	pRegDeleteValW  = advapi32.NewProc("RegDeleteValueW")
	pRegCloseKey    = advapi32.NewProc("RegCloseKey")
)

const (
	hkeyCurrentUser = uintptr(0x80000001)
	keyRead         = 0x20019
	keySetValue     = 0x0002
	regSZ           = 1
	runRegSubKey    = `Software\Microsoft\Windows\CurrentVersion\Run`
	runRegValName   = "DekShot"
)

type gifDoneResult struct {
	Shot    *ShotItem
	GIFPath string
	Err     error
}

// App owns the host message window, tray icon, global hotkeys, clipboard listener, recorder, and DeckManager.
type App struct {
	cfg           config.Config
	cfgPath       string
	hostHWND      uintptr
	trayIcon      uintptr
	trayAdded     bool
	taskbarMsg    uint32
	deck          *DeckManager
	rec           *RecorderSession
	capturing     bool
	ignoreClipSeq uint32
	lastClipSig   uint64
	lastClipAt    time.Time
	gifMu         sync.Mutex
	gifResults    []gifDoneResult
}

var (
	activeApp  *App
	activeDeck *DeckManager
)

// RunApp launches the DekShot tray application and blocks on the Win32 message loop.
func RunApp(cfg config.Config, cfgPath string, captureNow, recordNow bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	ConfigureLowMemoryRuntime()
	EnablePerMonitorDPI()
	_, _, _ = pOleInitialize.Call(0)
	defer pOleUninitialize.Call()

	mutexHandle, _, mutexErr := pCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(utf16Ptr("Local\\DekShotInstanceMutex"))))
	if mutexHandle != 0 {
		defer pCloseHandle.Call(mutexHandle)
		if errno, ok := mutexErr.(syscall.Errno); ok && errno == 183 {
			// Already running: notify or just return cleanly.
			return nil
		}
	}

	app := &App{
		cfg:           cfg,
		cfgPath:       cfgPath,
		ignoreClipSeq: GetClipboardSeq(),
	}
	app.deck = newDeckManager(app)
	activeApp = app
	activeDeck = app.deck
	defer func() {
		activeApp = nil
		activeDeck = nil
	}()

	hInst, _, _ := pGetModuleHandleW.Call(0)
	app.trayIcon = createDekShotTrayIcon()
	if app.trayIcon == 0 {
		app.trayIcon, _, _ = pLoadIconW.Call(0, 32512)
	} else {
		defer pDestroyIcon.Call(app.trayIcon)
	}

	tbMsg, _, _ := pRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(utf16Ptr("TaskbarCreated"))))
	app.taskbarMsg = uint32(tbMsg)

	clsName := utf16Ptr("DekShotHostClass")
	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(hostWndProc),
		HInstance:     hInst,
		HIcon:         app.trayIcon,
		LpszClassName: clsName,
	}
	_, _, _ = pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, err := pCreateWindowExW.Call(
		wsExToolWin,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(utf16Ptr("DekShot"))),
		wsPopup,
		0, 0, 1, 1,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW host failed: %v", err)
	}
	app.hostHWND = hwnd

	app.syncTrayIcon()
	if !app.trayAdded {
		_, _, _ = pSetTimer.Call(hwnd, timerTrayID, 1500, 0)
	}
	app.registerConfiguredHotkey()
	if app.cfg.WatchClipboard {
		_, _, _ = pAddClipboardListener.Call(hwnd)
	}

	if captureNow {
		_, _, _ = pPostMessageW.Call(hwnd, wmStartCap, 0, 0)
	} else if recordNow {
		_, _, _ = pPostMessageW.Call(hwnd, wmStartRec, 0, 0)
	}
	TrimProcessMemory()

	var m msg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		_, _, _ = pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}

	if app.rec != nil {
		app.rec.requestStop(false)
		select {
		case <-app.rec.resultReady:
		case <-time.After(3 * time.Second):
		}
		app.rec.destroyWindows()
		app.rec = nil
	}
	app.removeTrayIcon()
	_, _, _ = pUnregisterHotKey.Call(hwnd, hotkeyID)
	_, _, _ = pUnregisterHotKey.Call(hwnd, recHotkeyID)
	_, _, _ = pRemoveClipboardListener.Call(hwnd)
	return nil
}

func (a *App) registerConfiguredHotkey() {
	_, _, _ = pUnregisterHotKey.Call(a.hostHWND, hotkeyID)
	if !config.IsHotkeyDisabled(a.cfg.Hotkey) {
		if mods, vk, err := config.ParseHotkey(a.cfg.Hotkey); err == nil {
			_, _, _ = pRegisterHotKey.Call(a.hostHWND, hotkeyID, uintptr(mods|config.ModNoRepeat), uintptr(vk))
		}
	}

	_, _, _ = pUnregisterHotKey.Call(a.hostHWND, recHotkeyID)
	if !config.IsHotkeyDisabled(a.cfg.RecordHotkey) {
		if mods, vk, err := config.ParseHotkey(a.cfg.RecordHotkey); err == nil {
			_, _, _ = pRegisterHotKey.Call(a.hostHWND, recHotkeyID, uintptr(mods|config.ModNoRepeat), uintptr(vk))
		}
	}
}

func (a *App) syncTrayIcon() {
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = a.hostHWND
	nid.UID = trayIconID
	nid.UFlags = nifMsg | nifIcon | nifTip
	nid.UCallbackMessage = wmTrayIcon
	nid.HIcon = a.trayIcon

	tip := "DekShot"
	if !config.IsHotkeyDisabled(a.cfg.Hotkey) && !config.IsHotkeyDisabled(a.cfg.RecordHotkey) {
		tip = fmt.Sprintf("DekShot (%s · Rec %s)", a.cfg.Hotkey, a.cfg.RecordHotkey)
	} else if !config.IsHotkeyDisabled(a.cfg.Hotkey) {
		tip = fmt.Sprintf("DekShot (%s)", a.cfg.Hotkey)
	} else if !config.IsHotkeyDisabled(a.cfg.RecordHotkey) {
		tip = fmt.Sprintf("DekShot (Rec %s)", a.cfg.RecordHotkey)
	}
	u16, _ := syscall.UTF16FromString(tip)
	copy(nid.SzTip[:], u16)

	op := uintptr(nimAdd)
	if a.trayAdded {
		op = nimModify
	}
	ok, _, _ := pShellNotifyIconW.Call(op, uintptr(unsafe.Pointer(&nid)))
	if ok != 0 {
		a.trayAdded = true
	}
}

func (a *App) removeTrayIcon() {
	if !a.trayAdded {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = a.hostHWND
	nid.UID = trayIconID
	_, _, _ = pShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	a.trayAdded = false
}

func (a *App) triggerCapture() {
	if a.capturing {
		return
	}
	a.capturing = true
	defer func() { a.capturing = false }()

	// Reload config if user edited config.json on disk.
	if fresh, err := config.LoadOrCreate(a.cfgPath); err == nil {
		if fresh.Hotkey != a.cfg.Hotkey || fresh.RecordHotkey != a.cfg.RecordHotkey {
			a.cfg = fresh
			a.registerConfiguredHotkey()
			a.syncTrayIcon()
		} else {
			a.cfg = fresh
		}
	}

	shot, err := RunSelectionOverlay(a.hostHWND)
	if err != nil || shot == nil {
		return
	}
	a.lastClipSig = clipImageDigest(shot)
	a.lastClipAt = time.Now()
	a.deck.AddShot(shot)
	if a.cfg.AutoCopyCapture && len(a.deck.shots) > 0 {
		last := a.deck.shots[len(a.deck.shots)-1]
		a.deck.copyShot(last)
	}
	TrimProcessMemory()
}

func (a *App) triggerRecord() {
	if a.rec != nil {
		a.rec.requestStop(false)
		return
	}
	if a.capturing {
		return
	}
	a.capturing = true
	defer func() { a.capturing = false }()

	if fresh, err := config.LoadOrCreate(a.cfgPath); err == nil {
		if fresh.Hotkey != a.cfg.Hotkey || fresh.RecordHotkey != a.cfg.RecordHotkey {
			a.cfg = fresh
			a.registerConfiguredHotkey()
			a.syncTrayIcon()
		} else {
			a.cfg = fresh
		}
	}

	absRect, targetHWND, ok, err := RunRecordRegionOverlay(a.hostHWND)
	if err != nil || !ok {
		return
	}
	rec, err := newRecorderSession(a, absRect, targetHWND)
	if err != nil {
		showFatalErrorBox("DekShot Recording Error", err.Error())
		return
	}
	a.rec = rec
}

func (a *App) enqueueGIFResult(res gifDoneResult) {
	a.gifMu.Lock()
	a.gifResults = append(a.gifResults, res)
	a.gifMu.Unlock()
	if a.hostHWND != 0 {
		_, _, _ = pPostMessageW.Call(a.hostHWND, wmGifDone, 0, 0)
	}
}

func (a *App) handleGIFDone() {
	a.gifMu.Lock()
	items := a.gifResults
	a.gifResults = nil
	a.gifMu.Unlock()

	for _, it := range items {
		alive := false
		for _, s := range a.deck.shots {
			if s == it.Shot {
				alive = true
				break
			}
		}
		if !alive {
			continue
		}
		it.Shot.GIFExporting = false
		if it.Err != nil {
			it.Shot.ToastText = "GIF Failed"
			it.Shot.ToastUntil = time.Now().Add(1600 * time.Millisecond)
		} else {
			it.Shot.GIFPath = it.GIFPath
			it.Shot.PreferGIF = true
			it.Shot.ToastText = "GIF Ready!"
			it.Shot.ToastUntil = time.Now().Add(1500 * time.Millisecond)
		}
		a.deck.applyCardWindow(it.Shot)
		a.deck.applyBarWindow(it.Shot)
		a.deck.ensureAnimTimer()
	}
}

func (a *App) showTrayMenu() {
	menu, _, _ := pCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer pDestroyMenu.Call(menu)

	capLabel := "New Screenshot"
	if !config.IsHotkeyDisabled(a.cfg.Hotkey) {
		capLabel = fmt.Sprintf("New Screenshot (%s)", a.cfg.Hotkey)
	}
	_, _, _ = pAppendMenuW.Call(menu, mfString, menuCapture, uintptr(unsafe.Pointer(utf16Ptr(capLabel))))

	recLabel := "Record Screen"
	if a.rec != nil {
		recLabel = "Stop Recording"
	}
	if !config.IsHotkeyDisabled(a.cfg.RecordHotkey) {
		recLabel = fmt.Sprintf("%s (%s)", recLabel, a.cfg.RecordHotkey)
	}
	_, _, _ = pAppendMenuW.Call(menu, mfString, menuRecord, uintptr(unsafe.Pointer(utf16Ptr(recLabel))))

	stackedCount := len(a.deck.stackedShots())
	if stackedCount >= 2 {
		lbl := fmt.Sprintf("Expand Stack (%d)", stackedCount)
		if a.deck.expanded {
			lbl = fmt.Sprintf("Collapse Stack (%d)", stackedCount)
		}
		_, _, _ = pAppendMenuW.Call(menu, mfString, menuToggle, uintptr(unsafe.Pointer(utf16Ptr(lbl))))
	}
	if len(a.deck.shots) >= 2 && a.deck.detachedCount() > 0 {
		_, _, _ = pAppendMenuW.Call(menu, mfString, menuGather, uintptr(unsafe.Pointer(utf16Ptr(fmt.Sprintf("Gather All to Stack (%d)", len(a.deck.shots))))))
	}
	if len(a.deck.shots) > 0 {
		_, _, _ = pAppendMenuW.Call(menu, mfString, menuClearAll, uintptr(unsafe.Pointer(utf16Ptr("Close Stacked Cards"))))
	}

	_, _, _ = pAppendMenuW.Call(menu, mfSep, 0, 0)

	// Style submenu inline
	for idx, p := range render.AllPresets {
		flags := uintptr(mfString)
		if render.ParsePreset(a.cfg.DefaultPreset) == p {
			flags |= mfChecked
		}
		_, _, _ = pAppendMenuW.Call(menu, flags, uintptr(menuPresetBase+idx), uintptr(unsafe.Pointer(utf16Ptr("Default Style: "+p.Label()))))
	}

	_, _, _ = pAppendMenuW.Call(menu, mfSep, 0, 0)

	watchFlags := uintptr(mfString)
	if a.cfg.WatchClipboard {
		watchFlags |= mfChecked
	}
	_, _, _ = pAppendMenuW.Call(menu, watchFlags, menuWatchClip, uintptr(unsafe.Pointer(utf16Ptr("Auto-Catch Win+Shift+S"))))
	_, _, _ = pAppendMenuW.Call(menu, mfString, menuChangeHK, uintptr(unsafe.Pointer(utf16Ptr("Change Screenshot Hotkey..."))))
	_, _, _ = pAppendMenuW.Call(menu, mfString, menuChangeRecHK, uintptr(unsafe.Pointer(utf16Ptr("Change Record Hotkey..."))))
	_, _, _ = pAppendMenuW.Call(menu, mfString, menuOpenDir, uintptr(unsafe.Pointer(utf16Ptr("Open Screenshots Folder"))))
	_, _, _ = pAppendMenuW.Call(menu, mfString, menuOpenRecDir, uintptr(unsafe.Pointer(utf16Ptr("Open Recordings Folder"))))
	_, _, _ = pAppendMenuW.Call(menu, mfString, menuOpenCfg, uintptr(unsafe.Pointer(utf16Ptr("Open config.json"))))

	autoFlags := uintptr(mfString)
	if isAutostartEnabled() {
		autoFlags |= mfChecked
	}
	_, _, _ = pAppendMenuW.Call(menu, autoFlags, menuAutostart, uintptr(unsafe.Pointer(utf16Ptr("Start with Windows"))))

	_, _, _ = pAppendMenuW.Call(menu, mfSep, 0, 0)
	_, _, _ = pAppendMenuW.Call(menu, mfString, menuExit, uintptr(unsafe.Pointer(utf16Ptr("Exit"))))

	pt := getCursorPos()
	_, _, _ = pSetForegroundWindow.Call(a.hostHWND)
	_, _, _ = pTrackPopupMenu.Call(menu, tpmRightBtn|tpmBottomAlign, uintptr(pt.X), uintptr(pt.Y), 0, a.hostHWND, 0)
}

func hostWndProc(hwnd, umsg, wParam, lParam uintptr) uintptr {
	a := activeApp
	if a == nil {
		r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
		return r
	}

	if a.taskbarMsg != 0 && uint32(umsg) == a.taskbarMsg {
		a.trayAdded = false
		a.syncTrayIcon()
		return 0
	}

	switch umsg {
	case wmHotKey:
		if wParam == hotkeyID {
			a.triggerCapture()
		} else if wParam == recHotkeyID {
			a.triggerRecord()
		}
		return 0

	case wmStartCap:
		a.triggerCapture()
		return 0

	case wmStartRec:
		a.triggerRecord()
		return 0

	case wmRecordDone:
		if a.rec != nil {
			res := <-a.rec.resultReady
			a.rec.destroyWindows()
			a.rec = nil
			if !res.Canceled {
				if res.Err != nil {
					showFatalErrorBox("DekShot Recording Error", res.Err.Error())
				} else if res.FirstFrame != nil {
					a.deck.AddVideoRecording(res.OutPath, res.FirstFrame, res.Duration)
				}
			}
			TrimProcessMemory()
		}
		return 0

	case wmGifDone:
		a.handleGIFDone()
		TrimProcessMemory()
		return 0

	case wmClipboardUpd:
		if !a.cfg.WatchClipboard || a.capturing {
			return 0
		}
		seq := GetClipboardSeq()
		if seq == a.ignoreClipSeq {
			return 0
		}
		if owner, _, _ := pGetClipboardOwner.Call(); owner == hwnd {
			a.ignoreClipSeq = seq
			return 0
		}
		if img, ok := ReadClipboardImage(hwnd); ok {
			a.ignoreClipSeq = seq
			sig := clipImageDigest(img)
			if sig != 0 && sig == a.lastClipSig && time.Since(a.lastClipAt) < 2*time.Second {
				return 0
			}
			a.lastClipSig = sig
			a.lastClipAt = time.Now()
			a.deck.AddShot(img)
			TrimProcessMemory()
		}
		return 0

	case wmTimer:
		switch wParam {
		case timerAnimID:
			a.deck.stepAnimations()
		case timerTrayID:
			if !a.trayAdded {
				a.syncTrayIcon()
			}
			if a.trayAdded {
				_, _, _ = pKillTimer.Call(hwnd, timerTrayID)
			}
		}
		return 0

	case wmTrayIcon:
		switch lParam {
		case wmLButtonDown:
			if len(a.deck.stackedShots()) >= 2 {
				a.deck.toggleExpand()
			} else {
				a.triggerCapture()
			}
		case wmRButtonUp:
			a.showTrayMenu()
		}
		return 0

	case wmCommand:
		cmd := int(wParam & 0xFFFF)
		switch {
		case cmd == menuCapture:
			a.triggerCapture()
		case cmd == menuRecord:
			a.triggerRecord()
		case cmd == menuToggle:
			a.deck.toggleExpand()
		case cmd == menuGather:
			a.deck.GatherAll()
		case cmd == menuClearAll:
			a.deck.clearStackedShots()
		case cmd == menuWatchClip:
			a.cfg.WatchClipboard = !a.cfg.WatchClipboard
			if a.cfg.WatchClipboard {
				_, _, _ = pAddClipboardListener.Call(hwnd)
			} else {
				_, _, _ = pRemoveClipboardListener.Call(hwnd)
			}
			_ = config.Save(a.cfgPath, a.cfg)
		case cmd == menuChangeHK:
			if newSpec, ok := RunHotkeyDialog(a.cfg.Hotkey); ok {
				a.cfg.Hotkey = newSpec
				_ = config.Save(a.cfgPath, a.cfg)
				a.registerConfiguredHotkey()
				a.syncTrayIcon()
			}
		case cmd == menuChangeRecHK:
			if newSpec, ok := RunHotkeyDialog(a.cfg.RecordHotkey); ok {
				a.cfg.RecordHotkey = newSpec
				_ = config.Save(a.cfgPath, a.cfg)
				a.registerConfiguredHotkey()
				a.syncTrayIcon()
			}
		case cmd == menuOpenDir:
			_ = os.MkdirAll(a.cfg.SaveDir, 0o755)
			_, _, _ = pShellExecuteW.Call(0, uintptr(unsafe.Pointer(utf16Ptr("open"))), uintptr(unsafe.Pointer(utf16Ptr(a.cfg.SaveDir))), 0, 0, swShow)
		case cmd == menuOpenRecDir:
			recDir := a.cfg.RecordSaveDir
			if recDir == "" {
				recDir = a.cfg.SaveDir
			}
			_ = os.MkdirAll(recDir, 0o755)
			_, _, _ = pShellExecuteW.Call(0, uintptr(unsafe.Pointer(utf16Ptr("open"))), uintptr(unsafe.Pointer(utf16Ptr(recDir))), 0, 0, swShow)
		case cmd == menuOpenCfg:
			_ = config.Save(a.cfgPath, a.cfg)
			_, _, _ = pShellExecuteW.Call(0, uintptr(unsafe.Pointer(utf16Ptr("open"))), uintptr(unsafe.Pointer(utf16Ptr(a.cfgPath))), 0, 0, swShow)
		case cmd == menuAutostart:
			toggleAutostart()
		case cmd == menuExit:
			_, _, _ = pPostQuitMessage.Call(0)
		case cmd >= menuPresetBase && cmd < menuPresetBase+len(render.AllPresets):
			p := render.AllPresets[cmd-menuPresetBase]
			a.deck.setDefaultPreset(p)
		}
		return 0

	case wmDestroy:
		_, _, _ = pPostQuitMessage.Call(0)
		return 0
	}

	r, _, _ := pDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
	return r
}

func createDekShotTrayIcon() uintptr {
	type iconInfo struct {
		FIcon    int32
		XHotspot uint32
		YHotspot uint32
		HbmMask  uintptr
		HbmColor uintptr
	}
	screenDC, _, _ := pGetDC.Call(0)
	memDC, _, _ := pCreateCompatibleDC.Call(screenDC)
	colorBmp, _, _ := pCreateBitmap.Call(32, 32, 1, 32, 0)
	maskBmp, _, _ := pCreateBitmap.Call(32, 32, 1, 1, 0)
	oldBmp, _, _ := pSelectObject.Call(memDC, colorBmp)

	bgBr, _, _ := pCreateSolidBrush.Call(0x002D2727)
	bgPen, _, _ := pCreatePen.Call(0, 1, 0x0055555E)
	ob, _, _ := pSelectObject.Call(memDC, bgBr)
	op, _, _ := pSelectObject.Call(memDC, bgPen)
	_, _, _ = pRoundRect.Call(memDC, 1, 1, 31, 31, 12, 12)
	_, _, _ = pSelectObject.Call(memDC, ob)
	_, _, _ = pSelectObject.Call(memDC, op)
	_, _, _ = pDeleteObject.Call(bgBr)
	_, _, _ = pDeleteObject.Call(bgPen)

	innerBr, _, _ := pCreateSolidBrush.Call(0x00EAEAEF)
	innerPen, _, _ := pCreatePen.Call(0, 1, 0x00EAEAEF)
	oib, _, _ := pSelectObject.Call(memDC, innerBr)
	oip, _, _ := pSelectObject.Call(memDC, innerPen)
	_, _, _ = pRoundRect.Call(memDC, 9, 9, 23, 23, 5, 5)
	_, _, _ = pSelectObject.Call(memDC, oib)
	_, _, _ = pSelectObject.Call(memDC, oip)
	_, _, _ = pDeleteObject.Call(innerBr)
	_, _, _ = pDeleteObject.Call(innerPen)

	_, _, _ = pSelectObject.Call(memDC, oldBmp)
	_, _, _ = pDeleteDC.Call(memDC)
	_, _, _ = pReleaseDC.Call(0, screenDC)

	ii := iconInfo{FIcon: 1, HbmMask: maskBmp, HbmColor: colorBmp}
	hIcon, _, _ := pCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	_, _, _ = pDeleteObject.Call(colorBmp)
	_, _, _ = pDeleteObject.Call(maskBmp)
	return hIcon
}

func isAutostartEnabled() bool {
	var hKey uintptr
	r, _, _ := pRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(utf16Ptr(runRegSubKey))), 0, keyRead, uintptr(unsafe.Pointer(&hKey)))
	if r != 0 {
		return false
	}
	defer pRegCloseKey.Call(hKey)
	var typ, sz uint32
	q, _, _ := pRegQueryValueW.Call(hKey, uintptr(unsafe.Pointer(utf16Ptr(runRegValName))), 0, uintptr(unsafe.Pointer(&typ)), 0, uintptr(unsafe.Pointer(&sz)))
	return q == 0 && sz > 0
}

func toggleAutostart() {
	var hKey uintptr
	r, _, _ := pRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(utf16Ptr(runRegSubKey))), 0, keyRead|keySetValue, uintptr(unsafe.Pointer(&hKey)))
	if r != 0 {
		return
	}
	defer pRegCloseKey.Call(hKey)
	if isAutostartEnabled() {
		_, _, _ = pRegDeleteValW.Call(hKey, uintptr(unsafe.Pointer(utf16Ptr(runRegValName))))
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	absExe, _ := filepath.Abs(exe)
	val := fmt.Sprintf(`"%s"`, absExe)
	u16, err := syscall.UTF16FromString(val)
	if err != nil {
		return
	}
	_, _, _ = pRegSetValueExW.Call(hKey, uintptr(unsafe.Pointer(utf16Ptr(runRegValName))), 0, regSZ, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)*2))
}

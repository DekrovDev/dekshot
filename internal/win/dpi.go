//go:build windows

package win

import "unsafe"

// EnablePerMonitorDPI enables Per-Monitor v2 DPI awareness so screenshots and UI remain sharp across displays.
func EnablePerMonitorDPI() {
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (DPI_AWARENESS_CONTEXT)-4
	if r, _, _ := pSetProcessDpiCtx.Call(^uintptr(3)); r == 0 {
		_, _, _ = pSetProcessDPIAware.Call()
	}
}

// VirtualScreenRect returns the bounding rectangle covering all connected monitors.
func VirtualScreenRect() rect {
	x, _, _ := pGetSystemMetrics.Call(smXVirtualScreen)
	y, _, _ := pGetSystemMetrics.Call(smYVirtualScreen)
	w, _, _ := pGetSystemMetrics.Call(smCXVirtualScreen)
	h, _, _ := pGetSystemMetrics.Call(smCYVirtualScreen)
	return rect{
		Left:   int32(x),
		Top:    int32(y),
		Right:  int32(x) + int32(w),
		Bottom: int32(y) + int32(h),
	}
}

// MonitorWorkAreaFromPoint returns the work area and DPI scale factor for the monitor containing pt.
func MonitorWorkAreaFromPoint(pt point) (rect, float64) {
	// MONITOR_DEFAULTTONEAREST = 2
	packed := (uintptr(uint32(pt.Y)) << 32) | uintptr(uint32(pt.X))
	hMon, _, _ := pMonitorFromPoint.Call(packed, 2)
	if hMon != 0 {
		mi := monitorInfo{CbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
		ok, _, _ := pGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
		if ok != 0 {
			return mi.RcWork, monitorScale(hMon)
		}
	}
	vs := VirtualScreenRect()
	return vs, 1.0
}

// MonitorFullRectFromPoint returns the full monitor bounds (including taskbar) containing pt.
func MonitorFullRectFromPoint(pt point) rect {
	packed := (uintptr(uint32(pt.Y)) << 32) | uintptr(uint32(pt.X))
	hMon, _, _ := pMonitorFromPoint.Call(packed, 2)
	if hMon != 0 {
		mi := monitorInfo{CbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
		ok, _, _ := pGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
		if ok != 0 {
			return mi.RcMonitor
		}
	}
	return VirtualScreenRect()
}

func monitorScale(hMon uintptr) float64 {
	var dpiX, dpiY uint32
	// MDT_EFFECTIVE_DPI = 0
	hr, _, _ := pGetDpiForMonitor.Call(hMon, 0, uintptr(unsafe.Pointer(&dpiX)), uintptr(unsafe.Pointer(&dpiY)))
	if hr == 0 && dpiX >= 96 {
		return float64(dpiX) / 96.0
	}
	return 1.0
}

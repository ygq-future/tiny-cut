//go:build windows

package app

import (
	"syscall"
	"unsafe"
)

const (
	wmSetIcon = 0x0080
	iconSmall = 0
	iconBig   = 1
	imageIcon = 1
	lrDefault = 0x00000040 // LR_DEFAULTSIZE
)

var (
	iconKernel32      = syscall.NewLazyDLL("kernel32.dll")
	iconUser32        = syscall.NewLazyDLL("user32.dll")
	procGetModule     = iconKernel32.NewProc("GetModuleHandleW")
	procLoadImageW    = iconUser32.NewProc("LoadImageW")
	procSendMessageW  = iconUser32.NewProc("SendMessageW")
	procFindWindowExW = iconUser32.NewProc("FindWindowExW")
	procGetWindowPID  = iconUser32.NewProc("GetWindowThreadProcessId")
	procGetCurrentPID = iconKernel32.NewProc("GetCurrentProcessId")
	procGetSystemMet  = iconUser32.NewProc("GetSystemMetrics")
	smCxIcon          = uintptr(11)
	smCyIcon          = uintptr(12)
	smCxSmIcon        = uintptr(49)
	smCySmIcon        = uintptr(50)
)

// applyProcessWindowIcons loads the embedded RT_GROUP_ICON (resource ID 1) from the
// running executable and applies ICON_BIG and ICON_SMALL to all top-level windows
// owned by this process so Windows taskbar and Alt+Tab render the crisp multi-res icon.
func applyProcessWindowIcons() {
	hInst, _, _ := procGetModule.Call(0)
	if hInst == 0 {
		return
	}

	cxBig, _, _ := procGetSystemMet.Call(smCxIcon)
	cyBig, _, _ := procGetSystemMet.Call(smCyIcon)
	cxSmall, _, _ := procGetSystemMet.Call(smCxSmIcon)
	cySmall, _, _ := procGetSystemMet.Call(smCySmIcon)

	hBig, _, _ := procLoadImageW.Call(hInst, 1, imageIcon, cxBig, cyBig, lrDefault)
	hSmall, _, _ := procLoadImageW.Call(hInst, 1, imageIcon, cxSmall, cySmall, lrDefault)
	if hBig == 0 && hSmall == 0 {
		return
	}

	curPID, _, _ := procGetCurrentPID.Call()
	var hwnd uintptr
	for {
		hwnd, _, _ = procFindWindowExW.Call(0, hwnd, 0, 0)
		if hwnd == 0 {
			break
		}
		var pid uint32
		_, _, _ = procGetWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if uintptr(pid) != curPID {
			continue
		}
		if hBig != 0 {
			_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconBig, hBig)
		}
		if hSmall != 0 {
			_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, hSmall)
		}
	}
}

//go:build windows

package i18n

import (
	"syscall"
	"unsafe"
)

const localeNameMaxLength = 85

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	getUserDefaultLocaleName = kernel32.NewProc("GetUserDefaultLocaleName")
)

// DetectSystemLocale returns the Windows user's BCP-47 locale tag (e.g. "zh-CN", "en-US").
func DetectSystemLocale() string {
	buf := make([]uint16, localeNameMaxLength)
	ret, _, _ := getUserDefaultLocaleName.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if ret == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

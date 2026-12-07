//go:build windows

package app

import (
	"fmt"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	winCOINITApartmentThreaded = 0x2
	winCOINITDisableOLE1DDE    = 0x4
	winRPCChangedMode          = int32(-2147417850) // 0x80010106
)

var (
	ole32DLL                       = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx             = ole32DLL.NewProc("CoInitializeEx")
	procCoUninitialize             = ole32DLL.NewProc("CoUninitialize")
	procCoTaskMemFree              = ole32DLL.NewProc("CoTaskMemFree")
	shell32DLL                     = syscall.NewLazyDLL("shell32.dll")
	procSHParseDisplayName         = shell32DLL.NewProc("SHParseDisplayName")
	procSHOpenFolderAndSelectItems = shell32DLL.NewProc("SHOpenFolderAndSelectItems")
)

func parseItemPIDL(absPath string) (uintptr, error) {
	clean := filepath.Clean(absPath)
	utf16Path, err := syscall.UTF16PtrFromString(clean)
	if err != nil {
		return 0, fmt.Errorf("encode path %q: %w", clean, err)
	}
	var pidl uintptr
	hr, _, _ := procSHParseDisplayName.Call(
		uintptr(unsafe.Pointer(utf16Path)),
		0,
		uintptr(unsafe.Pointer(&pidl)),
		0,
		0,
	)
	if int32(hr) < 0 || pidl == 0 {
		return 0, fmt.Errorf("SHParseDisplayName(%q): HRESULT 0x%08X", clean, uint32(hr))
	}
	return pidl, nil
}

func runWithSTACOM(fn func() error) error {
	errCh := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		hr, _, _ := procCoInitializeEx.Call(0, winCOINITApartmentThreaded|winCOINITDisableOLE1DDE)
		hrCode := int32(uint32(hr))
		if hrCode < 0 && hrCode != winRPCChangedMode {
			errCh <- fmt.Errorf("CoInitializeEx: HRESULT 0x%08X", uint32(hr))
			return
		}
		if hrCode >= 0 {
			defer func() { _, _, _ = procCoUninitialize.Call() }()
		}
		errCh <- fn()
	}()
	return <-errCh
}

// revealItemWithShellAPI uses Shell32's SHOpenFolderAndSelectItems so Windows Explorer
// reuses an already-open window/tab for the parent directory and selects the item in place.
func revealItemWithShellAPI(absPath string) error {
	return runWithSTACOM(func() error {
		pidl, err := parseItemPIDL(absPath)
		if err != nil {
			return err
		}
		defer func() { _, _, _ = procCoTaskMemFree.Call(pidl) }()
		hr, _, _ := procSHOpenFolderAndSelectItems.Call(pidl, 0, 0, 0)
		if int32(hr) < 0 {
			return fmt.Errorf("SHOpenFolderAndSelectItems(%q): HRESULT 0x%08X", absPath, uint32(hr))
		}
		return nil
	})
}

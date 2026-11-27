//go:build windows

package media

import (
	"net/http"
	"net/url"
	"syscall"
	"unsafe"
)

const (
	winHTTPAccessTypeNoProxy    = 1
	winHTTPAccessTypeNamedProxy = 3
	winHTTPAutoProxyConfigURL   = 0x00000002
)

var (
	winhttpDLL                            = syscall.NewLazyDLL("winhttp.dll")
	kernel32DLL                           = syscall.NewLazyDLL("kernel32.dll")
	procWinHTTPGetIEProxyConfigForCurUser = winhttpDLL.NewProc("WinHttpGetIEProxyConfigForCurrentUser")
	procWinHTTPOpen                       = winhttpDLL.NewProc("WinHttpOpen")
	procWinHTTPSetTimeouts                = winhttpDLL.NewProc("WinHttpSetTimeouts")
	procWinHTTPGetProxyForURL             = winhttpDLL.NewProc("WinHttpGetProxyForUrl")
	procWinHTTPCloseHandle                = winhttpDLL.NewProc("WinHttpCloseHandle")
	procGlobalFree                        = kernel32DLL.NewProc("GlobalFree")
)

type winHTTPCurrentUserIEProxyConfig struct {
	AutoDetect    int32
	_             uint32
	AutoConfigURL *uint16
	Proxy         *uint16
	ProxyBypass   *uint16
}

type winHTTPAutoProxyOptions struct {
	Flags                 uint32
	AutoDetectFlags       uint32
	AutoConfigURL         *uint16
	Reserved              uintptr
	ReservedLength        uint32
	AutoLogonIfChallenged int32
}

type winHTTPProxyInfo struct {
	AccessType  uint32
	_           uint32
	Proxy       *uint16
	ProxyBypass *uint16
}

func resolveOSProxy(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}

	var cfg winHTTPCurrentUserIEProxyConfig
	r1, _, _ := procWinHTTPGetIEProxyConfigForCurUser.Call(uintptr(unsafe.Pointer(&cfg)))
	if r1 == 0 {
		return nil, nil
	}
	defer freeWinHTTPString(cfg.AutoConfigURL)
	defer freeWinHTTPString(cfg.Proxy)
	defer freeWinHTTPString(cfg.ProxyBypass)

	proxyStr := utf16PtrToString(cfg.Proxy)
	bypassStr := utf16PtrToString(cfg.ProxyBypass)
	if proxyStr != "" {
		if shouldBypassWindowsProxy(bypassStr, req.URL) {
			return nil, nil
		}
		return parseWindowsProxyServer(proxyStr, req.URL.Scheme)
	}

	pacURL := utf16PtrToString(cfg.AutoConfigURL)
	if pacURL == "" {
		return nil, nil
	}

	return resolveWinHTTPPACProxy(req.URL, cfg.AutoConfigURL)
}

func resolveWinHTTPPACProxy(targetURL *url.URL, pacURLPtr *uint16) (*url.URL, error) {
	uaPtr, err := syscall.UTF16PtrFromString("tiny-cut/1.0")
	if err != nil {
		return nil, nil
	}
	targetPtr, err := syscall.UTF16PtrFromString(targetURL.String())
	if err != nil {
		return nil, nil
	}

	session, _, _ := procWinHTTPOpen.Call(
		uintptr(unsafe.Pointer(uaPtr)),
		winHTTPAccessTypeNoProxy,
		0,
		0,
		0,
	)
	if session == 0 {
		return nil, nil
	}
	defer func() {
		_, _, _ = procWinHTTPCloseHandle.Call(session)
	}()

	_, _, _ = procWinHTTPSetTimeouts.Call(session, 2000, 2000, 2000, 2000)

	opts := winHTTPAutoProxyOptions{
		Flags:                 winHTTPAutoProxyConfigURL,
		AutoConfigURL:         pacURLPtr,
		AutoLogonIfChallenged: 1,
	}
	var info winHTTPProxyInfo
	ok, _, _ := procWinHTTPGetProxyForURL.Call(
		session,
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(unsafe.Pointer(&opts)),
		uintptr(unsafe.Pointer(&info)),
	)
	if ok == 0 {
		return nil, nil
	}
	defer freeWinHTTPString(info.Proxy)
	defer freeWinHTTPString(info.ProxyBypass)

	if info.AccessType != winHTTPAccessTypeNamedProxy {
		return nil, nil
	}
	proxyStr := utf16PtrToString(info.Proxy)
	bypassStr := utf16PtrToString(info.ProxyBypass)
	if proxyStr == "" || shouldBypassWindowsProxy(bypassStr, targetURL) {
		return nil, nil
	}
	return parseWindowsProxyServer(proxyStr, targetURL.Scheme)
}

func freeWinHTTPString(p *uint16) {
	if p != nil {
		_, _, _ = procGlobalFree.Call(uintptr(unsafe.Pointer(p)))
	}
}

func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	const maxUTF16Len = 4096
	slice := unsafe.Slice(p, maxUTF16Len)
	n := 0
	for n < maxUTF16Len && slice[n] != 0 {
		n++
	}
	return syscall.UTF16ToString(slice[:n])
}

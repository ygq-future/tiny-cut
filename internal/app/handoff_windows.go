package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	winSynchronize    = 0x00100000
	winWaitObject0    = 0x00000000
	winWaitTimeout    = 0x00000102
	updateHandoffWait = 15 * time.Second
	cleanupRetryCount = 10
	cleanupRetryDelay = 150 * time.Millisecond
)

var (
	kernel32DLL          = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess      = kernel32DLL.NewProc("OpenProcess")
	procWaitForSingleObj = kernel32DLL.NewProc("WaitForSingleObject")
)

// HandleUpdateHandoff waits for an exiting prior process PID (if specified) before
// removing the `.old` backup binary from an in-place self-update, plus any stale `<exe>.old`.
// This runs before RequestSingleInstanceLock so the new process cleanly takes over the lock.
func HandleUpdateHandoff(waitPID int, cleanupOld string) {
	if waitPID > 0 && waitPID != os.Getpid() {
		waitForProcessExit(waitPID, updateHandoffWait)
	}

	if strings.TrimSpace(cleanupOld) != "" {
		removeWithRetry(cleanupOld, cleanupRetryCount, cleanupRetryDelay)
	}

	if exePath, err := os.Executable(); err == nil && exePath != "" {
		staleOld := exePath + ".old"
		if !strings.EqualFold(filepath.Clean(staleOld), filepath.Clean(cleanupOld)) {
			_ = os.Remove(staleOld)
		}
	}
}

func waitForProcessExit(pid int, timeout time.Duration) {
	if pid <= 0 {
		return
	}
	handle, _, _ := procOpenProcess.Call(uintptr(winSynchronize), 0, uintptr(uint32(pid)))
	if handle == 0 {
		return
	}
	defer func() {
		_ = syscall.CloseHandle(syscall.Handle(handle))
	}()

	ms := uintptr(timeout.Milliseconds())
	r1, _, _ := procWaitForSingleObj.Call(handle, ms)
	if r1 != winWaitObject0 && r1 != winWaitTimeout {
		time.Sleep(150 * time.Millisecond)
	}
}

func removeWithRetry(path string, attempts int, delay time.Duration) {
	for i := range max(attempts, 1) {
		err := os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return
		}
		if i+1 < attempts {
			time.Sleep(delay)
		}
	}
}

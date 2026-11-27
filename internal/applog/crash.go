package applog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"
)

const (
	crashLatestName      = "crash-latest.log"
	crashArchivePrefix   = "crash-"
	crashArchiveSuffix   = ".log"
	sessionMarkerName    = ".session.active"
	defaultMaxCrashFiles = 5
)

// Recover captures any panic in the calling goroutine, logs the panic value and stack trace,
// and flushes the log file so background worker panics are always diagnosable.
func Recover(component string) {
	r := recover()
	if r == nil {
		return
	}
	Error("panic recovered",
		"component", component,
		"panic", fmt.Sprintf("%v", r),
		"stack", string(debug.Stack()),
	)
	Sync()
}

// RecoverAndRethrow logs and flushes any panic in the calling goroutine before re-panicking,
// preserving standard fatal crash output while ensuring a structured log entry is written.
func RecoverAndRethrow(component string) {
	r := recover()
	if r == nil {
		return
	}
	Error("fatal panic",
		"component", component,
		"panic", fmt.Sprintf("%v", r),
		"stack", string(debug.Stack()),
	)
	Sync()
	panic(r)
}

func archivePreviousCrash(logsDir string, maxCrash int) (archivedName string, size int64, err error) {
	latestPath := filepath.Join(logsDir, crashLatestName)
	info, statErr := os.Stat(latestPath)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return "", 0, nil
		}
		return "", 0, statErr
	}
	if info.Size() == 0 {
		_ = os.Remove(latestPath)
		return "", 0, nil
	}

	stamp := info.ModTime().Format("20060102-150405")
	archiveName := fmt.Sprintf("%s%s%s", crashArchivePrefix, stamp, crashArchiveSuffix)
	archivePath := filepath.Join(logsDir, archiveName)
	if _, err := os.Stat(archivePath); err == nil {
		archiveName = fmt.Sprintf("%s%s-%d%s", crashArchivePrefix, stamp, time.Now().UnixNano()%10000, crashArchiveSuffix)
		archivePath = filepath.Join(logsDir, archiveName)
	}

	if err := os.Rename(latestPath, archivePath); err != nil {
		return "", 0, err
	}
	if pruneErr := PruneFilesByPrefix(logsDir, crashArchivePrefix, crashArchiveSuffix, maxCrash); pruneErr != nil {
		return archiveName, info.Size(), pruneErr
	}
	return archiveName, info.Size(), nil
}

func enableCrashOutput(logsDir string) error {
	latestPath := filepath.Join(logsDir, crashLatestName)
	f, err := os.OpenFile(latestPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	setErr := debug.SetCrashOutput(f, debug.CrashOptions{})
	closeErr := f.Close()
	if setErr != nil {
		return setErr
	}
	return closeErr
}

func removeEmptyCrashLatest(logsDir string) {
	latestPath := filepath.Join(logsDir, crashLatestName)
	info, err := os.Stat(latestPath)
	if err == nil && info.Size() == 0 {
		_ = os.Remove(latestPath)
	}
}

func checkPreviousDirtySession(logsDir string) (string, bool) {
	markerPath := filepath.Join(logsDir, sessionMarkerName)
	raw, err := os.ReadFile(markerPath)
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(raw)), true
}

func writeActiveSessionMarker(logsDir, version string, portable bool) error {
	markerPath := filepath.Join(logsDir, sessionMarkerName)
	payload := fmt.Sprintf("pid=%d version=%s portable=%t started_at=%s\n",
		os.Getpid(),
		version,
		portable,
		time.Now().Format(time.RFC3339),
	)
	return os.WriteFile(markerPath, []byte(payload), 0o644)
}

func removeActiveSessionMarker(logsDir string) {
	_ = os.Remove(filepath.Join(logsDir, sessionMarkerName))
}

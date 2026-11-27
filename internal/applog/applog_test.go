package applog

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRotatingWriter_RotatesAndCapsBackups(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "tiny-cut.log")

	w, err := NewRotatingWriter(logPath, 64, 3)
	if err != nil {
		t.Fatalf("NewRotatingWriter failed: %v", err)
	}
	defer func() {
		_ = w.Close()
	}()

	line := strings.Repeat("A", 40) + "\n"
	for range 12 {
		if _, writeErr := w.Write([]byte(line)); writeErr != nil {
			t.Fatalf("Write failed: %v", writeErr)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) > 4 {
		t.Fatalf("expected at most 4 files (active + 3 backups), got %d (%v)", len(entries), entries)
	}
	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("expected active log file %q to exist: %v", logPath, err)
	}
	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Fatalf("expected backup .1 to exist: %v", err)
	}
	if _, err := os.Stat(logPath + ".4"); !os.IsNotExist(err) {
		t.Fatalf("expected backup .4 to be pruned, got err=%v", err)
	}
}

func TestInit_DirtyExitAndCrashArchiveLifecycle(t *testing.T) {
	logsDir := t.TempDir()

	// Seed a previous dirty session marker and a non-empty crash-latest.log plus 5 old crashes.
	if err := os.WriteFile(filepath.Join(logsDir, sessionMarkerName), []byte("pid=999 version=0.0.9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logsDir, crashLatestName), []byte("fatal runtime panic\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		name := filepath.Join(logsDir, "crash-20260101-00000"+string(rune('1'+i))+".log")
		if err := os.WriteFile(name, []byte("old crash"), 0o644); err != nil {
			t.Fatal(err)
		}
		ts := time.Date(2026, 1, 1, 0, 0, i+1, 0, time.UTC)
		_ = os.Chtimes(name, ts, ts)
	}

	sess, err := Init(Options{
		LogsDir:            logsDir,
		AppVersion:         "0.1.0",
		Portable:           true,
		MaxCrashFiles:      3,
		DisableCrashOutput: true,
	})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	Info("hello diagnostic", "key", "value")
	func() {
		defer Recover("test.worker")
		panic("boom in worker")
	}()

	if err := sess.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Active session marker should be removed on clean Close.
	if _, err := os.Stat(filepath.Join(logsDir, sessionMarkerName)); !os.IsNotExist(err) {
		t.Fatalf("expected session marker to be removed on close, got err=%v", err)
	}

	// crash-latest.log should have been archived and crash-*.log capped at 3.
	if _, err := os.Stat(filepath.Join(logsDir, crashLatestName)); !os.IsNotExist(err) {
		t.Fatalf("expected crash-latest.log to be archived, got err=%v", err)
	}
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		t.Fatal(err)
	}
	crashCount := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), crashArchivePrefix) && strings.HasSuffix(e.Name(), crashArchiveSuffix) {
			crashCount++
		}
	}
	if crashCount != 3 {
		t.Fatalf("expected 3 retained crash archives, got %d", crashCount)
	}

	raw, err := os.ReadFile(filepath.Join(logsDir, mainLogFileName))
	if err != nil {
		t.Fatal(err)
	}
	logText := string(raw)
	for _, expected := range []string{
		"previous session fatal crash detected",
		"previous session did not exit cleanly",
		"hello diagnostic",
		"panic recovered",
		"boom in worker",
	} {
		if !strings.Contains(logText, expected) {
			t.Fatalf("expected log to contain %q; got:\n%s", expected, logText)
		}
	}
}

func TestWatchdog_DetectsFreezeRecoveryAndRespectsPause(t *testing.T) {
	logsDir := t.TempDir()
	sess, err := Init(Options{
		LogsDir:            logsDir,
		AppVersion:         "0.1.0",
		DisableCrashOutput: true,
	})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() {
		_ = sess.Close()
	}()

	var mu sync.Mutex
	unblockCh := make(chan struct{})
	paused := false

	wd := StartWatchdog(WatchdogOptions{
		Interval:  15 * time.Millisecond,
		Threshold: 35 * time.Millisecond,
		Cooldown:  200 * time.Millisecond,
		StackDumper: func() string {
			return "goroutine 1 [running]:\nmain.stall()"
		},
		Dispatch: func(fn func()) {
			mu.Lock()
			ch := unblockCh
			isPaused := paused
			mu.Unlock()
			if isPaused {
				return
			}
			go func() {
				<-ch
				fn()
			}()
		},
	})
	defer wd.Stop()

	// Pause first: even if Dispatch never acks while paused, no freeze error should be logged.
	mu.Lock()
	paused = true
	mu.Unlock()
	wd.Pause()
	time.Sleep(80 * time.Millisecond)

	rawBefore, err := os.ReadFile(filepath.Join(logsDir, mainLogFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawBefore), "ui thread freeze detected") {
		t.Fatalf("watchdog logged freeze while paused:\n%s", string(rawBefore))
	}

	// Resume with blocked dispatch -> should detect freeze.
	mu.Lock()
	paused = false
	mu.Unlock()
	wd.Resume()

	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		raw, _ := os.ReadFile(filepath.Join(logsDir, mainLogFileName))
		if strings.Contains(string(raw), "ui thread freeze detected") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Unblock dispatch -> should log recovery.
	close(unblockCh)
	mu.Lock()
	unblockCh = make(chan struct{})
	close(unblockCh)
	mu.Unlock()

	deadline = time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		raw, _ := os.ReadFile(filepath.Join(logsDir, mainLogFileName))
		if strings.Contains(string(raw), "ui thread recovered") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	wd.Stop()

	rawAfter, err := os.ReadFile(filepath.Join(logsDir, mainLogFileName))
	if err != nil {
		t.Fatal(err)
	}
	text := string(rawAfter)
	if !strings.Contains(text, "ui thread freeze detected") {
		t.Fatalf("expected freeze detection log; got:\n%s", text)
	}
	if !strings.Contains(text, "main.stall()") {
		t.Fatalf("expected stack dump in freeze log; got:\n%s", text)
	}
	if !strings.Contains(text, "ui thread recovered") {
		t.Fatalf("expected recovery log; got:\n%s", text)
	}
}

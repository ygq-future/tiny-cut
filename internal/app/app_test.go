package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"tiny-cut/internal/i18n"
)

func TestMetadataVersionString(t *testing.T) {
	meta := NewMetadata()
	if meta.Name != Name {
		t.Fatalf("expected Name %q, got %q", Name, meta.Name)
	}
	if meta.Version == "" {
		t.Fatal("expected non-empty Version")
	}
	expected := Name + " v" + meta.Version
	if got := meta.VersionString(); got != expected {
		t.Fatalf("expected VersionString %q, got %q", expected, got)
	}
}

func TestDefaultWindowOptions(t *testing.T) {
	meta := NewMetadata()
	if meta.DisplayName != DisplayName {
		t.Fatalf("expected DisplayName %q, got %q", DisplayName, meta.DisplayName)
	}
	opts := DefaultWindowOptions(meta)
	if opts.Title != DisplayName {
		t.Fatalf("expected Title %q, got %q", DisplayName, opts.Title)
	}
	if opts.MinWidth != 1024 || opts.MinHeight != 640 {
		t.Fatalf("expected minimum size 1024x640, got %dx%d", opts.MinWidth, opts.MinHeight)
	}
	if opts.Content == nil {
		t.Fatal("expected non-nil native UI Content")
	}
}

type fakeWindowPresenter struct {
	minimized bool
	calls     []string
}

func (f *fakeWindowPresenter) IsMinimized() bool { return f.minimized }
func (f *fakeWindowPresenter) Restore()          { f.calls = append(f.calls, "restore") }
func (f *fakeWindowPresenter) Show()             { f.calls = append(f.calls, "show") }
func (f *fakeWindowPresenter) Focus()            { f.calls = append(f.calls, "focus") }

func TestPresentWindow(t *testing.T) {
	presentWindow(nil)

	normal := &fakeWindowPresenter{}
	presentWindow(normal)
	if !slices.Equal(normal.calls, []string{"show", "focus"}) {
		t.Fatalf("normal window calls = %v, want [show focus]", normal.calls)
	}

	minimized := &fakeWindowPresenter{minimized: true}
	presentWindow(minimized)
	if !slices.Equal(minimized.calls, []string{"restore", "show", "focus"}) {
		t.Fatalf("minimized window calls = %v, want [restore show focus]", minimized.calls)
	}
}

func TestSingleInstanceHelperProcess(_ *testing.T) {
	if os.Getenv("TINYCUT_TEST_SINGLE_INSTANCE") != "1" {
		return
	}
	configureAppIdentity(Metadata{
		Name:    os.Getenv("TINYCUT_TEST_APP_NAME"),
		Version: Version,
	})
	if !mygo.App.RequestSingleInstanceLock() {
		fmt.Println("blocked")
		return
	}
	fmt.Println("acquired")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestSingleInstanceLockBlocksSecondProcess(t *testing.T) {
	appName := fmt.Sprintf("tiny-cut-test-%d-%d", os.Getpid(), time.Now().UnixNano())
	env := append(os.Environ(),
		"TINYCUT_TEST_SINGLE_INSTANCE=1",
		"TINYCUT_TEST_APP_NAME="+appName,
	)

	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stdin pipe: %v", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		t.Fatalf("create stdout pipe: %v", err)
	}

	first := exec.Command(os.Args[0], "-test.run=^TestSingleInstanceHelperProcess$")
	first.Env = env
	first.Stdin = inR
	first.Stdout = outW
	first.Stderr = os.Stderr
	if err := first.Start(); err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		t.Fatalf("start first instance: %v", err)
	}
	_ = inR.Close()
	_ = outW.Close()

	firstExited := make(chan struct{})
	var firstWaitErr error
	go func() {
		firstWaitErr = first.Wait()
		close(firstExited)
	}()

	t.Cleanup(func() {
		_ = inW.Close()
		_ = outR.Close()
		select {
		case <-firstExited:
		case <-time.After(2 * time.Second):
			if first.Process != nil {
				_ = first.Process.Kill()
			}
			<-firstExited
		}
	})

	acquiredCh := make(chan string, 1)
	go func() {
		sent := false
		scanner := bufio.NewScanner(outR)
		for scanner.Scan() {
			if sent {
				continue
			}
			line := strings.TrimSpace(scanner.Text())
			if line == "acquired" || line == "blocked" {
				acquiredCh <- line
				sent = true
			}
		}
		if err := scanner.Err(); err != nil && !sent {
			acquiredCh <- err.Error()
			return
		}
		if !sent {
			acquiredCh <- ""
		}
	}()

	select {
	case got := <-acquiredCh:
		if got != "acquired" {
			t.Fatalf("first instance state = %q, want %q", got, "acquired")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for first instance to acquire single-instance lock")
	}

	secondCtx, secondCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer secondCancel()
	second := exec.CommandContext(secondCtx, os.Args[0], "-test.run=^TestSingleInstanceHelperProcess$")
	second.Env = env
	secondOut, err := second.CombinedOutput()
	if err != nil {
		t.Fatalf("second instance exited with error: %v\noutput:\n%s", err, secondOut)
	}
	if !strings.Contains(string(secondOut), "blocked") {
		t.Fatalf("second instance output = %q, expected %q", string(secondOut), "blocked")
	}

	_ = inW.Close()
	select {
	case <-firstExited:
		if firstWaitErr != nil {
			t.Fatalf("first instance failed on exit: %v", firstWaitErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for first instance to exit")
	}

	thirdCtx, thirdCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer thirdCancel()
	third := exec.CommandContext(thirdCtx, os.Args[0], "-test.run=^TestSingleInstanceHelperProcess$")
	third.Env = env
	third.Stdin = strings.NewReader("")
	thirdOut, err := third.CombinedOutput()
	if err != nil {
		t.Fatalf("third instance exited with error: %v\noutput:\n%s", err, thirdOut)
	}
	if !strings.Contains(string(thirdOut), "acquired") {
		t.Fatalf("third instance output = %q, expected %q after first exited", string(thirdOut), "acquired")
	}
}

func TestBuildTrayMenuIncludesSettings(t *testing.T) {
	for _, lang := range []i18n.Language{i18n.LangZhCN, i18n.LangEnUS} {
		var showCalls, settingsCalls, quitCalls int
		menu := buildTrayMenu(
			lang,
			func() { showCalls++ },
			func() { settingsCalls++ },
			func() { quitCalls++ },
		)
		items := menu.Items()
		if len(items) != 4 {
			t.Fatalf("lang=%q expected 4 tray menu items (Show, Settings, Separator, Quit), got %d", lang, len(items))
		}
		if items[0].Label != i18n.T(lang, i18n.KeyTrayShow) {
			t.Fatalf("lang=%q item[0] label = %q, want %q", lang, items[0].Label, i18n.T(lang, i18n.KeyTrayShow))
		}
		if items[1].Label != i18n.T(lang, i18n.KeyTraySettings) {
			t.Fatalf("lang=%q item[1] label = %q, want %q", lang, items[1].Label, i18n.T(lang, i18n.KeyTraySettings))
		}
		if items[2].Type != mygo.MenuItemSeparator {
			t.Fatalf("lang=%q expected item[2] to be separator", lang)
		}
		if items[3].Label != i18n.T(lang, i18n.KeyTrayQuit) {
			t.Fatalf("lang=%q item[3] label = %q, want %q", lang, items[3].Label, i18n.T(lang, i18n.KeyTrayQuit))
		}

		items[1].Click(items[1], nil)
		if settingsCalls != 1 || showCalls != 0 || quitCalls != 0 {
			t.Fatalf("lang=%q unexpected click counts after settings click: show=%d settings=%d quit=%d",
				lang, showCalls, settingsCalls, quitCalls)
		}
	}
}

func TestHandleUpdateHandoff_WaitsAndRemovesBackup(t *testing.T) {
	dir := t.TempDir()
	backupPath := filepath.Join(dir, "tiny-cut.exe.old")
	if err := os.WriteFile(backupPath, []byte("old-exe"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Spawn a short-lived helper process that exits cleanly, then verify HandleUpdateHandoff
	// waits for it and removes the .old backup file.
	cmd := exec.Command(os.Args[0], "-test.run=^TestSingleInstanceHelperProcess$")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper process: %v", err)
	}
	pid := cmd.Process.Pid
	HandleUpdateHandoff(pid, backupPath)
	_ = cmd.Wait()

	if _, err := os.Stat(backupPath); !os.IsNotExist(err) {
		t.Fatalf("expected backup file %q to be removed by HandleUpdateHandoff, got err=%v", backupPath, err)
	}
}

func TestRevealPath_ShellPrimaryAndFallback(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(target, []byte("mp4"), 0o644); err != nil {
		t.Fatal(err)
	}

	var shellCalls, fallbackCalls []string
	if err := revealPath(filepath.Join(dir, "missing.mp4"), func(p string) error {
		shellCalls = append(shellCalls, p)
		return nil
	}, func(p string) {
		fallbackCalls = append(fallbackCalls, p)
	}); err == nil {
		t.Fatal("expected error for missing path")
	}
	if len(shellCalls) != 0 || len(fallbackCalls) != 0 {
		t.Fatalf("expected no reveal calls for missing path, got shell=%v fallback=%v", shellCalls, fallbackCalls)
	}

	if err := revealPath(target, func(p string) error {
		shellCalls = append(shellCalls, p)
		return nil
	}, func(p string) {
		fallbackCalls = append(fallbackCalls, p)
	}); err != nil {
		t.Fatalf("revealPath failed: %v", err)
	}
	if len(shellCalls) != 1 || shellCalls[0] != target || len(fallbackCalls) != 0 {
		t.Fatalf("expected primary shell reveal only, got shell=%v fallback=%v", shellCalls, fallbackCalls)
	}

	shellCalls = nil
	if err := revealPath(target, func(p string) error {
		shellCalls = append(shellCalls, p)
		return fmt.Errorf("shell busy")
	}, func(p string) {
		fallbackCalls = append(fallbackCalls, p)
	}); err != nil {
		t.Fatalf("revealPath fallback failed: %v", err)
	}
	if len(shellCalls) != 1 || len(fallbackCalls) != 1 || fallbackCalls[0] != target {
		t.Fatalf("expected fallback after shell error, got shell=%v fallback=%v", shellCalls, fallbackCalls)
	}
}

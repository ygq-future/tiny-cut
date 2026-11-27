package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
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

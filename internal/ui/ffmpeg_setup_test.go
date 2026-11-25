package ui

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/ui/theme"
)

func buildTestZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"ffmpeg-essentials/bin/ffmpeg.exe":  "FFMPEG",
		"ffmpeg-essentials/bin/ffprobe.exe": "FFPROBE",
		"ffmpeg-essentials/README.txt":      "IGNORED",
	} {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFFmpegSetupUI_CopyWingetAndOpenDir(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), "bin")
	var openedDir string

	state := NewFFmpegSetupState(media.Binaries{}, FFmpegSetupConfig{
		BinDir: binDir,
		OpenDir: func(dir string) error {
			openedDir = dir
			return nil
		},
		Discover: func() media.Binaries { return media.Binaries{} },
	})

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		RenderFFmpegSetup(c, state, theme.Resolve(theme.ModeDark, true), i18n.LangZhCN)
	}, 960, 640)

	if !tester.HasText("需要 FFmpeg 媒体引擎") {
		t.Fatal("expected missing FFmpeg guide title")
	}

	if err := tester.Click("复制 winget 命令"); err != nil {
		t.Fatalf("click copy winget failed: %v", err)
	}
	if got := tester.Clipboard(); got != media.WingetInstallCommand {
		t.Fatalf("expected clipboard %q, got %q", media.WingetInstallCommand, got)
	}

	if err := tester.Click("打开 bin 目录"); err != nil {
		t.Fatalf("click open bin dir failed: %v", err)
	}
	if openedDir != binDir {
		t.Fatalf("expected OpenDir %q, got %q", binDir, openedDir)
	}
}

func TestFFmpegSetupUI_OneClickDownloadTransitionsToReady(t *testing.T) {
	zipBytes := buildTestZip(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(zipBytes)
	}))
	defer srv.Close()

	binDir := filepath.Join(t.TempDir(), "bin")
	readyCh := make(chan media.Binaries, 1)

	state := NewFFmpegSetupState(media.Binaries{}, FFmpegSetupConfig{
		BinDir: binDir,
		Discover: func() media.Binaries {
			return media.DiscoverBinaries(media.DiscoverOptions{
				AppDataBinDir: binDir,
				LookPath:      func(string) (string, error) { return "", errors.New("not in path") },
				Verify:        func(string) error { return nil },
			})
		},
		Download: func(ctx context.Context, onProgress func(media.DownloadProgress)) error {
			return media.DownloadEssentials(ctx, media.DownloadOptions{
				URL:        srv.URL,
				DestDir:    binDir,
				HTTPClient: srv.Client(),
				OnProgress: onProgress,
			})
		},
		OnReady: func(bins media.Binaries) {
			readyCh <- bins
		},
	})

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		if state.Ready() {
			mygoui.Text(c, "MAIN_WORKSPACE_READY")
			return
		}
		RenderFFmpegSetup(c, state, theme.Resolve(theme.ModeDark, true), i18n.LangZhCN)
	}, 960, 640)

	if err := tester.Click("一键下载 FFmpeg"); err != nil {
		t.Fatalf("click download failed: %v", err)
	}

	select {
	case bins := <-readyCh:
		if !bins.Ready() {
			t.Fatal("expected OnReady binaries to be ready")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for download and redetect to complete")
	}

	tester.Frame()
	if !tester.HasText("MAIN_WORKSPACE_READY") {
		t.Fatal("expected view to transition to main workspace after download")
	}

	if _, err := os.Stat(filepath.Join(binDir, media.FFmpegBinaryName)); err != nil {
		t.Fatalf("expected ffmpeg.exe in binDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(binDir, media.FFprobeBinaryName)); err != nil {
		t.Fatalf("expected ffprobe.exe in binDir: %v", err)
	}
}

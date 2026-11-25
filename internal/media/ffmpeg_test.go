package media

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func createDummyFile(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDiscoverBinaries_PriorityOrder(t *testing.T) {
	tmp := t.TempDir()
	pathDir := filepath.Join(tmp, "sys-path")
	exeDir := filepath.Join(tmp, "exe")
	appDataBinDir := filepath.Join(tmp, "appdata", "bin")

	pathFFmpeg := createDummyFile(t, filepath.Join(pathDir, FFmpegBinaryName))
	pathFFprobe := createDummyFile(t, filepath.Join(pathDir, FFprobeBinaryName))
	exeFFmpeg := createDummyFile(t, filepath.Join(exeDir, "bin", FFmpegBinaryName))
	exeFFprobe := createDummyFile(t, filepath.Join(exeDir, "bin", FFprobeBinaryName))
	appFFmpeg := createDummyFile(t, filepath.Join(appDataBinDir, FFmpegBinaryName))
	appFFprobe := createDummyFile(t, filepath.Join(appDataBinDir, FFprobeBinaryName))

	alwaysOK := func(string) error { return nil }

	// 1. System PATH wins when available.
	bins := DiscoverBinaries(DiscoverOptions{
		ExeDir:        exeDir,
		AppDataBinDir: appDataBinDir,
		LookPath: func(file string) (string, error) {
			if file == FFmpegBinaryName {
				return pathFFmpeg, nil
			}
			return pathFFprobe, nil
		},
		Verify: alwaysOK,
	})
	if !bins.Ready() {
		t.Fatal("expected Ready()=true")
	}
	if bins.FFmpeg != pathFFmpeg || bins.FFmpegSource != SourcePath {
		t.Fatalf("expected PATH ffmpeg %q, got %q (%s)", pathFFmpeg, bins.FFmpeg, bins.FFmpegSource)
	}
	if bins.FFprobe != pathFFprobe || bins.FFprobeSource != SourcePath {
		t.Fatalf("expected PATH ffprobe %q, got %q (%s)", pathFFprobe, bins.FFprobe, bins.FFprobeSource)
	}

	// 2. <exe-dir>\bin wins when PATH fails.
	bins = DiscoverBinaries(DiscoverOptions{
		ExeDir:        exeDir,
		AppDataBinDir: appDataBinDir,
		LookPath:      func(string) (string, error) { return "", errors.New("not found") },
		Verify:        alwaysOK,
	})
	if bins.FFmpeg != exeFFmpeg || bins.FFmpegSource != SourceExeBin {
		t.Fatalf("expected exe-bin ffmpeg %q, got %q (%s)", exeFFmpeg, bins.FFmpeg, bins.FFmpegSource)
	}
	if bins.FFprobe != exeFFprobe || bins.FFprobeSource != SourceExeBin {
		t.Fatalf("expected exe-bin ffprobe %q, got %q (%s)", exeFFprobe, bins.FFprobe, bins.FFprobeSource)
	}

	// 3. <AppDataDir>\bin wins when PATH and <exe-dir>\bin fail verification.
	bins = DiscoverBinaries(DiscoverOptions{
		ExeDir:        exeDir,
		AppDataBinDir: appDataBinDir,
		LookPath:      func(string) (string, error) { return "", errors.New("not found") },
		Verify: func(p string) error {
			if p == exeFFmpeg || p == exeFFprobe {
				return errors.New("corrupt binary")
			}
			return nil
		},
	})
	if bins.FFmpeg != appFFmpeg || bins.FFmpegSource != SourceAppDataBin {
		t.Fatalf("expected appdata-bin ffmpeg %q, got %q (%s)", appFFmpeg, bins.FFmpeg, bins.FFmpegSource)
	}
	if bins.FFprobe != appFFprobe || bins.FFprobeSource != SourceAppDataBin {
		t.Fatalf("expected appdata-bin ffprobe %q, got %q (%s)", appFFprobe, bins.FFprobe, bins.FFprobeSource)
	}
}

func buildMockEssentialsZip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDownloadEssentials_ExtractsOnlyFFmpegAndFFprobe(t *testing.T) {
	zipData := buildMockEssentialsZip(t, map[string][]byte{
		"ffmpeg-7.1-essentials_build/README.txt":      []byte("readme"),
		"ffmpeg-7.1-essentials_build/bin/ffmpeg.exe":  []byte("FAKE_FFMPEG_BINARY"),
		"ffmpeg-7.1-essentials_build/bin/ffprobe.exe": []byte("FAKE_FFPROBE_BINARY"),
		"ffmpeg-7.1-essentials_build/bin/ffplay.exe":  []byte("SHOULD_NOT_EXTRACT"),
		"ffmpeg-7.1-essentials_build/doc/ffmpeg.html": []byte("<html></html>"),
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(zipData)
	}))
	defer srv.Close()

	destDir := filepath.Join(t.TempDir(), "bin")
	var progressCount atomic.Int32

	err := DownloadEssentials(context.Background(), DownloadOptions{
		URL:        srv.URL,
		DestDir:    destDir,
		HTTPClient: srv.Client(),
		OnProgress: func(_ DownloadProgress) {
			progressCount.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("DownloadEssentials failed: %v", err)
	}
	if progressCount.Load() == 0 {
		t.Fatal("expected at least one progress callback")
	}

	entries, err := os.ReadDir(destDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected exactly 2 files in destDir, got %d: %v", len(entries), names)
	}

	gotFFmpeg, err := os.ReadFile(filepath.Join(destDir, FFmpegBinaryName))
	if err != nil || string(gotFFmpeg) != "FAKE_FFMPEG_BINARY" {
		t.Fatalf("unexpected ffmpeg.exe content: %q (err=%v)", string(gotFFmpeg), err)
	}
	gotFFprobe, err := os.ReadFile(filepath.Join(destDir, FFprobeBinaryName))
	if err != nil || string(gotFFprobe) != "FAKE_FFPROBE_BINARY" {
		t.Fatalf("unexpected ffprobe.exe content: %q (err=%v)", string(gotFFprobe), err)
	}
}

func TestDownloadEssentials_CancelCleansTempFiles(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		chunk := bytes.Repeat([]byte("A"), 16*1024)
		for i := range 100 {
			select {
			case <-r.Context().Done():
				return
			default:
				_, _ = w.Write(chunk)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				if i == 2 {
					cancel()
				}
			}
		}
	}))
	defer srv.Close()

	destDir := filepath.Join(t.TempDir(), "bin")
	err := DownloadEssentials(ctx, DownloadOptions{
		URL:        srv.URL,
		DestDir:    destDir,
		HTTPClient: srv.Client(),
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	entries, readErr := os.ReadDir(destDir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("expected destDir to be clean after cancel, found %d leftover files", len(entries))
	}
}

func TestDownloadEssentials_HTTPErrorReturnsReadableMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	err := DownloadEssentials(context.Background(), DownloadOptions{
		URL:        srv.URL,
		DestDir:    filepath.Join(t.TempDir(), "bin"),
		HTTPClient: srv.Client(),
	})
	if err == nil {
		t.Fatal("expected error for HTTP 503")
	}
	msg := FormatUserError(err)
	if !strings.Contains(msg, "503") {
		t.Fatalf("expected readable Chinese error containing status code, got %q", msg)
	}
}

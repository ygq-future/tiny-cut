package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestSemVer_ParseAndCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"0.1.0", "0.1.1", true},
		{"v0.1.0", "v0.2.0", true},
		{"0.1.9", "0.2.0", true},
		{"0.2.0-beta.1", "0.2.0", true},
		{"0.2.0-alpha.1", "0.2.0-beta.1", true},
		{"0.2.0", "0.2.0", false},
		{"0.2.0", "0.1.9", false},
		{"0.2.0", "0.2.0-rc.1", false},
	}
	for _, tc := range cases {
		got, err := IsNewer(tc.a, tc.b)
		if err != nil {
			t.Fatalf("IsNewer(%q, %q) unexpected error: %v", tc.a, tc.b, err)
		}
		if got != tc.want {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}

	if _, err := ParseSemVer("invalid"); err == nil {
		t.Fatal("expected error for invalid semver")
	}
	if _, err := ParseSemVer("01.0.0"); err == nil {
		t.Fatal("expected error for leading zero in semver")
	}
}

func TestCheckLatest_UpdateAvailableAndErrors(t *testing.T) {
	var statusCode int
	var payload string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/ygq-future/tiny-cut/releases/latest" {
			http.NotFound(w, r)
			return
		}
		if statusCode != http.StatusOK {
			if statusCode == http.StatusForbidden {
				w.Header().Set("X-RateLimit-Remaining", "0")
			}
			w.WriteHeader(statusCode)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	// 1. Update available, prefers standalone .exe over portable .zip.
	statusCode = http.StatusOK
	payload = `{
		"tag_name": "v0.2.0",
		"name": "v0.2.0",
		"body": "Release notes",
		"html_url": "https://github.com/ygq-future/tiny-cut/releases/tag/v0.2.0",
		"assets": [
			{"name": "tiny-cut-v0.2.0-windows-amd64-portable.zip", "browser_download_url": "` + srv.URL + `/zip", "size": 100},
			{"name": "tiny-cut-v0.2.0-windows-amd64.exe", "browser_download_url": "` + srv.URL + `/exe", "size": 200},
			{"name": "SHA256SUMS.txt", "browser_download_url": "` + srv.URL + `/sums", "size": 64}
		]
	}`
	res, err := CheckLatest(context.Background(), CheckOptions{
		Owner:          "ygq-future",
		Repo:           "tiny-cut",
		CurrentVersion: "0.1.0",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatalf("CheckLatest failed: %v", err)
	}
	if !res.UpdateAvailable || res.LatestVersion != "0.2.0" {
		t.Fatalf("unexpected CheckResult: %+v", res)
	}
	if res.Release.AssetName != "tiny-cut-v0.2.0-windows-amd64.exe" || res.Release.AssetIsZip {
		t.Fatalf("expected standalone exe asset, got %+v", res.Release)
	}
	if res.Release.ChecksumURL != srv.URL+"/sums" {
		t.Fatalf("expected SHA256SUMS.txt URL, got %q", res.Release.ChecksumURL)
	}

	// 2. Up to date.
	resUpToDate, err := CheckLatest(context.Background(), CheckOptions{
		Owner:          "ygq-future",
		Repo:           "tiny-cut",
		CurrentVersion: "0.2.0",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatalf("CheckLatest up-to-date failed: %v", err)
	}
	if resUpToDate.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false, got true")
	}

	// 3. 404 -> ErrNoRelease.
	statusCode = http.StatusNotFound
	if _, err := CheckLatest(context.Background(), CheckOptions{
		Owner:          "ygq-future",
		Repo:           "tiny-cut",
		CurrentVersion: "0.1.0",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
	}); !errors.Is(err, ErrNoRelease) {
		t.Fatalf("expected ErrNoRelease, got %v", err)
	}

	// 4. 403 rate limited -> ErrRateLimited.
	statusCode = http.StatusForbidden
	if _, err := CheckLatest(context.Background(), CheckOptions{
		Owner:          "ygq-future",
		Repo:           "tiny-cut",
		CurrentVersion: "0.1.0",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
	}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited, got %v", err)
	}
}

func TestStageUpdate_ChecksumZipAndErrors(t *testing.T) {
	exePayload := append([]byte("MZ"), bytes.Repeat([]byte{0x90}, 256)...)
	exeSum := sha256.Sum256(exePayload)
	exeSumHex := hex.EncodeToString(exeSum[:])

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	f, err := zw.Create("tiny-cut.exe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(exePayload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zipPayload := zipBuf.Bytes()
	zipSum := sha256.Sum256(zipPayload)
	zipSumHex := hex.EncodeToString(zipSum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/exe":
			_, _ = w.Write(exePayload)
		case "/bad-exe":
			_, _ = w.Write([]byte("not-pe"))
		case "/zip":
			_, _ = w.Write(zipPayload)
		case "/sums":
			_, _ = fmt.Fprintf(w, "%s  tiny-cut-v0.2.0-windows-amd64.exe\n%s  tiny-cut-v0.2.0-windows-amd64-portable.zip\n", exeSumHex, zipSumHex)
		case "/bad-sums":
			_, _ = fmt.Fprintf(w, "%s  tiny-cut-v0.2.0-windows-amd64.exe\n", strings.Repeat("0", 64))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	installDir := t.TempDir()
	targetExe := filepath.Join(installDir, "tiny-cut.exe")

	// 1. Standalone exe + valid checksum + custom VerifyBinary.
	var stages []DownloadStage
	stagedPath, err := StageUpdate(context.Background(), StageOptions{
		TargetExePath: targetExe,
		HTTPClient:    srv.Client(),
		Release: ReleaseInfo{
			Version:     "0.2.0",
			AssetName:   "tiny-cut-v0.2.0-windows-amd64.exe",
			AssetURL:    srv.URL + "/exe",
			ChecksumURL: srv.URL + "/sums",
		},
		VerifyBinary: func(_ context.Context, path, expectedVersion string) error {
			if expectedVersion != "0.2.0" {
				return fmt.Errorf("unexpected version %q", expectedVersion)
			}
			gotBytes, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !bytes.Equal(gotBytes, exePayload) {
				return errors.New("staged payload mismatch")
			}
			return nil
		},
		OnProgress: func(p DownloadProgress) {
			if len(stages) == 0 || stages[len(stages)-1] != p.Stage {
				stages = append(stages, p.Stage)
			}
		},
	})
	if err != nil {
		t.Fatalf("StageUpdate standalone failed: %v", err)
	}
	_ = os.Remove(stagedPath)
	if !slices.Equal(stages, []DownloadStage{StageDownloading, StageVerifying}) {
		t.Fatalf("unexpected stages: %v", stages)
	}

	// 2. Zip fallback extracts tiny-cut.exe and cleans zip temp file.
	stagedZipExe, err := StageUpdate(context.Background(), StageOptions{
		TargetExePath: targetExe,
		HTTPClient:    srv.Client(),
		Release: ReleaseInfo{
			Version:     "0.2.0",
			AssetName:   "tiny-cut-v0.2.0-windows-amd64-portable.zip",
			AssetURL:    srv.URL + "/zip",
			AssetIsZip:  true,
			ChecksumURL: srv.URL + "/sums",
		},
		VerifyBinary: func(context.Context, string, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("StageUpdate zip failed: %v", err)
	}
	gotExtracted, err := os.ReadFile(stagedZipExe)
	if err != nil || !bytes.Equal(gotExtracted, exePayload) {
		t.Fatalf("extracted zip exe mismatch: err=%v", err)
	}
	_ = os.Remove(stagedZipExe)

	// 3. Checksum mismatch returns ErrChecksumMismatch and leaves no temp files.
	if _, err := StageUpdate(context.Background(), StageOptions{
		TargetExePath: targetExe,
		HTTPClient:    srv.Client(),
		Release: ReleaseInfo{
			Version:     "0.2.0",
			AssetName:   "tiny-cut-v0.2.0-windows-amd64.exe",
			AssetURL:    srv.URL + "/exe",
			ChecksumURL: srv.URL + "/bad-sums",
		},
	}); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch, got %v", err)
	}

	// 4. Invalid PE header returns ErrInvalidBinary.
	if _, err := StageUpdate(context.Background(), StageOptions{
		TargetExePath: targetExe,
		HTTPClient:    srv.Client(),
		Release: ReleaseInfo{
			Version:   "0.2.0",
			AssetName: "tiny-cut-v0.2.0-windows-amd64.exe",
			AssetURL:  srv.URL + "/bad-exe",
		},
	}); !errors.Is(err, ErrInvalidBinary) {
		t.Fatalf("expected ErrInvalidBinary, got %v", err)
	}

	entries, err := os.ReadDir(installDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected all failed/cleaned staging temp files removed, found %v", entries)
	}
}

func TestApplyAndRelaunch_SwapAndRollback(t *testing.T) {
	dir := t.TempDir()
	currentExe := filepath.Join(dir, "tiny-cut.exe")
	stagedExe := filepath.Join(dir, ".tinycut-update-1.tmp")
	portableMarker := filepath.Join(dir, "portable")

	if err := os.WriteFile(currentExe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stagedExe, []byte("new-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(portableMarker, []byte("portable"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Failing StartProcess must roll back cleanly.
	err := ApplyAndRelaunch(currentExe, stagedExe, ApplyOptions{
		CurrentPID: 4242,
		StartProcess: func(string, []string) error {
			return errors.New("spawn failed")
		},
	})
	if err == nil {
		t.Fatal("expected ApplyAndRelaunch to fail when StartProcess fails")
	}
	gotCurrent, _ := os.ReadFile(currentExe)
	gotStaged, _ := os.ReadFile(stagedExe)
	if string(gotCurrent) != "old-binary" || string(gotStaged) != "new-binary" {
		t.Fatalf("rollback failed: current=%q staged=%q", string(gotCurrent), string(gotStaged))
	}

	// 2. Successful swap spawns new process with --wait-pid and --cleanup-old, and preserves portable marker.
	var launchedExe string
	var launchedArgs []string
	err = ApplyAndRelaunch(currentExe, stagedExe, ApplyOptions{
		CurrentPID: 4242,
		StartProcess: func(exePath string, args []string) error {
			launchedExe = exePath
			launchedArgs = args
			return nil
		},
	})
	if err != nil {
		t.Fatalf("ApplyAndRelaunch failed: %v", err)
	}
	if launchedExe != currentExe {
		t.Fatalf("launchedExe = %q, want %q", launchedExe, currentExe)
	}
	wantBackup := currentExe + ".old"
	wantArgs := []string{"--wait-pid", strconv.Itoa(4242), "--cleanup-old", wantBackup}
	if !slices.Equal(launchedArgs, wantArgs) {
		t.Fatalf("launchedArgs = %v, want %v", launchedArgs, wantArgs)
	}
	gotNew, _ := os.ReadFile(currentExe)
	gotOld, _ := os.ReadFile(wantBackup)
	if string(gotNew) != "new-binary" || string(gotOld) != "old-binary" {
		t.Fatalf("swap contents mismatch: current=%q backup=%q", string(gotNew), string(gotOld))
	}
	if _, err := os.Stat(portableMarker); err != nil {
		t.Fatalf("expected portable marker untouched: %v", err)
	}
}

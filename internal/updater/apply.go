package updater

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"tiny-cut/internal/media"
)

// DownloadStage identifies the active phase of downloading, verifying, or applying an update.
type DownloadStage string

const (
	StageDownloading DownloadStage = "downloading"
	StageVerifying   DownloadStage = "verifying"
	StageApplying    DownloadStage = "applying"
)

// DownloadProgress reports live update download and verification progress.
type DownloadProgress struct {
	Stage       DownloadStage
	Downloaded  int64
	Total       int64
	BytesPerSec float64
}

// Percent returns completion percentage in [0, 100], or -1 when Total is unknown.
func (p DownloadProgress) Percent() float64 {
	if p.Total <= 0 {
		return -1
	}
	pct := float64(p.Downloaded) * 100 / float64(p.Total)
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

var (
	// ErrPermissionDenied indicates the target executable directory is not writable by the current user.
	ErrPermissionDenied = errors.New("no write permission in install directory")
	// ErrChecksumMismatch indicates the downloaded artifact SHA-256 digest did not match the release manifest.
	ErrChecksumMismatch = errors.New("downloaded update checksum mismatch")
	// ErrInvalidBinary indicates the staged file is not a valid executable for the current platform.
	ErrInvalidBinary = errors.New("staged update is not a valid executable")
	// ErrVersionMismatch indicates the staged executable reported an unexpected version banner.
	ErrVersionMismatch = errors.New("staged update version verification failed")
)

const (
	downloadProxyConnectTimeout  = 10 * time.Second
	downloadProxyHeaderTimeout   = 15 * time.Second
	downloadProxyIdleTimeout     = 20 * time.Second
	downloadDirectConnectTimeout = 15 * time.Second
	downloadDirectHeaderTimeout  = 30 * time.Second
)

// StageOptions configures StageUpdate.
type StageOptions struct {
	Release       ReleaseInfo
	TargetExePath string
	HTTPClient    *http.Client
	ResolveProxy  func(*http.Request) (*url.URL, error)
	VerifyBinary  func(ctx context.Context, stagedPath, expectedVersion string) error
	OnProgress    func(DownloadProgress)
}

// ApplyOptions configures ApplyAndRelaunch.
type ApplyOptions struct {
	CurrentPID   int
	StartProcess func(exePath string, args []string) error
}

// StageUpdate downloads the release asset into a sibling temp file next to TargetExePath,
// verifies its SHA-256 checksum (when ChecksumURL is provided), extracts TinyCut.exe if zipped,
// validates the PE header and `--version` output, and returns the staged file path.
func StageUpdate(ctx context.Context, opts StageOptions) (string, error) {
	if strings.TrimSpace(opts.Release.AssetURL) == "" {
		return "", errors.New("release asset url is empty")
	}
	if strings.TrimSpace(opts.TargetExePath) == "" {
		return "", errors.New("target executable path is empty")
	}

	targetDir := filepath.Dir(filepath.Clean(opts.TargetExePath))
	tmpDownload, err := os.CreateTemp(targetDir, ".tinycut-update-*.tmp")
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return "", fmt.Errorf("%w: %w", ErrPermissionDenied, err)
		}
		return "", fmt.Errorf("create staging file in %q: %w", targetDir, err)
	}
	downloadPath := tmpDownload.Name()
	keepDownload := false
	defer func() {
		_ = tmpDownload.Close()
		if !keepDownload {
			_ = os.Remove(downloadPath)
		}
	}()

	if err := downloadAsset(ctx, opts, tmpDownload); err != nil {
		return "", err
	}
	if err := tmpDownload.Close(); err != nil {
		return "", fmt.Errorf("close downloaded update: %w", err)
	}

	if opts.OnProgress != nil {
		opts.OnProgress(DownloadProgress{Stage: StageVerifying})
	}

	if strings.TrimSpace(opts.Release.ChecksumURL) != "" {
		if err := verifyFileChecksum(ctx, downloadPath, opts.Release.AssetName, opts.Release.ChecksumURL, opts.HTTPClient, opts.ResolveProxy); err != nil {
			return "", err
		}
	}

	stagedPath := downloadPath
	if opts.Release.AssetIsZip {
		extractedPath, err := extractBinaryFromZip(downloadPath, targetDir, runtime.GOOS)
		if err != nil {
			return "", err
		}
		_ = os.Remove(downloadPath)
		stagedPath = extractedPath
	} else {
		if err := os.Chmod(stagedPath, 0o755); err != nil {
			return "", fmt.Errorf("chmod staged binary: %w", err)
		}
		keepDownload = true
	}

	cleanupStaged := true
	defer func() {
		if cleanupStaged {
			_ = os.Remove(stagedPath)
		}
	}()

	if err := verifyBinaryHeader(stagedPath, runtime.GOOS); err != nil {
		return "", err
	}

	verifyFn := opts.VerifyBinary
	if verifyFn == nil {
		verifyFn = defaultVerifyBinary
	}
	if err := verifyFn(ctx, stagedPath, opts.Release.Version); err != nil {
		return "", err
	}

	cleanupStaged = false
	return stagedPath, nil
}

// ApplyAndRelaunch atomically replaces currentExe with stagedPath (backing up currentExe to .old),
// launches the updated binary with handoff flags to await the current PID and clean up the backup,
// and rolls back cleanly if spawning the new process fails.
func ApplyAndRelaunch(currentExe, stagedPath string, opts ApplyOptions) error {
	if strings.TrimSpace(currentExe) == "" || strings.TrimSpace(stagedPath) == "" {
		return errors.New("current and staged executable paths are required")
	}

	pid := opts.CurrentPID
	if pid <= 0 {
		pid = os.Getpid()
	}
	startProc := opts.StartProcess
	if startProc == nil {
		startProc = defaultStartProcess
	}

	backupPath := currentExe + ".old"
	if err := os.Remove(backupPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		backupPath = fmt.Sprintf("%s.old.%d", currentExe, pid)
		_ = os.Remove(backupPath)
	}

	if err := os.Rename(currentExe, backupPath); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("%w: %w", ErrPermissionDenied, err)
		}
		return fmt.Errorf("backup running executable: %w", err)
	}

	if err := os.Rename(stagedPath, currentExe); err != nil {
		_ = os.Rename(backupPath, currentExe)
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("%w: %w", ErrPermissionDenied, err)
		}
		return fmt.Errorf("install staged executable: %w", err)
	}

	args := []string{"--wait-pid", strconv.Itoa(pid), "--cleanup-old", backupPath}
	if err := startProc(currentExe, args); err != nil {
		_ = os.Rename(currentExe, stagedPath)
		_ = os.Rename(backupPath, currentExe)
		return fmt.Errorf("launch updated executable: %w", err)
	}
	return nil
}

func downloadAsset(ctx context.Context, opts StageOptions, dst *os.File) error {
	if opts.HTTPClient != nil {
		return downloadFileAttempt(ctx, opts.Release.AssetURL, opts.HTTPClient, dst, 0, opts.OnProgress)
	}
	resolveProxy := opts.ResolveProxy
	if resolveProxy == nil {
		resolveProxy = media.ResolveSystemProxy
	}

	var proxyURL *url.URL
	if probeReq, err := http.NewRequestWithContext(ctx, http.MethodGet, opts.Release.AssetURL, nil); err == nil {
		if u, pErr := resolveProxy(probeReq); pErr == nil && u != nil {
			proxyURL = u
		}
	}

	if proxyURL != nil {
		proxyTr := cloneTransport(http.ProxyURL(proxyURL), downloadProxyConnectTimeout, downloadProxyHeaderTimeout)
		defer proxyTr.CloseIdleConnections()
		proxyClient := &http.Client{Transport: proxyTr}
		err := downloadFileAttempt(ctx, opts.Release.AssetURL, proxyClient, dst, downloadProxyIdleTimeout, opts.OnProgress)
		if err == nil || ctx.Err() != nil {
			return err
		}
	}

	directTr := cloneTransport(nil, downloadDirectConnectTimeout, downloadDirectHeaderTimeout)
	defer directTr.CloseIdleConnections()
	directClient := &http.Client{Transport: directTr}
	return downloadFileAttempt(ctx, opts.Release.AssetURL, directClient, dst, 0, opts.OnProgress)
}

func downloadFileAttempt(
	ctx context.Context,
	targetURL string,
	client *http.Client,
	dst *os.File,
	idleTimeout time.Duration,
	onProgress func(DownloadProgress),
) error {
	if err := dst.Truncate(0); err != nil {
		return fmt.Errorf("reset staging file: %w", err)
	}
	if _, err := dst.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("seek staging file: %w", err)
	}

	attemptCtx := ctx
	var attemptCancel context.CancelFunc
	var stalled atomic.Bool
	var stallTimer *time.Timer
	if idleTimeout > 0 {
		attemptCtx, attemptCancel = context.WithCancel(ctx)
		defer attemptCancel()
	}

	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return fmt.Errorf("build download request: %w", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download update: %w", err)
	}
	defer func() {
		if stallTimer != nil {
			stallTimer.Stop()
		}
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download update failed with HTTP %d", resp.StatusCode)
	}

	if idleTimeout > 0 {
		stallTimer = time.AfterFunc(idleTimeout, func() {
			stalled.Store(true)
			attemptCancel()
		})
	}

	total := resp.ContentLength
	var downloaded int64
	startedAt := time.Now()
	lastEmit := time.Time{}

	emit := func(force bool) {
		if onProgress == nil {
			return
		}
		now := time.Now()
		if !force && !lastEmit.IsZero() && now.Sub(lastEmit) < 60*time.Millisecond {
			return
		}
		lastEmit = now
		elapsed := now.Sub(startedAt).Seconds()
		var speed float64
		if elapsed > 0.01 {
			speed = float64(downloaded) / elapsed
		}
		onProgress(DownloadProgress{
			Stage:       StageDownloading,
			Downloaded:  downloaded,
			Total:       total,
			BytesPerSec: speed,
		})
	}

	emit(true)

	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if stallTimer != nil {
				stallTimer.Reset(idleTimeout)
			}
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return fmt.Errorf("write update: %w", writeErr)
			}
			downloaded += int64(n)
			emit(false)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			if stalled.Load() && ctx.Err() == nil {
				return fmt.Errorf("read update: %w", context.DeadlineExceeded)
			}
			return fmt.Errorf("read update: %w", readErr)
		}
	}

	emit(true)
	return nil
}

func verifyFileChecksum(
	ctx context.Context,
	filePath string,
	assetName string,
	checksumURL string,
	client *http.Client,
	resolveProxy func(*http.Request) (*url.URL, error),
) error {
	raw, err := fetchBytesWithProxyFallback(ctx, checksumURL, defaultCheckUserAgent, "", client, resolveProxy)
	if err != nil {
		return fmt.Errorf("fetch checksum manifest: %w", err)
	}
	wantHex, ok := parseSHA256ForAsset(string(raw), assetName)
	if !ok {
		return fmt.Errorf("%w: checksum entry for %q not found", ErrChecksumMismatch, assetName)
	}

	f, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("open downloaded update for checksum: %w", err)
	}
	defer func() {
		_ = f.Close()
	}()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("hash downloaded update: %w", err)
	}
	gotHex := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(gotHex, wantHex) {
		return fmt.Errorf("%w: got %s want %s", ErrChecksumMismatch, gotHex, wantHex)
	}
	return nil
}

func parseSHA256ForAsset(manifest, assetName string) (string, bool) {
	for line := range strings.SplitSeq(strings.ReplaceAll(manifest, "\r\n", "\n"), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 0 {
			continue
		}
		digest := strings.ToLower(fields[0])
		if len(digest) != 64 || !isHexString(digest) {
			continue
		}
		if len(fields) == 1 {
			// Single-asset `.sha256` file without filename.
			return digest, true
		}
		name := strings.TrimPrefix(fields[1], "*")
		if strings.EqualFold(filepath.Base(name), filepath.Base(assetName)) {
			return digest, true
		}
	}
	return "", false
}

func isHexString(s string) bool {
	for i := range len(s) {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isLowerHex := c >= 'a' && c <= 'f'
		if !isDigit && !isLowerHex {
			return false
		}
	}
	return true
}

func extractBinaryFromZip(zipPath, destDir, goos string) (string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", fmt.Errorf("open update zip: %w", err)
	}
	defer func() {
		_ = zr.Close()
	}()

	targetName := media.ExecutableName("TinyCut", goos)
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !strings.EqualFold(filepath.Base(f.Name), targetName) {
			continue
		}

		rc, err := f.Open()
		if err != nil {
			return "", fmt.Errorf("open zip entry %q: %w", f.Name, err)
		}
		tmpOut, err := os.CreateTemp(destDir, ".tinycut-update-bin-*.tmp")
		if err != nil {
			_ = rc.Close()
			return "", fmt.Errorf("create staged binary: %w", err)
		}
		outPath := tmpOut.Name()
		ok := false
		defer func() {
			_ = tmpOut.Close()
			if !ok {
				_ = os.Remove(outPath)
			}
		}()

		if _, err := io.Copy(tmpOut, rc); err != nil {
			_ = rc.Close()
			return "", fmt.Errorf("extract zip binary: %w", err)
		}
		_ = rc.Close()
		if err := tmpOut.Close(); err != nil {
			return "", fmt.Errorf("close staged binary: %w", err)
		}
		if err := os.Chmod(outPath, 0o755); err != nil {
			return "", fmt.Errorf("chmod staged binary: %w", err)
		}
		ok = true
		return outPath, nil
	}
	return "", fmt.Errorf("%w: zip archive missing %s", ErrInvalidBinary, targetName)
}

func verifyBinaryHeader(path, goos string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidBinary, err)
	}
	defer func() {
		_ = f.Close()
	}()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return fmt.Errorf("%w: short header", ErrInvalidBinary)
	}
	switch goos {
	case "windows":
		if magic[0] != 'M' || magic[1] != 'Z' {
			return fmt.Errorf("%w: missing MZ header", ErrInvalidBinary)
		}
	case "darwin":
		// Mach-O 32/64 (big/little endian) or Universal Fat binary magic.
		m := uint32(magic[0])<<24 | uint32(magic[1])<<16 | uint32(magic[2])<<8 | uint32(magic[3])
		switch m {
		case 0xFEEDFACE, 0xFEEDFACF, 0xCEFAEDFE, 0xCFFAEDFE, 0xCAFEBABE, 0xBEBAFECA:
		default:
			return fmt.Errorf("%w: missing Mach-O header", ErrInvalidBinary)
		}
	case "linux":
		if magic[0] != 0x7f || magic[1] != 'E' || magic[2] != 'L' || magic[3] != 'F' {
			return fmt.Errorf("%w: missing ELF header", ErrInvalidBinary)
		}
	}
	return nil
}

func defaultVerifyBinary(ctx context.Context, stagedPath, expectedVersion string) error {
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, stagedPath, "--version")
	hideCmdWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrVersionMismatch, err)
	}
	got := strings.TrimSpace(string(out))
	want := "tiny-cut v" + strings.TrimPrefix(strings.TrimSpace(expectedVersion), "v")
	if got != want {
		return fmt.Errorf("%w: got %q want %q", ErrVersionMismatch, got, want)
	}
	return nil
}

func defaultStartProcess(exePath string, args []string) error {
	cmd := exec.Command(exePath, args...)
	cmd.Dir = filepath.Dir(exePath)
	return cmd.Start()
}

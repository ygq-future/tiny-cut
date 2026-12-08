package media

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// DefaultEssentialsURL is the official Gyan.dev Windows static essentials archive.
	DefaultEssentialsURL = "https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip"
	// WingetInstallCommand is the offline/CLI fallback command for installing FFmpeg on Windows.
	WingetInstallCommand = "winget install Gyan.FFmpeg"
)

var (
	// FFmpegBinaryName is the platform-appropriate executable name for ffmpeg.
	FFmpegBinaryName = ExecutableName("ffmpeg", runtime.GOOS)
	// FFprobeBinaryName is the platform-appropriate executable name for ffprobe.
	FFprobeBinaryName = ExecutableName("ffprobe", runtime.GOOS)
)

// ExecutableName returns base with ".exe" appended on Windows, or base unchanged on Unix platforms.
func ExecutableName(base, goos string) string {
	if goos == "windows" {
		return base + ".exe"
	}
	return base
}

// InstallCommandForOS returns a recommended CLI package-manager command for installing FFmpeg.
func InstallCommandForOS(goos string) string {
	switch goos {
	case "darwin":
		return "brew install ffmpeg"
	case "linux":
		return "sudo apt install ffmpeg"
	default:
		return WingetInstallCommand
	}
}

// Source identifies where a binary was discovered.
type Source string

const (
	SourceNone       Source = ""
	SourcePath       Source = "path"
	SourceExeBin     Source = "exe-bin"
	SourceAppDataBin Source = "appdata-bin"
)

// Binaries holds the resolved executable paths for ffmpeg and ffprobe.
type Binaries struct {
	FFmpeg        string
	FFprobe       string
	FFmpegSource  Source
	FFprobeSource Source
}

// Ready reports whether both ffmpeg and ffprobe have been resolved.
func (b Binaries) Ready() bool {
	return b.FFmpeg != "" && b.FFprobe != ""
}

// DiscoverOptions configures binary discovery and allows dependency injection in tests.
type DiscoverOptions struct {
	ExeDir        string
	AppDataBinDir string
	LookPath      func(file string) (string, error)
	Verify        func(path string) error
}

// DiscoverBinaries resolves ffmpeg.exe and ffprobe.exe in strict priority order:
// 1. System PATH
// 2. <exe-dir>\bin\
// 3. <AppDataDir>\bin\
func DiscoverBinaries(opts DiscoverOptions) Binaries {
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	verify := opts.Verify
	if verify == nil {
		verify = verifyExecutable
	}

	ffmpegPath, ffmpegSrc := discoverSingle(FFmpegBinaryName, opts.ExeDir, opts.AppDataBinDir, lookPath, verify)
	ffprobePath, ffprobeSrc := discoverSingle(FFprobeBinaryName, opts.ExeDir, opts.AppDataBinDir, lookPath, verify)

	return Binaries{
		FFmpeg:        ffmpegPath,
		FFprobe:       ffprobePath,
		FFmpegSource:  ffmpegSrc,
		FFprobeSource: ffprobeSrc,
	}
}

func discoverSingle(
	name string,
	exeDir string,
	appDataBinDir string,
	lookPath func(string) (string, error),
	verify func(string) error,
) (string, Source) {
	if p, err := lookPath(name); err == nil && p != "" {
		if isRegularFile(p) && verify(p) == nil {
			return p, SourcePath
		}
	}

	if exeDir != "" {
		candidate := filepath.Join(exeDir, "bin", name)
		if isRegularFile(candidate) && verify(candidate) == nil {
			return candidate, SourceExeBin
		}
	}

	if appDataBinDir != "" {
		candidate := filepath.Join(appDataBinDir, name)
		if isRegularFile(candidate) && verify(candidate) == nil {
			return candidate, SourceAppDataBin
		}
	}

	return "", SourceNone
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func verifyExecutable(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, path, "-version")
	hideCmdWindow(cmd)
	return cmd.Run()
}

// DownloadStage describes the current phase of DownloadEssentials.
type DownloadStage string

const (
	StageDownloading DownloadStage = "downloading"
	StageExtracting  DownloadStage = "extracting"
)

// DownloadProgress reports live download and extraction progress.
type DownloadProgress struct {
	Stage       DownloadStage
	Downloaded  int64
	Total       int64
	BytesPerSec float64
}

// Percent returns the completion percentage in [0, 100], or -1 if Total is unknown.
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

const (
	defaultProxyConnectTimeout  = 10 * time.Second
	defaultProxyHeaderTimeout   = 15 * time.Second
	defaultProxyIdleTimeout     = 15 * time.Second
	defaultDirectConnectTimeout = 15 * time.Second
	defaultDirectHeaderTimeout  = 30 * time.Second
)

// DownloadOptions configures DownloadEssentials.
type DownloadOptions struct {
	URL                 string
	DestDir             string
	HTTPClient          *http.Client
	ResolveProxy        func(*http.Request) (*url.URL, error)
	ProxyConnectTimeout time.Duration
	ProxyHeaderTimeout  time.Duration
	ProxyIdleTimeout    time.Duration
	OnProgress          func(DownloadProgress)
}

// DownloadEssentials downloads the FFmpeg essentials zip archive and extracts
// only ffmpeg.exe and ffprobe.exe into opts.DestDir. When HTTPClient is nil,
// it resolves the system proxy first and automatically falls back to a DIRECT
// connection if the proxy connection or transfer times out or fails. Temporary
// files are always cleaned up on completion, error, or context cancellation.
func DownloadEssentials(ctx context.Context, opts DownloadOptions) error {
	if opts.DestDir == "" {
		return errors.New("destination directory is empty")
	}
	targetURL := opts.URL
	if targetURL == "" {
		targetURL = DefaultEssentialsURL
	}

	if err := os.MkdirAll(opts.DestDir, 0o755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}

	tmpFile, err := os.CreateTemp(opts.DestDir, "ffmpeg-essentials-*.zip.tmp")
	if err != nil {
		return fmt.Errorf("create temporary archive: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}()

	if opts.HTTPClient != nil {
		if err := downloadArchiveAttempt(ctx, targetURL, opts.HTTPClient, tmpFile, 0, opts.OnProgress); err != nil {
			return err
		}
	} else {
		if err := downloadWithProxyFallback(ctx, targetURL, opts, tmpFile); err != nil {
			return err
		}
	}

	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temporary archive: %w", err)
	}

	if opts.OnProgress != nil {
		opts.OnProgress(DownloadProgress{Stage: StageExtracting})
	}

	if err := ExtractFFmpegBinaries(tmpPath, opts.DestDir); err != nil {
		return err
	}

	return nil
}

func downloadWithProxyFallback(
	ctx context.Context,
	targetURL string,
	opts DownloadOptions,
	tmpFile *os.File,
) error {
	resolveProxy := opts.ResolveProxy
	if resolveProxy == nil {
		resolveProxy = ResolveSystemProxy
	}
	proxyConnTimeout := opts.ProxyConnectTimeout
	if proxyConnTimeout <= 0 {
		proxyConnTimeout = defaultProxyConnectTimeout
	}
	proxyHeaderTimeout := opts.ProxyHeaderTimeout
	if proxyHeaderTimeout <= 0 {
		proxyHeaderTimeout = defaultProxyHeaderTimeout
	}
	proxyIdleTimeout := opts.ProxyIdleTimeout
	if proxyIdleTimeout <= 0 {
		proxyIdleTimeout = defaultProxyIdleTimeout
	}

	var proxyURL *url.URL
	if probeReq, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil); err == nil {
		if u, pErr := resolveProxy(probeReq); pErr == nil && u != nil {
			proxyURL = u
		}
	}

	if proxyURL != nil {
		proxyTransport := cloneDefaultTransport(http.ProxyURL(proxyURL), proxyConnTimeout, proxyHeaderTimeout)
		defer proxyTransport.CloseIdleConnections()
		proxyClient := &http.Client{Transport: proxyTransport}

		err := downloadArchiveAttempt(ctx, targetURL, proxyClient, tmpFile, proxyIdleTimeout, opts.OnProgress)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}

	directTransport := cloneDefaultTransport(nil, defaultDirectConnectTimeout, defaultDirectHeaderTimeout)
	defer directTransport.CloseIdleConnections()
	directClient := &http.Client{Transport: directTransport}
	return downloadArchiveAttempt(ctx, targetURL, directClient, tmpFile, 0, opts.OnProgress)
}

func cloneDefaultTransport(
	proxy func(*http.Request) (*url.URL, error),
	connectTimeout time.Duration,
	headerTimeout time.Duration,
) *http.Transport {
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	dialer := &net.Dialer{
		Timeout:   connectTimeout,
		KeepAlive: 30 * time.Second,
	}
	tr.Proxy = proxy
	tr.DialContext = dialer.DialContext
	tr.TLSHandshakeTimeout = connectTimeout
	tr.ResponseHeaderTimeout = headerTimeout
	return tr
}

func downloadArchiveAttempt(
	ctx context.Context,
	targetURL string,
	client *http.Client,
	tmpFile *os.File,
	idleTimeout time.Duration,
	onProgress func(DownloadProgress),
) error {
	if err := tmpFile.Truncate(0); err != nil {
		return fmt.Errorf("reset temporary archive: %w", err)
	}
	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("seek temporary archive: %w", err)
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
		return fmt.Errorf("download archive: %w", err)
	}
	defer func() {
		if stallTimer != nil {
			stallTimer.Stop()
		}
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed with HTTP %d", resp.StatusCode)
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
	lastReport := time.Time{}

	emit := func(force bool) {
		if onProgress == nil {
			return
		}
		now := time.Now()
		if !force && !lastReport.IsZero() && now.Sub(lastReport) < 60*time.Millisecond {
			return
		}
		lastReport = now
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
			if _, writeErr := tmpFile.Write(buf[:n]); writeErr != nil {
				return fmt.Errorf("write archive: %w", writeErr)
			}
			downloaded += int64(n)
			emit(false)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			if stalled.Load() && ctx.Err() == nil {
				return fmt.Errorf("read archive: %w", context.DeadlineExceeded)
			}
			return fmt.Errorf("read archive: %w", readErr)
		}
	}

	emit(true)
	return nil
}

// ExtractFFmpegBinaries extracts only ffmpeg.exe and ffprobe.exe from zipPath
// into destDir using atomic temporary-file renames.
func ExtractFFmpegBinaries(zipPath, destDir string) error {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}

	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("open zip archive: %w", err)
	}
	defer func() {
		_ = reader.Close()
	}()

	targets := map[string]string{
		strings.ToLower(FFmpegBinaryName):  FFmpegBinaryName,
		strings.ToLower(FFprobeBinaryName): FFprobeBinaryName,
	}
	extracted := make(map[string]bool, len(targets))

	for _, f := range reader.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := strings.ToLower(filepath.Base(f.Name))
		canonical, ok := targets[base]
		if !ok || extracted[canonical] {
			continue
		}
		if err := extractZipEntryAtomic(f, filepath.Join(destDir, canonical)); err != nil {
			return err
		}
		extracted[canonical] = true
		if len(extracted) == len(targets) {
			break
		}
	}

	var missing []string
	for _, canonical := range []string{FFmpegBinaryName, FFprobeBinaryName} {
		if !extracted[canonical] {
			missing = append(missing, canonical)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("archive missing required binaries: %s", strings.Join(missing, ", "))
	}

	return nil
}

func extractZipEntryAtomic(f *zip.File, destPath string) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("open zip entry %q: %w", f.Name, err)
	}
	defer func() {
		_ = rc.Close()
	}()

	tmpFile, err := os.CreateTemp(filepath.Dir(destPath), filepath.Base(destPath)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary binary %q: %w", destPath, err)
	}
	tmpPath := tmpFile.Name()
	success := false
	defer func() {
		_ = tmpFile.Close()
		if !success {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmpFile, rc); err != nil {
		return fmt.Errorf("extract %q: %w", f.Name, err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temporary binary %q: %w", destPath, err)
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return fmt.Errorf("chmod temporary binary %q: %w", destPath, err)
	}

	_ = os.Remove(destPath)
	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("install binary %q: %w", destPath, err)
	}

	success = true
	return nil
}

// IsDownloadTimeout reports whether err represents a context deadline or network timeout.
func IsDownloadTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// FormatUserError converts a download or extraction error into a readable Chinese message.
func FormatUserError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "已取消下载"
	}
	if IsDownloadTimeout(err) {
		return "下载超时，请检查网络后重试，或使用下方离线方式安装"
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "HTTP "):
		return "下载服务器返回异常（" + msg + "），请稍后重试或使用下方离线方式"
	case strings.Contains(msg, "open zip archive"):
		return "下载的压缩包已损坏，请重试或手动放入 bin 目录"
	case strings.Contains(msg, "archive missing required binaries"):
		return fmt.Sprintf("下载包中缺少 %s 或 %s，请手动放入 bin 目录", FFmpegBinaryName, FFprobeBinaryName)
	default:
		return "下载失败，请检查网络连接或使用下方离线方式：" + msg
	}
}

// EncoderPriority defines the hardware-first H.264 encoder preference order across platforms.
var EncoderPriority = []string{"h264_videotoolbox", "h264_nvenc", "h264_qsv", "h264_amf", "h264_vaapi", "libx264"}

// ParseAvailableEncoders returns all encoders from EncoderPriority present in
// `ffmpeg -encoders` output, preserving strict priority order.
func ParseAvailableEncoders(encodersOutput string) []string {
	available := make([]string, 0, len(EncoderPriority))
	for _, candidate := range EncoderPriority {
		if strings.Contains(encodersOutput, candidate) {
			available = append(available, candidate)
		}
	}
	return available
}

// ParseBestEncoder selects the highest-priority H.264 encoder from `ffmpeg -encoders` output.
// Priority order: h264_nvenc -> h264_qsv -> h264_amf -> libx264.
func ParseBestEncoder(encodersOutput string) string {
	available := ParseAvailableEncoders(encodersOutput)
	if len(available) == 0 {
		return ""
	}
	return available[0]
}

// EncoderFallbackChain deduplicates and orders candidates according to EncoderPriority,
// always appending libx264 as the guaranteed software fallback.
func EncoderFallbackChain(candidates []string) []string {
	present := make(map[string]struct{}, len(candidates)+1)
	for _, c := range candidates {
		norm := strings.ToLower(strings.TrimSpace(c))
		if norm != "" {
			present[norm] = struct{}{}
		}
	}
	chain := make([]string, 0, len(EncoderPriority))
	for _, enc := range EncoderPriority {
		if _, ok := present[enc]; ok {
			chain = append(chain, enc)
		}
	}
	if _, hasSW := present["libx264"]; !hasSW {
		chain = append(chain, "libx264")
	}
	return chain
}

// DetectAvailableEncoders queries ffmpegPath for compiled H.264 encoders in priority order.
func DetectAvailableEncoders(ctx context.Context, ffmpegPath string) []string {
	if strings.TrimSpace(ffmpegPath) == "" {
		return nil
	}
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, ffmpegPath, "-hide_banner", "-encoders")
	hideCmdWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return ParseAvailableEncoders(string(out))
}

// SelectWorkingEncoder probes hardware encoder candidates in priority order and returns
// the first working encoder, falling back to libx264 when reached.
func SelectWorkingEncoder(
	ctx context.Context,
	ffmpegPath string,
	candidates []string,
	probeFn func(ctx context.Context, ffmpegPath, encoder string) error,
) string {
	if probeFn == nil {
		probeFn = probeHardwareEncoder
	}
	for _, enc := range EncoderFallbackChain(candidates) {
		if ctx.Err() != nil {
			return ""
		}
		if enc == "libx264" {
			return enc
		}
		if probeFn(ctx, ffmpegPath, enc) == nil {
			return enc
		}
	}
	return "libx264"
}

func probeHardwareEncoder(ctx context.Context, ffmpegPath, encoder string) error {
	if strings.TrimSpace(ffmpegPath) == "" {
		return errors.New("ffmpeg path is empty")
	}
	runCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(
		runCtx,
		ffmpegPath,
		"-hide_banner",
		"-loglevel", "error",
		"-f", "lavfi",
		"-i", "color=c=black:s=256x144:d=0.1",
		"-frames:v", "1",
		"-c:v", encoder,
		"-f", "null",
		"-",
	)
	hideCmdWindow(cmd)
	return cmd.Run()
}

// DetectBestEncoder queries ffmpegPath for available H.264 encoders, probes hardware
// candidates for runtime availability, and returns the best working encoder.
func DetectBestEncoder(ctx context.Context, ffmpegPath string) string {
	candidates := DetectAvailableEncoders(ctx, ffmpegPath)
	if len(candidates) == 0 {
		return ""
	}
	return SelectWorkingEncoder(ctx, ffmpegPath, candidates, probeHardwareEncoder)
}

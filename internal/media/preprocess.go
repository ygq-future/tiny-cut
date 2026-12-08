package media

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"tiny-cut/internal/applog"
)

// PreprocessMode selects the preprocessing strategy for an asset.
type PreprocessMode string

const (
	PreprocessNone      PreprocessMode = ""
	PreprocessRemux     PreprocessMode = "remux"
	PreprocessTranscode PreprocessMode = "transcode"
)

// PreprocessState tracks the lifecycle of an asset's preprocessing job.
type PreprocessState string

const (
	PreprocessIdle    PreprocessState = ""
	PreprocessQueued  PreprocessState = "queued"
	PreprocessRunning PreprocessState = "running"
	PreprocessDone    PreprocessState = "done"
	PreprocessFailed  PreprocessState = "failed"
)

// TargetFPSAuto selects automatic primary-clip CFR frame rate normalization.
const TargetFPSAuto = 0

// TargetFPSPresets lists the supported project target frame rate options (Auto, 24, 30, 60 fps).
var TargetFPSPresets = []int{TargetFPSAuto, 24, 30, 60}

// NormalizeTargetFPS clamps raw target FPS values to supported project presets (0/Auto, 24, 30, 60).
func NormalizeTargetFPS(fps int) int {
	switch fps {
	case 24, 30, 60:
		return fps
	default:
		return TargetFPSAuto
	}
}

// TargetSpec describes the canonical CFR output dimensions and frame rate.
type TargetSpec struct {
	Width  int
	Height int
	FPS    float64
}

// PreprocessProgress reports live FFmpeg progress parsed from `-progress pipe:1`.
type PreprocessProgress struct {
	Processed time.Duration
	Total     time.Duration
	Speed     float64
	Percent   float64
	Done      bool
}

// PreprocessRequest configures a single asset preprocessing execution.
type PreprocessRequest struct {
	InputPath  string
	CacheDir   string
	Mode       PreprocessMode
	Source     ProbeResult
	Target     TargetSpec
	FFmpegPath string
	Encoders   []string
}

// PreprocessResult describes a completed preprocessing artifact.
type PreprocessResult struct {
	OutputPath  string
	Mode        PreprocessMode
	Encoder     string
	ReusedCache bool
}

// PreprocessError captures a structured preprocessing failure with FFmpeg command logs.
type PreprocessError struct {
	Mode    PreprocessMode
	Encoder string
	RawLog  string
	Err     error
}

func (e *PreprocessError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("preprocess %s (%s): %v", e.Mode, e.Encoder, e.Err)
	}
	return fmt.Sprintf("preprocess %s (%s) failed", e.Mode, e.Encoder)
}

func (e *PreprocessError) Unwrap() error {
	return e.Err
}

// CacheCleanupResult summarizes files removed by CleanUnusedCache.
type CacheCleanupResult struct {
	RemovedFiles int
	FreedBytes   int64
}

// NormalizeCFRFrameRate derives a canonical constant frame rate from ProbeResult.
// Rates within 1.5% of common standards [24, 25, 30, 50, 60] snap to the standard rate;
// otherwise the rounded rate is clamped to [15, 60], defaulting to 30 when unknown or > 120.
func NormalizeCFRFrameRate(r ProbeResult) float64 {
	fps := EffectiveFPS(r)
	if fps <= 0 || fps > 120 {
		return 30
	}
	standards := []float64{24, 25, 30, 50, 60}
	for _, std := range standards {
		if math.Abs(fps-std)/std <= 0.015 {
			return std
		}
	}
	rounded := math.Round(fps)
	if rounded < 15 {
		return 15
	}
	if rounded > 60 {
		return 60
	}
	return rounded
}

// PreprocessCachePath returns the deterministic MP4 cache path strictly inside
// <cacheDir>/preprocessed/ keyed by normalized input path, mtime, size, mode, and target spec.
func PreprocessCachePath(
	cacheDir string,
	filePath string,
	modTimeUnix int64,
	fileSize int64,
	mode PreprocessMode,
	target TargetSpec,
) string {
	var payload string
	if mode == PreprocessRemux {
		payload = fmt.Sprintf(
			"%s|%d|%d|%s",
			NormalizePathKey(filePath),
			modTimeUnix,
			fileSize,
			mode,
		)
	} else {
		payload = fmt.Sprintf(
			"%s|%d|%d|%s|%dx%d@%.3f",
			NormalizePathKey(filePath),
			modTimeUnix,
			fileSize,
			mode,
			evenDimension(target.Width),
			evenDimension(target.Height),
			target.FPS,
		)
	}
	h := sha256.Sum256([]byte(payload))
	return filepath.Join(filepath.Clean(cacheDir), "preprocessed", hex.EncodeToString(h[:8])+".mp4")
}

// BuildRemuxArgs constructs FFmpeg CLI arguments for fast lossless stream-copy remuxing to MP4.
func BuildRemuxArgs(inputPath, outputPath string) []string {
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-nostats",
		"-stats_period", "0.1",
		"-progress", "pipe:1",
		"-y",
		"-i", inputPath,
		"-map", "0:v:0",
		"-map", "0:a:0?",
		"-c", "copy",
		"-movflags", "+faststart",
		"-f", "mp4",
		outputPath,
	}
}

// BuildTranscodeArgs constructs FFmpeg CLI arguments for canonical CFR H.264 + AAC MP4 conversion.
func BuildTranscodeArgs(
	inputPath string,
	outputPath string,
	src ProbeResult,
	target TargetSpec,
	encoder string,
) []string {
	enc := strings.ToLower(strings.TrimSpace(encoder))
	if enc == "" {
		enc = "libx264"
	}
	fps := target.FPS
	if fps <= 0 {
		fps = NormalizeCFRFrameRate(src)
	}

	tw := evenDimension(target.Width)
	th := evenDimension(target.Height)
	var vf string
	if tw > 0 && th > 0 && (src.Width != tw || src.Height != th) {
		vf = fmt.Sprintf(
			"scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:black,setsar=1,format=yuv420p",
			tw, th, tw, th,
		)
	} else {
		vf = "scale=trunc(iw/2)*2:trunc(ih/2)*2,format=yuv420p"
	}

	args := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-nostats",
		"-stats_period", "0.1",
		"-progress", "pipe:1",
		"-y",
		"-i", inputPath,
		"-map", "0:v:0",
		"-vf", vf,
		"-fps_mode", "cfr",
		"-r", formatFPSArg(fps),
	}

	args = appendVideoEncoderArgs(args, enc)

	// 1-second GOP keeps preprocessed clips fast to random-access during live scrubbing and seeking.
	gop := max(int(math.Round(fps)), 1)
	args = append(args, "-g", strconv.Itoa(gop), "-pix_fmt", "yuv420p")
	if src.HasAudio {
		args = append(args, "-map", "0:a:0?", "-c:a", "aac", "-ar", "48000", "-ac", "2", "-b:a", "192k")
	} else {
		args = append(args, "-an")
	}

	args = append(args, "-movflags", "+faststart", "-f", "mp4", outputPath)
	return args
}

// ParseFFmpegProgress parses FFmpeg `-progress pipe:1` key/value records from r and invokes
// onProgress for each progress block, clamping intermediate progress to 99.9% until `progress=end`.
func ParseFFmpegProgress(r io.Reader, total time.Duration, onProgress func(PreprocessProgress)) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 4096), 64*1024)

	var (
		hasOutTimeUS bool
		outTimeUS    int64
		outTimeRaw   string
		speed        float64
		lastEmit     time.Time
	)

	resetBlock := func() {
		hasOutTimeUS = false
		outTimeUS = 0
		outTimeRaw = ""
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)

		switch key {
		case "out_time_us", "out_time_ms":
			if val == "" || strings.EqualFold(val, "N/A") {
				continue
			}
			if us, err := strconv.ParseInt(val, 10, 64); err == nil && us >= 0 {
				outTimeUS = us
				hasOutTimeUS = true
			}
		case "out_time":
			if val != "" && !strings.EqualFold(val, "N/A") {
				outTimeRaw = val
			}
		case "speed":
			trimmed := strings.TrimSuffix(strings.TrimSpace(val), "x")
			if s, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(s) && s >= 0 {
				speed = s
			}
		case "progress":
			done := val == "end"
			processed := resolveProcessedDuration(hasOutTimeUS, outTimeUS, outTimeRaw)
			pct := computeProgressPercent(processed, total, done)

			if onProgress != nil {
				now := time.Now()
				if done || lastEmit.IsZero() || now.Sub(lastEmit) >= 30*time.Millisecond {
					lastEmit = now
					onProgress(PreprocessProgress{
						Processed: processed,
						Total:     total,
						Speed:     speed,
						Percent:   pct,
						Done:      done,
					})
				}
			}
			resetBlock()
		}
	}

	return scanner.Err()
}

// RunPreprocess executes remuxing or CFR transcoding for req, writing strictly inside
// <req.CacheDir>/preprocessed/ with automatic hardware-to-software encoder fallback and atomic install.
func RunPreprocess(
	ctx context.Context,
	req PreprocessRequest,
	onProgress func(PreprocessProgress),
) (PreprocessResult, error) {
	if strings.TrimSpace(req.InputPath) == "" {
		return PreprocessResult{}, errors.New("preprocess input path is empty")
	}
	if strings.TrimSpace(req.CacheDir) == "" {
		return PreprocessResult{}, errors.New("preprocess cache directory is empty")
	}
	if strings.TrimSpace(req.FFmpegPath) == "" {
		return PreprocessResult{}, errors.New("ffmpeg executable is not configured")
	}
	if req.Mode != PreprocessRemux && req.Mode != PreprocessTranscode {
		return PreprocessResult{}, fmt.Errorf("unsupported preprocess mode %q", req.Mode)
	}

	info, err := os.Stat(req.InputPath)
	if err != nil {
		return PreprocessResult{}, fmt.Errorf("stat preprocess input: %w", err)
	}

	absInput := req.InputPath
	if abs, absErr := filepath.Abs(req.InputPath); absErr == nil {
		absInput = abs
	}

	target := req.Target
	if req.Mode == PreprocessTranscode {
		if target.Width <= 0 || target.Height <= 0 {
			target.Width = req.Source.Width
			target.Height = req.Source.Height
		}
		if target.FPS <= 0 {
			target.FPS = NormalizeCFRFrameRate(req.Source)
		}
	}

	destPath := PreprocessCachePath(req.CacheDir, absInput, info.ModTime().Unix(), info.Size(), req.Mode, target)
	if existing, statErr := os.Stat(destPath); statErr == nil && !existing.IsDir() && existing.Size() > 0 {
		if onProgress != nil {
			onProgress(PreprocessProgress{
				Processed: req.Source.Duration,
				Total:     req.Source.Duration,
				Percent:   100,
				Done:      true,
			})
		}
		return PreprocessResult{
			OutputPath:  destPath,
			Mode:        req.Mode,
			Encoder:     "cached",
			ReusedCache: true,
		}, nil
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return PreprocessResult{}, fmt.Errorf("create preprocess cache directory: %w", err)
	}

	if req.Mode == PreprocessRemux {
		argsBuilder := func(outPath string) []string {
			return BuildRemuxArgs(absInput, outPath)
		}
		if err := runFFmpegToCache(ctx, req.FFmpegPath, destPath, req.Source.Duration, argsBuilder, onProgress); err != nil {
			if pErr, ok := errors.AsType[*PreprocessError](err); ok {
				pErr.Mode = PreprocessRemux
				pErr.Encoder = "copy"
			}
			return PreprocessResult{}, err
		}
		return PreprocessResult{
			OutputPath: destPath,
			Mode:       PreprocessRemux,
			Encoder:    "copy",
		}, nil
	}

	encoders := EncoderFallbackChain(req.Encoders)
	var lastErr error
	for _, enc := range encoders {
		if ctx.Err() != nil {
			return PreprocessResult{}, ctx.Err()
		}
		argsBuilder := func(outPath string) []string {
			return BuildTranscodeArgs(absInput, outPath, req.Source, target, enc)
		}
		err := runFFmpegToCache(ctx, req.FFmpegPath, destPath, req.Source.Duration, argsBuilder, onProgress)
		if err == nil {
			return PreprocessResult{
				OutputPath: destPath,
				Mode:       PreprocessTranscode,
				Encoder:    enc,
			}, nil
		}
		if pErr, ok := errors.AsType[*PreprocessError](err); ok {
			pErr.Mode = PreprocessTranscode
			pErr.Encoder = enc
		}
		lastErr = err
		if ctx.Err() != nil || enc == "libx264" {
			return PreprocessResult{}, err
		}
		applog.Warn("hardware preprocess encoder failed, falling back", "failed_encoder", enc, "path", req.InputPath, "err", err)
	}

	return PreprocessResult{}, lastErr
}

func runFFmpegToCache(
	ctx context.Context,
	ffmpegPath string,
	destPath string,
	total time.Duration,
	buildArgs func(tempOutputPath string) []string,
	onProgress func(PreprocessProgress),
) error {
	dir := filepath.Dir(destPath)
	tmpFile, err := os.CreateTemp(dir, "prep-*.tmp.mp4")
	if err != nil {
		return fmt.Errorf("create temp preprocess file: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()

	success := false
	defer func() {
		if !success {
			removeFileWithRetry(tmpPath)
		}
	}()

	args := buildArgs(tmpPath)
	cmd := exec.CommandContext(ctx, ffmpegPath, args...)
	hideCmdWindow(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open ffmpeg progress pipe: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return &PreprocessError{
			RawLog: buildRawCommandLog(ffmpegPath, args, stderr.String(), err),
			Err:    err,
		}
	}

	parseErr := ParseFFmpegProgress(stdout, total, onProgress)
	waitErr := cmd.Wait()

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if waitErr != nil {
		return &PreprocessError{
			RawLog: buildRawCommandLog(ffmpegPath, args, stderr.String(), waitErr),
			Err:    waitErr,
		}
	}
	if parseErr != nil {
		return &PreprocessError{
			RawLog: buildRawCommandLog(ffmpegPath, args, stderr.String(), parseErr),
			Err:    parseErr,
		}
	}

	info, statErr := os.Stat(tmpPath)
	if statErr != nil || info.Size() == 0 {
		emptyErr := errors.New("ffmpeg produced an empty output file")
		if statErr != nil {
			emptyErr = statErr
		}
		return &PreprocessError{
			RawLog: buildRawCommandLog(ffmpegPath, args, stderr.String(), emptyErr),
			Err:    emptyErr,
		}
	}

	_ = os.Remove(destPath)
	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("install preprocessed file %q: %w", destPath, err)
	}
	success = true
	return nil
}

// CleanUnusedCache removes files inside cacheDir that are not referenced by activePaths,
// always removing leftover *.tmp* files and pruning empty subdirectories while keeping cacheDir.
func CleanUnusedCache(cacheDir string, activePaths []string) (CacheCleanupResult, error) {
	if strings.TrimSpace(cacheDir) == "" {
		return CacheCleanupResult{}, nil
	}
	cleanRoot := filepath.Clean(cacheDir)
	if _, err := os.Stat(cleanRoot); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return CacheCleanupResult{}, nil
		}
		return CacheCleanupResult{}, fmt.Errorf("stat cache directory %q: %w", cleanRoot, err)
	}

	activeSet := make(map[string]struct{}, len(activePaths))
	for _, p := range activePaths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		activeSet[NormalizePathKey(p)] = struct{}{}
	}

	var result CacheCleanupResult
	var dirs []string

	err := filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			if filepath.Clean(path) != cleanRoot {
				dirs = append(dirs, path)
			}
			return nil
		}

		isTemp := strings.Contains(strings.ToLower(d.Name()), ".tmp")
		_, keep := activeSet[NormalizePathKey(path)]
		if keep && !isTemp {
			return nil
		}

		var size int64
		if info, infoErr := d.Info(); infoErr == nil {
			size = info.Size()
		}
		if remErr := os.Remove(path); remErr != nil {
			if errors.Is(remErr, os.ErrNotExist) || isTemp {
				return nil
			}
			return fmt.Errorf("remove cache file %q: %w", path, remErr)
		}
		result.RemovedFiles++
		result.FreedBytes += size
		return nil
	})
	if err != nil {
		return result, err
	}

	for _, dir := range slices.Backward(dirs) {
		entries, readErr := os.ReadDir(dir)
		if readErr == nil && len(entries) == 0 {
			_ = os.Remove(dir)
		}
	}

	return result, nil
}

func resolveProcessedDuration(hasUS bool, us int64, raw string) time.Duration {
	if hasUS {
		return time.Duration(us) * time.Microsecond
	}
	if raw == "" {
		return 0
	}
	return parseClockDuration(raw)
}

func parseClockDuration(raw string) time.Duration {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 3 {
		return 0
	}
	h, errH := strconv.ParseInt(parts[0], 10, 64)
	m, errM := strconv.ParseInt(parts[1], 10, 64)
	s, errS := strconv.ParseFloat(parts[2], 64)
	if errH != nil || errM != nil || errS != nil || h < 0 || m < 0 || s < 0 {
		return 0
	}
	totalSec := float64(h*3600+m*60) + s
	return time.Duration(math.Round(totalSec * float64(time.Second)))
}

func computeProgressPercent(processed, total time.Duration, done bool) float64 {
	if done {
		return 100
	}
	if total <= 0 {
		return -1
	}
	pct := float64(processed) * 100 / float64(total)
	if pct < 0 {
		return 0
	}
	if pct > 99.9 {
		return 99.9
	}
	return pct
}

func evenDimension(v int) int {
	if v <= 0 {
		return 0
	}
	if v%2 != 0 {
		return v - 1
	}
	return v
}

func formatFPSArg(fps float64) string {
	rounded := math.Round(fps*100) / 100
	return strconv.FormatFloat(rounded, 'f', -1, 64)
}

func appendVideoEncoderArgs(args []string, encoder string) []string {
	switch strings.ToLower(strings.TrimSpace(encoder)) {
	case "h264_videotoolbox":
		return append(args, "-c:v", "h264_videotoolbox", "-q:v", "65", "-allow_sw", "1")
	case "h264_nvenc":
		return append(args, "-c:v", "h264_nvenc", "-preset", "p4", "-rc", "vbr", "-cq", "20", "-b:v", "0")
	case "h264_qsv":
		return append(args, "-c:v", "h264_qsv", "-preset", "medium", "-global_quality", "20")
	case "h264_amf":
		return append(args, "-c:v", "h264_amf", "-quality", "balanced", "-rc", "cqp", "-qp_i", "20", "-qp_p", "20")
	case "h264_vaapi":
		return append(args, "-c:v", "h264_vaapi", "-qp", "20")
	default:
		return append(args, "-c:v", "libx264", "-preset", "fast", "-crf", "18")
	}
}

func removeFileWithRetry(path string) {
	if path == "" {
		return
	}
	for range 5 {
		err := os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"tiny-cut/internal/applog"
)

// ExportMode selects the export pipeline strategy.
type ExportMode string

const (
	// ExportModeReencode is the canonical anti-freeze CFR H.264 + 48kHz Stereo AAC MP4 pipeline.
	ExportModeReencode ExportMode = "reencode"
	// ExportModeLossless performs keyframe-snapped `-c copy` concatenation for identical CFR H.264 clips.
	ExportModeLossless ExportMode = "lossless"
)

const (
	// DefaultCompressCRF targets compact software H.264 output (comparable to CompressO Standard).
	DefaultCompressCRF = "31"
	// DefaultCompressNVENCQ calibrates NVENC constant quality to match libx264 slow CRF ~31 bitrate/SSIM.
	DefaultCompressNVENCQ = "39"
	// DefaultCompressQSVQ calibrates Intel QSV ICQ to match libx264 slow CRF ~31 compression ratio.
	DefaultCompressQSVQ = "36"
	// DefaultCompressAMFQPI and DefaultCompressAMFQPP calibrate AMD AMF CQP to match libx264 slow CRF ~31.
	DefaultCompressAMFQPI = "36"
	DefaultCompressAMFQPP = "38"
	// DefaultCompressVideoToolboxQ calibrates Apple VideoToolbox quality to match libx264 slow CRF ~31.
	DefaultCompressVideoToolboxQ = "45"
	// DefaultCompressVAAPIQP calibrates Linux VAAPI QP to match libx264 slow CRF ~31.
	DefaultCompressVAAPIQP = "34"
	// DefaultCompressAudioBitrate reduces stereo AAC bitrate from 192k to 96k for compressed exports.
	DefaultCompressAudioBitrate = "96k"
)

// ExportClip describes a single timeline segment prepared for export.
type ExportClip struct {
	Path      string
	SourceIn  time.Duration
	SourceOut time.Duration
	Probe     ProbeResult
}

// Duration returns the active trimmed duration of the clip.
func (c ExportClip) Duration() time.Duration {
	if c.SourceOut > c.SourceIn {
		return c.SourceOut - c.SourceIn
	}
	if c.SourceIn == 0 && c.SourceOut == 0 && c.Probe.Duration > 0 {
		return c.Probe.Duration
	}
	return 0
}

// LosslessIneligibleReason explains why lossless stream-copy export is unavailable.
type LosslessIneligibleReason string

const (
	LosslessReasonNone             LosslessIneligibleReason = ""
	LosslessReasonNoClips          LosslessIneligibleReason = "no_clips"
	LosslessReasonVFR              LosslessIneligibleReason = "vfr"
	LosslessReasonUnsupportedCodec LosslessIneligibleReason = "unsupported_codec"
	LosslessReasonSpecMismatch     LosslessIneligibleReason = "spec_mismatch"
	LosslessReasonAudioMismatch    LosslessIneligibleReason = "audio_mismatch"
)

// LosslessEligibility reports whether all timeline clips qualify for lossless `-c copy` concat.
type LosslessEligibility struct {
	Eligible bool
	Reason   LosslessIneligibleReason
}

// ExportProgress reports live export progress parsed from FFmpeg `-progress pipe:1`.
type ExportProgress struct {
	Processed time.Duration
	Total     time.Duration
	Speed     float64
	Percent   float64
	ETA       time.Duration
	Encoder   string
	Done      bool
}

// ExportRequest configures a full timeline export execution.
type ExportRequest struct {
	Clips      []ExportClip
	OutputPath string
	Mode       ExportMode
	Target     TargetSpec
	FFmpegPath string
	Encoders   []string
	Compress   bool
}

// ExportResult describes a completed exported MP4 file.
type ExportResult struct {
	OutputPath string
	Mode       ExportMode
	Encoder    string
	Target     TargetSpec
	Duration   time.Duration
	FileSize   int64
	Elapsed    time.Duration
	Compressed bool
}

// ExportError captures a structured export failure with FFmpeg command logs.
type ExportError struct {
	Mode    ExportMode
	Encoder string
	RawLog  string
	Err     error
}

func (e *ExportError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("export %s (%s): %v", e.Mode, e.Encoder, e.Err)
	}
	return fmt.Sprintf("export %s (%s) failed", e.Mode, e.Encoder)
}

func (e *ExportError) Unwrap() error {
	return e.Err
}

// TotalExportDuration returns the summed active duration across all valid clips.
func TotalExportDuration(clips []ExportClip) time.Duration {
	var total time.Duration
	for _, c := range clips {
		if d := c.Duration(); d > 0 {
			total += d
		}
	}
	return total
}

// ResolveExportTarget determines the canonical CFR resolution and frame rate from the primary
// timeline clip (the first clip with valid positive dimensions).
func ResolveExportTarget(clips []ExportClip) TargetSpec {
	return ResolveExportTargetWithFPS(clips, TargetFPSAuto)
}

// ResolveExportTargetWithFPS determines the canonical target resolution from the primary
// timeline clip and applies targetFPS when set to an explicit preset (24/30/60).
func ResolveExportTargetWithFPS(clips []ExportClip, targetFPS int) TargetSpec {
	norm := NormalizeTargetFPS(targetFPS)
	for _, c := range clips {
		w := evenDimension(c.Probe.Width)
		h := evenDimension(c.Probe.Height)
		if w > 0 && h > 0 {
			fps := NormalizeCFRFrameRate(c.Probe)
			if norm > 0 {
				fps = float64(norm)
			}
			return TargetSpec{
				Width:  w,
				Height: h,
				FPS:    fps,
			}
		}
	}
	fps := 30.0
	if norm > 0 {
		fps = float64(norm)
	}
	return TargetSpec{
		Width:  1920,
		Height: 1080,
		FPS:    fps,
	}
}

// CheckLosslessEligibility verifies whether every clip is non-VFR, H.264, and 100% identical in
// resolution, pixel format, frame rate, and audio stream layout for lossless `-c copy` concat.
func CheckLosslessEligibility(clips []ExportClip) LosslessEligibility {
	if len(clips) == 0 {
		return LosslessEligibility{Eligible: false, Reason: LosslessReasonNoClips}
	}

	for _, c := range clips {
		if strings.TrimSpace(c.Path) == "" || c.Duration() <= 0 {
			return LosslessEligibility{Eligible: false, Reason: LosslessReasonNoClips}
		}
		if c.Probe.IsVFR || c.Probe.HasTimestampAnomaly {
			return LosslessEligibility{Eligible: false, Reason: LosslessReasonVFR}
		}
		if !strings.EqualFold(strings.TrimSpace(c.Probe.VideoCodec), "h264") {
			return LosslessEligibility{Eligible: false, Reason: LosslessReasonUnsupportedCodec}
		}
		if c.Probe.HasAudio {
			ac := strings.ToLower(strings.TrimSpace(c.Probe.AudioCodec))
			if ac != "aac" && ac != "mp3" {
				return LosslessEligibility{Eligible: false, Reason: LosslessReasonUnsupportedCodec}
			}
			if c.Probe.AudioSampleRate <= 0 || c.Probe.AudioChannels <= 0 {
				return LosslessEligibility{Eligible: false, Reason: LosslessReasonAudioMismatch}
			}
		}
		if c.Probe.Width <= 0 || c.Probe.Height <= 0 || EffectiveFPS(c.Probe) <= 0 || strings.TrimSpace(c.Probe.PixFmt) == "" {
			return LosslessEligibility{Eligible: false, Reason: LosslessReasonSpecMismatch}
		}
	}

	first := clips[0]
	firstFPS := EffectiveFPS(first.Probe)
	for _, c := range clips[1:] {
		if c.Probe.Width != first.Probe.Width || c.Probe.Height != first.Probe.Height {
			return LosslessEligibility{Eligible: false, Reason: LosslessReasonSpecMismatch}
		}
		if !strings.EqualFold(strings.TrimSpace(c.Probe.PixFmt), strings.TrimSpace(first.Probe.PixFmt)) {
			return LosslessEligibility{Eligible: false, Reason: LosslessReasonSpecMismatch}
		}
		if math.Abs(EffectiveFPS(c.Probe)-firstFPS) > 0.01 {
			return LosslessEligibility{Eligible: false, Reason: LosslessReasonSpecMismatch}
		}
		if c.Probe.HasAudio != first.Probe.HasAudio {
			return LosslessEligibility{Eligible: false, Reason: LosslessReasonAudioMismatch}
		}
		if c.Probe.HasAudio {
			if !strings.EqualFold(strings.TrimSpace(c.Probe.AudioCodec), strings.TrimSpace(first.Probe.AudioCodec)) ||
				c.Probe.AudioSampleRate != first.Probe.AudioSampleRate ||
				c.Probe.AudioChannels != first.Probe.AudioChannels {
				return LosslessEligibility{Eligible: false, Reason: LosslessReasonAudioMismatch}
			}
		}
	}

	return LosslessEligibility{Eligible: true, Reason: LosslessReasonNone}
}

// CheckLosslessEligibilityForTarget checks lossless eligibility and additionally verifies
// that an explicit project targetFPS matches the clips' frame rate (since `-c copy` cannot change FPS).
func CheckLosslessEligibilityForTarget(clips []ExportClip, targetFPS int) LosslessEligibility {
	elig := CheckLosslessEligibility(clips)
	if !elig.Eligible {
		return elig
	}
	norm := NormalizeTargetFPS(targetFPS)
	if norm > 0 && math.Abs(EffectiveFPS(clips[0].Probe)-float64(norm)) > 0.01 {
		return LosslessEligibility{Eligible: false, Reason: LosslessReasonSpecMismatch}
	}
	return elig
}

// BuildExportFilterComplex builds a deterministic CFR video+audio FFmpeg filtergraph that
// normalizes timestamps, aspect-fit scales/pads to target dimensions, converts to 48kHz stereo
// audio (or synthesizes silent audio for silent clips), and concatenates clips gaplessly.
func BuildExportFilterComplex(clips []ExportClip, target TargetSpec) (filterGraph, videoOut, audioOut string) {
	if len(clips) == 0 {
		return "", "", ""
	}
	resolved := normalizeExportTarget(clips, target)
	fpsArg := formatFPSArg(resolved.FPS)

	parts := make([]string, 0, len(clips)*2+1)
	concatInputs := make([]string, 0, len(clips)*2)

	for i, c := range clips {
		dur := c.Duration()
		if dur <= 0 {
			dur = time.Millisecond
		}
		durArg := formatSecondsArg(dur)
		vPad := fmt.Sprintf("[v%d]", i)
		aPad := fmt.Sprintf("[a%d]", i)

		parts = append(parts, fmt.Sprintf(
			"[%d:v]setpts=PTS-STARTPTS,fps=%s,scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:black,setsar=1,format=yuv420p,trim=duration=%s,setpts=PTS-STARTPTS%s",
			i, fpsArg, resolved.Width, resolved.Height, resolved.Width, resolved.Height, durArg, vPad,
		))

		if c.Probe.HasAudio {
			parts = append(parts, fmt.Sprintf(
				"[%d:a]aresample=48000:async=1:first_pts=0,aformat=sample_fmts=fltp:sample_rates=48000:channel_layouts=stereo,apad=whole_dur=%s,atrim=duration=%s,asetpts=PTS-STARTPTS%s",
				i, durArg, durArg, aPad,
			))
		} else {
			parts = append(parts, fmt.Sprintf(
				"anullsrc=channel_layout=stereo:sample_rate=48000,atrim=duration=%s,asetpts=PTS-STARTPTS%s",
				durArg, aPad,
			))
		}
		concatInputs = append(concatInputs, vPad, aPad)
	}

	if len(clips) == 1 {
		return strings.Join(parts, ";"), "[v0]", "[a0]"
	}

	parts = append(parts, fmt.Sprintf(
		"%sconcat=n=%d:v=1:a=1[vout][aout]",
		strings.Join(concatInputs, ""), len(clips),
	))
	return strings.Join(parts, ";"), "[vout]", "[aout]"
}

// BuildExportReencodeArgs constructs FFmpeg CLI arguments for the single canonical anti-freeze
// CFR MP4 export pipeline (H.264 + AAC 48kHz Stereo 192kbps + faststart).
func BuildExportReencodeArgs(clips []ExportClip, target TargetSpec, encoder, outputPath string) []string {
	resolved := normalizeExportTarget(clips, target)
	filterGraph, videoOut, audioOut := BuildExportFilterComplex(clips, resolved)
	return buildExportReencodeArgsWithFilter(clips, resolved, encoder, outputPath, "-filter_complex", filterGraph, videoOut, audioOut, false)
}

// BuildExportCompressedArgs constructs FFmpeg CLI arguments for the default compression preset
// (calibrated H.264 CFR + metadata strip + AAC 48kHz Stereo 96kbps + faststart).
func BuildExportCompressedArgs(clips []ExportClip, target TargetSpec, encoder, outputPath string) []string {
	resolved := normalizeExportTarget(clips, target)
	filterGraph, videoOut, audioOut := BuildExportFilterComplex(clips, resolved)
	return buildExportReencodeArgsWithFilter(clips, resolved, encoder, outputPath, "-filter_complex", filterGraph, videoOut, audioOut, true)
}

func buildExportReencodeArgsWithFilter(
	clips []ExportClip,
	resolved TargetSpec,
	encoder string,
	outputPath string,
	filterFlag string,
	filterValue string,
	videoOut string,
	audioOut string,
	compress bool,
) []string {
	args := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-nostats",
		"-stats_period", "0.1",
		"-progress", "pipe:1",
		"-y",
	}

	for _, c := range clips {
		if c.SourceIn > 0 {
			args = append(args, "-ss", formatSecondsArg(c.SourceIn))
		}
		if dur := c.Duration(); dur > 0 {
			args = append(args, "-t", formatSecondsArg(dur))
		}
		args = append(args, "-i", c.Path)
	}

	args = append(args,
		filterFlag, filterValue,
		"-map", videoOut,
		"-map", audioOut,
	)
	audioBitrate := "192k"
	if compress {
		args = appendCompressedVideoEncoderArgs(args, encoder)
		audioBitrate = DefaultCompressAudioBitrate
	} else {
		args = appendVideoEncoderArgs(args, encoder)
	}
	args = append(args,
		"-pix_fmt", "yuv420p",
		"-fps_mode", "cfr",
		"-r", formatFPSArg(resolved.FPS),
		"-c:a", "aac",
		"-ar", "48000",
		"-ac", "2",
		"-b:a", audioBitrate,
	)
	if compress {
		args = append(args, "-map_metadata", "-1", "-map_chapters", "-1")
	}
	args = append(args,
		"-movflags", "+faststart",
		"-f", "mp4",
		outputPath,
	)
	return args
}

func appendCompressedVideoEncoderArgs(args []string, encoder string) []string {
	switch strings.ToLower(strings.TrimSpace(encoder)) {
	case "h264_videotoolbox":
		return append(args, "-c:v", "h264_videotoolbox", "-q:v", DefaultCompressVideoToolboxQ, "-allow_sw", "1")
	case "h264_nvenc":
		return append(args, "-c:v", "h264_nvenc", "-preset", "p5", "-tune", "hq", "-rc", "vbr", "-cq", DefaultCompressNVENCQ, "-b:v", "0")
	case "h264_qsv":
		return append(args, "-c:v", "h264_qsv", "-preset", "slow", "-global_quality", DefaultCompressQSVQ)
	case "h264_amf":
		return append(args, "-c:v", "h264_amf", "-quality", "quality", "-rc", "cqp", "-qp_i", DefaultCompressAMFQPI, "-qp_p", DefaultCompressAMFQPP)
	case "h264_vaapi":
		return append(args, "-c:v", "h264_vaapi", "-qp", DefaultCompressVAAPIQP)
	default:
		return append(args, "-c:v", "libx264", "-preset", "slow", "-crf", DefaultCompressCRF)
	}
}

// BuildExportLosslessConcatList builds an ffconcat v1.0 manifest with keyframe-snapped inpoint/outpoint directives.
func BuildExportLosslessConcatList(clips []ExportClip) string {
	var b strings.Builder
	b.WriteString("ffconcat version 1.0\n")
	for _, c := range clips {
		clean := filepath.ToSlash(c.Path)
		escaped := strings.ReplaceAll(clean, "'", `'\''`)
		b.WriteString("file '")
		b.WriteString(escaped)
		b.WriteString("'\n")
		if c.SourceIn > 0 {
			b.WriteString("inpoint ")
			b.WriteString(formatSecondsArg(c.SourceIn))
			b.WriteByte('\n')
		}
		if c.SourceOut > 0 && (c.Probe.Duration <= 0 || c.SourceOut < c.Probe.Duration-time.Millisecond) {
			b.WriteString("outpoint ")
			b.WriteString(formatSecondsArg(c.SourceOut))
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// BuildExportLosslessArgs constructs FFmpeg CLI arguments for fast lossless `-c copy` concatenation.
func BuildExportLosslessArgs(concatListPath, outputPath string) []string {
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-nostats",
		"-stats_period", "0.1",
		"-progress", "pipe:1",
		"-y",
		"-f", "concat",
		"-safe", "0",
		"-i", concatListPath,
		"-map", "0:v:0",
		"-map", "0:a:0?",
		"-c", "copy",
		"-movflags", "+faststart",
		"-f", "mp4",
		outputPath,
	}
}

// ComputeExportETA estimates remaining export wall-clock duration from FFmpeg speed or elapsed wall time.
func ComputeExportETA(processed, total time.Duration, speed float64, wallElapsed time.Duration) time.Duration {
	if total <= 0 || processed >= total {
		return 0
	}
	remaining := total - processed
	if speed > 0.01 && !math.IsNaN(speed) && !math.IsInf(speed, 0) {
		etaSec := remaining.Seconds() / speed
		if etaSec < 0 {
			return 0
		}
		return time.Duration(math.Round(etaSec)) * time.Second
	}
	if processed > 100*time.Millisecond && wallElapsed > 100*time.Millisecond {
		ratio := float64(remaining) / float64(processed)
		etaSec := wallElapsed.Seconds() * ratio
		if etaSec > 0 {
			return time.Duration(math.Round(etaSec)) * time.Second
		}
	}
	return 0
}

// FormatETA formats an estimated remaining duration as tabular MM:SS or HH:MM:SS, or "--" when unknown.
func FormatETA(d time.Duration) string {
	if d <= 0 {
		return "--"
	}
	totalSec := int64((d + 500*time.Millisecond) / time.Second)
	if totalSec <= 0 {
		totalSec = 1
	}
	sec := totalSec % 60
	totalMin := totalSec / 60
	minPart := totalMin % 60
	hours := totalMin / 60
	if hours > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", hours, minPart, sec)
	}
	return fmt.Sprintf("%02d:%02d", minPart, sec)
}

// NextExportFilePath returns a non-colliding export file path in dir formatted as tinycut_YYYYMMDD_NN.mp4.
func NextExportFilePath(dir string, now time.Time) string {
	cleanDir := filepath.Clean(dir)
	if cleanDir == "" || cleanDir == "." {
		cleanDir = "."
	}
	dateTag := now.Format("20060102")
	for seq := 1; seq <= 9999; seq++ {
		name := fmt.Sprintf("tinycut_%s_%02d.mp4", dateTag, seq)
		candidate := filepath.Join(cleanDir, name)
		if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate
		}
	}
	return filepath.Join(cleanDir, fmt.Sprintf("tinycut_%s_%d.mp4", dateTag, now.Unix()))
}

// RunExport executes either the lossless concat or canonical anti-freeze CFR re-encode pipeline,
// writing atomically via a sibling temporary file and cleaning up all temporary artifacts on error/cancel.
func RunExport(
	ctx context.Context,
	req ExportRequest,
	onProgress func(ExportProgress),
) (ExportResult, error) {
	if len(req.Clips) == 0 {
		return ExportResult{}, errors.New("export clips list is empty")
	}
	for i, c := range req.Clips {
		if strings.TrimSpace(c.Path) == "" {
			return ExportResult{}, fmt.Errorf("export clip %d path is empty", i)
		}
		if c.Duration() <= 0 {
			return ExportResult{}, fmt.Errorf("export clip %d has non-positive duration", i)
		}
	}
	if strings.TrimSpace(req.OutputPath) == "" {
		return ExportResult{}, errors.New("export output path is empty")
	}
	if strings.TrimSpace(req.FFmpegPath) == "" {
		return ExportResult{}, errors.New("ffmpeg executable is not configured")
	}

	mode := req.Mode
	if mode == "" {
		mode = ExportModeReencode
	}
	if mode != ExportModeReencode && mode != ExportModeLossless {
		return ExportResult{}, fmt.Errorf("unsupported export mode %q", mode)
	}

	absOutput := req.OutputPath
	if abs, err := filepath.Abs(req.OutputPath); err == nil {
		absOutput = abs
	}
	outDir := filepath.Dir(absOutput)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return ExportResult{}, fmt.Errorf("create export directory %q: %w", outDir, err)
	}

	totalDur := TotalExportDuration(req.Clips)
	target := normalizeExportTarget(req.Clips, req.Target)

	applog.Info("export started",
		"mode", string(mode),
		"compress", req.Compress,
		"clips", len(req.Clips),
		"duration", totalDur.String(),
		"width", target.Width,
		"height", target.Height,
		"fps", target.FPS,
		"output", absOutput,
	)

	if mode == ExportModeLossless {
		if req.Compress {
			return ExportResult{}, &ExportError{
				Mode:    ExportModeLossless,
				Encoder: "copy",
				Err:     errors.New("compression cannot be combined with lossless stream-copy export"),
			}
		}
		elig := CheckLosslessEligibility(req.Clips)
		if !elig.Eligible {
			applog.Warn("lossless export ineligible", "reason", string(elig.Reason))
			return ExportResult{}, &ExportError{
				Mode:    ExportModeLossless,
				Encoder: "copy",
				Err:     fmt.Errorf("lossless concat ineligible: %s", elig.Reason),
			}
		}

		concatFile, err := os.CreateTemp(outDir, ".tinycut-concat-*.txt")
		if err != nil {
			applog.Error("create export concat manifest failed", "err", err)
			return ExportResult{}, fmt.Errorf("create concat list file: %w", err)
		}
		concatPath := concatFile.Name()
		manifest := BuildExportLosslessConcatList(req.Clips)
		if _, err := concatFile.WriteString(manifest); err != nil {
			_ = concatFile.Close()
			removeFileWithRetry(concatPath)
			applog.Error("write export concat manifest failed", "err", err)
			return ExportResult{}, fmt.Errorf("write concat list file: %w", err)
		}
		if err := concatFile.Close(); err != nil {
			removeFileWithRetry(concatPath)
			applog.Error("close export concat manifest failed", "err", err)
			return ExportResult{}, fmt.Errorf("close concat list file: %w", err)
		}
		defer removeFileWithRetry(concatPath)

		res, err := runExportAttempt(
			ctx,
			req.FFmpegPath,
			absOutput,
			totalDur,
			ExportModeLossless,
			"copy",
			target,
			func(tmpOut string) []string {
				return BuildExportLosslessArgs(concatPath, tmpOut)
			},
			onProgress,
		)
		logExportOutcome(res, err)
		return res, err
	}

	filterGraph, videoOut, audioOut := BuildExportFilterComplex(req.Clips, target)
	filterFlag := "-filter_complex"
	filterValue := filterGraph
	if len(filterGraph) > 8192 {
		scriptFile, err := os.CreateTemp(outDir, ".tinycut-filter-*.txt")
		if err != nil {
			return ExportResult{}, fmt.Errorf("create filter script file: %w", err)
		}
		scriptPath := scriptFile.Name()
		if _, err := scriptFile.WriteString(filterGraph); err != nil {
			_ = scriptFile.Close()
			removeFileWithRetry(scriptPath)
			return ExportResult{}, fmt.Errorf("write filter script file: %w", err)
		}
		if err := scriptFile.Close(); err != nil {
			removeFileWithRetry(scriptPath)
			return ExportResult{}, fmt.Errorf("close filter script file: %w", err)
		}
		defer removeFileWithRetry(scriptPath)
		filterFlag = "-filter_complex_script"
		filterValue = scriptPath
	}

	encoders := EncoderFallbackChain(req.Encoders)
	var lastErr error
	for _, enc := range encoders {
		if ctx.Err() != nil {
			return ExportResult{}, ctx.Err()
		}
		res, err := runExportAttempt(
			ctx,
			req.FFmpegPath,
			absOutput,
			totalDur,
			ExportModeReencode,
			enc,
			target,
			func(tmpOut string) []string {
				return buildExportReencodeArgsWithFilter(req.Clips, target, enc, tmpOut, filterFlag, filterValue, videoOut, audioOut, req.Compress)
			},
			onProgress,
		)
		if err == nil {
			res.Compressed = req.Compress
			logExportOutcome(res, nil)
			return res, nil
		}
		lastErr = err
		if ctx.Err() != nil || enc == "libx264" {
			logExportOutcome(ExportResult{}, err)
			return ExportResult{}, err
		}
		applog.Warn("hardware export encoder failed, falling back", "failed_encoder", enc, "err", err)
	}

	logExportOutcome(ExportResult{}, lastErr)
	return ExportResult{}, lastErr
}

func logExportOutcome(res ExportResult, err error) {
	if err == nil {
		applog.Info("export completed",
			"mode", string(res.Mode),
			"encoder", res.Encoder,
			"elapsed", res.Elapsed.Round(time.Millisecond).String(),
			"bytes", res.FileSize,
			"output", res.OutputPath,
		)
		return
	}
	if errors.Is(err, context.Canceled) {
		applog.Warn("export canceled")
		return
	}
	rawLog := ""
	if eErr, ok := errors.AsType[*ExportError](err); ok {
		rawLog = applog.TruncateTail(eErr.RawLog, 1024)
	}
	applog.Error("export failed", "err", err, "raw_log", rawLog)
}

func runExportAttempt(
	ctx context.Context,
	ffmpegPath string,
	destPath string,
	totalDur time.Duration,
	mode ExportMode,
	encoder string,
	target TargetSpec,
	buildArgs func(tempOutputPath string) []string,
	onProgress func(ExportProgress),
) (ExportResult, error) {
	startedAt := time.Now()
	dir := filepath.Dir(destPath)
	tmpFile, err := os.CreateTemp(dir, ".tinycut-export-*.tmp.mp4")
	if err != nil {
		return ExportResult{}, fmt.Errorf("create temp export file: %w", err)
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
		return ExportResult{}, fmt.Errorf("open ffmpeg progress pipe: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if onProgress != nil {
		onProgress(ExportProgress{
			Total:   totalDur,
			Encoder: encoder,
		})
	}

	if err := cmd.Start(); err != nil {
		return ExportResult{}, &ExportError{
			Mode:    mode,
			Encoder: encoder,
			RawLog:  buildRawCommandLog(ffmpegPath, args, stderr.String(), err),
			Err:     err,
		}
	}

	var wrappedProgress func(PreprocessProgress)
	if onProgress != nil {
		wrappedProgress = func(p PreprocessProgress) {
			eta := ComputeExportETA(p.Processed, totalDur, p.Speed, time.Since(startedAt))
			onProgress(ExportProgress{
				Processed: p.Processed,
				Total:     totalDur,
				Speed:     p.Speed,
				Percent:   p.Percent,
				ETA:       eta,
				Encoder:   encoder,
				Done:      p.Done,
			})
		}
	}

	parseErr := ParseFFmpegProgress(stdout, totalDur, wrappedProgress)
	waitErr := cmd.Wait()

	if ctx.Err() != nil {
		return ExportResult{}, ctx.Err()
	}
	if waitErr != nil {
		return ExportResult{}, &ExportError{
			Mode:    mode,
			Encoder: encoder,
			RawLog:  buildRawCommandLog(ffmpegPath, args, stderr.String(), waitErr),
			Err:     waitErr,
		}
	}
	if parseErr != nil {
		return ExportResult{}, &ExportError{
			Mode:    mode,
			Encoder: encoder,
			RawLog:  buildRawCommandLog(ffmpegPath, args, stderr.String(), parseErr),
			Err:     parseErr,
		}
	}

	info, statErr := os.Stat(tmpPath)
	if statErr != nil || info.Size() == 0 {
		emptyErr := errors.New("ffmpeg produced an empty export file")
		if statErr != nil {
			emptyErr = statErr
		}
		return ExportResult{}, &ExportError{
			Mode:    mode,
			Encoder: encoder,
			RawLog:  buildRawCommandLog(ffmpegPath, args, stderr.String(), emptyErr),
			Err:     emptyErr,
		}
	}

	_ = os.Remove(destPath)
	if err := os.Rename(tmpPath, destPath); err != nil {
		return ExportResult{}, fmt.Errorf("install export file %q: %w", destPath, err)
	}
	success = true

	return ExportResult{
		OutputPath: destPath,
		Mode:       mode,
		Encoder:    encoder,
		Target:     target,
		Duration:   totalDur,
		FileSize:   info.Size(),
		Elapsed:    time.Since(startedAt),
	}, nil
}

func normalizeExportTarget(clips []ExportClip, target TargetSpec) TargetSpec {
	resolved := ResolveExportTarget(clips)
	w := evenDimension(target.Width)
	h := evenDimension(target.Height)
	if w > 0 && h > 0 {
		resolved.Width = w
		resolved.Height = h
	}
	if target.FPS > 0 && !math.IsNaN(target.FPS) && !math.IsInf(target.FPS, 0) {
		resolved.FPS = target.FPS
	}
	return resolved
}

func formatSecondsArg(d time.Duration) string {
	if d <= 0 {
		return "0.000000"
	}
	return fmt.Sprintf("%.6f", d.Seconds())
}

package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// HealthStatus classifies whether an imported video asset can be previewed/edited natively
// or requires preprocessing (remux or transcode to CFR MP4).
type HealthStatus string

const (
	HealthPending   HealthStatus = "pending"
	HealthNative    HealthStatus = "native"
	HealthRemux     HealthStatus = "remux"
	HealthTranscode HealthStatus = "transcode"
	HealthError     HealthStatus = "error"
)

// HealthReason explains why an asset requires preprocessing or failed inspection.
type HealthReason string

const (
	ReasonContainerUnsupported  HealthReason = "container_unsupported"
	ReasonVFR                   HealthReason = "vfr"
	ReasonTimestampAnomaly      HealthReason = "timestamp_anomaly"
	ReasonCodecUnsupported      HealthReason = "codec_unsupported"
	ReasonAudioCodecUnsupported HealthReason = "audio_codec_unsupported"
	ReasonNoVideoStream         HealthReason = "no_video_stream"
	ReasonSpecMismatch          HealthReason = "spec_mismatch"
)

// ProbeErrorKind categorizes ffprobe inspection failures for localized user display.
type ProbeErrorKind string

const (
	ProbeErrFileNotFound         ProbeErrorKind = "file_not_found"
	ProbeErrNotVideo             ProbeErrorKind = "not_video"
	ProbeErrCorruptOrUnsupported ProbeErrorKind = "corrupt_or_unsupported"
	ProbeErrTimeout              ProbeErrorKind = "timeout"
	ProbeErrExecFailed           ProbeErrorKind = "exec_failed"
)

// ProbeError represents a structured failure during ffprobe inspection while preserving raw logs.
type ProbeError struct {
	Kind   ProbeErrorKind
	RawLog string
	Err    error
}

func (e *ProbeError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Kind, e.Err)
	}
	return string(e.Kind)
}

func (e *ProbeError) Unwrap() error {
	return e.Err
}

// ProbeResult holds normalized stream/container metadata and health classification for a media file.
type ProbeResult struct {
	FormatName          string
	ContainerExt        string
	Duration            time.Duration
	BitRate             int64
	Width               int
	Height              int
	VideoCodec          string
	PixFmt              string
	AvgFrameRate        float64
	RealFrameRate       float64
	HasAudio            bool
	AudioCodec          string
	AudioSampleRate     int
	AudioChannels       int
	StartTime           float64
	IsVFR               bool
	HasTimestampAnomaly bool
	Health              HealthStatus
	Reasons             []HealthReason
}

// ParseFraction parses an ffprobe rational string such as "30000/1001" into a float64.
// Returns 0 for invalid, zero, or negative-denominator values.
func ParseFraction(raw string) float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "0/0" {
		return 0
	}
	numStr, denStr, hasSlash := strings.Cut(raw, "/")
	if !hasSlash {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0
		}
		return v
	}
	num, errNum := strconv.ParseFloat(strings.TrimSpace(numStr), 64)
	den, errDen := strconv.ParseFloat(strings.TrimSpace(denStr), 64)
	if errNum != nil || errDen != nil || den <= 0 || num < 0 {
		return 0
	}
	v := num / den
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// DetectVFR determines whether avgFPS and realFPS indicate variable frame rate media.
func DetectVFR(avgFPS, realFPS float64) bool {
	if realFPS > 240 && avgFPS > 0 && avgFPS < 120 {
		return true
	}
	if avgFPS <= 0 || realFPS <= 0 {
		return false
	}
	diff := math.Abs(avgFPS - realFPS)
	return diff/max(avgFPS, realFPS) > 0.02
}

// DiagnoseHealth evaluates container, codec, VFR, and timestamp properties on res,
// updating IsVFR, HasTimestampAnomaly, Health, and Reasons in-place.
func DiagnoseHealth(res *ProbeResult) {
	res.Reasons = nil
	res.IsVFR = false
	res.HasTimestampAnomaly = false
	res.VideoCodec = strings.ToLower(strings.TrimSpace(res.VideoCodec))
	res.AudioCodec = strings.ToLower(strings.TrimSpace(res.AudioCodec))
	res.FormatName = strings.ToLower(strings.TrimSpace(res.FormatName))
	res.ContainerExt = strings.ToLower(strings.TrimSpace(res.ContainerExt))

	if res.Width <= 0 || res.Height <= 0 || res.VideoCodec == "" {
		res.Health = HealthError
		res.Reasons = append(res.Reasons, ReasonNoVideoStream)
		return
	}

	if DetectVFR(res.AvgFrameRate, res.RealFrameRate) {
		res.IsVFR = true
		res.Reasons = append(res.Reasons, ReasonVFR)
	}

	if res.Duration <= 0 || res.StartTime < -1.0 || res.StartTime > 10.0 {
		res.HasTimestampAnomaly = true
		res.Reasons = append(res.Reasons, ReasonTimestampAnomaly)
	}

	videoOK := res.VideoCodec == "h264"
	if !videoOK {
		res.Reasons = append(res.Reasons, ReasonCodecUnsupported)
	}

	audioOK := !res.HasAudio || res.AudioCodec == "aac" || res.AudioCodec == "mp3"
	if !audioOK {
		res.Reasons = append(res.Reasons, ReasonAudioCodecUnsupported)
	}

	nativeContainer := isNativeMFContainer(res.ContainerExt, res.FormatName)
	if !nativeContainer {
		res.Reasons = append(res.Reasons, ReasonContainerUnsupported)
	}

	switch {
	case res.IsVFR || res.HasTimestampAnomaly || !videoOK || !audioOK:
		res.Health = HealthTranscode
	case !nativeContainer:
		res.Health = HealthRemux
	default:
		res.Health = HealthNative
	}
}

func isNativeMFContainer(ext, formatName string) bool {
	switch ext {
	case ".mp4", ".m4v", ".mov":
	default:
		return false
	}
	if formatName == "" {
		return true
	}
	for _, bad := range []string{"matroska", "webm", "flv", "mpegts", "avi", "asf"} {
		if strings.Contains(formatName, bad) {
			return false
		}
	}
	return strings.Contains(formatName, "mp4") || strings.Contains(formatName, "mov")
}

type ffprobeOutput struct {
	Streams []ffprobeStream `json:"streams"`
	Format  ffprobeFormat   `json:"format"`
}

type ffprobeStream struct {
	CodecType     string             `json:"codec_type"`
	CodecName     string             `json:"codec_name"`
	Width         int                `json:"width"`
	Height        int                `json:"height"`
	PixFmt        string             `json:"pix_fmt"`
	AvgFrameRate  string             `json:"avg_frame_rate"`
	RealFrameRate string             `json:"r_frame_rate"`
	Duration      string             `json:"duration"`
	StartTime     string             `json:"start_time"`
	SampleRate    string             `json:"sample_rate"`
	Channels      int                `json:"channels"`
	Disposition   ffprobeDisposition `json:"disposition"`
}

type ffprobeDisposition struct {
	AttachedPic int `json:"attached_pic"`
}

type ffprobeFormat struct {
	FormatName string `json:"format_name"`
	Duration   string `json:"duration"`
	BitRate    string `json:"bit_rate"`
	StartTime  string `json:"start_time"`
}

// ParseFFprobeJSON decodes `ffprobe -print_format json -show_format -show_streams` output
// and runs health diagnosis for filePath.
func ParseFFprobeJSON(filePath string, stdout []byte) (ProbeResult, error) {
	var parsed ffprobeOutput
	if err := json.Unmarshal(stdout, &parsed); err != nil {
		return ProbeResult{}, &ProbeError{
			Kind:   ProbeErrCorruptOrUnsupported,
			RawLog: string(stdout),
			Err:    fmt.Errorf("decode ffprobe json: %w", err),
		}
	}

	var video *ffprobeStream
	var audio *ffprobeStream
	for i := range parsed.Streams {
		st := &parsed.Streams[i]
		switch st.CodecType {
		case "video":
			if video == nil && st.Disposition.AttachedPic == 0 {
				video = st
			}
		case "audio":
			if audio == nil {
				audio = st
			}
		}
	}

	if video == nil {
		return ProbeResult{}, &ProbeError{
			Kind:   ProbeErrNotVideo,
			RawLog: string(stdout),
			Err:    errors.New("no primary video stream found"),
		}
	}

	durSec := parseFloatOrZero(parsed.Format.Duration)
	if durSec <= 0 {
		durSec = parseFloatOrZero(video.Duration)
	}
	startSec := parseFloatOrZero(parsed.Format.StartTime)
	if parsed.Format.StartTime == "" {
		startSec = parseFloatOrZero(video.StartTime)
	}

	res := ProbeResult{
		FormatName:    parsed.Format.FormatName,
		ContainerExt:  strings.ToLower(filepath.Ext(filePath)),
		Duration:      time.Duration(math.Round(durSec * float64(time.Second))),
		BitRate:       parseInt64OrZero(parsed.Format.BitRate),
		Width:         video.Width,
		Height:        video.Height,
		VideoCodec:    video.CodecName,
		PixFmt:        video.PixFmt,
		AvgFrameRate:  ParseFraction(video.AvgFrameRate),
		RealFrameRate: ParseFraction(video.RealFrameRate),
		StartTime:     startSec,
	}

	if audio != nil {
		res.HasAudio = true
		res.AudioCodec = audio.CodecName
		res.AudioSampleRate = int(parseInt64OrZero(audio.SampleRate))
		res.AudioChannels = audio.Channels
	}

	DiagnoseHealth(&res)
	if res.Health == HealthError {
		return res, &ProbeError{
			Kind:   ProbeErrNotVideo,
			RawLog: string(stdout),
			Err:    errors.New("invalid video dimensions or codec"),
		}
	}

	return res, nil
}

// ProbeFile executes ffprobe against filePath and returns its normalized metadata and health diagnosis.
func ProbeFile(ctx context.Context, ffprobePath, filePath string) (ProbeResult, error) {
	if _, err := os.Stat(filePath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ProbeResult{}, &ProbeError{
				Kind:   ProbeErrFileNotFound,
				RawLog: err.Error(),
				Err:    err,
			}
		}
		return ProbeResult{}, &ProbeError{
			Kind:   ProbeErrExecFailed,
			RawLog: err.Error(),
			Err:    err,
		}
	}

	if strings.TrimSpace(ffprobePath) == "" {
		return ProbeResult{}, &ProbeError{
			Kind:   ProbeErrExecFailed,
			RawLog: "ffprobe path is empty",
			Err:    errors.New("ffprobe executable is not configured"),
		}
	}

	absPath := filePath
	if p, err := filepath.Abs(filePath); err == nil {
		absPath = p
	}

	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	args := []string{
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		absPath,
	}
	cmd := exec.CommandContext(runCtx, ffprobePath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	rawErrLog := buildRawCommandLog(ffprobePath, args, stderr.String(), err)
	if err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return ProbeResult{}, &ProbeError{
				Kind:   ProbeErrTimeout,
				RawLog: rawErrLog,
				Err:    runCtx.Err(),
			}
		}
		kind := ProbeErrExecFailed
		if strings.TrimSpace(stderr.String()) != "" {
			kind = ProbeErrCorruptOrUnsupported
		}
		return ProbeResult{}, &ProbeError{
			Kind:   kind,
			RawLog: rawErrLog,
			Err:    err,
		}
	}

	res, parseErr := ParseFFprobeJSON(absPath, stdout.Bytes())
	if parseErr != nil {
		var pErr *ProbeError
		if errors.As(parseErr, &pErr) && strings.TrimSpace(stderr.String()) != "" {
			pErr.RawLog = rawErrLog + "\n" + pErr.RawLog
		}
		return res, parseErr
	}
	if !res.IsVFR && isISOBMFFFormat(res.ContainerExt, res.FormatName) {
		if isVFR, ok, _ := DetectMP4VFR(absPath); ok && isVFR {
			applyDetectedVFR(&res)
		}
	}
	return res, nil
}

func isISOBMFFFormat(ext, formatName string) bool {
	if isNativeMFContainer(ext, formatName) {
		return true
	}
	lower := strings.ToLower(formatName)
	for _, token := range []string{"mp4", "mov", "3gp", "m4a", "mj2", "quicktime"} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

func applyDetectedVFR(res *ProbeResult) {
	if res == nil {
		return
	}
	res.IsVFR = true
	if !slices.Contains(res.Reasons, ReasonVFR) {
		res.Reasons = append(res.Reasons, ReasonVFR)
	}
	if res.Health != HealthError {
		res.Health = HealthTranscode
	}
}

func buildRawCommandLog(bin string, args []string, stderr string, err error) string {
	var b strings.Builder
	b.WriteString(bin)
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(a)
	}
	if err != nil {
		b.WriteString("\nerror: ")
		b.WriteString(err.Error())
	}
	if trimmed := strings.TrimSpace(stderr); trimmed != "" {
		b.WriteString("\nstderr:\n")
		b.WriteString(trimmed)
	}
	return b.String()
}

// EffectiveFPS returns the preferred display/comparison frame rate for a ProbeResult.
func EffectiveFPS(r ProbeResult) float64 {
	if r.AvgFrameRate > 0 {
		return r.AvgFrameRate
	}
	return r.RealFrameRate
}

// SpecsDiffer reports whether two healthy ProbeResults differ in resolution, codec, or frame rate.
func SpecsDiffer(a, b ProbeResult) bool {
	if a.Width != b.Width || a.Height != b.Height {
		return true
	}
	if !strings.EqualFold(a.VideoCodec, b.VideoCodec) {
		return true
	}
	fpsA := EffectiveFPS(a)
	fpsB := EffectiveFPS(b)
	if fpsA > 0 && fpsB > 0 && math.Abs(fpsA-fpsB) > 0.5 {
		return true
	}
	return false
}

// FormatDuration formats a duration with centisecond precision using fixed-width fields
// ("MM:SS.cc" under one hour, "HH:MM:SS.cc" at or above one hour).
func FormatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalCentis := int64(math.Round(d.Seconds() * 100))
	centis := totalCentis % 100
	totalSec := totalCentis / 100
	secs := totalSec % 60
	totalMin := totalSec / 60
	mins := totalMin % 60
	hours := totalMin / 60
	if hours > 0 {
		return fmt.Sprintf("%02d:%02d:%02d.%02d", hours, mins, secs, centis)
	}
	return fmt.Sprintf("%02d:%02d.%02d", mins, secs, centis)
}

// FormatResolutionLabel returns a compact resolution tag (e.g. "1080p", "4K", or "1080x1920").
func FormatResolutionLabel(w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	switch {
	case w == 3840 && h == 2160:
		return "4K"
	case w == 2560 && h == 1440:
		return "1440p"
	case w == 1920 && h == 1080:
		return "1080p"
	case w == 1280 && h == 720:
		return "720p"
	case (w == 854 || w == 640) && h == 480:
		return "480p"
	default:
		return fmt.Sprintf("%dx%d", w, h)
	}
}

// FormatFPSLabel formats a frame rate concisely (e.g. "30fps" or "29.97fps").
func FormatFPSLabel(fps float64) string {
	if fps <= 0 {
		return ""
	}
	rounded := math.Round(fps)
	if math.Abs(fps-rounded) < 0.01 {
		return fmt.Sprintf("%.0ffps", rounded)
	}
	return fmt.Sprintf("%.2ffps", fps)
}

// FormatCodecLabel converts an ffprobe codec identifier into a clean UI badge label.
func FormatCodecLabel(codec string) string {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "":
		return ""
	case "h264":
		return "H.264"
	case "hevc", "h265":
		return "H.265"
	case "vp9":
		return "VP9"
	case "vp8":
		return "VP8"
	case "av1":
		return "AV1"
	case "mpeg4":
		return "MPEG-4"
	default:
		return strings.ToUpper(codec)
	}
}

// FormatSpecSummary renders the compact monospace spec summary for a media card
// (e.g. "1080p · 30fps · H.264").
func FormatSpecSummary(r ProbeResult) string {
	parts := make([]string, 0, 3)
	if res := FormatResolutionLabel(r.Width, r.Height); res != "" {
		parts = append(parts, res)
	}
	if fps := FormatFPSLabel(EffectiveFPS(r)); fps != "" {
		parts = append(parts, fps)
	}
	if codec := FormatCodecLabel(r.VideoCodec); codec != "" {
		parts = append(parts, codec)
	}
	return strings.Join(parts, " · ")
}

func parseFloatOrZero(raw string) float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "N/A" {
		return 0
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func parseInt64OrZero(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "N/A" {
		return 0
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

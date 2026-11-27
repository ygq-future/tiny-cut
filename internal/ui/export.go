package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

type exportErrorKind uint8

const (
	exportErrNone exportErrorKind = iota
	exportErrNoClips
	exportErrMissingClips
	exportErrNoFFmpeg
	exportErrGeneric
)

// ExportStatus tracks the lifecycle of the export modal and pipeline.
type ExportStatus uint8

const (
	ExportIdle ExportStatus = iota
	ExportRunning
	ExportDone
	ExportCanceled
	ExportFailed
)

// ExportConfig configures an ExportState controller.
type ExportConfig struct {
	Pool                *media.Pool
	Timeline            *TimelineState
	GetBinaries         func() media.Binaries
	GetEncoder          func() string
	GetSettings         func() settings.Settings
	GetTargetFPS        func() int
	OnTargetFPSChanged  func(fps int)
	FallbackDir         string
	Now                 func() time.Time
	PickSavePath        func(defaultPath string) (string, error)
	RunExport           func(ctx context.Context, req media.ExportRequest, onProgress func(media.ExportProgress)) (media.ExportResult, error)
	RevealFile          func(path string) error
	PlayFile            func(path string) error
	OnSaveLastExportDir func(dir string)
	OnPausePreview      func()
	OnTaskbarProgress   func(active bool, fraction float64)
	OnInvalidate        func()
}

// ExportState coordinates export preparation, lossless eligibility evaluation,
// background FFmpeg export execution, cancellation, and post-export actions.
type ExportState struct {
	cfg        ExportConfig
	rootCtx    context.Context
	rootCancel context.CancelFunc
	wg         sync.WaitGroup

	mu                sync.Mutex
	closed            bool
	open              bool
	browsing          bool
	status            ExportStatus
	clips             []media.ExportClip
	targetFPS         int
	target            media.TargetSpec
	totalDur          time.Duration
	eligibility       media.LosslessEligibility
	lossless          bool
	outputPath        string
	customOutputPath  bool
	defaultExportDir  string
	preferredEncoder  string
	progress          media.ExportProgress
	result            media.ExportResult
	errKind           exportErrorKind
	errDetail         string
	missingClips      int
	rawLog            string
	actionErr         string
	logExpanded       bool
	jobSeq            uint64
	runCancel         context.CancelFunc
	services          mygoui.Services
	pickSavePath      func(defaultPath string) (string, error)
	onTaskbarProgress func(active bool, fraction float64)
}

// NewExportState initializes an ExportState controller.
func NewExportState(cfg ExportConfig) *ExportState {
	if cfg.RunExport == nil {
		cfg.RunExport = media.RunExport
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	rootCtx, rootCancel := context.WithCancel(context.Background())
	return &ExportState{
		cfg:               cfg,
		rootCtx:           rootCtx,
		rootCancel:        rootCancel,
		pickSavePath:      cfg.PickSavePath,
		onTaskbarProgress: cfg.OnTaskbarProgress,
	}
}

// ResolveDefaultExportDir chooses the initial output directory according to user policy.
func ResolveDefaultExportDir(
	policy settings.ExportDirPolicy,
	lastExportDir string,
	firstSourcePath string,
	fallbackDir string,
) string {
	if policy == settings.ExportDirLast && strings.TrimSpace(lastExportDir) != "" {
		return filepath.Clean(lastExportDir)
	}
	if strings.TrimSpace(firstSourcePath) != "" {
		return filepath.Dir(firstSourcePath)
	}
	if strings.TrimSpace(lastExportDir) != "" {
		return filepath.Clean(lastExportDir)
	}
	if strings.TrimSpace(fallbackDir) != "" {
		return filepath.Clean(fallbackDir)
	}
	return "."
}

func collectTimelineExportClips(
	pool *media.Pool,
	tlClips []timeline.Clip,
) (clips []media.ExportClip, firstSourcePath string, missingClips int) {
	if pool == nil || len(tlClips) == 0 {
		return nil, "", 0
	}
	clips = make([]media.ExportClip, 0, len(tlClips))
	for _, tc := range tlClips {
		asset, ok := pool.AssetByID(tc.AssetID)
		if !ok || asset.IsMissing() {
			missingClips++
			continue
		}
		effPath := asset.EffectivePath()
		if strings.TrimSpace(effPath) == "" || tc.Duration() <= 0 {
			continue
		}
		if firstSourcePath == "" {
			if strings.TrimSpace(asset.Path) != "" {
				firstSourcePath = asset.Path
			} else {
				firstSourcePath = effPath
			}
		}
		clips = append(clips, media.ExportClip{
			Path:      effPath,
			SourceIn:  tc.SourceIn,
			SourceOut: tc.SourceOut,
			Probe:     asset.Probe,
		})
	}
	return clips, firstSourcePath, missingClips
}

// SetPickSavePath registers the native save-file dialog callback.
func (s *ExportState) SetPickSavePath(fn func(defaultPath string) (string, error)) {
	s.mu.Lock()
	s.pickSavePath = fn
	s.mu.Unlock()
}

// SetTaskbarProgress registers the native window taskbar progress callback.
func (s *ExportState) SetTaskbarProgress(fn func(active bool, fraction float64)) {
	s.mu.Lock()
	s.onTaskbarProgress = fn
	s.mu.Unlock()
}

// ExportInlineSnapshot captures the inspector's live export draft (when idle)
// or the frozen running job snapshot (when an export is in progress).
type ExportInlineSnapshot struct {
	Status           ExportStatus
	Running          bool
	Browsing         bool
	ClipCount        int
	MissingClips     int
	Target           media.TargetSpec
	TotalDur         time.Duration
	Eligibility      media.LosslessEligibility
	Lossless         bool
	OutputPath       string
	PreferredEncoder string
	Progress         media.ExportProgress
	Result           media.ExportResult
	ErrKind          exportErrorKind
	ErrDetail        string
	ActionErr        string
}

type exportDraft struct {
	clips        []media.ExportClip
	missingClips int
	targetFPS    int
	target       media.TargetSpec
	totalDur     time.Duration
	eligibility  media.LosslessEligibility
	defaultDir   string
	encoder      string
}

func (s *ExportState) computeTimelineDraft(tlClips []timeline.Clip) exportDraft {
	exportClips, firstSourcePath, missingClips := collectTimelineExportClips(s.cfg.Pool, tlClips)
	targetFPS := media.TargetFPSAuto
	if s.cfg.GetTargetFPS != nil {
		targetFPS = media.NormalizeTargetFPS(s.cfg.GetTargetFPS())
	}
	var (
		target   media.TargetSpec
		totalDur time.Duration
		elig     media.LosslessEligibility
	)
	if len(exportClips) > 0 {
		target = media.ResolveExportTargetWithFPS(exportClips, targetFPS)
		totalDur = media.TotalExportDuration(exportClips)
		elig = media.CheckLosslessEligibilityForTarget(exportClips, targetFPS)
	}

	var st settings.Settings
	if s.cfg.GetSettings != nil {
		st = s.cfg.GetSettings()
	} else {
		st = settings.Default()
	}
	dir := ResolveDefaultExportDir(st.DefaultExportDir, st.LastExportDir, firstSourcePath, s.cfg.FallbackDir)

	enc := "libx264"
	if s.cfg.GetEncoder != nil {
		if detected := strings.TrimSpace(s.cfg.GetEncoder()); detected != "" {
			enc = detected
		}
	}
	return exportDraft{
		clips:        exportClips,
		missingClips: missingClips,
		targetFPS:    targetFPS,
		target:       target,
		totalDur:     totalDur,
		eligibility:  elig,
		defaultDir:   dir,
		encoder:      enc,
	}
}

func (s *ExportState) inlineSnapshotLocked() ExportInlineSnapshot {
	return ExportInlineSnapshot{
		Status:           s.status,
		Running:          s.status == ExportRunning,
		Browsing:         s.browsing,
		ClipCount:        len(s.clips),
		MissingClips:     s.missingClips,
		Target:           s.target,
		TotalDur:         s.totalDur,
		Eligibility:      s.eligibility,
		Lossless:         s.lossless,
		OutputPath:       s.outputPath,
		PreferredEncoder: s.preferredEncoder,
		Progress:         s.progress,
		Result:           s.result,
		ErrKind:          s.errKind,
		ErrDetail:        s.errDetail,
		ActionErr:        s.actionErr,
	}
}

// InlineSnapshot synchronizes draft export metadata with the current timeline when idle,
// or returns the frozen running job snapshot unaffected by concurrent timeline edits.
func (s *ExportState) InlineSnapshot() ExportInlineSnapshot {
	s.mu.Lock()
	if s.closed || s.status == ExportRunning {
		snap := s.inlineSnapshotLocked()
		s.mu.Unlock()
		return snap
	}
	s.mu.Unlock()

	var tlClips []timeline.Clip
	if s.cfg.Timeline != nil {
		tlClips = s.cfg.Timeline.Clips()
	}
	draft := s.computeTimelineDraft(tlClips)

	s.mu.Lock()
	if s.closed || s.status == ExportRunning {
		snap := s.inlineSnapshotLocked()
		s.mu.Unlock()
		return snap
	}
	s.clips = draft.clips
	s.missingClips = draft.missingClips
	s.targetFPS = draft.targetFPS
	s.target = draft.target
	s.totalDur = draft.totalDur
	s.eligibility = draft.eligibility
	s.preferredEncoder = draft.encoder
	if !s.eligibility.Eligible {
		s.lossless = false
	}
	if !s.customOutputPath && len(draft.clips) > 0 && (s.outputPath == "" || s.defaultExportDir != draft.defaultDir) {
		s.outputPath = media.NextExportFilePath(draft.defaultDir, s.cfg.Now())
		s.defaultExportDir = draft.defaultDir
	}
	snap := s.inlineSnapshotLocked()
	s.mu.Unlock()
	return snap
}

// StartInline freezes a fresh snapshot of the current timeline and starts export in the background
// without opening the blocking modal or pausing preview playback.
func (s *ExportState) StartInline(services mygoui.Services) bool {
	if s.cfg.Timeline == nil || s.cfg.Pool == nil {
		return false
	}
	tlClips := s.cfg.Timeline.Clips()
	if len(tlClips) == 0 {
		return false
	}
	draft := s.computeTimelineDraft(tlClips)
	if len(draft.clips) == 0 && draft.missingClips == 0 {
		return false
	}

	s.mu.Lock()
	if s.closed || s.status == ExportRunning {
		s.mu.Unlock()
		return false
	}
	s.clips = draft.clips
	s.missingClips = draft.missingClips
	s.targetFPS = draft.targetFPS
	s.target = draft.target
	s.totalDur = draft.totalDur
	s.eligibility = draft.eligibility
	s.preferredEncoder = draft.encoder
	if !s.eligibility.Eligible {
		s.lossless = false
	}
	needFreshPath := !s.customOutputPath && (s.outputPath == "" || s.defaultExportDir != draft.defaultDir)
	if !needFreshPath && !s.customOutputPath && s.outputPath != "" {
		if _, err := os.Stat(s.outputPath); err == nil {
			needFreshPath = true
		}
	}
	if needFreshPath {
		s.outputPath = media.NextExportFilePath(draft.defaultDir, s.cfg.Now())
		s.defaultExportDir = draft.defaultDir
	}
	s.mu.Unlock()

	return s.Start(services)
}

// ActiveInputPaths returns the frozen source paths currently read by a running export job.
func (s *ExportState) ActiveInputPaths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != ExportRunning || len(s.clips) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.clips))
	for _, c := range s.clips {
		if c.Path != "" {
			out = append(out, c.Path)
		}
	}
	return out
}

// Open snaps the current timeline into export clips, resolves defaults, and opens the export modal.
// If an export is already running, it surfaces the running export modal without altering its snapshot.
// Returns false when the timeline has no valid exportable clips.
func (s *ExportState) Open() bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	if s.status == ExportRunning {
		s.open = true
		s.mu.Unlock()
		s.invalidate()
		return true
	}
	s.mu.Unlock()

	if s.cfg.Timeline == nil || s.cfg.Pool == nil {
		return false
	}
	tlClips := s.cfg.Timeline.Clips()
	if len(tlClips) == 0 {
		return false
	}

	draft := s.computeTimelineDraft(tlClips)
	if len(draft.clips) == 0 && draft.missingClips == 0 {
		return false
	}

	if s.cfg.OnPausePreview != nil {
		s.cfg.OnPausePreview()
	}

	outPath := media.NextExportFilePath(draft.defaultDir, s.cfg.Now())

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	if s.status == ExportRunning {
		s.open = true
		s.mu.Unlock()
		s.invalidate()
		return true
	}
	s.open = true
	s.status = ExportIdle
	s.clips = draft.clips
	s.targetFPS = draft.targetFPS
	s.target = draft.target
	s.totalDur = draft.totalDur
	s.eligibility = draft.eligibility
	s.lossless = false
	s.outputPath = outPath
	s.customOutputPath = false
	s.defaultExportDir = draft.defaultDir
	s.preferredEncoder = draft.encoder
	s.progress = media.ExportProgress{}
	s.result = media.ExportResult{}
	s.errKind = exportErrNone
	s.errDetail = ""
	s.missingClips = draft.missingClips
	s.rawLog = ""
	s.actionErr = ""
	s.logExpanded = false
	s.mu.Unlock()

	s.invalidate()
	return true
}

// MissingClips returns the count of timeline clips whose source files are missing.
func (s *ExportState) MissingClips() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.missingClips
}

// CloseModal hides the export modal when no export is actively running.
func (s *ExportState) CloseModal() bool {
	s.mu.Lock()
	if s.status == ExportRunning {
		s.mu.Unlock()
		return false
	}
	s.open = false
	s.mu.Unlock()
	s.invalidate()
	return true
}

// SetOutputPath updates the target output MP4 path when no export is running.
func (s *ExportState) SetOutputPath(path string) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return
	}
	if !strings.EqualFold(filepath.Ext(trimmed), ".mp4") {
		trimmed += ".mp4"
	}
	clean := filepath.Clean(trimmed)

	s.mu.Lock()
	if s.closed || s.status == ExportRunning {
		s.mu.Unlock()
		return
	}
	s.outputPath = clean
	s.customOutputPath = true
	s.mu.Unlock()
	s.invalidate()
}

// SetLossless enables or disables fast lossless stream-copy concatenation when eligible.
func (s *ExportState) SetLossless(on bool) bool {
	s.mu.Lock()
	if s.closed || s.status == ExportRunning {
		s.mu.Unlock()
		return false
	}
	if on && !s.eligibility.Eligible {
		s.lossless = false
		s.mu.Unlock()
		return false
	}
	s.lossless = on
	s.mu.Unlock()
	s.invalidate()
	return true
}

// TargetFPS returns the project target frame rate active for export (0 = Auto, or 24/30/60).
func (s *ExportState) TargetFPS() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.targetFPS
}

// SetTargetFPS updates the project target frame rate, refreshes target spec & lossless eligibility,
// and propagates the selection back to the shared project controller.
func (s *ExportState) SetTargetFPS(fps int) {
	norm := media.NormalizeTargetFPS(fps)
	s.mu.Lock()
	if s.closed || s.status == ExportRunning {
		s.mu.Unlock()
		return
	}
	changed := s.targetFPS != norm
	s.targetFPS = norm
	if len(s.clips) > 0 {
		s.target = media.ResolveExportTargetWithFPS(s.clips, norm)
		s.eligibility = media.CheckLosslessEligibilityForTarget(s.clips, norm)
		if !s.eligibility.Eligible {
			s.lossless = false
		}
	}
	s.mu.Unlock()
	if changed && s.cfg.OnTargetFPSChanged != nil {
		s.cfg.OnTargetFPSChanged(norm)
	}
	s.invalidate()
}

// BrowseOutputPath opens the native save-file dialog asynchronously to choose the output MP4 path.
func (s *ExportState) BrowseOutputPath(services mygoui.Services) {
	s.mu.Lock()
	if s.closed || s.status == ExportRunning || s.browsing {
		s.mu.Unlock()
		return
	}
	picker := s.pickSavePath
	curPath := s.outputPath
	if picker == nil {
		s.mu.Unlock()
		return
	}
	s.browsing = true
	s.services = services
	s.mu.Unlock()

	s.wg.Go(func() {
		picked, err := picker(curPath)
		s.mu.Lock()
		s.browsing = false
		s.mu.Unlock()
		if err == nil && strings.TrimSpace(picked) != "" {
			s.SetOutputPath(picked)
		}
		s.invalidateWith(services)
	})
}

// Start launches the background FFmpeg export pipeline.
func (s *ExportState) Start(services mygoui.Services) bool {
	var bins media.Binaries
	if s.cfg.GetBinaries != nil {
		bins = s.cfg.GetBinaries()
	}

	s.mu.Lock()
	if s.closed || s.status == ExportRunning {
		s.mu.Unlock()
		return false
	}
	if s.missingClips > 0 {
		s.status = ExportFailed
		s.errKind = exportErrMissingClips
		s.errDetail = ""
		s.rawLog = ""
		s.mu.Unlock()
		s.invalidateWith(services)
		return false
	}
	if len(s.clips) == 0 {
		s.status = ExportFailed
		s.errKind = exportErrNoClips
		s.errDetail = ""
		s.rawLog = ""
		s.mu.Unlock()
		s.invalidateWith(services)
		return false
	}
	if strings.TrimSpace(bins.FFmpeg) == "" {
		s.status = ExportFailed
		s.errKind = exportErrNoFFmpeg
		s.errDetail = ""
		s.rawLog = ""
		s.mu.Unlock()
		s.invalidateWith(services)
		return false
	}
	if strings.TrimSpace(s.outputPath) == "" {
		s.mu.Unlock()
		return false
	}

	mode := media.ExportModeReencode
	activeEncoder := s.preferredEncoder
	if activeEncoder == "" {
		activeEncoder = "libx264"
	}
	if s.lossless && s.eligibility.Eligible {
		mode = media.ExportModeLossless
		activeEncoder = "copy"
	}

	var encoders []string
	if mode == media.ExportModeReencode && s.preferredEncoder != "" {
		encoders = []string{s.preferredEncoder}
	}

	s.jobSeq++
	mySeq := s.jobSeq
	runCtx, runCancel := context.WithCancel(s.rootCtx)
	s.runCancel = runCancel
	s.status = ExportRunning
	s.progress = media.ExportProgress{
		Total:   s.totalDur,
		Encoder: activeEncoder,
	}
	s.result = media.ExportResult{}
	s.errKind = exportErrNone
	s.errDetail = ""
	s.rawLog = ""
	s.actionErr = ""
	s.logExpanded = false
	s.services = services

	req := media.ExportRequest{
		Clips:      append([]media.ExportClip(nil), s.clips...),
		OutputPath: s.outputPath,
		Mode:       mode,
		Target:     s.target,
		FFmpegPath: bins.FFmpeg,
		Encoders:   encoders,
	}
	s.mu.Unlock()

	s.notifyTaskbar(true, 0)
	s.invalidateWith(services)

	s.wg.Go(func() {
		defer runCancel()

		res, err := s.cfg.RunExport(runCtx, req, func(prog media.ExportProgress) {
			s.mu.Lock()
			active := !s.closed && s.jobSeq == mySeq && s.status == ExportRunning
			if active {
				s.progress = prog
			}
			s.mu.Unlock()
			if active {
				if prog.Percent >= 0 {
					s.notifyTaskbar(true, prog.Percent/100)
				}
				s.invalidateWith(services)
			}
		})

		s.notifyTaskbar(false, 0)

		s.mu.Lock()
		if s.jobSeq != mySeq {
			s.mu.Unlock()
			return
		}
		s.runCancel = nil

		if err == nil {
			s.status = ExportDone
			s.result = res
			s.progress = media.ExportProgress{
				Processed: res.Duration,
				Total:     res.Duration,
				Percent:   100,
				Encoder:   res.Encoder,
				Done:      true,
			}
			s.mu.Unlock()

			if s.cfg.OnSaveLastExportDir != nil {
				s.cfg.OnSaveLastExportDir(filepath.Dir(res.OutputPath))
			}

			if s.cfg.GetSettings != nil {
				switch s.cfg.GetSettings().AfterExport {
				case settings.AfterExportReveal:
					_ = s.RevealOutput()
				case settings.AfterExportPlay:
					_ = s.PlayOutput()
				}
			}
			s.invalidateWith(services)
			return
		}

		if errors.Is(err, context.Canceled) || runCtx.Err() != nil {
			s.status = ExportCanceled
			s.progress = media.ExportProgress{}
			s.errKind = exportErrNone
			s.errDetail = ""
			s.rawLog = ""
			s.mu.Unlock()
			s.invalidateWith(services)
			return
		}

		rawLog := err.Error()
		if expErr, ok := errors.AsType[*media.ExportError](err); ok && expErr.RawLog != "" {
			rawLog = expErr.RawLog
		}
		s.status = ExportFailed
		s.errKind = exportErrGeneric
		s.errDetail = err.Error()
		s.rawLog = rawLog
		s.mu.Unlock()
		s.invalidateWith(services)
	})

	return true
}

// Cancel stops an active export job and triggers temporary artifact cleanup.
func (s *ExportState) Cancel() {
	s.mu.Lock()
	var cancel context.CancelFunc
	if s.status == ExportRunning {
		cancel = s.runCancel
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Close cancels any running export and waits for FFmpeg subprocesses and temp cleanup to finish.
func (s *ExportState) Close() {
	s.mu.Lock()
	alreadyClosed := s.closed
	s.closed = true
	cancel := s.runCancel
	s.mu.Unlock()

	if !alreadyClosed {
		s.rootCancel()
		if cancel != nil {
			cancel()
		}
	}
	s.wg.Wait()
	s.notifyTaskbar(false, 0)
}

// ToggleLogExpanded toggles visibility of the raw FFmpeg log drawer on failed exports.
func (s *ExportState) ToggleLogExpanded() {
	s.mu.Lock()
	s.logExpanded = !s.logExpanded
	s.mu.Unlock()
	s.invalidate()
}

// RevealOutput opens the file manager highlighting the completed export file.
func (s *ExportState) RevealOutput() error {
	s.mu.Lock()
	outPath := s.result.OutputPath
	s.mu.Unlock()
	if outPath == "" || s.cfg.RevealFile == nil {
		return nil
	}
	err := s.cfg.RevealFile(outPath)
	s.mu.Lock()
	if err != nil {
		s.actionErr = err.Error()
	} else {
		s.actionErr = ""
	}
	s.mu.Unlock()
	s.invalidate()
	return err
}

// PlayOutput opens the completed export file in the system default media player.
func (s *ExportState) PlayOutput() error {
	s.mu.Lock()
	outPath := s.result.OutputPath
	s.mu.Unlock()
	if outPath == "" || s.cfg.PlayFile == nil {
		return nil
	}
	err := s.cfg.PlayFile(outPath)
	s.mu.Lock()
	if err != nil {
		s.actionErr = err.Error()
	} else {
		s.actionErr = ""
	}
	s.mu.Unlock()
	s.invalidate()
	return err
}

// IsOpen reports whether the export modal is open.
func (s *ExportState) IsOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open
}

// Running reports whether an export job is currently executing.
func (s *ExportState) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status == ExportRunning
}

// Status returns the current export lifecycle status.
func (s *ExportState) Status() ExportStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Eligibility returns the lossless stream-copy eligibility for the opened timeline snapshot.
func (s *ExportState) Eligibility() media.LosslessEligibility {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.eligibility
}

// LosslessEnabled reports whether fast lossless concat mode is selected.
func (s *ExportState) LosslessEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lossless
}

// OutputPath returns the configured destination MP4 path.
func (s *ExportState) OutputPath() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.outputPath
}

// Progress returns the latest export progress snapshot.
func (s *ExportState) Progress() media.ExportProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progress
}

// Result returns the completed export result snapshot.
func (s *ExportState) Result() media.ExportResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

// RawLog returns the captured FFmpeg command log for failed exports.
func (s *ExportState) RawLog() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rawLog
}

// Target returns the resolved canonical target output specification.
func (s *ExportState) Target() media.TargetSpec {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.target
}

// TotalDuration returns the total timeline export duration.
func (s *ExportState) TotalDuration() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totalDur
}

// ClipCount returns the number of clips staged for export.
func (s *ExportState) ClipCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clips)
}

// PreferredEncoder returns the probed preferred H.264 encoder name.
func (s *ExportState) PreferredEncoder() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.preferredEncoder
}

func (s *ExportState) notifyTaskbar(active bool, fraction float64) {
	s.mu.Lock()
	fn := s.onTaskbarProgress
	s.mu.Unlock()
	if fn != nil {
		fn(active, fraction)
	}
}

func (s *ExportState) invalidate() {
	s.mu.Lock()
	services := s.services
	s.mu.Unlock()
	s.invalidateWith(services)
}

func (s *ExportState) invalidateWith(services mygoui.Services) {
	services.Invalidate()
	if s.cfg.OnInvalidate != nil {
		s.cfg.OnInvalidate()
	}
}

// RenderExportModal renders the single-standard anti-freeze export dialog.
func RenderExportModal(
	c *mygoui.Context,
	s *ExportState,
	pal theme.Palette,
	lang i18n.Language,
) {
	if s == nil {
		return
	}

	services := c.Services()
	s.mu.Lock()
	s.services = services
	open := s.open
	status := s.status
	clipCount := len(s.clips)
	targetFPS := s.targetFPS
	target := s.target
	totalDur := s.totalDur
	elig := s.eligibility
	lossless := s.lossless
	outPath := s.outputPath
	prefEnc := s.preferredEncoder
	prog := s.progress
	res := s.result
	errKind := s.errKind
	errDetail := s.errDetail
	missingClips := s.missingClips
	rawLog := s.rawLog
	actionErr := s.actionErr
	logExpanded := s.logExpanded
	canBrowse := s.pickSavePath != nil && !s.browsing
	s.mu.Unlock()

	modalOpen := open
	components.Modal(c, pal, &modalOpen, components.ModalOptions{
		Title:          i18n.T(lang, i18n.KeyExportTitle),
		CloseLabel:     i18n.T(lang, i18n.KeyExportClose),
		MaxWidth:       theme.Spacing.ModalMaxWidth,
		PreventDismiss: status == ExportRunning,
	}, func() {
		useLossless := lossless && elig.Eligible
		formatText := i18n.T(lang, i18n.KeyExportFormatStandard)
		encoderText := prefEnc
		if encoderText == "" {
			encoderText = "libx264"
		}
		if useLossless {
			formatText = i18n.T(lang, i18n.KeyExportFormatLossless)
			encoderText = i18n.T(lang, i18n.KeyExportEncoderCopy)
		}
		if status == ExportRunning && prog.Encoder != "" {
			if prog.Encoder == "copy" {
				encoderText = i18n.T(lang, i18n.KeyExportEncoderCopy)
			} else {
				encoderText = prog.Encoder
			}
		}

		resTag := media.FormatResolutionLabel(target.Width, target.Height)
		fpsTag := media.FormatFPSLabel(target.FPS)
		specSummary := i18n.Tf(
			lang,
			i18n.KeyExportSpecValue,
			resTag,
			fpsTag,
			clipCount,
			timeline.FormatTimecode(totalDur),
		)

		// Summary card: canonical format, target spec, active encoder, and output path
		mygoui.Column(c).
			FillWidth().
			Padding(theme.Spacing.MD).
			Gap(theme.Spacing.SM).
			Background(pal.SurfaceElevated).
			Border(1, pal.Border).
			Radius(theme.Radius.LG).
			Children(func() {
				renderExportMetaRow(c, pal, i18n.T(lang, i18n.KeyExportFormatLabel), formatText, false)
				renderExportMetaRow(c, pal, i18n.T(lang, i18n.KeyExportSpecLabel), specSummary, true)
				renderExportMetaRow(c, pal, i18n.T(lang, i18n.KeyExportEncoderLabel), encoderText, true)

				if status != ExportRunning {
					fpsVal := targetFPS
					fpsOptions := make([]components.RadioOption[int], 0, len(media.TargetFPSPresets))
					for _, preset := range media.TargetFPSPresets {
						label := i18n.T(lang, i18n.KeyTargetFPSAuto)
						if preset > 0 {
							label = media.FormatFPSLabel(float64(preset))
						}
						fpsOptions = append(fpsOptions, components.RadioOption[int]{
							Value: preset,
							Label: label,
						})
					}
					mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
						mygoui.Text(c, i18n.T(lang, i18n.KeyTargetFPSLabel)).
							SingleLine().
							FontSize(theme.Typography.SizeSM).
							TextColor(pal.TextMuted).
							Grow(1)
						if components.RadioGroup(c, pal, i18n.T(lang, i18n.KeyTargetFPSLabel), &fpsVal, fpsOptions) {
							s.SetTargetFPS(fpsVal)
						}
					})
				}

				mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
					mygoui.Text(c, i18n.T(lang, i18n.KeyExportPathLabel)).
						SingleLine().
						FontSize(theme.Typography.SizeSM).
						TextColor(pal.TextMuted)
					mygoui.Text(c, outPath).
						SingleLine().
						Font(theme.Typography.MonoFamily).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.Text).
						Grow(1)
					if status != ExportRunning {
						if components.Button(c, pal, i18n.T(lang, i18n.KeyExportBrowse), components.ButtonOptions{
							Variant:  components.ButtonDefault,
							Size:     components.ButtonSizeXS,
							Disabled: !canBrowse,
						}).Clicked() {
							s.BrowseOutputPath(services)
						}
					}
				})
			})

		// Fast lossless concat toggle (shown strictly when 100% identical CFR H.264 specs)
		if elig.Eligible && status != ExportRunning {
			toggleVal := lossless
			mygoui.Column(c).
				FillWidth().
				Padding(theme.Spacing.SM, theme.Spacing.MD).
				Gap(theme.Spacing.XS).
				Background(pal.SurfaceElevated).
				Border(1, pal.Border).
				Radius(theme.Radius.MD).
				Children(func() {
					mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
						mygoui.Text(c, i18n.T(lang, i18n.KeyExportLosslessLabel)).
							FontSize(theme.Typography.SizeBase).
							FontWeight(theme.Typography.WeightMedium).
							TextColor(pal.Text).
							Grow(1)
						if components.Switch(c, pal, &toggleVal, i18n.T(lang, i18n.KeyExportLosslessLabel)).Changed() {
							s.SetLossless(toggleVal)
						}
					})
					mygoui.Text(c, i18n.T(lang, i18n.KeyExportLosslessHint)).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.TextMuted)
				})
		}

		// Live progress / result / error state
		if missingClips > 0 && status != ExportRunning {
			mygoui.Row(c).
				FillWidth().
				Padding(theme.Spacing.SM, theme.Spacing.MD).
				Background(pal.SurfaceElevated).
				Border(1, pal.Danger).
				Radius(theme.Radius.MD).
				Children(func() {
					mygoui.Text(c, i18n.Tf(lang, i18n.KeyExportErrMissingClips, missingClips)).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.Danger)
				})
		}

		switch status {
		case ExportRunning:
			renderExportRunningState(c, s, pal, lang, prog, totalDur)
		case ExportDone:
			renderExportDoneState(c, s, pal, lang, res, actionErr)
		case ExportCanceled:
			renderExportCanceledState(c, s, pal, lang, services)
		case ExportFailed:
			renderExportFailedState(c, s, pal, lang, errKind, errDetail, rawLog, logExpanded, services)
		default:
			renderExportIdleActions(c, s, pal, lang, missingClips > 0, services)
		}
	})

	if !modalOpen && status != ExportRunning && s.IsOpen() {
		s.CloseModal()
	}
}

func renderExportMetaRow(c *mygoui.Context, pal theme.Palette, label, value string, mono bool) {
	mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
		mygoui.Text(c, label).
			SingleLine().
			FontSize(theme.Typography.SizeSM).
			TextColor(pal.TextMuted).
			Grow(1)
		txt := mygoui.Text(c, value).
			SingleLine().
			FontSize(theme.Typography.SizeSM).
			TextColor(pal.Text)
		if mono {
			txt.Font(theme.Typography.MonoFamily).
				FontFeatures(theme.Typography.TabularNums)
		}
	})
}

func renderExportIdleActions(
	c *mygoui.Context,
	s *ExportState,
	pal theme.Palette,
	lang i18n.Language,
	disableStart bool,
	services mygoui.Services,
) {
	mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Box(c).Grow(1)
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportCancel), components.ButtonOptions{
			Variant: components.ButtonGhost,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.CloseModal()
		}
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportStart), components.ButtonOptions{
			Variant:  components.ButtonPrimary,
			Size:     components.ButtonSizeSM,
			Disabled: disableStart,
		}).Clicked() {
			s.Start(services)
		}
	})
}

func renderExportRunningState(
	c *mygoui.Context,
	s *ExportState,
	pal theme.Palette,
	lang i18n.Language,
	prog media.ExportProgress,
	totalDur time.Duration,
) {
	total := prog.Total
	if total <= 0 {
		total = totalDur
	}
	frac := -1.0
	pctDisplay := 0.0
	if prog.Percent >= 0 {
		pctDisplay = min(max(prog.Percent, 0), 100)
		frac = pctDisplay / 100
	}
	speedStr := "--"
	if prog.Speed > 0 {
		speedStr = fmt.Sprintf("%.1fx", prog.Speed)
	}

	mygoui.Column(c).FillWidth().Gap(theme.Spacing.SM).Children(func() {
		mygoui.Row(c).FillWidth().Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
			components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, "", false)
			mygoui.Text(c, i18n.T(lang, i18n.KeyExportRunningLabel)).
				SingleLine().
				FontSize(theme.Typography.SizeSM).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(pal.Text).
				Grow(1)
			if prog.Encoder != "" {
				mygoui.Row(c).
					Padding(theme.Spacing.BadgePadY, theme.Spacing.BadgePadX).
					Background(pal.BadgeBg).
					Radius(theme.Radius.Pill).
					Children(func() {
						mygoui.Text(c, prog.Encoder).
							SingleLine().
							Font(theme.Typography.MonoFamily).
							FontSize(theme.Typography.SizeXS).
							TextColor(pal.BadgeText)
					})
			}
		})

		components.ProgressBar(c, pal, "export-progress-bar", frac, theme.Spacing.ProgressBarHeight)

		mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
			mygoui.Text(c, i18n.Tf(
				lang,
				i18n.KeyExportProgressLine,
				pctDisplay,
				timeline.FormatTimecode(prog.Processed),
				timeline.FormatTimecode(total),
			)).
				SingleLine().
				Font(theme.Typography.MonoFamily).
				FontFeatures(theme.Typography.TabularNums).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Text).
				Grow(1)

			mygoui.Text(c, i18n.Tf(
				lang,
				i18n.KeyExportSpeedETA,
				speedStr,
				media.FormatETA(prog.ETA),
			)).
				SingleLine().
				Font(theme.Typography.MonoFamily).
				FontFeatures(theme.Typography.TabularNums).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted)
		})
	})

	mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Box(c).Grow(1)
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportCancelRunning), components.ButtonOptions{
			Variant: components.ButtonDefault,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.Cancel()
		}
	})
}

func renderExportDoneState(
	c *mygoui.Context,
	s *ExportState,
	pal theme.Palette,
	lang i18n.Language,
	res media.ExportResult,
	actionErr string,
) {
	mygoui.Column(c).
		FillWidth().
		Padding(theme.Spacing.MD).
		Gap(theme.Spacing.XS).
		Background(pal.SurfaceElevated).
		Border(1, pal.Border).
		Radius(theme.Radius.MD).
		Children(func() {
			mygoui.Text(c, i18n.T(lang, i18n.KeyExportDoneTitle)).
				FontSize(theme.Typography.SizeBase).
				FontWeight(theme.Typography.WeightSemibold).
				TextColor(pal.Success)
			mygoui.Text(c, i18n.Tf(
				lang,
				i18n.KeyExportDoneMeta,
				formatByteSize(res.FileSize),
				timeline.FormatTimecode(res.Elapsed),
				res.Encoder,
			)).
				SingleLine().
				Font(theme.Typography.MonoFamily).
				FontFeatures(theme.Typography.TabularNums).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted)
			mygoui.Text(c, res.OutputPath).
				Font(theme.Typography.MonoFamily).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Text)
		})

	if actionErr != "" {
		mygoui.Text(c, i18n.Tf(lang, i18n.KeyExportErrAction, actionErr)).
			FontSize(theme.Typography.SizeXS).
			TextColor(pal.Danger)
	}

	mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Box(c).Grow(1)
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportClose), components.ButtonOptions{
			Variant: components.ButtonGhost,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.CloseModal()
		}
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportPlay), components.ButtonOptions{
			Variant: components.ButtonDefault,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			_ = s.PlayOutput()
		}
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportReveal), components.ButtonOptions{
			Variant: components.ButtonPrimary,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			_ = s.RevealOutput()
		}
	})
}

func renderExportCanceledState(
	c *mygoui.Context,
	s *ExportState,
	pal theme.Palette,
	lang i18n.Language,
	services mygoui.Services,
) {
	mygoui.Column(c).
		FillWidth().
		Padding(theme.Spacing.MD).
		Gap(theme.Spacing.XS).
		Background(pal.SurfaceElevated).
		Border(1, pal.Border).
		Radius(theme.Radius.MD).
		Children(func() {
			mygoui.Text(c, i18n.T(lang, i18n.KeyExportCanceledTitle)).
				FontSize(theme.Typography.SizeBase).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(pal.Text)
			mygoui.Text(c, i18n.T(lang, i18n.KeyExportCanceledBody)).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted)
		})

	mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Box(c).Grow(1)
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportClose), components.ButtonOptions{
			Variant: components.ButtonGhost,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.CloseModal()
		}
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportStart), components.ButtonOptions{
			Variant: components.ButtonPrimary,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.Start(services)
		}
	})
}

func exportErrorMessage(lang i18n.Language, errKind exportErrorKind, errDetail string, missingClips int) string {
	switch errKind {
	case exportErrNoFFmpeg:
		return i18n.T(lang, i18n.KeyExportErrNoFFmpeg)
	case exportErrNoClips:
		return i18n.T(lang, i18n.KeyExportErrNoClips)
	case exportErrMissingClips:
		return i18n.Tf(lang, i18n.KeyExportErrMissingClips, missingClips)
	default:
		return i18n.Tf(lang, i18n.KeyExportErrGeneric, errDetail)
	}
}

func renderExportFailedState(
	c *mygoui.Context,
	s *ExportState,
	pal theme.Palette,
	lang i18n.Language,
	errKind exportErrorKind,
	errDetail string,
	rawLog string,
	logExpanded bool,
	services mygoui.Services,
) {
	msg := exportErrorMessage(lang, errKind, errDetail, s.MissingClips())

	mygoui.Column(c).
		FillWidth().
		Padding(theme.Spacing.MD).
		Gap(theme.Spacing.XS).
		Background(pal.SurfaceElevated).
		Border(1, pal.Border).
		Radius(theme.Radius.MD).
		Children(func() {
			mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Text(c, i18n.T(lang, i18n.KeyExportFailedTitle)).
					FontSize(theme.Typography.SizeBase).
					FontWeight(theme.Typography.WeightSemibold).
					TextColor(pal.Danger).
					Grow(1)
				if rawLog != "" {
					toggleKey := i18n.KeyMediaShowLog
					if logExpanded {
						toggleKey = i18n.KeyMediaHideLog
					}
					if components.Button(c, pal, i18n.T(lang, toggleKey), components.ButtonOptions{
						Variant: components.ButtonGhost,
						Size:    components.ButtonSize2XS,
					}).Clicked() {
						s.ToggleLogExpanded()
					}
				}
			})
			mygoui.Text(c, msg).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Danger)

			if logExpanded && rawLog != "" {
				mygoui.Column(c).
					FillWidth().
					MaxHeight(theme.Spacing.ConfirmListMaxHeight).
					Padding(theme.Spacing.SM).
					Background(pal.Background).
					Border(1, pal.Border).
					Radius(theme.Radius.SM).
					Children(func() {
						mygoui.Scroll(c).FillWidth().Children(func() {
							mygoui.Text(c, rawLog).
								Font(theme.Typography.MonoFamily).
								FontSize(theme.Typography.SizeXS).
								TextColor(pal.TextMuted)
						})
					})
			}
		})

	mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
		mygoui.Box(c).Grow(1)
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportClose), components.ButtonOptions{
			Variant: components.ButtonGhost,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.CloseModal()
		}
		if components.Button(c, pal, i18n.T(lang, i18n.KeyExportRetry), components.ButtonOptions{
			Variant: components.ButtonPrimary,
			Size:    components.ButtonSizeSM,
		}).Clicked() {
			s.Start(services)
		}
	})
}

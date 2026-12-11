package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/media"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/timeline"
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

// ExportStage identifies the active sub-stage while Status() == ExportRunning.
type ExportStage uint8

const (
	ExportStageExport ExportStage = iota
	ExportStagePreprocess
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
	OnExportSucceeded   func(result media.ExportResult)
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
	stage             ExportStage
	prepDone          int
	prepTotal         int
	tlClips           []timeline.Clip
	clips             []media.ExportClip
	targetFPS         int
	target            media.TargetSpec
	totalDur          time.Duration
	eligibility       media.LosslessEligibility
	lossless          bool
	compress          bool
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
	cancelConfirmOpen bool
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
	Stage            ExportStage
	PrepDone         int
	PrepTotal        int
	Running          bool
	Browsing         bool
	ClipCount        int
	MissingClips     int
	Target           media.TargetSpec
	TotalDur         time.Duration
	Eligibility      media.LosslessEligibility
	Lossless         bool
	Compress         bool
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
		Stage:            s.stage,
		PrepDone:         s.prepDone,
		PrepTotal:        s.prepTotal,
		Running:          s.status == ExportRunning,
		Browsing:         s.browsing,
		ClipCount:        len(s.clips),
		MissingClips:     s.missingClips,
		Target:           s.target,
		TotalDur:         s.totalDur,
		Eligibility:      s.eligibility,
		Lossless:         s.lossless,
		Compress:         s.effectiveCompressLocked(),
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
	s.tlClips = append([]timeline.Clip(nil), tlClips...)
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
	s.tlClips = append([]timeline.Clip(nil), tlClips...)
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
	s.stage = ExportStageExport
	s.prepDone = 0
	s.prepTotal = 0
	s.tlClips = append([]timeline.Clip(nil), tlClips...)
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
	s.cancelConfirmOpen = false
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
// Enabling lossless turns off compression since stream-copy does not re-encode.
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
	if on {
		s.compress = false
	}
	s.mu.Unlock()
	s.invalidate()
	return true
}

// SetCompress enables or disables the default compression preset for re-encoded exports.
// Enabling compression turns off lossless stream-copy mode.
func (s *ExportState) SetCompress(on bool) {
	s.mu.Lock()
	if s.closed || s.status == ExportRunning {
		s.mu.Unlock()
		return
	}
	s.compress = on
	if on {
		s.lossless = false
	}
	s.mu.Unlock()
	s.invalidate()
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

	frozenTLClips := append([]timeline.Clip(nil), s.tlClips...)
	wantLossless := s.lossless
	wantCompress := s.compress
	targetFPS := s.targetFPS
	origPrefEnc := s.preferredEncoder
	prefEnc := origPrefEnc
	if prefEnc == "" {
		prefEnc = "libx264"
	}
	var (
		activePrepIDs []string
		hasTranscode  bool
		prepWeight    float64
	)
	if s.cfg.Pool != nil && len(frozenTLClips) > 0 {
		activePrepIDs, hasTranscode = s.cfg.Pool.ActivePreprocessAssets(uniqueTimelineAssetIDs(frozenTLClips))
		if len(activePrepIDs) > 0 {
			switch {
			case !hasTranscode:
				prepWeight = 0.20
			case wantLossless:
				prepWeight = 0.85
			default:
				prepWeight = 0.50
			}
		} else {
			// Refresh clips in case background preprocessing finished between Open() and Start().
			if freshClips, _, freshMissing := collectTimelineExportClips(s.cfg.Pool, frozenTLClips); freshMissing == 0 && len(freshClips) > 0 {
				s.clips = freshClips
				s.target = media.ResolveExportTargetWithFPS(freshClips, targetFPS)
				s.totalDur = media.TotalExportDuration(freshClips)
				s.eligibility = media.CheckLosslessEligibilityForTarget(freshClips, targetFPS)
				if !s.eligibility.Eligible {
					s.lossless = false
					wantLossless = false
				}
			}
		}
	}

	mode := media.ExportModeReencode
	activeEncoder := prefEnc
	compress := wantCompress
	if wantLossless && s.eligibility.Eligible {
		mode = media.ExportModeLossless
		activeEncoder = "copy"
		compress = false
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
	if len(activePrepIDs) > 0 {
		s.stage = ExportStagePreprocess
		s.prepDone = 0
		s.prepTotal = len(activePrepIDs)
	} else {
		s.stage = ExportStageExport
		s.prepDone = 0
		s.prepTotal = 0
	}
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
	s.cancelConfirmOpen = false
	s.services = services

	req := media.ExportRequest{
		Clips:      append([]media.ExportClip(nil), s.clips...),
		OutputPath: s.outputPath,
		Mode:       mode,
		Target:     s.target,
		Compress:   compress,
		FFmpegPath: bins.FFmpeg,
		Encoders:   encoders,
	}
	s.mu.Unlock()

	s.notifyTaskbar(true, 0)
	s.invalidateWith(services)

	s.wg.Go(func() {
		defer runCancel()

		finishCanceled := func() {
			s.notifyTaskbar(false, 0)
			s.mu.Lock()
			if s.jobSeq != mySeq {
				s.mu.Unlock()
				return
			}
			s.runCancel = nil
			s.status = ExportCanceled
			s.stage = ExportStageExport
			s.prepDone = 0
			s.prepTotal = 0
			s.progress = media.ExportProgress{}
			s.errKind = exportErrNone
			s.errDetail = ""
			s.rawLog = ""
			s.mu.Unlock()
			s.invalidateWith(services)
		}

		finishKindError := func(kind exportErrorKind, missing int) {
			s.notifyTaskbar(false, 0)
			s.mu.Lock()
			if s.jobSeq != mySeq {
				s.mu.Unlock()
				return
			}
			s.runCancel = nil
			s.status = ExportFailed
			s.stage = ExportStageExport
			s.prepDone = 0
			s.prepTotal = 0
			s.missingClips = missing
			s.errKind = kind
			s.errDetail = ""
			s.rawLog = ""
			s.mu.Unlock()
			s.invalidateWith(services)
		}

		if len(activePrepIDs) > 0 && s.cfg.Pool != nil {
			prepStart := time.Now()
			waitErr := s.cfg.Pool.WaitAssetsPreprocess(runCtx, activePrepIDs, func(ap media.AssetPreprocessProgress) {
				overallPct := -1.0
				if ap.Percent >= 0 {
					overallPct = min(max(ap.Percent*prepWeight, 0), prepWeight*100)
				}
				eta := media.ComputeExportETA(ap.Processed, ap.TotalDur, ap.Speed, time.Since(prepStart))
				enc := ap.Encoder
				if enc == "" {
					enc = activeEncoder
				}
				s.mu.Lock()
				active := !s.closed && s.jobSeq == mySeq && s.status == ExportRunning
				if active {
					s.stage = ExportStagePreprocess
					s.prepDone = ap.Completed
					s.prepTotal = ap.Total
					s.progress = media.ExportProgress{
						Processed: ap.Processed,
						Total:     ap.TotalDur,
						Speed:     ap.Speed,
						Percent:   overallPct,
						ETA:       eta,
						Encoder:   enc,
					}
				}
				s.mu.Unlock()
				if active {
					if overallPct >= 0 {
						s.notifyTaskbar(true, overallPct/100)
					}
					s.invalidateWith(services)
				}
			})
			if waitErr != nil || runCtx.Err() != nil {
				finishCanceled()
				return
			}

			freshClips, _, freshMissing := collectTimelineExportClips(s.cfg.Pool, frozenTLClips)
			if freshMissing > 0 {
				finishKindError(exportErrMissingClips, freshMissing)
				return
			}
			if len(freshClips) == 0 {
				finishKindError(exportErrNoClips, 0)
				return
			}
			freshTarget := media.ResolveExportTargetWithFPS(freshClips, targetFPS)
			freshTotal := media.TotalExportDuration(freshClips)
			freshElig := media.CheckLosslessEligibilityForTarget(freshClips, targetFPS)
			freshMode := media.ExportModeReencode
			freshEnc := prefEnc
			freshCompress := wantCompress
			var freshEncoders []string
			if wantLossless && freshElig.Eligible {
				freshMode = media.ExportModeLossless
				freshEnc = "copy"
				freshCompress = false
			} else if origPrefEnc != "" {
				freshEncoders = []string{origPrefEnc}
			}
			req.Clips = freshClips
			req.Target = freshTarget
			req.Mode = freshMode
			req.Compress = freshCompress
			req.Encoders = freshEncoders

			s.mu.Lock()
			active := !s.closed && s.jobSeq == mySeq && s.status == ExportRunning
			if active {
				s.clips = freshClips
				s.target = freshTarget
				s.totalDur = freshTotal
				s.eligibility = freshElig
				if !freshElig.Eligible {
					s.lossless = false
				}
				s.stage = ExportStageExport
				s.prepDone = 0
				s.prepTotal = 0
				s.progress = media.ExportProgress{
					Total:   freshTotal,
					Percent: prepWeight * 100,
					Encoder: freshEnc,
				}
			}
			s.mu.Unlock()
			if !active {
				return
			}
			s.notifyTaskbar(true, prepWeight)
			s.invalidateWith(services)
		}

		res, err := s.cfg.RunExport(runCtx, req, func(prog media.ExportProgress) {
			if prepWeight > 0 && prog.Percent >= 0 {
				prog.Percent = min(max(prepWeight*100+prog.Percent*(1-prepWeight), 0), 100)
			}
			s.mu.Lock()
			active := !s.closed && s.jobSeq == mySeq && s.status == ExportRunning
			if active {
				s.stage = ExportStageExport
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
		s.stage = ExportStageExport
		s.prepDone = 0
		s.prepTotal = 0
		s.cancelConfirmOpen = false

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
			if s.cfg.OnExportSucceeded != nil {
				s.cfg.OnExportSucceeded(res)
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

// CancelConfirmOpen reports whether the stop-export confirmation modal is currently visible.
func (s *ExportState) CancelConfirmOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cancelConfirmOpen
}

// RequestCancel opens the confirmation dialog before stopping an active export job.
func (s *ExportState) RequestCancel() {
	s.mu.Lock()
	if s.closed || s.status != ExportRunning {
		s.mu.Unlock()
		return
	}
	s.cancelConfirmOpen = true
	s.mu.Unlock()
	s.invalidate()
}

// DismissCancelConfirm closes the stop-export confirmation dialog without interrupting the export.
func (s *ExportState) DismissCancelConfirm() {
	s.mu.Lock()
	changed := s.cancelConfirmOpen
	s.cancelConfirmOpen = false
	s.mu.Unlock()
	if changed {
		s.invalidate()
	}
}

// ConfirmCancel closes the confirmation dialog and cancels the active export job.
func (s *ExportState) ConfirmCancel() {
	s.Cancel()
}

// Cancel stops an active export job and triggers temporary artifact cleanup.
func (s *ExportState) Cancel() {
	s.mu.Lock()
	var cancel context.CancelFunc
	changed := s.cancelConfirmOpen
	s.cancelConfirmOpen = false
	if s.status == ExportRunning {
		cancel = s.runCancel
	}
	s.mu.Unlock()
	if changed {
		s.invalidate()
	}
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
	s.cancelConfirmOpen = false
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

// Stage returns the current running sub-stage (preprocessing handoff vs FFmpeg export).
func (s *ExportState) Stage() ExportStage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stage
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

// CompressEnabled reports whether compressed export mode is selected.
func (s *ExportState) CompressEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.effectiveCompressLocked()
}

func (s *ExportState) effectiveCompressLocked() bool {
	return s.compress && (!s.lossless || !s.eligibility.Eligible)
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

type exportModalSnapshot struct {
	open         bool
	status       ExportStatus
	stage        ExportStage
	prepDone     int
	prepTotal    int
	clipCount    int
	targetFPS    int
	target       media.TargetSpec
	totalDur     time.Duration
	elig         media.LosslessEligibility
	lossless     bool
	compress     bool
	outPath      string
	prefEnc      string
	prog         media.ExportProgress
	res          media.ExportResult
	errKind      exportErrorKind
	errDetail    string
	missingClips int
	rawLog       string
	actionErr    string
	logExpanded  bool
	canBrowse    bool
}

func (s *ExportState) modalSnapshot(services mygoui.Services) exportModalSnapshot {
	s.mu.Lock()
	s.services = services
	snap := exportModalSnapshot{
		open:         s.open,
		status:       s.status,
		stage:        s.stage,
		prepDone:     s.prepDone,
		prepTotal:    s.prepTotal,
		clipCount:    len(s.clips),
		targetFPS:    s.targetFPS,
		target:       s.target,
		totalDur:     s.totalDur,
		elig:         s.eligibility,
		lossless:     s.lossless,
		compress:     s.effectiveCompressLocked(),
		outPath:      s.outputPath,
		prefEnc:      s.preferredEncoder,
		prog:         s.progress,
		res:          s.result,
		errKind:      s.errKind,
		errDetail:    s.errDetail,
		missingClips: s.missingClips,
		rawLog:       s.rawLog,
		actionErr:    s.actionErr,
		logExpanded:  s.logExpanded,
		canBrowse:    s.pickSavePath != nil && !s.browsing,
	}
	s.mu.Unlock()
	return snap
}

func uniqueTimelineAssetIDs(clips []timeline.Clip) []string {
	if len(clips) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(clips))
	ids := make([]string, 0, len(clips))
	for _, c := range clips {
		if c.AssetID == "" {
			continue
		}
		if _, dup := seen[c.AssetID]; dup {
			continue
		}
		seen[c.AssetID] = struct{}{}
		ids = append(ids, c.AssetID)
	}
	return ids
}

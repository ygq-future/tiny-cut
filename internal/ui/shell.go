package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/applog"
	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/project"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/assets"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

// ShellConfig configures the main application window shell and settings panel.
type ShellConfig struct {
	AppVersion        string
	DataRoot          string
	CacheDir          string
	LogsDir           string
	RepoURL           string
	Portable          bool
	SystemLocale      string
	SettingsPath      string
	AutosavePath      string
	AutosaveDebounce  time.Duration
	Initial           settings.Settings
	InitialBins       media.Binaries
	Setup             *FFmpegSetupState
	Updater           *UpdateState
	Discover          func() media.Binaries
	DetectEncoder     func(ctx context.Context, ffmpegPath string) string
	Pool              *media.Pool
	PickFiles         func() ([]string, error)
	PickOpenProject   func(defaultDir string) (string, error)
	PickSaveProject   func(defaultPath string) (string, error)
	PickRelocateFile  func(defaultDir string) (string, error)
	OpenDir           func(dir string) error
	OpenURL           func(url string) error
	SaveSettings      func(path string, s settings.Settings) error
	CalcCacheSize     func(dir string) (int64, error)
	ClearCache        func(dir string) error
	FilmstripExtract  media.FilmstripExtractFunc
	WaveformExtract   media.WaveformExtractFunc
	OpenVideo         PreviewPlayerOpener
	NewScrubDecoder   func() media.ScrubDecoder
	NewAudioScrubber  func() media.AudioScrubber
	PickSavePath      func(defaultPath string) (string, error)
	PickSaveSnapshot  func(defaultPath string) (string, error)
	RunSnapshot       media.SnapshotFunc
	RevealFile        func(path string) error
	PlayFile          func(path string) error
	RunExport         func(ctx context.Context, req media.ExportRequest, onProgress func(media.ExportProgress)) (media.ExportResult, error)
	OnTaskbarProgress func(active bool, fraction float64)
	OnHideToTray      func()
	OnForceClose      func()
	OnMinimize        func()
	OnToggleMaximize  func()
	IsMaximized       func() bool
	OnClose           func()
}

type workspacePane uint8

const (
	paneMediaBin workspacePane = iota
	paneTimeline
)

// ShellState holds reactive UI state for the main window chrome and settings panel.
type ShellState struct {
	cfg ShellConfig

	mu                      sync.Mutex
	current                 settings.Settings
	bins                    media.Binaries
	encoder                 string
	settingsOpen            bool
	exportCloseConfirmOpen  bool
	exportClosePending      bool
	unsavedCloseConfirmOpen bool
	cacheSizeBytes          int64
	cacheNotice             localizedMsg
	saveErr                 string
	services                mygoui.Services
	pool                    *media.Pool
	mediaBin                *MediaBinState
	timeline                *TimelineState
	preview                 *PreviewState
	export                  *ExportState
	activePane              workspacePane
	sidebarWidth            float32
	timelineHeight          float32
	autosaver               *project.Autosaver
	projectPath             string
	projectDirty            bool
	suppressAutosave        bool
	preserveAutosaveOnClose bool
	recoveredBannerOpen     bool
	recoveredMissing        int
	projectNotice           localizedMsg
	projectNoticeDanger     bool
	projectNoticeActionPath string
	pickOpenProject         func(defaultDir string) (string, error)
	pickSaveProject         func(defaultPath string) (string, error)
	pickRelocateFile        func(defaultDir string) (string, error)
	pickSaveSnapshot        func(defaultPath string) (string, error)
	runSnapshot             media.SnapshotFunc
	snapshotBusy            bool
	onMinimize              func()
	onToggleMax             func()
	isMaximized             func() bool
	onClose                 func()
	onHideToTray            func()
	onForceClose            func()
	onLanguageChanged       func(i18n.Language)
}

// NewShellState initializes ShellState with normalized settings and initial runtime diagnostics.
func NewShellState(cfg ShellConfig) *ShellState {
	if cfg.SaveSettings == nil {
		cfg.SaveSettings = settings.Save
	}
	if cfg.CalcCacheSize == nil {
		cfg.CalcCacheSize = settings.DirSize
	}
	if cfg.DetectEncoder == nil {
		cfg.DetectEncoder = media.DetectBestEncoder
	}
	if cfg.RunSnapshot == nil {
		cfg.RunSnapshot = media.CaptureSnapshot
	}
	autosavePath := strings.TrimSpace(cfg.AutosavePath)
	if autosavePath == "" && strings.TrimSpace(cfg.DataRoot) != "" {
		autosavePath = project.AutosavePath(cfg.DataRoot)
	}

	s := &ShellState{
		cfg:              cfg,
		current:          settings.Normalize(cfg.Initial),
		bins:             cfg.InitialBins,
		sidebarWidth:     theme.Spacing.SidebarDefaultWidth,
		timelineHeight:   theme.Spacing.TimelineDefaultHeight,
		pickOpenProject:  cfg.PickOpenProject,
		pickSaveProject:  cfg.PickSaveProject,
		pickRelocateFile: cfg.PickRelocateFile,
		pickSaveSnapshot: cfg.PickSaveSnapshot,
		runSnapshot:      cfg.RunSnapshot,
		onMinimize:       cfg.OnMinimize,
		onToggleMax:      cfg.OnToggleMaximize,
		isMaximized:      cfg.IsMaximized,
		onClose:          cfg.OnClose,
		onHideToTray:     cfg.OnHideToTray,
		onForceClose:     cfg.OnForceClose,
	}
	if autosavePath != "" {
		s.autosaver = project.NewAutosaver(autosavePath, cfg.AutosaveDebounce, nil)
	}
	if size, err := cfg.CalcCacheSize(cfg.CacheDir); err == nil {
		s.cacheSizeBytes = size
	}
	if cfg.InitialBins.FFmpeg != "" {
		s.encoder = cfg.DetectEncoder(context.Background(), cfg.InitialBins.FFmpeg)
	}
	onAssetProbed := func(asset media.Asset) {
		if s.timeline != nil && asset.Status != media.HealthPending && asset.Status != media.HealthError && asset.Probe.Duration > 0 {
			s.timeline.SyncAssetDuration(asset.ID, asset.Probe.Duration)
		}
		if s.preview != nil {
			s.preview.OnTimelineChanged()
		}
		if s.ProjectDirty() || s.ProjectPath() == "" {
			s.scheduleAutosave()
		}
		s.Invalidate()
	}
	onSourceReplaced := func(assetID string, effectivePath string) {
		if s.timeline != nil {
			s.timeline.InvalidateFilmstrip(effectivePath)
			s.timeline.InvalidateWaveform(effectivePath)
		}
		if s.preview != nil {
			s.preview.OnSourceReplaced(assetID, effectivePath)
		}
		s.markProjectEdited()
		s.Invalidate()
	}
	pool := cfg.Pool
	if pool == nil {
		pool = media.NewPool(media.PoolOptions{
			CacheDir:         cfg.CacheDir,
			GetBinaries:      s.Binaries,
			OnAssetProbed:    onAssetProbed,
			OnSourceReplaced: onSourceReplaced,
			OnChange:         s.Invalidate,
		})
	} else {
		pool.SetProjectObserver(onAssetProbed, onSourceReplaced)
	}
	s.pool = pool
	s.timeline = NewTimelineState(TimelineConfig{
		Pool:             pool,
		CacheDir:         cfg.CacheDir,
		GetBinaries:      s.Binaries,
		FilmstripExtract: cfg.FilmstripExtract,
		WaveformExtract:  cfg.WaveformExtract,
		OnClipsChanged: func() {
			s.syncTimelineRefCounts()
			if s.preview != nil {
				s.preview.OnTimelineChanged()
			}
			s.markProjectEdited()
		},
		OnPlayheadChanged: func(_ time.Duration) {
			s.scheduleAutosave()
		},
		OnViewportChanged: func() {
			s.scheduleAutosave()
		},
		OnTrackInteracted: func() {
			s.mu.Lock()
			s.activePane = paneTimeline
			s.mu.Unlock()
			if s.preview != nil {
				s.preview.EnterTrackMode()
			}
		},
		OnScrubStart: func(t time.Duration, at time.Time) {
			if s.preview != nil {
				s.preview.BeginTrackScrub(t, at)
			}
		},
		OnScrubMove: func(t time.Duration, at time.Time) {
			if s.preview != nil {
				s.preview.UpdateTrackScrub(t, at)
			}
		},
		OnScrubEnd: func(t time.Duration, at time.Time) {
			if s.preview != nil {
				s.preview.EndTrackScrub(t, at)
			}
		},
		OnTrimPreviewStart: func(assetID string, sourceTime time.Duration, now time.Time) {
			if s.preview != nil {
				s.preview.BeginTrimPreview(assetID, sourceTime, now)
			}
		},
		OnTrimPreviewMove: func(assetID string, sourceTime time.Duration, now time.Time) {
			if s.preview != nil {
				s.preview.UpdateTrimPreview(assetID, sourceTime, now)
			}
		},
		OnTrimPreviewEnd: func(now time.Time) {
			if s.preview != nil {
				s.preview.EndTrimPreview(now)
			}
		},
		OnRestoreMedia: func(assets []media.Asset, selectedIDs []string, activeID string) {
			if s.pool != nil {
				s.pool.Restore(assets)
			}
			if s.mediaBin != nil {
				s.mediaBin.RestoreSelection(selectedIDs, activeID)
			}
			s.syncTimelineRefCounts()
			s.Invalidate()
		},
		OnRemoveMedia: func(assetIDs []string) {
			if s.pool != nil {
				s.pool.Remove(assetIDs)
			}
			if s.mediaBin != nil {
				s.mediaBin.PruneUIState()
			}
			if s.preview != nil {
				s.preview.OnAssetsRemoved(assetIDs)
			}
			s.syncTimelineRefCounts()
			s.Invalidate()
		},
		OnOpenExport: func() {
			if s.export != nil {
				s.export.Open()
			}
		},
		GetTargetFPS:       s.TargetFPS,
		OnTargetFPSChanged: s.SetTargetFPS,
	})
	s.preview = NewPreviewState(PreviewConfig{
		Pool:             pool,
		Track:            s.timeline.Track(),
		OpenVideo:        cfg.OpenVideo,
		NewScrubDecoder:  cfg.NewScrubDecoder,
		NewAudioScrubber: cfg.NewAudioScrubber,
		OnInvalidate:     s.Invalidate,
		OnTrackPlaybackTick: func(playhead time.Duration, now time.Time) {
			if s.timeline != nil {
				s.timeline.EnsurePlayheadVisible(playhead, now, true)
			}
		},
		OnResumeAutoFollow: func() {
			if s.timeline != nil {
				s.timeline.ResumeAutoFollow()
			}
		},
		OnPlayheadSettled: func(_ time.Duration) {
			s.scheduleAutosave()
		},
		OnPlaybackStateChanged: func() {
			s.scheduleAutosave()
		},
		OnRelocateAsset: s.TriggerRelocateAsset,
		OnRemoveMissingClip: func(clipID string) {
			if s.timeline != nil {
				s.timeline.RemoveClipByID(clipID, time.Now(), true)
			}
		},
		OnRemoveMissingAsset: func(assetID string) {
			s.removeAssetsAndClips([]string{assetID})
		},
		OnSnapshot:     s.TriggerSnapshot,
		IsSnapshotBusy: s.SnapshotBusy,
	})
	s.mediaBin = NewMediaBinState(MediaBinConfig{
		Pool:      pool,
		PickFiles: cfg.PickFiles,
		OnAddToTimeline: func(assetID string) {
			s.mu.Lock()
			s.activePane = paneTimeline
			s.mu.Unlock()
			if s.timeline.AppendAsset(assetID) {
				if s.preview != nil {
					s.preview.EnterTrackMode()
				}
			}
		},
		OnAssetActivated: func(assetID string) {
			s.mu.Lock()
			s.activePane = paneMediaBin
			s.mu.Unlock()
			if s.preview != nil {
				s.preview.EnterAssetMode(assetID)
			}
		},
		OnRelocateRequest: s.TriggerRelocateAsset,
		OnAssetsImported: func(_ media.ImportSummary) {
			s.markProjectEdited()
		},
		OnRemoveRequest: func(ids []string) {
			s.removeAssetsAndClips(ids)
		},
	})
	s.export = NewExportState(ExportConfig{
		Pool:               pool,
		Timeline:           s.timeline,
		GetBinaries:        s.Binaries,
		GetEncoder:         s.PreferredEncoder,
		GetSettings:        s.Settings,
		GetTargetFPS:       s.TargetFPS,
		OnTargetFPSChanged: s.SetTargetFPS,
		FallbackDir:        cfg.DataRoot,
		PickSavePath:       cfg.PickSavePath,
		RunExport:          cfg.RunExport,
		RevealFile:         cfg.RevealFile,
		PlayFile:           cfg.PlayFile,
		OnSaveLastExportDir: func(dir string) {
			if dir == "" {
				return
			}
			s.updateSettings(func(st *settings.Settings) {
				st.LastExportDir = dir
			})
		},
		OnPausePreview: func() {
			if s.preview != nil {
				s.preview.Pause()
			}
		},
		OnTaskbarProgress: cfg.OnTaskbarProgress,
		OnInvalidate:      s.Invalidate,
	})
	if autosavePath != "" {
		if doc, err := project.Load(autosavePath); err == nil && doc.ShouldAutosave() {
			missing := s.applyProjectDocument(doc, doc.ProjectPath, doc.Dirty || doc.ProjectPath == "", true)
			applog.Info("recovered autosave session",
				"assets", len(doc.Assets),
				"clips", len(doc.Clips),
				"missing", missing,
			)
		} else if err != nil {
			applog.Warn("failed to load autosave session", "path", autosavePath, "err", err)
		}
	}
	return s
}

// Binaries returns a snapshot of the currently resolved FFmpeg/ffprobe binaries.
func (s *ShellState) Binaries() media.Binaries {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bins
}

// MediaBin returns the left media pool UI controller.
func (s *ShellState) MediaBin() *MediaBinState {
	return s.mediaBin
}

// Timeline returns the bottom single magnetic timeline controller.
func (s *ShellState) Timeline() *TimelineState {
	return s.timeline
}

// Preview returns the center video preview controller.
func (s *ShellState) Preview() *PreviewState {
	return s.preview
}

// Export returns the single-standard anti-freeze export controller.
func (s *ShellState) Export() *ExportState {
	return s.export
}

// PreferredEncoder returns the detected hardware-first H.264 encoder name.
func (s *ShellState) PreferredEncoder() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.encoder
}

// TargetFPS returns the active project target frame rate (0 = Auto, or 24/30/60).
func (s *ShellState) TargetFPS() int {
	if s.pool == nil {
		return media.TargetFPSAuto
	}
	return s.pool.TargetFPS()
}

// SetTargetFPS updates the shared project target frame rate used by media pool preprocessing and export.
func (s *ShellState) SetTargetFPS(fps int) {
	if s.pool != nil {
		s.pool.SetTargetFPS(fps)
	}
	s.markProjectEdited()
	s.Invalidate()
}

// ExportCloseConfirmOpen reports whether the window-close confirmation modal for active export is open.
func (s *ShellState) ExportCloseConfirmOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exportCloseConfirmOpen
}

// UnsavedCloseConfirmOpen reports whether the unsaved-changes close confirmation modal is open.
func (s *ShellState) UnsavedCloseConfirmOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.unsavedCloseConfirmOpen
}

// SetPickSavePath registers the native save-file dialog callback for exports.
func (s *ShellState) SetPickSavePath(fn func(defaultPath string) (string, error)) {
	if s.export != nil {
		s.export.SetPickSavePath(fn)
	}
}

// SetTaskbarProgress registers the native window taskbar progress callback for exports.
func (s *ShellState) SetTaskbarProgress(fn func(active bool, fraction float64)) {
	if s.export != nil {
		s.export.SetTaskbarProgress(fn)
	}
}

// SetHideToTray registers the callback that hides the window into the system tray.
func (s *ShellState) SetHideToTray(fn func()) {
	s.mu.Lock()
	s.onHideToTray = fn
	s.mu.Unlock()
}

// SetForceClose registers the forced window-close callback used after confirming exit.
func (s *ShellState) SetForceClose(fn func()) {
	s.mu.Lock()
	s.onForceClose = fn
	s.mu.Unlock()
}

// SetOnLanguageChanged registers a callback invoked when the resolved UI language changes.
func (s *ShellState) SetOnLanguageChanged(fn func(i18n.Language)) {
	s.mu.Lock()
	s.onLanguageChanged = fn
	s.mu.Unlock()
}

// RequestWindowClose checks whether closing the main window should hide to tray, prompt, or exit.
func (s *ShellState) RequestWindowClose() bool {
	s.mu.Lock()
	closeToTray := s.current.CloseToTray
	hideToTray := s.onHideToTray
	s.mu.Unlock()

	if closeToTray && hideToTray != nil {
		if s.preview != nil {
			s.preview.Pause()
		}
		hideToTray()
		return false
	}
	return s.requestExitConfirm()
}

// RequestAppQuit checks whether quitting the application from the tray menu can proceed immediately
// or must open a confirmation modal first (bypassing CloseToTray).
func (s *ShellState) RequestAppQuit() bool {
	return s.requestExitConfirm()
}

func (s *ShellState) requestExitConfirm() bool {
	if s.export != nil && s.export.Running() {
		s.mu.Lock()
		if !s.exportClosePending {
			s.exportCloseConfirmOpen = true
		}
		s.mu.Unlock()
		s.Invalidate()
		return false
	}
	if s.ProjectDirty() {
		s.mu.Lock()
		s.unsavedCloseConfirmOpen = true
		s.mu.Unlock()
		s.Invalidate()
		return false
	}
	return true
}

// Undo reverts the most recent timeline or combined media-removal action.
func (s *ShellState) Undo() bool {
	if s.timeline == nil {
		return false
	}
	return s.timeline.Undo(time.Now(), true)
}

// Redo re-applies the most recently undone timeline or combined media-removal action.
func (s *ShellState) Redo() bool {
	if s.timeline == nil {
		return false
	}
	return s.timeline.Redo(time.Now(), true)
}

// CanUndo reports whether an undo step is available.
func (s *ShellState) CanUndo() bool {
	return s.timeline != nil && s.timeline.CanUndo()
}

// CanRedo reports whether a redo step is available.
func (s *ShellState) CanRedo() bool {
	return s.timeline != nil && s.timeline.CanRedo()
}

func (s *ShellState) syncTimelineRefCounts() {
	if s.pool == nil || s.timeline == nil {
		return
	}
	counts := s.timeline.AssetRefCounts()
	for _, a := range s.pool.Snapshot() {
		s.pool.SetRefCount(a.ID, counts[a.ID])
	}
	s.Invalidate()
}

// SidebarWidth returns the current left media bin width in DIPs.
func (s *ShellState) SidebarWidth() float32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sidebarWidth
}

// TimelineHeight returns the current bottom timeline height in DIPs.
func (s *ShellState) TimelineHeight() float32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.timelineHeight
}

// InspectorOpen reports whether the right collapsible status & inspector panel is expanded.
func (s *ShellState) InspectorOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current.InspectorOpen
}

// SetInspectorOpen updates and persists the right inspector panel open state.
func (s *ShellState) SetInspectorOpen(open bool) {
	s.mu.Lock()
	changed := s.current.InspectorOpen != open
	s.mu.Unlock()
	if !changed {
		return
	}
	s.updateSettings(func(st *settings.Settings) {
		st.InspectorOpen = open
	})
	s.Invalidate()
}

// ToggleInspector flips the right inspector panel open state.
func (s *ShellState) ToggleInspector() {
	s.SetInspectorOpen(!s.InspectorOpen())
}

// SetPickFiles registers the native file dialog callback for adding media assets.
func (s *ShellState) SetPickFiles(fn func() ([]string, error)) {
	if s.mediaBin != nil {
		s.mediaBin.SetPickFiles(fn)
	}
}

// SetPickOpenProject registers the native open-project dialog callback.
func (s *ShellState) SetPickOpenProject(fn func(defaultDir string) (string, error)) {
	s.mu.Lock()
	s.pickOpenProject = fn
	s.mu.Unlock()
}

// SetPickSaveProject registers the native save-project dialog callback.
func (s *ShellState) SetPickSaveProject(fn func(defaultPath string) (string, error)) {
	s.mu.Lock()
	s.pickSaveProject = fn
	s.mu.Unlock()
}

// SetPickRelocateFile registers the native file dialog callback for relocating missing media files.
func (s *ShellState) SetPickRelocateFile(fn func(defaultDir string) (string, error)) {
	s.mu.Lock()
	s.pickRelocateFile = fn
	s.mu.Unlock()
}

// SetPickSaveSnapshot registers the native save-file dialog callback for frame snapshots.
func (s *ShellState) SetPickSaveSnapshot(fn func(defaultPath string) (string, error)) {
	s.mu.Lock()
	s.pickSaveSnapshot = fn
	s.mu.Unlock()
}

// SnapshotBusy reports whether a frame snapshot capture is currently running.
func (s *ShellState) SnapshotBusy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotBusy
}

// TriggerSnapshot pauses preview, prompts for a destination image path, and captures the active frame.
func (s *ShellState) TriggerSnapshot() {
	if s.SnapshotBusy() {
		return
	}
	if s.preview != nil {
		s.preview.Pause()
	}

	var (
		snapSrc SnapshotSource
		ok      bool
	)
	if s.preview != nil {
		snapSrc, ok = s.preview.CurrentSnapshotSource()
	}
	if !ok {
		s.mu.Lock()
		s.projectNotice = localizedMsg{key: i18n.KeySnapshotErrNoSource}
		s.projectNoticeDanger = true
		s.projectNoticeActionPath = ""
		s.mu.Unlock()
		s.Invalidate()
		return
	}

	ffmpegPath := strings.TrimSpace(s.Binaries().FFmpeg)
	if ffmpegPath == "" {
		s.mu.Lock()
		s.projectNotice = localizedMsg{key: i18n.KeySnapshotErrNoFFmpeg}
		s.projectNoticeDanger = true
		s.projectNoticeActionPath = ""
		s.mu.Unlock()
		s.Invalidate()
		return
	}

	s.mu.Lock()
	picker := s.pickSaveSnapshot
	st := s.current
	s.mu.Unlock()
	if picker == nil {
		return
	}

	dir := ResolveDefaultExportDir(st.DefaultExportDir, st.LastExportDir, snapSrc.SourcePath, s.cfg.DataRoot)
	defaultPath := media.NextSnapshotFilePath(dir, time.Now())

	go func() {
		chosen, err := picker(defaultPath)
		if err != nil || strings.TrimSpace(chosen) == "" {
			return
		}
		_ = s.CaptureSnapshotToPath(snapSrc, chosen)
	}()
}

// CaptureSnapshotToPath captures src at its timestamp into destPath and updates the top status banner.
func (s *ShellState) CaptureSnapshotToPath(src SnapshotSource, destPath string) error {
	ffmpegPath := strings.TrimSpace(s.Binaries().FFmpeg)
	if ffmpegPath == "" {
		err := errors.New("ffmpeg is not available")
		s.mu.Lock()
		s.projectNotice = localizedMsg{key: i18n.KeySnapshotErrNoFFmpeg}
		s.projectNoticeDanger = true
		s.projectNoticeActionPath = ""
		s.mu.Unlock()
		s.Invalidate()
		return err
	}

	dest := media.EnsureSnapshotExtension(destPath)
	if dest == "" {
		return errors.New("snapshot output path is empty")
	}

	s.mu.Lock()
	if s.snapshotBusy {
		s.mu.Unlock()
		return errors.New("snapshot capture already in progress")
	}
	s.snapshotBusy = true
	runFn := s.runSnapshot
	s.mu.Unlock()
	s.Invalidate()

	defer func() {
		s.mu.Lock()
		s.snapshotBusy = false
		s.mu.Unlock()
		s.Invalidate()
	}()

	res, err := runFn(context.Background(), media.SnapshotRequest{
		FFmpegPath: ffmpegPath,
		VideoPath:  src.VideoPath,
		OutputPath: dest,
		Timestamp:  src.Timestamp,
		Duration:   src.Duration,
	})
	if err != nil {
		applog.Error("capture snapshot failed", "video", src.VideoPath, "out", dest, "err", err)
		s.mu.Lock()
		s.projectNotice = localizedMsg{key: i18n.KeySnapshotErrFailed, args: []any{err.Error()}}
		s.projectNoticeDanger = true
		s.projectNoticeActionPath = ""
		s.mu.Unlock()
		return err
	}

	s.mu.Lock()
	s.projectNotice = localizedMsg{key: i18n.KeySnapshotSavedNotice, args: []any{filepath.Base(res.OutputPath)}}
	s.projectNoticeDanger = false
	s.projectNoticeActionPath = res.OutputPath
	s.mu.Unlock()
	return nil
}

// ProjectPath returns the currently associated .tinycut.json file path, or "" if untitled.
func (s *ShellState) ProjectPath() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.projectPath
}

// ProjectDirty reports whether the workspace has unsaved edits.
func (s *ShellState) ProjectDirty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.projectDirty
}

// RecoveredBannerOpen reports whether the crash-recovery banner is currently visible.
func (s *ShellState) RecoveredBannerOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recoveredBannerOpen
}

// DismissRecoveredBanner dismisses the top crash-recovery banner without discarding recovered edits.
func (s *ShellState) DismissRecoveredBanner() {
	s.mu.Lock()
	s.recoveredBannerOpen = false
	s.recoveredMissing = 0
	s.mu.Unlock()
	s.Invalidate()
}

// DismissProjectNotice clears any transient project save/open notice banner.
func (s *ShellState) DismissProjectNotice() {
	s.mu.Lock()
	s.projectNotice = localizedMsg{}
	s.projectNoticeDanger = false
	s.projectNoticeActionPath = ""
	s.mu.Unlock()
	s.Invalidate()
}

// BuildProjectDocument serializes the current pool, timeline, playhead, and target FPS into a project Document.
func (s *ShellState) BuildProjectDocument() project.Document {
	var assetsSnap []media.Asset
	targetFPS := media.TargetFPSAuto
	if s.pool != nil {
		assetsSnap = s.pool.Snapshot()
		targetFPS = s.pool.TargetFPS()
	}
	var tlClips []timeline.Clip
	var playhead time.Duration
	var zoomPPS float64
	var scrollX float64
	if s.timeline != nil {
		tlClips = s.timeline.Clips()
		playhead = s.timeline.Playhead()
		vp := s.timeline.Viewport()
		zoomPPS = vp.PixelsPerSecond
		scrollX = vp.ScrollX
	}

	var (
		previewMode   string
		activeAssetID string
		assetPos      time.Duration
		volume        = 1.0
		muted         bool
		rate          = 1.0
		playing       bool
	)
	if s.preview != nil {
		var mode PreviewMode
		mode, activeAssetID, assetPos, volume, muted, rate, playing = s.preview.PlaybackSnapshot()
		if mode == PreviewModeAsset && activeAssetID != "" {
			previewMode = "asset"
		} else {
			activeAssetID = ""
			assetPos = 0
		}
	}

	s.mu.Lock()
	projPath := s.projectPath
	dirty := s.projectDirty
	s.mu.Unlock()

	volCopy := volume
	doc := project.Document{
		Version:       project.FormatVersion,
		TargetFPS:     targetFPS,
		PlayheadNS:    int64(playhead),
		ZoomPPS:       zoomPPS,
		ScrollX:       scrollX,
		Volume:        &volCopy,
		Muted:         muted,
		PlaybackRate:  rate,
		Playing:       playing,
		PreviewMode:   previewMode,
		ActiveAssetID: activeAssetID,
		AssetPosNS:    int64(assetPos),
		Assets:        make([]project.AssetRef, 0, len(assetsSnap)),
		Clips:         make([]project.ClipRef, 0, len(tlClips)),
		SavedAt:       time.Now().UTC(),
		ProjectPath:   projPath,
		Dirty:         dirty,
	}
	for _, a := range assetsSnap {
		doc.Assets = append(doc.Assets, project.AssetRef{
			ID:               a.ID,
			Path:             a.Path,
			Name:             a.Name,
			DurationNS:       int64(a.Probe.Duration),
			PreprocessedPath: a.PreprocessedPath,
			PreprocessMode:   string(a.PreprocessMode),
		})
	}
	for _, c := range tlClips {
		doc.Clips = append(doc.Clips, project.ClipRef{
			ID:               c.ID,
			AssetID:          c.AssetID,
			Name:             c.Name,
			SourceDurationNS: int64(c.SourceDuration),
			SourceInNS:       int64(c.SourceIn),
			SourceOutNS:      int64(c.SourceOut),
		})
	}
	return doc
}

// SaveProject saves to the current ProjectPath if known, otherwise prompts for a save path via PickSaveProject.
func (s *ShellState) SaveProject() error {
	s.mu.Lock()
	projPath := s.projectPath
	s.mu.Unlock()
	if projPath != "" {
		return s.SaveProjectToPath(projPath)
	}
	s.TriggerSaveProjectAs()
	return nil
}

// SaveProjectToPath saves the current workspace as a lightweight .tinycut.json file at path,
// resets the dirty indicator, and clears autosave recovery state.
func (s *ShellState) SaveProjectToPath(path string) error {
	target := project.EnsureProjectExtension(path)
	if abs, err := filepath.Abs(target); err == nil {
		target = abs
	}
	doc := s.BuildProjectDocument()
	if err := project.SaveProjectFile(target, doc); err != nil {
		applog.Error("save project failed", "path", target, "err", err)
		s.mu.Lock()
		s.projectNotice = localizedMsg{key: i18n.KeyProjectErrSave, args: []any{err.Error()}}
		s.projectNoticeDanger = true
		s.projectNoticeActionPath = ""
		s.mu.Unlock()
		s.Invalidate()
		return err
	}

	s.mu.Lock()
	s.projectPath = target
	s.projectDirty = false
	s.recoveredBannerOpen = false
	s.recoveredMissing = 0
	s.projectNotice = localizedMsg{}
	s.projectNoticeDanger = false
	s.projectNoticeActionPath = ""
	saver := s.autosaver
	s.mu.Unlock()

	if saver != nil {
		_ = saver.Clear()
	}
	s.recordRecentProject(target)
	s.Invalidate()
	return nil
}

// OpenProjectFile loads a .tinycut.json file, replaces the workspace, and highlights any missing source files.
func (s *ShellState) OpenProjectFile(path string) error {
	if s.export != nil && s.export.Running() {
		return errors.New("cannot open project while export is running")
	}
	doc, err := project.Load(path)
	if err != nil {
		applog.Error("open project failed", "path", path, "err", err)
		missingFile := errors.Is(err, os.ErrNotExist)
		msg := localizedMsg{key: i18n.KeyProjectErrOpen, args: []any{err.Error()}}
		switch {
		case missingFile:
			msg = localizedMsg{key: i18n.KeyProjectErrNotFound, args: []any{project.DisplayName(path)}}
		case errors.Is(err, project.ErrUnsupportedVersion):
			msg = localizedMsg{key: i18n.KeyProjectErrUnsupportedVersion}
		case errors.Is(err, project.ErrInvalidFormat):
			msg = localizedMsg{key: i18n.KeyProjectErrInvalidFormat}
		}
		if missingFile {
			s.RemoveRecentProject(path)
		}
		s.mu.Lock()
		s.projectNotice = msg
		s.projectNoticeDanger = true
		s.projectNoticeActionPath = ""
		s.mu.Unlock()
		s.Invalidate()
		return err
	}

	absPath := filepath.Clean(path)
	if abs, absErr := filepath.Abs(absPath); absErr == nil {
		absPath = abs
	}
	missing := s.applyProjectDocument(doc, absPath, false, false)

	s.mu.Lock()
	if missing > 0 {
		s.projectNotice = localizedMsg{key: i18n.KeyProjectOpenedMissing, args: []any{project.DisplayName(absPath), missing}}
		s.projectNoticeDanger = true
	} else {
		s.projectNotice = localizedMsg{key: i18n.KeyProjectOpenedNotice, args: []any{project.DisplayName(absPath)}}
		s.projectNoticeDanger = false
	}
	s.projectNoticeActionPath = ""
	saver := s.autosaver
	s.mu.Unlock()

	if saver != nil {
		_ = saver.Clear()
	}
	s.recordRecentProject(absPath)
	s.Invalidate()
	return nil
}

// RelocateAsset re-binds a missing (or moved) asset to newPath, updates timeline clip labels, and queues re-inspection.
func (s *ShellState) RelocateAsset(assetID, newPath string) error {
	if s.pool == nil {
		return errors.New("media pool is unavailable")
	}
	updated, err := s.pool.RelocateAsset(assetID, newPath)
	if err != nil {
		applog.Error("relocate asset failed", "asset_id", assetID, "new_path", newPath, "err", err)
		msg := localizedMsg{key: i18n.KeyMediaRelocateFailed, args: []any{err.Error()}}
		if errors.Is(err, media.ErrDuplicateAssetPath) {
			msg = localizedMsg{key: i18n.KeyMediaRelocateDuplicate}
		}
		s.mu.Lock()
		s.projectNotice = msg
		s.projectNoticeDanger = true
		s.projectNoticeActionPath = ""
		s.mu.Unlock()
		s.Invalidate()
		return err
	}
	if s.timeline != nil {
		s.timeline.RenameAssetClips(assetID, updated.Name)
	}
	if s.preview != nil {
		s.preview.OnTimelineChanged()
	}
	missingRemaining := s.countMissingAssets()
	s.mu.Lock()
	s.recoveredMissing = missingRemaining
	s.projectNotice = localizedMsg{}
	s.projectNoticeDanger = false
	s.projectNoticeActionPath = ""
	s.mu.Unlock()

	s.markProjectEdited()
	s.Invalidate()
	return nil
}

// ResetWorkspace clears the media pool, timeline, preview, project path, and autosave session.
func (s *ShellState) ResetWorkspace() {
	s.mu.Lock()
	s.suppressAutosave = true
	saver := s.autosaver
	s.mu.Unlock()

	if s.preview != nil {
		s.preview.Reset()
	}
	if s.timeline != nil {
		s.timeline.Reset()
	}
	if s.pool != nil {
		s.pool.Clear()
	}
	if s.mediaBin != nil {
		s.mediaBin.ResetUIState()
	}

	s.mu.Lock()
	s.projectPath = ""
	s.projectDirty = false
	s.recoveredBannerOpen = false
	s.recoveredMissing = 0
	s.projectNotice = localizedMsg{}
	s.projectNoticeDanger = false
	s.projectNoticeActionPath = ""
	s.suppressAutosave = false
	s.mu.Unlock()

	if saver != nil {
		_ = saver.Clear()
	}
	s.Invalidate()
}

// TriggerOpenProject opens the native project file picker asynchronously and loads the chosen .tinycut.json.
func (s *ShellState) TriggerOpenProject() {
	if s.export != nil && s.export.Running() {
		return
	}
	s.mu.Lock()
	picker := s.pickOpenProject
	projPath := s.projectPath
	s.mu.Unlock()
	if picker == nil {
		return
	}
	defaultDir := ""
	if projPath != "" {
		defaultDir = filepath.Dir(projPath)
	}
	go func() {
		chosen, err := picker(defaultDir)
		if err != nil || strings.TrimSpace(chosen) == "" {
			return
		}
		_ = s.OpenProjectFile(chosen)
	}()
}

// TriggerSaveProject saves directly when ProjectPath is set, otherwise triggers Save As.
func (s *ShellState) TriggerSaveProject() {
	if s.export != nil && s.export.Running() {
		return
	}
	s.mu.Lock()
	projPath := s.projectPath
	s.mu.Unlock()
	if projPath != "" {
		_ = s.SaveProjectToPath(projPath)
		return
	}
	s.TriggerSaveProjectAs()
}

// TriggerSaveProjectAs opens the native save-project picker asynchronously and saves the project.
func (s *ShellState) TriggerSaveProjectAs() {
	if s.export != nil && s.export.Running() {
		return
	}
	s.mu.Lock()
	picker := s.pickSaveProject
	projPath := s.projectPath
	s.mu.Unlock()
	if picker == nil {
		return
	}
	defaultPath := s.defaultSaveProjectPath(projPath)
	go func() {
		chosen, err := picker(defaultPath)
		if err != nil || strings.TrimSpace(chosen) == "" {
			return
		}
		_ = s.SaveProjectToPath(chosen)
	}()
}

// TriggerRelocateAsset opens the native video file picker asynchronously to relocate assetID.
func (s *ShellState) TriggerRelocateAsset(assetID string) {
	if assetID == "" || (s.export != nil && s.export.Running()) {
		return
	}
	s.mu.Lock()
	picker := s.pickRelocateFile
	s.mu.Unlock()
	if picker == nil {
		return
	}
	defaultDir := ""
	if s.pool != nil {
		if a, ok := s.pool.AssetByID(assetID); ok && a.Path != "" {
			defaultDir = filepath.Dir(a.Path)
		}
	}
	go func() {
		chosen, err := picker(defaultDir)
		if err != nil || strings.TrimSpace(chosen) == "" {
			return
		}
		_ = s.RelocateAsset(assetID, chosen)
	}()
}

func (s *ShellState) defaultSaveProjectPath(currentPath string) string {
	if strings.TrimSpace(currentPath) != "" {
		return currentPath
	}
	if s.pool != nil {
		for _, a := range s.pool.Snapshot() {
			if strings.TrimSpace(a.Path) != "" {
				return filepath.Join(filepath.Dir(a.Path), "project"+project.FileExtension)
			}
		}
	}
	return "project" + project.FileExtension
}

func (s *ShellState) applyProjectDocument(doc project.Document, projectPath string, dirty, recovered bool) int {
	s.mu.Lock()
	s.suppressAutosave = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.suppressAutosave = false
		s.mu.Unlock()
	}()

	specs := make([]media.ProjectAssetSpec, 0, len(doc.Assets))
	assetNames := make(map[string]string, len(doc.Assets))
	for _, a := range doc.Assets {
		name := a.Name
		if name == "" {
			name = filepath.Base(a.Path)
		}
		assetNames[a.ID] = name
		specs = append(specs, media.ProjectAssetSpec{
			ID:               a.ID,
			Path:             a.Path,
			Name:             name,
			Duration:         time.Duration(a.DurationNS),
			PreprocessedPath: a.PreprocessedPath,
			PreprocessMode:   media.PreprocessMode(a.PreprocessMode),
		})
	}

	missingCount := 0
	if s.pool != nil {
		missingCount = s.pool.ReplaceWithProject(specs, doc.TargetFPS)
	}
	if s.mediaBin != nil {
		s.mediaBin.ResetUIState()
	}
	if s.preview != nil {
		s.preview.Reset()
	}

	tlClips := make([]timeline.Clip, 0, len(doc.Clips))
	for _, c := range doc.Clips {
		name := c.Name
		if name == "" {
			name = assetNames[c.AssetID]
		}
		tlClips = append(tlClips, timeline.Clip{
			ID:             c.ID,
			AssetID:        c.AssetID,
			Name:           name,
			SourceDuration: time.Duration(c.SourceDurationNS),
			SourceIn:       time.Duration(c.SourceInNS),
			SourceOut:      time.Duration(c.SourceOutNS),
		})
	}
	if s.timeline != nil {
		s.timeline.LoadProject(tlClips, time.Duration(doc.PlayheadNS), doc.ZoomPPS, doc.ScrollX)
	}
	s.syncTimelineRefCounts()

	s.mu.Lock()
	s.projectPath = strings.TrimSpace(projectPath)
	s.projectDirty = dirty
	s.recoveredBannerOpen = recovered
	if recovered {
		s.recoveredMissing = missingCount
		s.projectNotice = localizedMsg{}
		s.projectNoticeDanger = false
		s.projectNoticeActionPath = ""
	} else {
		s.recoveredMissing = 0
	}
	s.mu.Unlock()

	if s.preview != nil {
		s.preview.OnTimelineChanged()
		var restoreMode PreviewMode
		if doc.PreviewMode == "asset" {
			restoreMode = PreviewModeAsset
		}
		s.preview.RestorePlaybackState(
			doc.Volume,
			doc.Muted,
			doc.PlaybackRate,
			restoreMode,
			doc.ActiveAssetID,
			time.Duration(doc.AssetPosNS),
			doc.Playing,
		)
	}
	s.Invalidate()
	return missingCount
}

func (s *ShellState) removeAssetsAndClips(ids []string) {
	if s.pool == nil || s.timeline == nil || s.mediaBin == nil || len(ids) == 0 {
		return
	}
	selBefore, activeBefore := s.mediaBin.SelectionSnapshot()
	beforeTL := s.timeline.Snapshot()
	removedAssets := s.pool.RemoveReturning(ids)
	if len(removedAssets) == 0 {
		return
	}
	s.mediaBin.PruneUIState()
	removedClips := s.timeline.RemoveByAssetIDsNoHistory(ids, time.Now(), true)
	afterTL := s.timeline.Snapshot()
	s.timeline.RecordMediaRemoval(beforeTL, afterTL, removedAssets, selBefore, activeBefore)
	if removedClips > 0 {
		s.syncTimelineRefCounts()
	} else {
		s.Invalidate()
	}
	if s.preview != nil {
		s.preview.OnAssetsRemoved(ids)
		if removedClips > 0 {
			s.preview.OnTimelineChanged()
		}
	}
	s.markProjectEdited()
}

func (s *ShellState) countMissingAssets() int {
	if s.pool == nil {
		return 0
	}
	missing := 0
	for _, a := range s.pool.Snapshot() {
		if a.IsMissing() {
			missing++
		}
	}
	return missing
}

func (s *ShellState) markProjectEdited() {
	s.mu.Lock()
	if s.suppressAutosave {
		s.mu.Unlock()
		return
	}
	projPath := s.projectPath
	s.mu.Unlock()

	hasContent := (s.pool != nil && len(s.pool.Snapshot()) > 0) || (s.timeline != nil && s.timeline.ClipCount() > 0)
	if projPath == "" && !hasContent {
		s.mu.Lock()
		s.projectDirty = false
		s.recoveredMissing = 0
		saver := s.autosaver
		s.mu.Unlock()
		if saver != nil {
			_ = saver.Clear()
		}
		s.Invalidate()
		return
	}

	missing := s.countMissingAssets()
	s.mu.Lock()
	s.projectDirty = true
	if s.recoveredBannerOpen {
		s.recoveredMissing = missing
	}
	s.mu.Unlock()

	s.scheduleAutosave()
	s.Invalidate()
}

func (s *ShellState) scheduleAutosave() {
	s.mu.Lock()
	if s.suppressAutosave || s.autosaver == nil {
		s.mu.Unlock()
		return
	}
	saver := s.autosaver
	s.mu.Unlock()

	doc := s.BuildProjectDocument()
	if !doc.ShouldAutosave() {
		_ = saver.Clear()
		return
	}
	saver.Schedule(doc)
}

func (s *ShellState) handleDroppedFiles(dropped []string, services mygoui.Services) {
	for _, p := range dropped {
		if project.IsProjectFile(p) {
			_ = s.OpenProjectFile(p)
			return
		}
	}
	s.mediaBin.ImportPathsAsync(dropped, services)
}

// PrepareUpdateRestart flushes any active workspace session to autosave.json and instructs
// Close() to preserve the autosave file across the self-update relaunch.
func (s *ShellState) PrepareUpdateRestart() {
	s.mu.Lock()
	saver := s.autosaver
	s.preserveAutosaveOnClose = true
	s.mu.Unlock()

	if saver != nil {
		doc := s.BuildProjectDocument()
		if doc.HasContent() {
			saver.Schedule(doc)
			_ = saver.Flush()
		}
	}
}

// Close shuts down active exports, preview players, background timeline, media pool workers, and clears autosave.
func (s *ShellState) Close() {
	s.mu.Lock()
	saver := s.autosaver
	preserve := s.preserveAutosaveOnClose
	s.suppressAutosave = true
	s.mu.Unlock()

	if saver != nil {
		if preserve {
			_ = saver.Close(true)
		} else {
			_ = saver.Clear()
			_ = saver.Close(false)
		}
	}

	if s.cfg.Updater != nil {
		s.cfg.Updater.Close()
	}
	if s.export != nil {
		s.export.Close()
	}
	if s.preview != nil {
		s.preview.Close()
	}
	if s.timeline != nil {
		s.timeline.Close()
	}
	if s.pool != nil {
		s.pool.Close()
	}
}

// Invalidate schedules a UI re-render if a MyGo UI context has been attached.
func (s *ShellState) Invalidate() {
	s.mu.Lock()
	services := s.services
	s.mu.Unlock()
	services.Invalidate()
}

// BindWindowControls attaches native window control actions once the window is created.
func (s *ShellState) BindWindowControls(
	onMinimize func(),
	onToggleMaximize func(),
	isMaximized func() bool,
	onClose func(),
) {
	s.mu.Lock()
	s.onMinimize = onMinimize
	s.onToggleMax = onToggleMaximize
	s.isMaximized = isMaximized
	s.onClose = onClose
	s.mu.Unlock()
}

// Settings returns a snapshot of the current user settings.
func (s *ShellState) Settings() settings.Settings {
	s.mu.Lock()
	st := s.current
	st.RecentProjects = slices.Clone(st.RecentProjects)
	s.mu.Unlock()
	return st
}

// RecentProjects returns the most-recent-first list of saved or opened project paths.
func (s *ShellState) RecentProjects() []string {
	s.mu.Lock()
	out := slices.Clone(s.current.RecentProjects)
	s.mu.Unlock()
	return out
}

// ClearRecentProjects clears the persisted recent project history.
func (s *ShellState) ClearRecentProjects() {
	s.updateSettings(func(st *settings.Settings) {
		st.RecentProjects = nil
	})
	s.Invalidate()
}

// RemoveRecentProject removes path from the persisted recent project history.
func (s *ShellState) RemoveRecentProject(path string) {
	s.updateSettings(func(st *settings.Settings) {
		st.RecentProjects = settings.RemoveRecentProject(st.RecentProjects, path)
	})
	s.Invalidate()
}

func (s *ShellState) recordRecentProject(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	s.updateSettings(func(st *settings.Settings) {
		st.RecentProjects = settings.RecordRecentProject(st.RecentProjects, path)
	})
}

// SettingsOpen reports whether the settings modal is currently visible.
func (s *ShellState) SettingsOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settingsOpen
}

// OpenSettings opens the settings modal and refreshes cache size.
func (s *ShellState) OpenSettings() {
	size, err := s.cfg.CalcCacheSize(s.cfg.CacheDir)
	s.mu.Lock()
	s.settingsOpen = true
	s.cacheNotice = localizedMsg{}
	if err == nil {
		s.cacheSizeBytes = size
	}
	s.mu.Unlock()
	s.Invalidate()
}

// ToggleSettings toggles the settings modal visibility.
func (s *ShellState) ToggleSettings() {
	s.mu.Lock()
	open := s.settingsOpen
	s.mu.Unlock()
	if open {
		s.mu.Lock()
		s.settingsOpen = false
		s.mu.Unlock()
		return
	}
	s.OpenSettings()
}

// UpdateBinaries updates the known FFmpeg binaries and refreshes hardware encoder detection.
func (s *ShellState) UpdateBinaries(bins media.Binaries) {
	enc := ""
	if bins.FFmpeg != "" && s.cfg.DetectEncoder != nil {
		enc = s.cfg.DetectEncoder(context.Background(), bins.FFmpeg)
	}
	s.mu.Lock()
	s.bins = bins
	s.encoder = enc
	tl := s.timeline
	s.mu.Unlock()
	if bins.Ready() && tl != nil {
		tl.ResetFilmstripCache()
		tl.ResetWaveformCache()
	}
}

func (s *ShellState) updateSettings(mut func(*settings.Settings)) {
	s.mu.Lock()
	prev := s.current
	next := prev
	next.RecentProjects = slices.Clone(prev.RecentProjects)
	mut(&next)
	next = settings.Normalize(next)
	s.current = next
	sysLocale := s.cfg.SystemLocale
	onLangChanged := s.onLanguageChanged
	s.mu.Unlock()

	if prev.Language != next.Language && onLangChanged != nil {
		onLangChanged(i18n.ResolveLanguage(next.Language, sysLocale))
	}

	if s.cfg.SettingsPath != "" && s.cfg.SaveSettings != nil {
		if err := s.cfg.SaveSettings(s.cfg.SettingsPath, next); err != nil {
			applog.Error("save settings failed", "path", s.cfg.SettingsPath, "err", err)
			s.mu.Lock()
			s.saveErr = err.Error()
			s.mu.Unlock()
		} else {
			s.mu.Lock()
			s.saveErr = ""
			s.mu.Unlock()
		}
	}
}

func (s *ShellState) redetectEngine(services mygoui.Services) {
	if s.cfg.Discover == nil {
		return
	}
	bins := s.cfg.Discover()
	s.UpdateBinaries(bins)
	services.Invalidate()
}

func (s *ShellState) clearCache(services mygoui.Services) {
	var notice localizedMsg
	if s.cfg.ClearCache != nil {
		if err := s.cfg.ClearCache(s.cfg.CacheDir); err != nil {
			applog.Error("clear cache failed", "dir", s.cfg.CacheDir, "err", err)
			s.mu.Lock()
			s.cacheNotice = localizedMsg{key: i18n.KeySettingsClearCacheFailed, args: []any{err.Error()}}
			s.mu.Unlock()
			services.Invalidate()
			return
		}
		notice = localizedMsg{key: i18n.KeySettingsCacheCleared}
	} else {
		var active []string
		if s.pool != nil {
			active = append(active, s.pool.ActiveCachePaths()...)
		}
		if s.timeline != nil {
			active = append(active, s.timeline.ActiveFilmstripPaths()...)
			active = append(active, s.timeline.ActiveWaveformPaths()...)
		}
		if s.export != nil {
			active = append(active, s.export.ActiveInputPaths()...)
		}
		res, err := media.CleanUnusedCache(s.cfg.CacheDir, active)
		if err != nil {
			applog.Error("clean unused cache failed", "dir", s.cfg.CacheDir, "err", err)
			s.mu.Lock()
			s.cacheNotice = localizedMsg{key: i18n.KeySettingsClearCacheFailed, args: []any{err.Error()}}
			s.mu.Unlock()
			services.Invalidate()
			return
		}
		if res.RemovedFiles > 0 {
			notice = localizedMsg{key: i18n.KeySettingsUnusedCacheCleared, args: []any{res.RemovedFiles}}
		} else {
			notice = localizedMsg{key: i18n.KeySettingsCacheCleared}
		}
	}

	if s.mediaBin != nil {
		s.mediaBin.ResetThumbCache()
	}
	if s.timeline != nil {
		s.timeline.ResetFilmstripCache()
		s.timeline.ResetWaveformCache()
	}
	size, _ := s.cfg.CalcCacheSize(s.cfg.CacheDir)
	s.mu.Lock()
	s.cacheSizeBytes = size
	s.cacheNotice = notice
	s.mu.Unlock()
	services.Invalidate()
}

// RenderShell renders the complete tiny-cut window: immersive title bar, main content, and settings modal.
func RenderShell(c *mygoui.Context, s *ShellState) {
	s.mu.Lock()
	s.services = c.Services()
	s.mu.Unlock()

	systemDark := c.Theme().Dark
	cur := s.Settings()
	pal := theme.Resolve(cur.Theme, systemDark)
	c.SetTheme(theme.ToMyGoTheme(pal))

	sysLocale := s.cfg.SystemLocale
	if sysLocale == "" {
		sysLocale = c.Locale()
	}
	lang := i18n.ResolveLanguage(cur.Language, sysLocale)

	if !s.export.IsOpen() && !s.ExportCloseConfirmOpen() && !s.UnsavedCloseConfirmOpen() && c.Shortcut(mygoui.Ctrl, mygoui.KeyComma) {
		s.ToggleSettings()
	}

	mygoui.Column(c).Fill().Background(pal.Background).Children(func() {
		renderTitleBar(c, s, pal, lang, systemDark)

		// Main body
		body := mygoui.Column(c).FillWidth().Grow(1).Shrink(1).Clip()
		if s.cfg.Setup != nil && !s.cfg.Setup.Ready() {
			body.Children(func() {
				RenderFFmpegSetup(c, s.cfg.Setup, pal, lang)
			})
			return
		}

		dropped := body.DroppedFiles()
		dragOver := body.FileDragOver()
		modalOpen := s.SettingsOpen() || s.mediaBin.ConfirmOpen() || s.export.IsOpen() || s.ExportCloseConfirmOpen() || s.UnsavedCloseConfirmOpen()
		if len(dropped) > 0 && !modalOpen && !s.mediaBin.Busy() {
			s.handleDroppedFiles(dropped, c.Services())
		}

		body.Children(func() {
			renderProjectBanner(c, s, pal, lang)
			renderUpdateBanner(c, s, pal, lang)
			renderWorkspace(c, s, pal, lang, dragOver)
		})
	})

	renderSettingsModal(c, s, pal, lang)
	renderMediaConfirmModal(c, s.mediaBin, pal, lang)
	RenderExportModal(c, s.export, pal, lang)
	renderExportCloseConfirmModal(c, s, pal, lang)
	renderUnsavedCloseConfirmModal(c, s, pal, lang)
}

func clampSidebarWidth(width, windowWidth float32) float32 {
	minW := theme.Spacing.SidebarMinWidth
	maxW := theme.Spacing.SidebarMaxWidth
	if windowWidth > 0 {
		half := windowWidth * 0.48
		if half < minW {
			maxW = minW
		} else if half < maxW {
			maxW = half
		}
	}
	if width < minW {
		return minW
	}
	if width > maxW {
		return maxW
	}
	return width
}

func clampTimelineHeight(height, bodyHeight float32) float32 {
	minH := theme.Spacing.TimelineMinHeight
	if bodyHeight <= 0 {
		return max(height, minH)
	}
	maxH := max(minH, bodyHeight-theme.Spacing.PreviewMinHeight-1)
	return clampFloat32(height, minH, maxH)
}

func computeSidebarSplitterSpans(
	wsBounds, canvasBounds mygoui.Rect,
	bodyH, effectiveTimelineH, laneTop, clipH float32,
) (upperH, lowerTop, lowerH float32) {
	var clipTop, clipBottom float32
	if wsBounds.H > 0 && canvasBounds.H > 0 && clipH > 0 {
		clipTop = (canvasBounds.Y - wsBounds.Y) + laneTop
		clipBottom = clipTop + clipH
	} else {
		canvasTop := max(bodyH-effectiveTimelineH, 0) + 1 + theme.Spacing.TimelineToolbarHeight
		canvasH := max(effectiveTimelineH-1-theme.Spacing.TimelineToolbarHeight, 0)
		_, _, _, lt, ch := computeTrackLaneGeometry(mygoui.Rect{H: canvasH})
		clipTop = canvasTop + lt
		clipBottom = clipTop + ch
	}
	gapPad := theme.Spacing.XS / 2
	upperH = clampFloat32(clipTop-gapPad, 0, bodyH)
	lowerTop = clampFloat32(clipBottom+gapPad, upperH, bodyH)
	lowerH = max(bodyH-lowerTop, 0)
	return upperH, lowerTop, lowerH
}

func handleSidebarSplitter(
	c *mygoui.Context,
	s *ShellState,
	handle mygoui.Element,
	effectiveSidebarW, winW float32,
) bool {
	overshoot := mygoui.Local(handle, "overshoot", func() float32 { return 0 })
	dx, _, held := handle.Dragged()
	switch {
	case handle.DoubleClicked():
		*overshoot = 0
		s.mu.Lock()
		changed := s.sidebarWidth != theme.Spacing.SidebarDefaultWidth
		s.sidebarWidth = theme.Spacing.SidebarDefaultWidth
		s.mu.Unlock()
		if changed {
			c.Services().Invalidate()
		}
	case held:
		if dx != 0 {
			want := effectiveSidebarW + dx + *overshoot
			clamped := clampSidebarWidth(want, winW)
			*overshoot = want - clamped
			s.mu.Lock()
			changed := clamped != s.sidebarWidth
			s.sidebarWidth = clamped
			s.mu.Unlock()
			if changed {
				c.Services().Invalidate()
			}
		}
	default:
		*overshoot = 0
	}
	return held || handle.Hovered()
}

func renderWorkspace(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
	dragOver bool,
) {
	allowShortcuts := !s.SettingsOpen() && !s.export.IsOpen() && !s.ExportCloseConfirmOpen() && !s.UnsavedCloseConfirmOpen()
	if allowShortcuts && !s.mediaBin.ConfirmOpen() && !c.FocusTakesText() {
		switch {
		case c.Shortcut(mygoui.Ctrl|mygoui.Shift, mygoui.KeyS):
			s.TriggerSaveProjectAs()
		case c.Shortcut(mygoui.Ctrl, mygoui.KeyS):
			s.TriggerSaveProject()
		case c.Shortcut(mygoui.Ctrl, mygoui.KeyO):
			s.TriggerOpenProject()
		case c.Shortcut(mygoui.Ctrl, mygoui.KeyE):
			s.export.Open()
		case c.Shortcut(mygoui.Ctrl, mygoui.KeyI):
			s.ToggleInspector()
		case c.Shortcut(mygoui.Ctrl|mygoui.Shift, mygoui.KeyZ) || c.Shortcut(mygoui.Ctrl, mygoui.KeyY):
			s.timeline.Redo(c.Now(), !c.Instant())
		case c.Shortcut(mygoui.Ctrl, mygoui.KeyZ):
			s.timeline.Undo(c.Now(), !c.Instant())
		}
	}

	s.mu.Lock()
	pane := s.activePane
	desiredSidebarW := s.sidebarWidth
	desiredTimelineH := s.timelineHeight
	s.mu.Unlock()

	mediaDeleteEnabled := pane == paneMediaBin || len(s.timeline.SelectedClipIDs()) == 0
	s.mediaBin.SetDeleteEnabled(mediaDeleteEnabled)
	s.timeline.SetDeleteEnabled(!mediaDeleteEnabled)

	winW, winH := c.Size()
	ws := mygoui.Row(c).
		Key("workspace-root").
		FillWidth().
		Grow(1).
		Shrink(1).
		Clip().
		AlignItems(mygoui.Stretch)

	bodyH := ws.Bounds().H
	if bodyH <= 0 {
		tbH := max(theme.Spacing.TitleBarHeight, c.TitleBar().Height)
		bodyH = max(winH-tbH, 0)
	}

	effectiveSidebarW := clampSidebarWidth(desiredSidebarW, winW)
	effectiveTimelineH := clampTimelineHeight(desiredTimelineH, bodyH)
	childShortcuts := allowShortcuts && !s.mediaBin.ConfirmOpen()
	grip := theme.Spacing.SplitHandleGrip
	canvasBounds, laneTop, clipH := s.timeline.TrackLaneVerticalSpan()
	upperH, lowerTop, lowerH := computeSidebarSplitterSpans(
		ws.Bounds(), canvasBounds, bodyH, effectiveTimelineH, laneTop, clipH,
	)

	ws.Children(func() {
		vActive := false

		mygoui.Box(c).
			Width(effectiveSidebarW).
			FillHeight().
			Shrink(0).
			Clip().
			Children(func() {
				RenderMediaBin(c, s.mediaBin, pal, lang, dragOver, allowShortcuts)
			})

		vDiv := mygoui.Box(c).Width(1).FillHeight().Shrink(0)
		vDiv.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
			p.Fill(r, pal.Border, 0)
			if vActive {
				topSegH := min(upperH, r.H)
				if topSegH > 0 {
					p.Fill(mygoui.Rect{X: r.X, Y: r.Y, W: r.W, H: topSegH}, pal.Accent, 0)
				}
				if lowerH > 0 && lowerTop < r.H {
					botSegH := min(lowerH, r.H-lowerTop)
					if botSegH > 0 {
						p.Fill(mygoui.Rect{X: r.X, Y: r.Y + lowerTop, W: r.W, H: botSegH}, pal.Accent, 0)
					}
				}
			}
		})

		rightCol := mygoui.Column(c).
			Key("workspace-right").
			Grow(1).
			Shrink(1).
			FillHeight().
			Clip()

		rightCol.Children(func() {
			hActive := false

			availRightW := winW - effectiveSidebarW - 1
			inspectorFits := winW <= 0 || availRightW >= theme.Spacing.PreviewMinWidth+theme.Spacing.InspectorMinWidth+1
			effectiveInspectorW := theme.Spacing.InspectorDefaultWidth
			if winW > 0 && inspectorFits {
				maxInspectorW := availRightW - theme.Spacing.PreviewMinWidth - 1
				effectiveInspectorW = clampFloat32(
					theme.Spacing.InspectorDefaultWidth,
					theme.Spacing.InspectorMinWidth,
					max(theme.Spacing.InspectorMinWidth, maxInspectorW),
				)
			}
			inspectorVisible := s.InspectorOpen() && inspectorFits

			mygoui.Row(c).
				Key("workspace-upper-right").
				FillWidth().
				Grow(1).
				Shrink(1).
				Clip().
				AlignItems(mygoui.Stretch).
				Children(func() {
					mygoui.Box(c).
						Key("workspace-preview-pane").
						Grow(1).
						Shrink(1).
						MinWidth(0).
						FillHeight().
						Clip().
						Children(func() {
							RenderPreview(c, s.preview, pal, lang, childShortcuts, !inspectorVisible)
						})

					renderInspectorPane(c, s, pal, lang, inspectorVisible, effectiveInspectorW)
				})

			hDiv := mygoui.Box(c).FillWidth().Height(1).Shrink(0)
			hDiv.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
				line := pal.Border
				if hActive {
					line = pal.Accent
				}
				p.Fill(r, line, 0)
			})

			mygoui.Box(c).
				Key("workspace-timeline-pane").
				FillWidth().
				Height(effectiveTimelineH).
				Shrink(0).
				Clip().
				Children(func() {
					RenderTimeline(c, s.timeline, pal, lang, childShortcuts)
				})

			hHandle := mygoui.Box(c).
				Key("workspace-timeline-splitter").
				Absolute().
				Left(0).
				Right(0).
				Bottom(effectiveTimelineH - (grip-1)/2).
				Height(grip).
				Cursor(mygoui.CursorResizeNS)
			hOvershoot := mygoui.Local(hHandle, "overshoot", func() float32 { return 0 })
			_, dy, hHeld := hHandle.Dragged()
			switch {
			case hHandle.DoubleClicked():
				*hOvershoot = 0
				s.mu.Lock()
				changed := s.timelineHeight != theme.Spacing.TimelineDefaultHeight
				s.timelineHeight = theme.Spacing.TimelineDefaultHeight
				s.mu.Unlock()
				if changed {
					c.Services().Invalidate()
				}
			case hHeld:
				if dy != 0 {
					want := effectiveTimelineH - dy + *hOvershoot
					clamped := clampTimelineHeight(want, bodyH)
					*hOvershoot = want - clamped
					s.mu.Lock()
					changed := clamped != s.timelineHeight
					s.timelineHeight = clamped
					s.mu.Unlock()
					if changed {
						c.Services().Invalidate()
					}
				}
			default:
				*hOvershoot = 0
			}
			hActive = hHeld || hHandle.Hovered()
		})

		vTopHandle := mygoui.Box(c).
			Key("workspace-sidebar-splitter-top").
			Absolute().
			Left(effectiveSidebarW - (grip-1)/2).
			Top(0).
			Width(grip).
			Height(upperH).
			Cursor(mygoui.CursorResizeEW)
		vTopActive := handleSidebarSplitter(c, s, vTopHandle, effectiveSidebarW, winW)

		vBottomActive := false
		if lowerH > 0 {
			vBottomHandle := mygoui.Box(c).
				Key("workspace-sidebar-splitter-bottom").
				Absolute().
				Left(effectiveSidebarW - (grip-1)/2).
				Top(lowerTop).
				Width(grip).
				Height(lowerH).
				Cursor(mygoui.CursorResizeEW)
			vBottomActive = handleSidebarSplitter(c, s, vBottomHandle, effectiveSidebarW, winW)
		}
		vActive = vTopActive || vBottomActive
	})
}

func renderTitleBar(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
	systemDark bool,
) {
	tb := c.TitleBar()
	height := theme.Spacing.TitleBarHeight
	if tb.Height > height {
		height = tb.Height
	}
	leftInset := tb.Left + theme.Spacing.MD
	rightInset := tb.Right + theme.Spacing.SM

	mygoui.Row(c).
		FillWidth().
		Height(height).
		Shrink(0).
		Background(pal.TitleBarBg).
		BorderWidth(0, 0, 1, 0).
		BorderColor(pal.TitleBarBorder).
		Padding(0, rightInset, 0, leftInset).
		Gap(theme.Spacing.SM).
		AlignItems(mygoui.Center).
		Children(func() {
			// Left zone: brand icon, app name, project name placeholder, compact open/save actions
			mygoui.Row(c).Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Row(c).Height(24).Gap(6).AlignItems(mygoui.Center).Children(func() {
					mygoui.Icon(c, assets.MarkSVG()).
						Size(15, 15).
						TextColor(pal.Text)
					mygoui.Text(c, i18n.T(lang, i18n.KeyAppName)).
						SingleLine().
						FontSize(theme.Typography.SizeSM).
						FontWeight(theme.Typography.WeightSemibold).
						TextColor(pal.Text)
				})
				s.mu.Lock()
				projPath := s.projectPath
				projDirty := s.projectDirty
				s.mu.Unlock()
				projName := project.DisplayName(projPath)
				if projName == "" {
					projName = i18n.T(lang, i18n.KeyUntitledProject)
				}
				mygoui.Row(c).Height(24).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
					mygoui.Text(c, projName).
						SingleLine().
						TruncateMiddle().
						FontSize(theme.Typography.SizeSM).
						TextColor(pal.TextMuted)
					statusColor := pal.Success
					statusText := i18n.T(lang, i18n.KeyProjectStatusSaved)
					if projDirty {
						statusColor = pal.Warning
						statusText = i18n.T(lang, i18n.KeyProjectStatusUnsaved)
					}
					statusDot := mygoui.Box(c).
						Key("tb-project-status-dot").
						Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).
						Radius(theme.Radius.Pill).
						Background(statusColor).
						Label(statusText)
					components.Tooltip(c, pal, statusDot, statusText, "")
				})
				exportRunning := s.export != nil && s.export.Running()
				if components.Button(c, pal, i18n.T(lang, i18n.KeyActionOpen), components.ButtonOptions{
					Key:      "tb-open",
					Variant:  components.ButtonTitleBar,
					Size:     components.ButtonSizeXS,
					Disabled: exportRunning,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipActionOpen),
					Shortcut: "Ctrl+O",
				}).Clicked() {
					s.TriggerOpenProject()
				}
				renderRecentProjectsControl(c, s, pal, lang, exportRunning)
				if components.Button(c, pal, i18n.T(lang, i18n.KeyActionSave), components.ButtonOptions{
					Key:      "tb-save",
					Variant:  components.ButtonTitleBar,
					Size:     components.ButtonSizeXS,
					Disabled: exportRunning,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipActionSave),
					Shortcut: "Ctrl+S",
				}).Clicked() {
					s.TriggerSaveProject()
				}
			})

			// Center zone: draggable title bar handle + portable badge
			mygoui.Row(c).
				Grow(1).
				FillHeight().
				Center().
				Gap(theme.Spacing.SM).
				DragWindow().
				Children(func() {
					if s.cfg.Portable {
						mygoui.Row(c).
							Padding(theme.Spacing.XS/2, theme.Spacing.SM).
							Background(pal.BadgeBg).
							Radius(theme.Radius.Pill).
							Children(func() {
								mygoui.Text(c, i18n.T(lang, i18n.KeyBadgePortable)).
									FontSize(theme.Typography.SizeXS).
									FontWeight(theme.Typography.WeightMedium).
									TextColor(pal.BadgeText)
							})
					}
				})

			// Right zone: inspector toggle, dark/light toggle, settings trigger, and embedded window controls
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyInspectorToggle), components.ButtonOptions{
					Key:      "tb-inspector",
					Variant:  components.ButtonTitleBar,
					Size:     components.ButtonSizeXS,
					Active:   s.InspectorOpen(),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipToggleInspector),
					Shortcut: "Ctrl+I",
				}).Clicked() {
					s.ToggleInspector()
				}
				toggleKey := i18n.KeyToggleThemeDark
				toggleTooltipKey := i18n.KeyTooltipToggleThemeDark
				if pal.Dark {
					toggleKey = i18n.KeyToggleThemeLight
					toggleTooltipKey = i18n.KeyTooltipToggleThemeLight
				}
				if components.Button(c, pal, i18n.T(lang, toggleKey), components.ButtonOptions{
					Key:     "tb-theme",
					Variant: components.ButtonTitleBar,
					Size:    components.ButtonSizeXS,
					Tooltip: i18n.T(lang, toggleTooltipKey),
				}).Clicked() {
					cur := s.Settings()
					nextMode := theme.ToggleDarkLight(cur.Theme, systemDark)
					s.updateSettings(func(st *settings.Settings) {
						st.Theme = nextMode
					})
				}
				mygoui.Box(c).Key("titlebar-settings-wrap").Shrink(0).Children(func() {
					if components.Button(c, pal, i18n.T(lang, i18n.KeyOpenSettings), components.ButtonOptions{
						Key:      "tb-settings",
						Variant:  components.ButtonTitleBar,
						Size:     components.ButtonSizeXS,
						Tooltip:  i18n.T(lang, i18n.KeyTooltipOpenSettings),
						Shortcut: "Ctrl+,",
					}).Clicked() {
						s.ToggleSettings()
					}
					if s.cfg.Updater != nil && s.cfg.Updater.HasAvailableUpdate() {
						mygoui.Box(c).
							Absolute().
							Top(2).
							Right(2).
							Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).
							Radius(theme.Radius.Pill).
							Background(pal.Success).
							IgnoreInput(true)
					}
				})

				s.mu.Lock()
				onMin := s.onMinimize
				onMax := s.onToggleMax
				isMaxFn := s.isMaximized
				onClose := s.onClose
				s.mu.Unlock()

				if onMin != nil || onMax != nil || onClose != nil {
					mygoui.Box(c).
						Size(1, 14).
						Margin(0, theme.Spacing.XS).
						Background(pal.Border)
					maximized := isMaxFn != nil && isMaxFn()
					components.WindowControls(c, pal, components.WindowControlsConfig{
						MinimizeLabel: i18n.T(lang, i18n.KeyWindowMinimize),
						MaximizeLabel: i18n.T(lang, i18n.KeyWindowMaximize),
						RestoreLabel:  i18n.T(lang, i18n.KeyWindowRestore),
						CloseLabel:    i18n.T(lang, i18n.KeyWindowClose),
						IsMaximized:   maximized,
						OnMinimize:    onMin,
						OnMaximize:    onMax,
						OnClose:       onClose,
					})
				}
			})
		})
}

func sameProjectPath(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	return media.NormalizePathKey(a) == media.NormalizePathKey(b)
}

func renderRecentProjectsControl(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
	disabled bool,
) {
	label := i18n.T(lang, i18n.KeyActionRecent)
	wrap := mygoui.Box(c).Key("tb-recent-wrap").Shrink(0)
	openPtr := mygoui.Local(wrap, "recent-open", func() bool { return false })
	if disabled && *openPtr {
		*openPtr = false
	}

	var trigger mygoui.Element
	wrap.Children(func() {
		btn := mygoui.ButtonBase(c).
			Height(24).
			Padding(0, 8).
			Radius(theme.Radius.MD).
			Center().
			Disabled(disabled)
		if !disabled {
			btn = btn.Cursor(mygoui.CursorPointer)
		}

		hovered := !disabled && btn.Hovered()
		pressed := !disabled && btn.Pressed()
		anim := components.HoverColorAnimation(pressed)

		targetBG := mygoui.Transparent
		if pressed {
			targetBG = pal.ControlPressed.Alpha(0.88)
		} else if hovered || *openPtr {
			targetBG = pal.ControlHover.Alpha(0.76)
		}
		targetFG := pal.TitleBarButtonText
		if disabled {
			targetFG = pal.TextMuted
		} else if hovered || pressed || *openPtr {
			targetFG = pal.Text
		}

		animBG := btn.AnimateColor("tb-recent-bg", targetBG, anim)
		if animBG.A > 0 {
			btn = btn.Background(animBG)
		}
		fg := btn.AnimateColor("tb-recent-fg", targetFG, anim)

		btn.Children(func() {
			mygoui.Text(c, label).
				SingleLine().
				FontSize(theme.Typography.SizeSM).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(fg)
		})
		trigger = btn
	})

	if disabled {
		components.Tooltip(c, pal, wrap, i18n.T(lang, i18n.KeyTooltipActionRecent), "")
	} else {
		components.Tooltip(c, pal, trigger, i18n.T(lang, i18n.KeyTooltipActionRecent), "")
	}

	services := c.Services()
	if !disabled && trigger.Clicked() {
		*openPtr = !*openPtr
		services.Invalidate()
	}

	target := float32(0)
	if *openPtr {
		target = 1
	}
	progress := wrap.Animate("recent-popover-presence", target, theme.Motion.Fast)
	if !*openPtr && progress <= 0.001 {
		return
	}

	recents := s.RecentProjects()
	activePath := s.ProjectPath()

	shadowAlpha := float32(0.14)
	if pal.Dark {
		shadowAlpha = 0.28
	}
	visible := true
	mygoui.PopoverBase(c, trigger, &visible, func(panel mygoui.Element) {
		scale := 0.96 + 0.04*progress
		offsetY := -(1 - progress) * 4

		panel.
			Margin(theme.Spacing.XS, 0, 0, 0).
			Width(theme.Spacing.RecentPopoverWidth).
			Padding(theme.Spacing.XS).
			Background(pal.SurfaceElevated).
			Border(1, pal.Border).
			Radius(theme.Radius.MD).
			Shadow(0, 8, 20, 0, mygoui.RGBA(0, 0, 0, shadowAlpha*progress)).
			Opacity(progress).
			Scale(scale, scale).
			Translate(0, offsetY)

		if !*openPtr {
			panel.IgnoreInput(true)
		}

		if len(recents) == 0 {
			mygoui.Box(c).
				FillWidth().
				Padding(theme.Spacing.MD, theme.Spacing.SM).
				Center().
				Children(func() {
					mygoui.Text(c, i18n.T(lang, i18n.KeyRecentProjectsEmpty)).
						SingleLine().
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.TextMuted)
				})
			return
		}

		mygoui.Scroll(c).
			FillWidth().
			MaxHeight(theme.Spacing.RecentPopoverMaxHeight).
			Gap(1).
			Children(func() {
				for i, itemPath := range recents {
					p := itemPath
					isActive := sameProjectPath(p, activePath)
					name := project.DisplayName(p)
					dir := filepath.Dir(p)

					row := mygoui.Row(c).
						Key(fmt.Sprintf("recent-row-%d", i)).
						FillWidth().
						Padding(theme.Spacing.XS, theme.Spacing.SM).
						Gap(theme.Spacing.XS).
						AlignItems(mygoui.Center).
						Radius(theme.Radius.SM)

					rowHover := *openPtr && row.Hovered()
					rowAnim := components.HoverColorAnimation(false)
					targetBG := mygoui.Transparent
					switch {
					case rowHover:
						targetBG = pal.ControlHover
					case isActive:
						targetBG = pal.Selection.Alpha(0.55)
					}
					animBG := row.AnimateColor("recent-row-bg", targetBG, rowAnim)
					if animBG.A > 0 {
						row = row.Background(animBG)
					}

					row.Children(func() {
						openItem := mygoui.ButtonBase(c).
							Key(fmt.Sprintf("recent-item-%d", i)).
							Grow(1).
							Shrink(1).
							MinWidth(0).
							Cursor(mygoui.CursorPointer)

						if openItem.Clicked() && *openPtr {
							*openPtr = false
							services.Invalidate()
							_ = s.OpenProjectFile(p)
						}

						openItem.Children(func() {
							mygoui.Column(c).FillWidth().Gap(1).Children(func() {
								mygoui.Text(c, name).
									SingleLine().
									TruncateMiddle().
									FontSize(theme.Typography.SizeBase).
									FontWeight(theme.Typography.WeightMedium).
									TextColor(pal.Text).
									FillWidth().
									MinWidth(0)
								mygoui.Text(c, dir).
									SingleLine().
									TruncateMiddle().
									FontSize(theme.Typography.SizeXS).
									TextColor(pal.TextMuted).
									FillWidth().
									MinWidth(0)
							})
						})

						rmBtn := mygoui.ButtonBase(c).
							Key(fmt.Sprintf("recent-remove-%d", i)).
							Size(18, 18).
							Radius(theme.Radius.SM).
							Shrink(0).
							Center().
							Label(i18n.T(lang, i18n.KeyRecentProjectsRemove)).
							Cursor(mygoui.CursorPointer)

						rmHover := *openPtr && rmBtn.Hovered()
						rmPress := *openPtr && rmBtn.Pressed()
						rmAnim := components.HoverColorAnimation(rmPress)
						rmTargetBG := mygoui.Transparent
						rmTargetFG := pal.TextMuted
						switch {
						case rmPress:
							rmTargetBG = pal.BorderHover.Alpha(0.45)
							rmTargetFG = pal.Text
						case rmHover:
							rmTargetBG = pal.ControlPressed
							rmTargetFG = pal.Text
						}
						rmAnimBG := rmBtn.AnimateColor("recent-rm-bg", rmTargetBG, rmAnim)
						if rmAnimBG.A > 0 {
							rmBtn = rmBtn.Background(rmAnimBG)
						}
						rmFG := rmBtn.AnimateColor("recent-rm-fg", rmTargetFG, rmAnim)

						if rmBtn.Clicked() && *openPtr {
							s.RemoveRecentProject(p)
						}
						rmBtn.Draw(func(painter *mygoui.Painter, r mygoui.Rect) {
							cx := r.X + r.W*0.5
							cy := r.Y + r.H*0.5
							const half = float32(3)
							painter.StrokePolyline([][2]float32{
								{cx - half, cy - half},
								{cx + half, cy + half},
							}, 1.2, rmFG)
							painter.StrokePolyline([][2]float32{
								{cx + half, cy - half},
								{cx - half, cy + half},
							}, 1.2, rmFG)
						})
					})
				}
			})

		mygoui.Box(c).
			FillWidth().
			Height(1).
			Margin(theme.Spacing.XS, 0, theme.Spacing.XS, 0).
			Background(pal.Border)

		mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Children(func() {
			mygoui.Box(c).Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyRecentProjectsClear), components.ButtonOptions{
				Key:     "recent-clear",
				Variant: components.ButtonGhost,
				Size:    components.ButtonSizeXS,
			}).Clicked() && *openPtr {
				*openPtr = false
				s.ClearRecentProjects()
			}
		})
	})

	if !visible && *openPtr {
		*openPtr = false
		services.Invalidate()
	}
}

func renderSettingsModal(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
) {
	s.mu.Lock()
	open := s.settingsOpen
	cur := s.current
	bins := s.bins
	encoder := s.encoder
	cacheSize := s.cacheSizeBytes
	cacheNotice := s.cacheNotice
	saveErr := s.saveErr
	s.mu.Unlock()

	services := c.Services()
	_, winH := c.Size()
	maxBodyH := max(winH-theme.Spacing.SettingsModalChromeReserve, theme.Spacing.SettingsModalMinBodyHeight)

	components.Modal(c, pal, &open, components.ModalOptions{
		Title:           i18n.T(lang, i18n.KeySettingsTitle),
		CloseLabel:      i18n.T(lang, i18n.KeySettingsClose),
		MaxWidth:        theme.Spacing.ModalMaxWidth,
		ScrollMaxHeight: maxBodyH,
	}, func() {
		// Group 1: Appearance
		renderSettingsSection(c, pal, i18n.T(lang, i18n.KeySettingsAppearance), func() {
			themeMode := cur.Theme
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsTheme), func() {
				if components.RadioGroup(c, pal, i18n.T(lang, i18n.KeySettingsTheme), &themeMode, []components.RadioOption[theme.Mode]{
					{Value: theme.ModeSystem, Label: i18n.T(lang, i18n.KeyThemeSystem)},
					{Value: theme.ModeDark, Label: i18n.T(lang, i18n.KeyThemeDark)},
					{Value: theme.ModeLight, Label: i18n.T(lang, i18n.KeyThemeLight)},
				}) {
					s.updateSettings(func(st *settings.Settings) { st.Theme = themeMode })
				}
			})

			langPref := cur.Language
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsLanguage), func() {
				if components.RadioGroup(c, pal, i18n.T(lang, i18n.KeySettingsLanguage), &langPref, []components.RadioOption[i18n.Language]{
					{Value: i18n.LangAuto, Label: i18n.T(lang, i18n.KeyLangAuto)},
					{Value: i18n.LangZhCN, Label: i18n.T(lang, i18n.KeyLangZhCN)},
					{Value: i18n.LangEnUS, Label: i18n.T(lang, i18n.KeyLangEnUS)},
				}) {
					s.updateSettings(func(st *settings.Settings) { st.Language = langPref })
				}
			})
		})

		// Group 2: Behavior (ordered from compact toggle to longer policy choices)
		renderSettingsSection(c, pal, i18n.T(lang, i18n.KeySettingsBehavior), func() {
			closeToTray := cur.CloseToTray
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsCloseToTray), func() {
				if components.Switch(c, pal, &closeToTray, i18n.T(lang, i18n.KeySettingsCloseToTray)).Changed() {
					s.updateSettings(func(st *settings.Settings) {
						st.CloseToTray = closeToTray
					})
				}
			})

			afterExport := cur.AfterExport
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsAfterExport), func() {
				if components.RadioGroup(c, pal, i18n.T(lang, i18n.KeySettingsAfterExport), &afterExport, []components.RadioOption[settings.AfterExportAction]{
					{Value: settings.AfterExportNone, Label: i18n.T(lang, i18n.KeyAfterExportNone)},
					{Value: settings.AfterExportReveal, Label: i18n.T(lang, i18n.KeyAfterExportReveal)},
					{Value: settings.AfterExportPlay, Label: i18n.T(lang, i18n.KeyAfterExportPlay)},
				}) {
					s.updateSettings(func(st *settings.Settings) { st.AfterExport = afterExport })
				}
			})

			exportDir := cur.DefaultExportDir
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsExportDir), func() {
				if components.RadioGroup(c, pal, i18n.T(lang, i18n.KeySettingsExportDir), &exportDir, []components.RadioOption[settings.ExportDirPolicy]{
					{Value: settings.ExportDirSource, Label: i18n.T(lang, i18n.KeyExportDirSource)},
					{Value: settings.ExportDirLast, Label: i18n.T(lang, i18n.KeyExportDirLast)},
				}) {
					s.updateSettings(func(st *settings.Settings) { st.DefaultExportDir = exportDir })
				}
			})
		})

		// Group 3: Storage & Engine (ordered from short status/toggles to long paths)
		renderSettingsSection(c, pal, i18n.T(lang, i18n.KeySettingsStorageEngine), func() {
			modeKey := i18n.KeyRunModeStandard
			if s.cfg.Portable {
				modeKey = i18n.KeyRunModePortable
			}
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsRunMode), func() {
				mygoui.Text(c, i18n.T(lang, modeKey)).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted)
			})

			encLabel := encoder
			if encLabel == "" {
				encLabel = i18n.T(lang, i18n.KeySettingsEncoderNone)
			}
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsEncoder), func() {
				mygoui.Text(c, encLabel).
					Font(theme.Typography.MonoFamily).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted)
			})

			clearOnExit := cur.ClearCacheOnExit
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsClearCacheOnExit), func() {
				if components.Switch(c, pal, &clearOnExit, i18n.T(lang, i18n.KeySettingsClearCacheOnExit)).Changed() {
					s.updateSettings(func(st *settings.Settings) {
						st.ClearCacheOnExit = clearOnExit
					})
				}
			})

			statusKey := i18n.KeySettingsFFmpegMissing
			statusColor := pal.Danger
			if bins.Ready() {
				statusKey = i18n.KeySettingsFFmpegReady
				statusColor = pal.Success
			}
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsFFmpegStatus), func() {
				mygoui.Text(c, i18n.T(lang, statusKey)).
					FontSize(theme.Typography.SizeSM).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(statusColor)
				if components.Button(c, pal, i18n.T(lang, i18n.KeySettingsRedetectFFmpeg), components.ButtonOptions{
					Variant: components.ButtonDefault,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					s.redetectEngine(services)
				}
			})

			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsCacheSize), func() {
				mygoui.Text(c, formatByteSize(cacheSize)).
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted)
				if components.Button(c, pal, i18n.T(lang, i18n.KeySettingsClearCache), components.ButtonOptions{
					Variant: components.ButtonDefault,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					s.clearCache(services)
				}
			})
			if !cacheNotice.empty() {
				mygoui.Text(c, cacheNotice.render(lang)).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)
			}

			renderSettingPathRow(
				c, pal, "settings-open-data-dir",
				i18n.T(lang, i18n.KeySettingsDataDir),
				s.cfg.DataRoot,
				i18n.T(lang, i18n.KeySettingsOpenDataDir),
				func() {
					if s.cfg.OpenDir != nil {
						if err := s.cfg.OpenDir(s.cfg.DataRoot); err != nil {
							applog.Error("open data directory failed", "dir", s.cfg.DataRoot, "err", err)
						}
					}
				},
			)

			if strings.TrimSpace(s.cfg.LogsDir) != "" {
				renderSettingPathRow(
					c, pal, "settings-open-logs-dir",
					i18n.T(lang, i18n.KeySettingsLogsDir),
					s.cfg.LogsDir,
					i18n.T(lang, i18n.KeySettingsOpenLogsDir),
					func() {
						if s.cfg.OpenDir != nil {
							if err := s.cfg.OpenDir(s.cfg.LogsDir); err != nil {
								applog.Error("open logs directory failed", "dir", s.cfg.LogsDir, "err", err)
							}
						}
					},
				)
			}

			if bins.FFmpeg != "" {
				renderSettingPathRow(
					c, pal, "settings-open-ffmpeg-dir",
					i18n.T(lang, i18n.KeySettingsFFmpegPath),
					bins.FFmpeg,
					i18n.T(lang, i18n.KeySettingsOpenFFmpegDir),
					func() {
						if s.cfg.OpenDir != nil {
							ffmpegDir := filepath.Dir(bins.FFmpeg)
							if err := s.cfg.OpenDir(ffmpegDir); err != nil {
								applog.Error("open ffmpeg directory failed", "dir", ffmpegDir, "err", err)
							}
						}
					},
				)
			}
		})

		// Group 4: About & Updates (short switch first, version second, bottom check/update row)
		renderSettingsSection(c, pal, i18n.T(lang, i18n.KeySettingsAboutUpdates), func() {
			autoCheck := cur.AutoCheckUpdates
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsAutoCheckUpdates), func() {
				if components.Switch(c, pal, &autoCheck, i18n.T(lang, i18n.KeySettingsAutoCheckUpdates)).Changed() {
					s.updateSettings(func(st *settings.Settings) {
						st.AutoCheckUpdates = autoCheck
					})
				}
			})

			verLabel := strings.TrimPrefix(strings.TrimSpace(s.cfg.AppVersion), "v")
			if verLabel == "" {
				verLabel = "0.1.0"
			}
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsVersion), func() {
				mygoui.Text(c, fmt.Sprintf("%s v%s", i18n.T(lang, i18n.KeyAppName), verLabel)).
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted)
				if strings.TrimSpace(s.cfg.RepoURL) != "" {
					if components.Button(c, pal, i18n.T(lang, i18n.KeySettingsOpenGitHub), components.ButtonOptions{
						Variant: components.ButtonDefault,
						Size:    components.ButtonSizeSM,
					}).Clicked() {
						s.openExternalURL(s.cfg.RepoURL)
					}
				}
			})

			renderAboutUpdateControls(c, s, pal, lang)
		})

		if saveErr != "" {
			mygoui.Text(c, saveErr).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Danger)
		}
	})

	s.mu.Lock()
	s.settingsOpen = open
	s.mu.Unlock()
}

func renderSettingsSection(c *mygoui.Context, pal theme.Palette, title string, content func()) {
	mygoui.Column(c).
		FillWidth().
		Gap(theme.Spacing.SM).
		Padding(theme.Spacing.SM, 0, 0, 0).
		BorderWidth(1, 0, 0, 0).
		BorderColor(pal.Border).
		Children(func() {
			mygoui.Text(c, title).
				FontSize(theme.Typography.SizeSM).
				FontWeight(theme.Typography.WeightSemibold).
				TextColor(pal.TextMuted)
			content()
		})
}

func renderSettingRow(c *mygoui.Context, pal theme.Palette, label string, controls func()) {
	mygoui.Row(c).
		FillWidth().
		Gap(theme.Spacing.SM).
		AlignItems(mygoui.Center).
		Children(func() {
			mygoui.Text(c, label).
				SingleLine().
				FontSize(theme.Typography.SizeBase).
				TextColor(pal.Text).
				Grow(1).
				Shrink(0)
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(controls)
		})
}

func renderSettingPathRow(
	c *mygoui.Context,
	pal theme.Palette,
	btnKey string,
	label string,
	pathValue string,
	openLabel string,
	onOpen func(),
) {
	mygoui.Row(c).
		FillWidth().
		Gap(theme.Spacing.SM).
		AlignItems(mygoui.Center).
		Children(func() {
			mygoui.Text(c, label).
				SingleLine().
				FontSize(theme.Typography.SizeBase).
				TextColor(pal.Text).
				Shrink(0)
			mygoui.Text(c, pathValue).
				SingleLine().
				TruncateMiddle().
				Font(theme.Typography.MonoFamily).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted).
				Grow(1).
				Shrink(1).
				MinWidth(0).
				TextAlign(mygoui.End)
			mygoui.Box(c).Key(btnKey).Shrink(0).Children(func() {
				if components.Button(c, pal, openLabel, components.ButtonOptions{
					Variant: components.ButtonDefault,
					Size:    components.ButtonSizeSM,
				}).Clicked() && onOpen != nil {
					onOpen()
				}
			})
		})
}

func formatByteSize(bytes int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case bytes >= gb:
		return fmt.Sprintf("%.2f GB", float64(bytes)/float64(gb))
	case bytes >= mb:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(mb))
	case bytes >= kb:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(kb))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func renderExportCloseConfirmModal(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
) {
	s.mu.Lock()
	open := s.exportCloseConfirmOpen
	s.mu.Unlock()

	modalOpen := open
	components.Modal(c, pal, &modalOpen, components.ModalOptions{
		Title:      i18n.T(lang, i18n.KeyExportConfirmCloseTitle),
		CloseLabel: i18n.T(lang, i18n.KeyExportClose),
		MaxWidth:   theme.Spacing.CardMaxWidth,
	}, func() {
		mygoui.Text(c, i18n.T(lang, i18n.KeyExportConfirmCloseBody)).
			FontSize(theme.Typography.SizeBase).
			TextColor(pal.TextMuted)

		mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
			mygoui.Box(c).Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyExportConfirmCloseContinue), components.ButtonOptions{
				Variant: components.ButtonDefault,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.mu.Lock()
				s.exportCloseConfirmOpen = false
				s.mu.Unlock()
				s.Invalidate()
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyExportConfirmCloseExit), components.ButtonOptions{
				Variant: components.ButtonPrimary,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.mu.Lock()
				alreadyPending := s.exportClosePending
				s.exportClosePending = true
				s.exportCloseConfirmOpen = false
				forceClose := s.onForceClose
				s.mu.Unlock()
				if !alreadyPending {
					go func() {
						if s.export != nil {
							s.export.Close()
						}
						if forceClose != nil {
							forceClose()
						}
					}()
				}
			}
		})
	})

	if !modalOpen && open {
		s.mu.Lock()
		s.exportCloseConfirmOpen = false
		s.mu.Unlock()
	}
}

func renderUnsavedCloseConfirmModal(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
) {
	s.mu.Lock()
	open := s.unsavedCloseConfirmOpen
	closeToTray := s.current.CloseToTray
	hasTray := s.onHideToTray != nil
	s.mu.Unlock()

	modalOpen := open
	components.Modal(c, pal, &modalOpen, components.ModalOptions{
		Title:      i18n.T(lang, i18n.KeyCloseConfirmTitle),
		CloseLabel: i18n.T(lang, i18n.KeySettingsClose),
		MaxWidth:   theme.Spacing.CardMaxWidth,
	}, func() {
		mygoui.Text(c, i18n.T(lang, i18n.KeyCloseConfirmBody)).
			FontSize(theme.Typography.SizeBase).
			TextColor(pal.TextMuted)

		if components.Checkbox(c, pal, &closeToTray, i18n.T(lang, i18n.KeyCloseConfirmTrayCheckbox)).Changed() {
			s.updateSettings(func(st *settings.Settings) {
				st.CloseToTray = closeToTray
			})
		}

		mygoui.Row(c).FillWidth().AlignItems(mygoui.Center).Gap(theme.Spacing.SM).Children(func() {
			mygoui.Box(c).Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyCloseConfirmCancel), components.ButtonOptions{
				Variant: components.ButtonGhost,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.mu.Lock()
				s.unsavedCloseConfirmOpen = false
				s.mu.Unlock()
				s.Invalidate()
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyCloseConfirmDiscard), components.ButtonOptions{
				Variant: components.ButtonDefault,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.mu.Lock()
				s.unsavedCloseConfirmOpen = false
				forceClose := s.onForceClose
				s.mu.Unlock()
				if forceClose != nil {
					forceClose()
				}
			}
			if closeToTray && hasTray {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyCloseConfirmHideTray), components.ButtonOptions{
					Variant: components.ButtonPrimary,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					s.mu.Lock()
					s.unsavedCloseConfirmOpen = false
					hideToTray := s.onHideToTray
					s.mu.Unlock()
					if s.preview != nil {
						s.preview.Pause()
					}
					if hideToTray != nil {
						hideToTray()
					}
				}
			} else {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyCloseConfirmSaveExit), components.ButtonOptions{
					Variant: components.ButtonPrimary,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					s.mu.Lock()
					s.unsavedCloseConfirmOpen = false
					projPath := s.projectPath
					pickSave := s.pickSaveProject
					forceClose := s.onForceClose
					s.mu.Unlock()
					if projPath != "" {
						go func() {
							if err := s.SaveProjectToPath(projPath); err == nil && forceClose != nil {
								forceClose()
							}
						}()
					} else if pickSave != nil {
						defaultPath := s.defaultSaveProjectPath("")
						go func() {
							chosen, err := pickSave(defaultPath)
							if err != nil || strings.TrimSpace(chosen) == "" {
								return
							}
							if err := s.SaveProjectToPath(chosen); err == nil && forceClose != nil {
								forceClose()
							}
						}()
					}
				}
			}
		})
	})

	if !modalOpen && open {
		s.mu.Lock()
		s.unsavedCloseConfirmOpen = false
		s.mu.Unlock()
	}
}

type lastProjectBanner struct {
	recovered        bool
	recoveredMissing int
	notice           localizedMsg
	noticeDanger     bool
	actionPath       string
}

func renderProjectBanner(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
) {
	s.mu.Lock()
	recovered := s.recoveredBannerOpen
	recoveredMissing := s.recoveredMissing
	notice := s.projectNotice
	noticeDanger := s.projectNoticeDanger
	actionPath := s.projectNoticeActionPath
	s.mu.Unlock()

	visible := recovered || !notice.empty()
	wrap := mygoui.Box(c).
		Key("project-banner-wrap").
		FillWidth().
		Shrink(0).
		Clip()

	last := mygoui.Local(wrap, "last-project-banner", func() lastProjectBanner { return lastProjectBanner{} })
	if visible {
		last.recovered = recovered
		last.recoveredMissing = recoveredMissing
		last.notice = notice
		last.noticeDanger = noticeDanger
		last.actionPath = actionPath
	}

	target := float32(0)
	dur := theme.Motion.Fast
	if visible {
		target = 1
		dur = theme.Motion.Standard
	}
	progress := wrap.Animate("project-banner-presence", target, dur)
	if !visible && progress <= 0.001 {
		wrap.Height(0)
		return
	}
	if !last.recovered && last.notice.empty() {
		wrap.Height(0)
		return
	}

	bannerH := theme.Spacing.ProjectBannerHeight
	rowKey := "project-notice-banner"
	if last.recovered {
		rowKey = "project-recovered-banner"
	}

	wrap.Height(bannerH * progress).Opacity(progress).Children(func() {
		row := mygoui.Row(c).
			Key(rowKey).
			FillWidth().
			Height(bannerH).
			Padding(0, theme.Spacing.MD).
			Gap(theme.Spacing.SM).
			AlignItems(mygoui.Center).
			Background(pal.SurfaceElevated).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.Border)
		if !visible {
			row = row.IgnoreInput(true)
		}
		row.Children(func() {
			if last.recovered {
				msg := i18n.T(lang, i18n.KeyProjectRecoveredBanner)
				dotColor := pal.Success
				if last.recoveredMissing > 0 {
					msg = i18n.Tf(lang, i18n.KeyProjectRecoveredMissing, last.recoveredMissing)
					dotColor = pal.Danger
				}
				mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(dotColor)
				mygoui.Text(c, msg).
					SingleLine().
					FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(pal.Text).
					Grow(1)
				if components.Button(c, pal, i18n.T(lang, i18n.KeyProjectResetWorkspace), components.ButtonOptions{
					Variant: components.ButtonDefault,
					Size:    components.ButtonSize2XS,
				}).Clicked() && visible {
					s.ResetWorkspace()
				}
				if components.Button(c, pal, i18n.T(lang, i18n.KeyProjectBannerDismiss), components.ButtonOptions{
					Variant: components.ButtonGhost,
					Size:    components.ButtonSize2XS,
				}).Clicked() && visible {
					s.DismissRecoveredBanner()
				}
				return
			}

			textColor := pal.TextMuted
			dotColor := pal.Success
			if last.noticeDanger {
				textColor = pal.Danger
				dotColor = pal.Danger
			}
			mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(dotColor)
			mygoui.Text(c, last.notice.render(lang)).
				SingleLine().
				FontSize(theme.Typography.SizeXS).
				TextColor(textColor).
				Grow(1)
			if !last.noticeDanger && last.actionPath != "" {
				targetPath := last.actionPath
				if s.cfg.RevealFile != nil {
					if components.Button(c, pal, i18n.T(lang, i18n.KeySnapshotReveal), components.ButtonOptions{
						Key:     "banner-snapshot-reveal",
						Variant: components.ButtonDefault,
						Size:    components.ButtonSize2XS,
					}).Clicked() && visible {
						_ = s.cfg.RevealFile(targetPath)
					}
				}
				if s.cfg.PlayFile != nil {
					if components.Button(c, pal, i18n.T(lang, i18n.KeySnapshotOpen), components.ButtonOptions{
						Key:     "banner-snapshot-open",
						Variant: components.ButtonDefault,
						Size:    components.ButtonSize2XS,
					}).Clicked() && visible {
						_ = s.cfg.PlayFile(targetPath)
					}
				}
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyProjectBannerDismiss), components.ButtonOptions{
				Variant: components.ButtonGhost,
				Size:    components.ButtonSize2XS,
			}).Clicked() && visible {
				s.DismissProjectNotice()
			}
		})
	})
}

func (s *ShellState) openExternalURL(rawURL string) {
	if strings.TrimSpace(rawURL) == "" || s.cfg.OpenURL == nil {
		return
	}
	if err := s.cfg.OpenURL(rawURL); err != nil {
		applog.Error("open external url failed", "url", rawURL, "err", err)
	}
}

func renderAboutUpdateControls(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
) {
	upd := s.cfg.Updater
	if upd == nil {
		return
	}
	snap := upd.Snapshot()
	releaseURL := updateReleasePageURL(snap.Release, s.cfg.RepoURL)
	manualURL := updateManualDownloadURL(snap.Release, s.cfg.RepoURL)

	switch snap.Status {
	case UpdateChecking:
		mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
			label := i18n.T(lang, i18n.KeyUpdateChecking)
			components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, label, true)
			mygoui.Text(c, label).
				FontSize(theme.Typography.SizeSM).
				TextColor(pal.TextMuted)
		})

	case UpdateDownloading, UpdateVerifying, UpdateApplying:
		mygoui.Column(c).FillWidth().Gap(theme.Spacing.XS).Children(func() {
			frac := -1.0
			var label string
			switch snap.Status {
			case UpdateVerifying:
				label = i18n.T(lang, i18n.KeyUpdateVerifying)
			case UpdateApplying:
				label = i18n.T(lang, i18n.KeyUpdateApplying)
			default:
				pct := snap.Progress.Percent()
				if pct >= 0 {
					frac = pct / 100
					label = i18n.Tf(lang, i18n.KeyUpdateDownloadingPct, pct, snap.Progress.BytesPerSec/(1024*1024))
				} else {
					label = i18n.Tf(lang, i18n.KeyUpdateDownloadingMB, float64(snap.Progress.Downloaded)/(1024*1024), snap.Progress.BytesPerSec/(1024*1024))
				}
			}
			components.ProgressBar(c, pal, "self-update-progress", frac, theme.Spacing.ProgressBarHeight)
			mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Text(c, label).
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted).
					Grow(1)
				if snap.Status == UpdateDownloading {
					if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateCancel), components.ButtonOptions{
						Variant: components.ButtonDefault,
						Size:    components.ButtonSizeSM,
					}).Clicked() {
						upd.CancelInstall()
					}
				}
			})
		})

	case UpdateAvailable:
		mygoui.Column(c).FillWidth().Gap(theme.Spacing.XS).Children(func() {
			mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(pal.Success)
				mygoui.Text(c, i18n.Tf(lang, i18n.KeyUpdateAvailable, snap.Release.Version)).
					FontSize(theme.Typography.SizeSM).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(pal.Success).
					Grow(1)
				if releaseURL != "" {
					if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateViewRelease), components.ButtonOptions{
						Variant: components.ButtonDefault,
						Size:    components.ButtonSizeSM,
					}).Clicked() {
						s.openExternalURL(releaseURL)
					}
				}
				if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateDownloadInstall), components.ButtonOptions{
					Variant: components.ButtonPrimary,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					upd.StartInstall()
				}
			})
			if strings.TrimSpace(snap.Release.Body) != "" {
				mygoui.Scroll(c).
					FillWidth().
					MaxHeight(theme.Spacing.UpdateNotesMaxHeight).
					Padding(theme.Spacing.XS).
					Background(pal.Background).
					Border(1, pal.Border).
					Radius(theme.Radius.SM).
					Children(func() {
						mygoui.Text(c, strings.TrimSpace(snap.Release.Body)).
							FontSize(theme.Typography.SizeXS).
							TextColor(pal.TextMuted)
					})
			}
		})

	case UpdateError:
		mygoui.Column(c).FillWidth().Gap(theme.Spacing.XS).Children(func() {
			mygoui.Text(c, snap.ErrMsg.render(lang)).
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Danger)
			mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Box(c).Grow(1)
				if manualURL != "" {
					if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateDownloadManual), components.ButtonOptions{
						Variant: components.ButtonDefault,
						Size:    components.ButtonSizeSM,
					}).Clicked() {
						s.openExternalURL(manualURL)
					}
				}
				if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateRetry), components.ButtonOptions{
					Variant: components.ButtonPrimary,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					if snap.Release.AssetURL != "" {
						upd.StartInstall()
					} else {
						upd.CheckAsync(true)
					}
				}
			})
		})

	default:
		mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
			if snap.Status == UpdateUpToDate {
				mygoui.Text(c, i18n.T(lang, i18n.KeyUpdateUpToDate)).
					FontSize(theme.Typography.SizeSM).
					TextColor(pal.TextMuted).
					Grow(1)
			} else {
				mygoui.Box(c).Grow(1)
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateCheck), components.ButtonOptions{
				Variant: components.ButtonDefault,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				upd.CheckAsync(true)
			}
		})
	}
}

func renderUpdateBanner(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
) {
	upd := s.cfg.Updater
	if upd == nil {
		return
	}
	snap := upd.Snapshot()
	visible := snap.BannerVisible && snap.Release.Version != "" && !s.RecoveredBannerOpen()

	wrap := mygoui.Box(c).
		Key("update-banner-wrap").
		FillWidth().
		Shrink(0).
		Clip()

	lastVer := mygoui.Local(wrap, "last-update-ver", func() string { return "" })
	if visible {
		*lastVer = snap.Release.Version
	}

	target := float32(0)
	dur := theme.Motion.Fast
	if visible {
		target = 1
		dur = theme.Motion.Standard
	}
	progress := wrap.Animate("update-banner-presence", target, dur)
	if !visible && progress <= 0.001 {
		wrap.Height(0)
		return
	}
	if *lastVer == "" {
		wrap.Height(0)
		return
	}

	bannerH := theme.Spacing.ProjectBannerHeight
	wrap.Height(bannerH * progress).Opacity(progress).Children(func() {
		row := mygoui.Row(c).
			Key("update-available-banner").
			FillWidth().
			Height(bannerH).
			Padding(0, theme.Spacing.MD).
			Gap(theme.Spacing.SM).
			AlignItems(mygoui.Center).
			Background(pal.SurfaceElevated).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.Border)
		if !visible {
			row = row.IgnoreInput(true)
		}
		row.Children(func() {
			mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(pal.Success)
			mygoui.Text(c, i18n.Tf(lang, i18n.KeyUpdateBannerAvailable, *lastVer)).
				SingleLine().
				FontSize(theme.Typography.SizeXS).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(pal.Text).
				Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateBannerAction), components.ButtonOptions{
				Variant: components.ButtonDefault,
				Size:    components.ButtonSize2XS,
			}).Clicked() && visible {
				s.OpenSettings()
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyUpdateBannerDismiss), components.ButtonOptions{
				Variant: components.ButtonGhost,
				Size:    components.ButtonSize2XS,
			}).Clicked() && visible {
				upd.DismissBanner()
			}
		})
	})
}

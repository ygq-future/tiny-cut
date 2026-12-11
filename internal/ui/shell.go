package ui

import (
	"context"
	"errors"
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
	"tiny-cut/internal/ui/theme"
)

// ShellRuntimeConfig configures runtime metadata, paths, persisted settings, and update/setup state.
type ShellRuntimeConfig struct {
	AppVersion       string
	RepoURL          string
	Portable         bool
	AutoRemux        bool
	SystemLocale     string
	DataRoot         string
	CacheDir         string
	LogsDir          string
	SettingsPath     string
	AutosavePath     string
	AutosaveDebounce time.Duration
	Initial          settings.Settings
	InitialBins      media.Binaries
	Setup            *FFmpegSetupState
	Updater          *UpdateState
	SaveSettings     func(path string, s settings.Settings) error
	CalcCacheSize    func(dir string) (int64, error)
	ClearCache       func(dir string) error
}

// ShellMediaHooks configures media processing, playback, scrubbing, snapshot, and export callbacks.
type ShellMediaHooks struct {
	Pool             *media.Pool
	Discover         func() media.Binaries
	DetectEncoder    func(ctx context.Context, ffmpegPath string) string
	FilmstripExtract media.FilmstripExtractFunc
	WaveformExtract  media.WaveformExtractFunc
	OpenVideo        PreviewPlayerOpener
	NewScrubDecoder  func() media.ScrubDecoder
	NewAudioScrubber func() media.AudioScrubber
	RunSnapshot      media.SnapshotFunc
	RunExport        func(ctx context.Context, req media.ExportRequest, onProgress func(media.ExportProgress)) (media.ExportResult, error)
}

// ShellDialogs configures native file picker and desktop shell integration callbacks.
type ShellDialogs struct {
	PickFiles        func() ([]string, error)
	PickOpenProject  func(defaultDir string) (string, error)
	PickSaveProject  func(defaultPath string) (string, error)
	PickRelocateFile func(defaultDir string) (string, error)
	PickSavePath     func(defaultPath string) (string, error)
	PickSaveSnapshot func(defaultPath string) (string, error)
	OpenDir          func(dir string) error
	OpenURL          func(url string) error
	RevealFile       func(path string) error
	PlayFile         func(path string) error
}

// ShellWindowHooks configures window controls, system tray, and taskbar progress callbacks.
type ShellWindowHooks struct {
	OnTaskbarProgress func(active bool, fraction float64)
	OnHideToTray      func()
	OnForceClose      func()
	OnMinimize        func()
	OnToggleMaximize  func()
	IsMaximized       func() bool
	OnClose           func()
}

// ShellConfig configures the main application window shell and settings panel.
type ShellConfig struct {
	Runtime ShellRuntimeConfig
	Media   ShellMediaHooks
	Dialogs ShellDialogs
	Window  ShellWindowHooks
}

type shellEnv struct {
	appVersion    string
	repoURL       string
	portable      bool
	systemLocale  string
	dataRoot      string
	cacheDir      string
	logsDir       string
	settingsPath  string
	setup         *FFmpegSetupState
	updater       *UpdateState
	saveSettings  func(path string, s settings.Settings) error
	calcCacheSize func(dir string) (int64, error)
	clearCache    func(dir string) error
	discover      func() media.Binaries
	detectEncoder func(ctx context.Context, ffmpegPath string) string
	openDir       func(dir string) error
	openURL       func(url string) error
	revealFile    func(path string) error
	playFile      func(path string) error
	runSnapshot   media.SnapshotFunc
}

type shellWindowControls struct {
	onMinimize  func()
	onToggleMax func()
	isMaximized func() bool
	onClose     func()
	onHideTray  func()
	onForceExit func()
}

type settingsModalState struct {
	open        bool
	current     settings.Settings
	bins        media.Binaries
	encoder     string
	cacheSize   int64
	cacheNotice localizedMsg
	saveErr     string
}

type workspacePane uint8

const (
	paneMediaBin workspacePane = iota
	paneTimeline
)

// ShellState holds reactive UI state for the main window chrome, workspace panes, and settings panel.
type ShellState struct {
	env shellEnv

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
	project                 *ProjectSession
	activePane              workspacePane
	sidebarWidth            float32
	timelineHeight          float32
	pickSaveSnapshot        func(defaultPath string) (string, error)
	snapshotBusy            bool
	window                  shellWindowControls
	onLanguageChanged       func(i18n.Language)
}

// NewShellState initializes ShellState with normalized settings, sub-controllers, and autosave recovery.
func NewShellState(cfg ShellConfig) *ShellState {
	rt := cfg.Runtime
	mh := cfg.Media
	dlg := cfg.Dialogs
	win := cfg.Window

	if rt.SaveSettings == nil {
		rt.SaveSettings = settings.Save
	}
	if rt.CalcCacheSize == nil {
		rt.CalcCacheSize = settings.DirSize
	}
	if mh.DetectEncoder == nil {
		mh.DetectEncoder = media.DetectBestEncoder
	}
	if mh.RunSnapshot == nil {
		mh.RunSnapshot = media.CaptureSnapshot
	}
	autosavePath := strings.TrimSpace(rt.AutosavePath)
	if autosavePath == "" && strings.TrimSpace(rt.DataRoot) != "" {
		autosavePath = project.AutosavePath(rt.DataRoot)
	}
	settingsPath := strings.TrimSpace(rt.SettingsPath)
	if settingsPath == "" && strings.TrimSpace(rt.DataRoot) != "" {
		settingsPath = settings.FilePath(rt.DataRoot)
	}

	s := &ShellState{
		env: shellEnv{
			appVersion:    rt.AppVersion,
			repoURL:       rt.RepoURL,
			portable:      rt.Portable,
			systemLocale:  rt.SystemLocale,
			dataRoot:      rt.DataRoot,
			cacheDir:      rt.CacheDir,
			logsDir:       rt.LogsDir,
			settingsPath:  settingsPath,
			setup:         rt.Setup,
			updater:       rt.Updater,
			saveSettings:  rt.SaveSettings,
			calcCacheSize: rt.CalcCacheSize,
			clearCache:    rt.ClearCache,
			discover:      mh.Discover,
			detectEncoder: mh.DetectEncoder,
			openDir:       dlg.OpenDir,
			openURL:       dlg.OpenURL,
			revealFile:    dlg.RevealFile,
			playFile:      dlg.PlayFile,
			runSnapshot:   mh.RunSnapshot,
		},
		current:          settings.Normalize(rt.Initial),
		bins:             rt.InitialBins,
		sidebarWidth:     theme.Spacing.SidebarDefaultWidth,
		timelineHeight:   theme.Spacing.TimelineDefaultHeight,
		pickSaveSnapshot: dlg.PickSaveSnapshot,
		window: shellWindowControls{
			onMinimize:  win.OnMinimize,
			onToggleMax: win.OnToggleMaximize,
			isMaximized: win.IsMaximized,
			onClose:     win.OnClose,
			onHideTray:  win.OnHideToTray,
			onForceExit: win.OnForceClose,
		},
	}
	if size, err := rt.CalcCacheSize(rt.CacheDir); err == nil {
		s.cacheSizeBytes = size
	}
	if rt.InitialBins.FFmpeg != "" {
		s.encoder = mh.DetectEncoder(context.Background(), rt.InitialBins.FFmpeg)
	}

	onAssetProbed := func(asset media.Asset) {
		if s.timeline != nil && asset.Status != media.HealthPending && asset.Status != media.HealthError && asset.Probe.Duration > 0 {
			s.timeline.SyncAssetDuration(asset.ID, asset.Probe.Duration)
		}
		if s.preview != nil {
			s.preview.OnTimelineChanged()
		}
		if s.project != nil && (s.project.Dirty() || s.project.Path() == "") {
			s.project.ScheduleAutosave()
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
		if s.project != nil {
			s.project.MarkEdited()
		}
		s.Invalidate()
	}

	pool := mh.Pool
	if pool == nil {
		pool = media.NewPool(media.PoolOptions{
			CacheDir:         rt.CacheDir,
			AutoRemux:        rt.AutoRemux,
			GetBinaries:      s.Binaries,
			OnAssetProbed:    onAssetProbed,
			OnSourceReplaced: onSourceReplaced,
			OnChange:         s.Invalidate,
		})
	}
	s.pool = pool

	s.timeline = NewTimelineState(TimelineConfig{
		Pool:             pool,
		CacheDir:         rt.CacheDir,
		GetBinaries:      s.Binaries,
		FilmstripExtract: mh.FilmstripExtract,
		WaveformExtract:  mh.WaveformExtract,
		OnClipsChanged: func() {
			s.syncTimelineRefCounts()
			if s.preview != nil {
				s.preview.OnTimelineChanged()
			}
			if s.project != nil {
				s.project.MarkEdited()
			}
		},
		OnPlayheadChanged: func(_ time.Duration) {
			if s.project != nil {
				s.project.ScheduleAutosave()
			}
		},
		OnViewportChanged: func() {
			if s.project != nil {
				s.project.ScheduleAutosave()
			}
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
		OpenVideo:        mh.OpenVideo,
		NewScrubDecoder:  mh.NewScrubDecoder,
		NewAudioScrubber: mh.NewAudioScrubber,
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
			if s.project != nil {
				s.project.ScheduleAutosave()
			}
		},
		OnPlaybackStateChanged: func() {
			if s.project != nil {
				s.project.ScheduleAutosave()
			}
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
		PickFiles: dlg.PickFiles,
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
			if s.project != nil {
				s.project.MarkEdited()
			}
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
		FallbackDir:        rt.DataRoot,
		PickSavePath:       dlg.PickSavePath,
		RunExport:          mh.RunExport,
		RevealFile:         dlg.RevealFile,
		PlayFile:           dlg.PlayFile,
		OnSaveLastExportDir: func(dir string) {
			if dir == "" {
				return
			}
			s.updateSettings(func(st *settings.Settings) {
				st.LastExportDir = dir
			})
		},
		OnExportSucceeded: func(media.ExportResult) {
			if s.project != nil {
				s.project.RecordExportSuccess()
			}
		},
		OnPausePreview: func() {
			if s.preview != nil {
				s.preview.Pause()
			}
		},
		OnTaskbarProgress: win.OnTaskbarProgress,
		OnInvalidate:      s.Invalidate,
	})

	s.project = NewProjectSession(ProjectSessionConfig{
		AutosavePath:     autosavePath,
		AutosaveDebounce: rt.AutosaveDebounce,
		Pool:             pool,
		Timeline:         s.timeline,
		MediaBin:         s.mediaBin,
		Preview:          s.preview,
		Export:           s.export,
		PickOpenProject:  dlg.PickOpenProject,
		PickSaveProject:  dlg.PickSaveProject,
		PickRelocateFile: dlg.PickRelocateFile,
		OnSyncRefCounts:  s.syncTimelineRefCounts,
		OnRecordRecent:   s.recordRecentProject,
		OnRemoveRecent:   s.RemoveRecentProject,
		OnInvalidate:     s.Invalidate,
	})
	// Attach observer only after s.project is initialized so async probes cannot miss project callbacks.
	if mh.Pool != nil {
		mh.Pool.SetProjectObserver(onAssetProbed, onSourceReplaced)
	}
	s.project.RecoverAutosave()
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

// Project returns the project session controller.
func (s *ShellState) Project() *ProjectSession {
	return s.project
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
	if s.project != nil {
		s.project.MarkEdited()
	}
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
	s.window.onHideTray = fn
	s.mu.Unlock()
}

// SetForceClose registers the forced window-close callback used after confirming exit.
func (s *ShellState) SetForceClose(fn func()) {
	s.mu.Lock()
	s.window.onForceExit = fn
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
	hideToTray := s.window.onHideTray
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
	s.project.SetPickOpenProject(fn)
}

// SetPickSaveProject registers the native save-project dialog callback.
func (s *ShellState) SetPickSaveProject(fn func(defaultPath string) (string, error)) {
	s.project.SetPickSaveProject(fn)
}

// SetPickRelocateFile registers the native file dialog callback for relocating missing media files.
func (s *ShellState) SetPickRelocateFile(fn func(defaultDir string) (string, error)) {
	s.project.SetPickRelocateFile(fn)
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
		s.project.SetNotice(localizedMsg{key: i18n.KeySnapshotErrNoSource}, true, "")
		return
	}

	ffmpegPath := strings.TrimSpace(s.Binaries().FFmpeg)
	if ffmpegPath == "" {
		s.project.SetNotice(localizedMsg{key: i18n.KeySnapshotErrNoFFmpeg}, true, "")
		return
	}

	s.mu.Lock()
	picker := s.pickSaveSnapshot
	st := s.current
	s.mu.Unlock()
	if picker == nil {
		return
	}

	dir := ResolveDefaultExportDir(st.DefaultExportDir, st.LastExportDir, snapSrc.SourcePath, s.env.dataRoot)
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
		s.project.SetNotice(localizedMsg{key: i18n.KeySnapshotErrNoFFmpeg}, true, "")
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
	runFn := s.env.runSnapshot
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
		s.project.SetNotice(localizedMsg{key: i18n.KeySnapshotErrFailed, args: []any{err.Error()}}, true, "")
		return err
	}

	s.project.SetNotice(localizedMsg{key: i18n.KeySnapshotSavedNotice, args: []any{filepath.Base(res.OutputPath)}}, false, res.OutputPath)
	return nil
}

// ProjectPath returns the currently associated .tinycut.json file path, or "" if untitled.
func (s *ShellState) ProjectPath() string {
	return s.project.Path()
}

// ProjectDirty reports whether the workspace has unsaved edits.
func (s *ShellState) ProjectDirty() bool {
	return s.project.Dirty()
}

// RecoveredBannerOpen reports whether the crash-recovery banner is currently visible.
func (s *ShellState) RecoveredBannerOpen() bool {
	return s.project.RecoveredBannerOpen()
}

// DismissRecoveredBanner dismisses the top crash-recovery banner without discarding recovered edits.
func (s *ShellState) DismissRecoveredBanner() {
	s.project.DismissRecoveredBanner()
}

// DismissProjectNotice clears any transient project save/open notice banner.
func (s *ShellState) DismissProjectNotice() {
	s.project.DismissNotice()
}

// BuildProjectDocument serializes the current pool, timeline, playhead, and target FPS into a project Document.
func (s *ShellState) BuildProjectDocument() project.Document {
	return s.project.BuildDocument()
}

// SaveProject saves to the current ProjectPath if known, otherwise prompts for a save path via PickSaveProject.
func (s *ShellState) SaveProject() error {
	return s.project.Save()
}

// SaveProjectToPath saves the current workspace as a lightweight .tinycut.json file at path,
// resets the dirty indicator, and clears autosave recovery state.
func (s *ShellState) SaveProjectToPath(path string) error {
	return s.project.SaveToPath(path)
}

// OpenProjectFile loads a .tinycut.json file, replaces the workspace, and highlights any missing source files.
func (s *ShellState) OpenProjectFile(path string) error {
	return s.project.OpenFile(path)
}

// RelocateAsset re-binds a missing (or moved) asset to newPath, updates timeline clip labels, and queues re-inspection.
func (s *ShellState) RelocateAsset(assetID, newPath string) error {
	return s.project.RelocateAsset(assetID, newPath)
}

// ResetWorkspace clears the media pool, timeline, preview, project path, and autosave session.
func (s *ShellState) ResetWorkspace() {
	s.project.Reset()
}

// TriggerOpenProject opens the native project file picker asynchronously and loads the chosen .tinycut.json.
func (s *ShellState) TriggerOpenProject() {
	s.project.TriggerOpen()
}

// TriggerSaveProject saves directly when ProjectPath is set, otherwise triggers Save As.
func (s *ShellState) TriggerSaveProject() {
	s.project.TriggerSave()
}

// TriggerSaveProjectAs opens the native save-project picker asynchronously and saves the project.
func (s *ShellState) TriggerSaveProjectAs() {
	s.project.TriggerSaveAs()
}

// TriggerRelocateAsset opens the native video file picker asynchronously to relocate assetID.
func (s *ShellState) TriggerRelocateAsset(assetID string) {
	s.project.TriggerRelocateAsset(assetID)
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
	s.project.MarkEdited()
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
	s.project.PrepareUpdateRestart()
}

// Close shuts down autosave, updater, exports, preview players, timeline, and media pool workers cleanly.
func (s *ShellState) Close() {
	s.project.Close()

	if s.env.updater != nil {
		s.env.updater.Close()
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
	if s.mediaBin != nil {
		s.mediaBin.Close()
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
	s.window.onMinimize = onMinimize
	s.window.onToggleMax = onToggleMaximize
	s.window.isMaximized = isMaximized
	s.window.onClose = onClose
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

// ShouldClearCacheOnExit reports whether shutdown should clear the preprocessing cache.
// Saved projects own their cache policy (default: keep). Untitled workspaces follow the
// global settings switch.
func (s *ShellState) ShouldClearCacheOnExit() bool {
	if s.project != nil && strings.TrimSpace(s.project.Path()) != "" {
		return s.project.ClearCacheOnExit()
	}
	return s.Settings().ClearCacheOnExit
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
	size, err := s.env.calcCacheSize(s.env.cacheDir)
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
		s.setSettingsOpen(false)
		return
	}
	s.OpenSettings()
}

// UpdateBinaries updates the known FFmpeg binaries and refreshes hardware encoder detection.
func (s *ShellState) UpdateBinaries(bins media.Binaries) {
	enc := ""
	if bins.FFmpeg != "" && s.env.detectEncoder != nil {
		enc = s.env.detectEncoder(context.Background(), bins.FFmpeg)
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
	sysLocale := s.env.systemLocale
	onLangChanged := s.onLanguageChanged
	s.mu.Unlock()

	if prev.Language != next.Language && onLangChanged != nil {
		onLangChanged(i18n.ResolveLanguage(next.Language, sysLocale))
	}

	if s.env.settingsPath != "" && s.env.saveSettings != nil {
		if err := s.env.saveSettings(s.env.settingsPath, next); err != nil {
			applog.Error("save settings failed", "path", s.env.settingsPath, "err", err)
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
	if s.env.discover == nil {
		return
	}
	bins := s.env.discover()
	s.UpdateBinaries(bins)
	services.Invalidate()
}

func (s *ShellState) clearCache(services mygoui.Services) {
	var notice localizedMsg
	if s.env.clearCache != nil {
		if err := s.env.clearCache(s.env.cacheDir); err != nil {
			applog.Error("clear cache failed", "dir", s.env.cacheDir, "err", err)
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
		res, err := media.CleanUnusedCache(s.env.cacheDir, active)
		if err != nil {
			applog.Error("clean unused cache failed", "dir", s.env.cacheDir, "err", err)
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
	size, _ := s.env.calcCacheSize(s.env.cacheDir)
	s.mu.Lock()
	s.cacheSizeBytes = size
	s.cacheNotice = notice
	s.mu.Unlock()
	services.Invalidate()
}

func (s *ShellState) openExternalURL(rawURL string) {
	if strings.TrimSpace(rawURL) == "" || s.env.openURL == nil {
		return
	}
	if err := s.env.openURL(rawURL); err != nil {
		applog.Error("open external url failed", "url", rawURL, "err", err)
	}
}

func (s *ShellState) setServices(services mygoui.Services) {
	s.mu.Lock()
	s.services = services
	s.mu.Unlock()
}

func (s *ShellState) workspaceLayoutState() (workspacePane, float32, float32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activePane, s.sidebarWidth, s.timelineHeight
}

func (s *ShellState) setSidebarWidth(w float32) bool {
	s.mu.Lock()
	changed := s.sidebarWidth != w
	s.sidebarWidth = w
	s.mu.Unlock()
	return changed
}

func (s *ShellState) setTimelineHeight(h float32) bool {
	s.mu.Lock()
	changed := s.timelineHeight != h
	s.timelineHeight = h
	s.mu.Unlock()
	return changed
}

func (s *ShellState) windowControlsSnapshot() shellWindowControls {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.window
}

func (s *ShellState) setExportCloseConfirmOpen(open bool) {
	s.mu.Lock()
	s.exportCloseConfirmOpen = open
	s.mu.Unlock()
}

func (s *ShellState) confirmExportForceClose() {
	s.mu.Lock()
	alreadyPending := s.exportClosePending
	s.exportClosePending = true
	s.exportCloseConfirmOpen = false
	forceClose := s.window.onForceExit
	s.mu.Unlock()
	if alreadyPending {
		return
	}
	go func() {
		if s.export != nil {
			s.export.Close()
		}
		if forceClose != nil {
			forceClose()
		}
	}()
}

func (s *ShellState) unsavedCloseModalState() (open, closeToTray, hasTray bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.unsavedCloseConfirmOpen, s.current.CloseToTray, s.window.onHideTray != nil
}

func (s *ShellState) setUnsavedCloseConfirmOpen(open bool) {
	s.mu.Lock()
	s.unsavedCloseConfirmOpen = open
	s.mu.Unlock()
}

func (s *ShellState) discardAndForceClose() {
	s.mu.Lock()
	s.unsavedCloseConfirmOpen = false
	forceClose := s.window.onForceExit
	s.mu.Unlock()
	if forceClose != nil {
		forceClose()
	}
}

func (s *ShellState) hideToTrayFromUnsavedModal() {
	s.mu.Lock()
	s.unsavedCloseConfirmOpen = false
	hideToTray := s.window.onHideTray
	s.mu.Unlock()
	if s.preview != nil {
		s.preview.Pause()
	}
	if hideToTray != nil {
		hideToTray()
	}
}

func (s *ShellState) saveAndForceClose() {
	s.mu.Lock()
	s.unsavedCloseConfirmOpen = false
	forceClose := s.window.onForceExit
	s.mu.Unlock()
	s.project.SaveAndThen(forceClose)
}

func (s *ShellState) settingsModalSnapshot() settingsModalState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return settingsModalState{
		open:        s.settingsOpen,
		current:     s.current,
		bins:        s.bins,
		encoder:     s.encoder,
		cacheSize:   s.cacheSizeBytes,
		cacheNotice: s.cacheNotice,
		saveErr:     s.saveErr,
	}
}

func (s *ShellState) setSettingsOpen(open bool) {
	s.mu.Lock()
	s.settingsOpen = open
	s.mu.Unlock()
}

func (s *ShellState) inspectorSource() inspectorDataSource {
	return inspectorDataSource{
		encoder:  s.PreferredEncoder(),
		pool:     s.pool,
		timeline: s.timeline,
		preview:  s.preview,
		mediaBin: s.mediaBin,
		export:   s.export,
	}
}

func (s *ShellState) inspectorActions() inspectorActions {
	return inspectorActions{
		onCollapse: func() {
			s.SetInspectorOpen(false)
		},
		onBackToTrack: func() {
			if s.preview != nil {
				s.preview.EnterTrackMode()
			}
		},
		onRelocateAsset: s.TriggerRelocateAsset,
		onPreprocessAsset: func(assetID string, services mygoui.Services) {
			if s.mediaBin != nil {
				s.mediaBin.PreprocessAsset(assetID, services)
			}
		},
		export: s.export,
	}
}

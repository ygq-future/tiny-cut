package ui

import (
	"context"
	"fmt"
	"sync"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/settings"
	"tiny-cut/internal/ui/assets"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

// ShellConfig configures the main application window shell and settings panel.
type ShellConfig struct {
	AppVersion        string
	DataRoot          string
	CacheDir          string
	Portable          bool
	SystemLocale      string
	SettingsPath      string
	Initial           settings.Settings
	InitialBins       media.Binaries
	Setup             *FFmpegSetupState
	Discover          func() media.Binaries
	DetectEncoder     func(ctx context.Context, ffmpegPath string) string
	Pool              *media.Pool
	PickFiles         func() ([]string, error)
	OpenDir           func(dir string) error
	SaveSettings      func(path string, s settings.Settings) error
	CalcCacheSize     func(dir string) (int64, error)
	ClearCache        func(dir string) error
	FilmstripExtract  media.FilmstripExtractFunc
	OpenVideo         PreviewPlayerOpener
	PickSavePath      func(defaultPath string) (string, error)
	RevealFile        func(path string) error
	PlayFile          func(path string) error
	RunExport         func(ctx context.Context, req media.ExportRequest, onProgress func(media.ExportProgress)) (media.ExportResult, error)
	OnTaskbarProgress func(active bool, fraction float64)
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

	mu                     sync.Mutex
	current                settings.Settings
	bins                   media.Binaries
	encoder                string
	settingsOpen           bool
	exportCloseConfirmOpen bool
	exportClosePending     bool
	cacheSizeBytes         int64
	cacheNotice            localizedMsg
	saveErr                string
	services               mygoui.Services
	pool                   *media.Pool
	mediaBin               *MediaBinState
	timeline               *TimelineState
	preview                *PreviewState
	export                 *ExportState
	activePane             workspacePane
	sidebarWidth           float32
	timelineHeight         float32
	onMinimize             func()
	onToggleMax            func()
	isMaximized            func() bool
	onClose                func()
	onForceClose           func()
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

	s := &ShellState{
		cfg:            cfg,
		current:        settings.Normalize(cfg.Initial),
		bins:           cfg.InitialBins,
		sidebarWidth:   theme.Spacing.SidebarDefaultWidth,
		timelineHeight: theme.Spacing.TimelineDefaultHeight,
		onMinimize:     cfg.OnMinimize,
		onToggleMax:    cfg.OnToggleMaximize,
		isMaximized:    cfg.IsMaximized,
		onClose:        cfg.OnClose,
		onForceClose:   cfg.OnForceClose,
	}
	if size, err := cfg.CalcCacheSize(cfg.CacheDir); err == nil {
		s.cacheSizeBytes = size
	}
	if cfg.InitialBins.FFmpeg != "" {
		s.encoder = cfg.DetectEncoder(context.Background(), cfg.InitialBins.FFmpeg)
	}
	pool := cfg.Pool
	if pool == nil {
		pool = media.NewPool(media.PoolOptions{
			CacheDir:    cfg.CacheDir,
			GetBinaries: s.Binaries,
			OnSourceReplaced: func(assetID string, effectivePath string) {
				if s.timeline != nil {
					s.timeline.InvalidateFilmstrip(effectivePath)
				}
				if s.preview != nil {
					s.preview.OnSourceReplaced(assetID, effectivePath)
				}
				s.Invalidate()
			},
			OnChange: s.Invalidate,
		})
	}
	s.pool = pool
	s.timeline = NewTimelineState(TimelineConfig{
		Pool:             pool,
		CacheDir:         cfg.CacheDir,
		GetBinaries:      s.Binaries,
		FilmstripExtract: cfg.FilmstripExtract,
		OnClipsChanged: func() {
			s.syncTimelineRefCounts()
			if s.preview != nil {
				s.preview.OnTimelineChanged()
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
		Pool:         pool,
		Timeline:     s.timeline,
		OpenVideo:    cfg.OpenVideo,
		OnInvalidate: s.Invalidate,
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
		OnRemoveRequest: func(ids []string) {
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
	s.Invalidate()
}

// ExportCloseConfirmOpen reports whether the window-close confirmation modal for active export is open.
func (s *ShellState) ExportCloseConfirmOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exportCloseConfirmOpen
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

// SetForceClose registers the forced window-close callback used after confirming export cancellation.
func (s *ShellState) SetForceClose(fn func()) {
	s.mu.Lock()
	s.onForceClose = fn
	s.mu.Unlock()
}

// RequestWindowClose checks whether the main window may close immediately.
// When an export is actively running, it opens a confirmation modal and returns false.
func (s *ShellState) RequestWindowClose() bool {
	if s.export != nil && s.export.Running() {
		s.mu.Lock()
		if !s.exportClosePending {
			s.exportCloseConfirmOpen = true
		}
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

// SetPickFiles registers the native file dialog callback for adding media assets.
func (s *ShellState) SetPickFiles(fn func() ([]string, error)) {
	if s.mediaBin != nil {
		s.mediaBin.SetPickFiles(fn)
	}
}

// Close shuts down active exports, preview players, background timeline, and media pool workers cleanly.
func (s *ShellState) Close() {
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
	defer s.mu.Unlock()
	return s.current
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
	}
}

func (s *ShellState) updateSettings(mut func(*settings.Settings)) {
	s.mu.Lock()
	next := s.current
	mut(&next)
	next = settings.Normalize(next)
	s.current = next
	s.mu.Unlock()

	if s.cfg.SettingsPath != "" && s.cfg.SaveSettings != nil {
		if err := s.cfg.SaveSettings(s.cfg.SettingsPath, next); err != nil {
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
		}
		res, err := media.CleanUnusedCache(s.cfg.CacheDir, active)
		if err != nil {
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

	if !s.export.IsOpen() && !s.ExportCloseConfirmOpen() && c.Shortcut(mygoui.Ctrl, mygoui.KeyComma) {
		s.ToggleSettings()
	}

	mygoui.Column(c).Fill().Background(pal.Background).Children(func() {
		renderTitleBar(c, s, pal, lang, systemDark)

		// Main body
		body := mygoui.Column(c).Fill().Grow(1)
		if s.cfg.Setup != nil && !s.cfg.Setup.Ready() {
			body.Children(func() {
				RenderFFmpegSetup(c, s.cfg.Setup, pal, lang)
			})
			return
		}

		dropped := body.DroppedFiles()
		dragOver := body.FileDragOver()
		modalOpen := s.SettingsOpen() || s.mediaBin.ConfirmOpen() || s.export.IsOpen() || s.ExportCloseConfirmOpen()
		if len(dropped) > 0 && !modalOpen && !s.mediaBin.Busy() {
			s.mediaBin.ImportPathsAsync(dropped, c.Services())
		}

		body.Children(func() {
			renderWorkspace(c, s, pal, lang, dragOver)
		})
	})

	renderSettingsModal(c, s, pal, lang)
	renderMediaConfirmModal(c, s.mediaBin, pal, lang)
	RenderExportModal(c, s.export, pal, lang)
	renderExportCloseConfirmModal(c, s, pal, lang)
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

func renderWorkspace(
	c *mygoui.Context,
	s *ShellState,
	pal theme.Palette,
	lang i18n.Language,
	dragOver bool,
) {
	allowShortcuts := !s.SettingsOpen() && !s.export.IsOpen() && !s.ExportCloseConfirmOpen()
	if allowShortcuts && !s.mediaBin.ConfirmOpen() && !c.FocusTakesText() {
		switch {
		case c.Shortcut(mygoui.Ctrl, mygoui.KeyE):
			s.export.Open()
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
		Fill().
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
				upperH := max(r.H-effectiveTimelineH-1, 0)
				if upperH > 0 {
					p.Fill(mygoui.Rect{X: r.X, Y: r.Y, W: r.W, H: upperH}, pal.Accent, 0)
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

			mygoui.Box(c).
				FillWidth().
				Grow(1).
				Shrink(1).
				Clip().
				Children(func() {
					RenderPreview(c, s.preview, pal, lang, childShortcuts)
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

		vHandle := mygoui.Box(c).
			Key("workspace-sidebar-splitter").
			Absolute().
			Left(effectiveSidebarW - (grip-1)/2).
			Top(0).
			Width(grip).
			Cursor(mygoui.CursorResizeEW)
		if bodyH <= 0 || bodyH > effectiveTimelineH+1 {
			vHandle = vHandle.Bottom(effectiveTimelineH + 1)
		} else {
			vHandle = vHandle.Height(0)
		}
		vOvershoot := mygoui.Local(vHandle, "overshoot", func() float32 { return 0 })
		dx, _, vHeld := vHandle.Dragged()
		switch {
		case vHandle.DoubleClicked():
			*vOvershoot = 0
			s.mu.Lock()
			changed := s.sidebarWidth != theme.Spacing.SidebarDefaultWidth
			s.sidebarWidth = theme.Spacing.SidebarDefaultWidth
			s.mu.Unlock()
			if changed {
				c.Services().Invalidate()
			}
		case vHeld:
			if dx != 0 {
				want := effectiveSidebarW + dx + *vOvershoot
				clamped := clampSidebarWidth(want, winW)
				*vOvershoot = want - clamped
				s.mu.Lock()
				changed := clamped != s.sidebarWidth
				s.sidebarWidth = clamped
				s.mu.Unlock()
				if changed {
					c.Services().Invalidate()
				}
			}
		default:
			*vOvershoot = 0
		}
		vActive = vHeld || vHandle.Hovered()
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
				mygoui.Row(c).Height(24).AlignItems(mygoui.Center).Children(func() {
					mygoui.Text(c, i18n.T(lang, i18n.KeyUntitledProject)).
						SingleLine().
						FontSize(theme.Typography.SizeSM).
						TextColor(pal.TextMuted)
				})
				components.Button(c, pal, i18n.T(lang, i18n.KeyActionOpen), components.ButtonOptions{
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSizeXS,
					Disabled: true,
				})
				components.Button(c, pal, i18n.T(lang, i18n.KeyActionSave), components.ButtonOptions{
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSizeXS,
					Disabled: true,
				})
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

			// Right zone: compact one-click dark/light toggle, settings trigger, and embedded window controls
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				toggleKey := i18n.KeyToggleThemeDark
				if pal.Dark {
					toggleKey = i18n.KeyToggleThemeLight
				}
				if components.Button(c, pal, i18n.T(lang, toggleKey), components.ButtonOptions{
					Variant: components.ButtonGhost,
					Size:    components.ButtonSizeXS,
				}).Clicked() {
					cur := s.Settings()
					nextMode := theme.ToggleDarkLight(cur.Theme, systemDark)
					s.updateSettings(func(st *settings.Settings) {
						st.Theme = nextMode
					})
				}
				if components.Button(c, pal, i18n.T(lang, i18n.KeyOpenSettings), components.ButtonOptions{
					Variant: components.ButtonGhost,
					Size:    components.ButtonSizeXS,
				}).Clicked() {
					s.ToggleSettings()
				}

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
	components.Modal(c, pal, &open, components.ModalOptions{
		Title:      i18n.T(lang, i18n.KeySettingsTitle),
		CloseLabel: i18n.T(lang, i18n.KeySettingsClose),
		MaxWidth:   theme.Spacing.ModalMaxWidth,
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

		// Group 2: Storage & Engine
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

			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsDataDir), func() {
				mygoui.Text(c, s.cfg.DataRoot).
					Font(theme.Typography.MonoFamily).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted).
					Grow(1)
				if components.Button(c, pal, i18n.T(lang, i18n.KeySettingsOpenDataDir), components.ButtonOptions{
					Variant: components.ButtonDefault,
					Size:    components.ButtonSizeSM,
				}).Clicked() {
					if s.cfg.OpenDir != nil {
						_ = s.cfg.OpenDir(s.cfg.DataRoot)
					}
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

			if bins.FFmpeg != "" {
				renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsFFmpegPath), func() {
					mygoui.Text(c, bins.FFmpeg).
						Font(theme.Typography.MonoFamily).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.TextMuted)
				})
			}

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
		})

		// Group 3: Behavior
		renderSettingsSection(c, pal, i18n.T(lang, i18n.KeySettingsBehavior), func() {
			exportDir := cur.DefaultExportDir
			renderSettingRow(c, pal, i18n.T(lang, i18n.KeySettingsExportDir), func() {
				if components.RadioGroup(c, pal, i18n.T(lang, i18n.KeySettingsExportDir), &exportDir, []components.RadioOption[settings.ExportDirPolicy]{
					{Value: settings.ExportDirSource, Label: i18n.T(lang, i18n.KeyExportDirSource)},
					{Value: settings.ExportDirLast, Label: i18n.T(lang, i18n.KeyExportDirLast)},
				}) {
					s.updateSettings(func(st *settings.Settings) { st.DefaultExportDir = exportDir })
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
		Padding(theme.Spacing.MD, 0, 0, 0).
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
				FontSize(theme.Typography.SizeBase).
				TextColor(pal.Text).
				Grow(1)
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(controls)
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

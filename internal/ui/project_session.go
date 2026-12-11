package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tiny-cut/internal/applog"
	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/project"
	"tiny-cut/internal/timeline"
)

type projectBannerState struct {
	recovered        bool
	recoveredMissing int
	notice           localizedMsg
	noticeDanger     bool
	actionPath       string
}

// ProjectSessionConfig configures a ProjectSession controller for project lifecycle,
// autosave recovery, missing-asset relocation, and top banner notices.
type ProjectSessionConfig struct {
	AutosavePath     string
	AutosaveDebounce time.Duration
	Pool             *media.Pool
	Timeline         *TimelineState
	MediaBin         *MediaBinState
	Preview          *PreviewState
	Export           *ExportState
	PickOpenProject  func(defaultDir string) (string, error)
	PickSaveProject  func(defaultPath string) (string, error)
	PickRelocateFile func(defaultDir string) (string, error)
	OnSyncRefCounts  func()
	OnRecordRecent   func(path string)
	OnRemoveRecent   func(path string)
	OnInvalidate     func()
}

// ProjectSession owns project path, dirty flag, debounced autosave, crash recovery,
// asset relocation, and project/snapshot status banners.
type ProjectSession struct {
	mu                      sync.Mutex
	pool                    *media.Pool
	timeline                *TimelineState
	mediaBin                *MediaBinState
	preview                 *PreviewState
	export                  *ExportState
	autosavePath            string
	autosaver               *project.Autosaver
	projectPath             string
	projectDirty            bool
	clearCacheOnExit        bool
	exportCount             int
	suppressAutosave        bool
	preserveAutosaveOnClose bool
	recoveredBannerOpen     bool
	recoveredMissing        int
	notice                  localizedMsg
	noticeDanger            bool
	noticeActionPath        string
	pickOpenProject         func(defaultDir string) (string, error)
	pickSaveProject         func(defaultPath string) (string, error)
	pickRelocateFile        func(defaultDir string) (string, error)
	onSyncRefCounts         func()
	onRecordRecent          func(path string)
	onRemoveRecent          func(path string)
	onInvalidate            func()
}

// NewProjectSession creates a ProjectSession and initializes its debounced autosaver if AutosavePath is set.
func NewProjectSession(cfg ProjectSessionConfig) *ProjectSession {
	autosavePath := strings.TrimSpace(cfg.AutosavePath)
	p := &ProjectSession{
		pool:             cfg.Pool,
		timeline:         cfg.Timeline,
		mediaBin:         cfg.MediaBin,
		preview:          cfg.Preview,
		export:           cfg.Export,
		autosavePath:     autosavePath,
		pickOpenProject:  cfg.PickOpenProject,
		pickSaveProject:  cfg.PickSaveProject,
		pickRelocateFile: cfg.PickRelocateFile,
		onSyncRefCounts:  cfg.OnSyncRefCounts,
		onRecordRecent:   cfg.OnRecordRecent,
		onRemoveRecent:   cfg.OnRemoveRecent,
		onInvalidate:     cfg.OnInvalidate,
	}
	if autosavePath != "" {
		p.autosaver = project.NewAutosaver(autosavePath, cfg.AutosaveDebounce, nil)
	}
	return p
}

// RecoverAutosave attempts to restore a previously saved crash-recovery session from disk.
func (p *ProjectSession) RecoverAutosave() (recovered bool, missing int) {
	if p == nil || p.autosavePath == "" {
		return false, 0
	}
	doc, err := project.Load(p.autosavePath)
	if err == nil && doc.ShouldAutosave() {
		missing = p.applyDocument(doc, doc.ProjectPath, doc.Dirty || doc.ProjectPath == "", true)
		applog.Info("recovered autosave session",
			"assets", len(doc.Assets),
			"clips", len(doc.Clips),
			"missing", missing,
		)
		return true, missing
	}
	if err != nil {
		applog.Warn("failed to load autosave session", "path", p.autosavePath, "err", err)
	}
	return false, 0
}

// Path returns the currently associated .tinycut.json file path, or "" if untitled.
func (p *ProjectSession) Path() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.projectPath
}

// Dirty reports whether the workspace has unsaved edits.
func (p *ProjectSession) Dirty() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.projectDirty
}

// ClearCacheOnExit reports whether this project's preprocessing cache should be cleared on exit.
func (p *ProjectSession) ClearCacheOnExit() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.clearCacheOnExit
}

// ExportCount reports how many successful exports this project has recorded.
func (p *ProjectSession) ExportCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exportCount
}

// SetClearCacheOnExit stores this project's cache cleanup preference and persists it
// for saved projects. Projects that have exported successfully always retain their cache.
func (p *ProjectSession) SetClearCacheOnExit(on bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.exportCount > 0 {
		on = false
	}
	p.clearCacheOnExit = on
	path := p.projectPath
	count := p.exportCount
	p.mu.Unlock()

	if path != "" {
		if err := persistProjectMetadata(path, count, on); err != nil {
			applog.Warn("persist project cache preference failed", "path", path, "err", err)
			p.MarkEdited()
		}
	} else {
		p.MarkEdited()
	}
	p.invalidate()
}

// RecordExportSuccess records a completed export in this project, keeps its preprocessing
// cache on exit, and persists the metadata immediately for saved projects.
func (p *ProjectSession) RecordExportSuccess() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.exportCount++
	p.clearCacheOnExit = false
	path := p.projectPath
	count := p.exportCount
	p.mu.Unlock()

	if path != "" {
		if err := persistProjectMetadata(path, count, false); err != nil {
			applog.Warn("persist project export metadata failed", "path", path, "err", err)
			p.MarkEdited()
		}
	} else {
		p.MarkEdited()
	}
	p.invalidate()
}

func persistProjectMetadata(path string, exportCount int, clearCacheOnExit bool) error {
	doc, err := project.Load(path)
	if err != nil {
		return err
	}
	doc.ExportCount = exportCount
	doc.SetClearCacheOnExit(clearCacheOnExit)
	return project.SaveProjectFile(path, doc)
}

// TitleBarStatus returns the current project path and dirty flag for title bar rendering.
func (p *ProjectSession) TitleBarStatus() (path string, dirty bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.projectPath, p.projectDirty
}

// RecoveredBannerOpen reports whether the crash-recovery banner is currently visible.
func (p *ProjectSession) RecoveredBannerOpen() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.recoveredBannerOpen
}

// DismissRecoveredBanner dismisses the top crash-recovery banner without discarding recovered edits.
func (p *ProjectSession) DismissRecoveredBanner() {
	p.mu.Lock()
	p.recoveredBannerOpen = false
	p.recoveredMissing = 0
	p.mu.Unlock()
	p.invalidate()
}

// SetNotice sets the transient top status notice banner.
func (p *ProjectSession) SetNotice(msg localizedMsg, danger bool, actionPath string) {
	p.mu.Lock()
	p.notice = msg
	p.noticeDanger = danger
	p.noticeActionPath = actionPath
	p.mu.Unlock()
	p.invalidate()
}

// DismissNotice clears any transient project or snapshot notice banner.
func (p *ProjectSession) DismissNotice() {
	p.mu.Lock()
	p.notice = localizedMsg{}
	p.noticeDanger = false
	p.noticeActionPath = ""
	p.mu.Unlock()
	p.invalidate()
}

// BannerSnapshot returns an immutable snapshot of recovery and notice banner state.
func (p *ProjectSession) BannerSnapshot() projectBannerState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return projectBannerState{
		recovered:        p.recoveredBannerOpen,
		recoveredMissing: p.recoveredMissing,
		notice:           p.notice,
		noticeDanger:     p.noticeDanger,
		actionPath:       p.noticeActionPath,
	}
}

// SetPickOpenProject registers the native open-project dialog callback.
func (p *ProjectSession) SetPickOpenProject(fn func(defaultDir string) (string, error)) {
	p.mu.Lock()
	p.pickOpenProject = fn
	p.mu.Unlock()
}

// SetPickSaveProject registers the native save-project dialog callback.
func (p *ProjectSession) SetPickSaveProject(fn func(defaultPath string) (string, error)) {
	p.mu.Lock()
	p.pickSaveProject = fn
	p.mu.Unlock()
}

// SetPickRelocateFile registers the native file dialog callback for relocating missing media files.
func (p *ProjectSession) SetPickRelocateFile(fn func(defaultDir string) (string, error)) {
	p.mu.Lock()
	p.pickRelocateFile = fn
	p.mu.Unlock()
}

// BuildDocument serializes the current pool, timeline, playhead, and preview state into a project Document.
func (p *ProjectSession) BuildDocument() project.Document {
	var assetsSnap []media.Asset
	targetFPS := media.TargetFPSAuto
	if p.pool != nil {
		assetsSnap = p.pool.Snapshot()
		targetFPS = p.pool.TargetFPS()
	}
	var tlClips []timeline.Clip
	var playhead time.Duration
	var zoomPPS float64
	var scrollX float64
	if p.timeline != nil {
		tlClips = p.timeline.Clips()
		playhead = p.timeline.Playhead()
		vp := p.timeline.Viewport()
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
	if p.preview != nil {
		var mode PreviewMode
		mode, activeAssetID, assetPos, volume, muted, rate, playing = p.preview.PlaybackSnapshot()
		if mode == PreviewModeAsset && activeAssetID != "" {
			previewMode = "asset"
		} else {
			activeAssetID = ""
			assetPos = 0
		}
	}

	p.mu.Lock()
	projPath := p.projectPath
	dirty := p.projectDirty
	clearCacheOnExit := p.clearCacheOnExit
	exportCount := p.exportCount
	p.mu.Unlock()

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
		ExportCount:   exportCount,
		SavedAt:       time.Now().UTC(),
		ProjectPath:   projPath,
		Dirty:         dirty,
	}
	doc.SetClearCacheOnExit(clearCacheOnExit)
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

// Save saves to the current ProjectPath if known, otherwise prompts via PickSaveProject.
func (p *ProjectSession) Save() error {
	p.mu.Lock()
	projPath := p.projectPath
	p.mu.Unlock()
	if projPath != "" {
		return p.SaveToPath(projPath)
	}
	p.TriggerSaveAs()
	return nil
}

// SaveAndThen saves the current project (prompting for a destination if untitled) and runs onSaved when successful.
func (p *ProjectSession) SaveAndThen(onSaved func()) {
	p.mu.Lock()
	projPath := p.projectPath
	pickSave := p.pickSaveProject
	p.mu.Unlock()

	if projPath != "" {
		go func() {
			if err := p.SaveToPath(projPath); err == nil && onSaved != nil {
				onSaved()
			}
		}()
		return
	}
	if pickSave != nil {
		defaultPath := p.DefaultSavePath("")
		go func() {
			chosen, err := pickSave(defaultPath)
			if err != nil || strings.TrimSpace(chosen) == "" {
				return
			}
			if err := p.SaveToPath(chosen); err == nil && onSaved != nil {
				onSaved()
			}
		}()
	}
}

// SaveToPath saves the current workspace as a .tinycut.json file at path,
// resets the dirty indicator, and clears autosave recovery state.
func (p *ProjectSession) SaveToPath(path string) error {
	target := project.EnsureProjectExtension(path)
	if abs, err := filepath.Abs(target); err == nil {
		target = abs
	}
	doc := p.BuildDocument()
	if err := project.SaveProjectFile(target, doc); err != nil {
		applog.Error("save project failed", "path", target, "err", err)
		p.mu.Lock()
		p.notice = localizedMsg{key: i18n.KeyProjectErrSave, args: []any{err.Error()}}
		p.noticeDanger = true
		p.noticeActionPath = ""
		p.mu.Unlock()
		p.invalidate()
		return err
	}

	p.mu.Lock()
	p.projectPath = target
	p.projectDirty = false
	p.recoveredBannerOpen = false
	p.recoveredMissing = 0
	p.notice = localizedMsg{}
	p.noticeDanger = false
	p.noticeActionPath = ""
	saver := p.autosaver
	p.mu.Unlock()

	if saver != nil {
		_ = saver.Clear()
	}
	if p.onRecordRecent != nil {
		p.onRecordRecent(target)
	}
	p.invalidate()
	return nil
}

// OpenFile loads a .tinycut.json file, replaces the workspace, and highlights any missing source files.
func (p *ProjectSession) OpenFile(path string) error {
	if p.export != nil && p.export.Running() {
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
		if missingFile && p.onRemoveRecent != nil {
			p.onRemoveRecent(path)
		}
		p.mu.Lock()
		p.notice = msg
		p.noticeDanger = true
		p.noticeActionPath = ""
		p.mu.Unlock()
		p.invalidate()
		return err
	}

	absPath := filepath.Clean(path)
	if abs, absErr := filepath.Abs(absPath); absErr == nil {
		absPath = abs
	}
	missing := p.applyDocument(doc, absPath, false, false)

	p.mu.Lock()
	if missing > 0 {
		p.notice = localizedMsg{key: i18n.KeyProjectOpenedMissing, args: []any{project.DisplayName(absPath), missing}}
		p.noticeDanger = true
	} else {
		p.notice = localizedMsg{key: i18n.KeyProjectOpenedNotice, args: []any{project.DisplayName(absPath)}}
		p.noticeDanger = false
	}
	p.noticeActionPath = ""
	saver := p.autosaver
	p.mu.Unlock()

	if saver != nil {
		_ = saver.Clear()
	}
	if p.onRecordRecent != nil {
		p.onRecordRecent(absPath)
	}
	p.invalidate()
	return nil
}

// RelocateAsset re-binds a missing (or moved) asset to newPath, updates timeline clip labels, and queues re-inspection.
func (p *ProjectSession) RelocateAsset(assetID, newPath string) error {
	if p.pool == nil {
		return errors.New("media pool is unavailable")
	}
	updated, err := p.pool.RelocateAsset(assetID, newPath)
	if err != nil {
		applog.Error("relocate asset failed", "asset_id", assetID, "new_path", newPath, "err", err)
		msg := localizedMsg{key: i18n.KeyMediaRelocateFailed, args: []any{err.Error()}}
		if errors.Is(err, media.ErrDuplicateAssetPath) {
			msg = localizedMsg{key: i18n.KeyMediaRelocateDuplicate}
		}
		p.mu.Lock()
		p.notice = msg
		p.noticeDanger = true
		p.noticeActionPath = ""
		p.mu.Unlock()
		p.invalidate()
		return err
	}
	if p.timeline != nil {
		p.timeline.RenameAssetClips(assetID, updated.Name)
	}
	if p.preview != nil {
		p.preview.OnTimelineChanged()
	}
	missingRemaining := p.CountMissingAssets()
	p.mu.Lock()
	p.recoveredMissing = missingRemaining
	p.notice = localizedMsg{}
	p.noticeDanger = false
	p.noticeActionPath = ""
	p.mu.Unlock()

	p.MarkEdited()
	p.invalidate()
	return nil
}

// Reset clears the media pool, timeline, preview, project path, and autosave session.
func (p *ProjectSession) Reset() {
	p.mu.Lock()
	p.suppressAutosave = true
	saver := p.autosaver
	p.mu.Unlock()

	if p.preview != nil {
		p.preview.Reset()
	}
	if p.timeline != nil {
		p.timeline.Reset()
	}
	if p.pool != nil {
		p.pool.Clear()
	}
	if p.mediaBin != nil {
		p.mediaBin.ResetUIState()
	}

	p.mu.Lock()
	p.projectPath = ""
	p.projectDirty = false
	p.clearCacheOnExit = false
	p.exportCount = 0
	p.recoveredBannerOpen = false
	p.recoveredMissing = 0
	p.notice = localizedMsg{}
	p.noticeDanger = false
	p.noticeActionPath = ""
	p.suppressAutosave = false
	p.mu.Unlock()

	if saver != nil {
		_ = saver.Clear()
	}
	p.invalidate()
}

// TriggerOpen opens the native project file picker asynchronously and loads the chosen .tinycut.json.
func (p *ProjectSession) TriggerOpen() {
	if p.export != nil && p.export.Running() {
		return
	}
	p.mu.Lock()
	picker := p.pickOpenProject
	projPath := p.projectPath
	p.mu.Unlock()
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
		_ = p.OpenFile(chosen)
	}()
}

// TriggerSave saves directly when Path is set, otherwise triggers Save As.
func (p *ProjectSession) TriggerSave() {
	if p.export != nil && p.export.Running() {
		return
	}
	p.mu.Lock()
	projPath := p.projectPath
	p.mu.Unlock()
	if projPath != "" {
		_ = p.SaveToPath(projPath)
		return
	}
	p.TriggerSaveAs()
}

// TriggerSaveAs opens the native save-project picker asynchronously and saves the project.
func (p *ProjectSession) TriggerSaveAs() {
	if p.export != nil && p.export.Running() {
		return
	}
	p.mu.Lock()
	picker := p.pickSaveProject
	projPath := p.projectPath
	p.mu.Unlock()
	if picker == nil {
		return
	}
	defaultPath := p.DefaultSavePath(projPath)
	go func() {
		chosen, err := picker(defaultPath)
		if err != nil || strings.TrimSpace(chosen) == "" {
			return
		}
		_ = p.SaveToPath(chosen)
	}()
}

// TriggerRelocateAsset opens the native video file picker asynchronously to relocate assetID.
func (p *ProjectSession) TriggerRelocateAsset(assetID string) {
	if assetID == "" || (p.export != nil && p.export.Running()) {
		return
	}
	p.mu.Lock()
	picker := p.pickRelocateFile
	p.mu.Unlock()
	if picker == nil {
		return
	}
	defaultDir := ""
	if p.pool != nil {
		if a, ok := p.pool.AssetByID(assetID); ok && a.Path != "" {
			defaultDir = filepath.Dir(a.Path)
		}
	}
	go func() {
		chosen, err := picker(defaultDir)
		if err != nil || strings.TrimSpace(chosen) == "" {
			return
		}
		_ = p.RelocateAsset(assetID, chosen)
	}()
}

// DefaultSavePath returns the suggested .tinycut.json destination path when saving.
func (p *ProjectSession) DefaultSavePath(currentPath string) string {
	if strings.TrimSpace(currentPath) != "" {
		return currentPath
	}
	if p.pool != nil {
		for _, a := range p.pool.Snapshot() {
			if strings.TrimSpace(a.Path) != "" {
				return filepath.Join(filepath.Dir(a.Path), "project"+project.FileExtension)
			}
		}
	}
	return "project" + project.FileExtension
}

func (p *ProjectSession) applyDocument(doc project.Document, projectPath string, dirty, recovered bool) int {
	p.mu.Lock()
	p.suppressAutosave = true
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.suppressAutosave = false
		p.mu.Unlock()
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
	if p.pool != nil {
		missingCount = p.pool.ReplaceWithProject(specs, doc.TargetFPS)
	}
	if p.mediaBin != nil {
		p.mediaBin.ResetUIState()
	}
	if p.preview != nil {
		p.preview.Reset()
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
	if p.timeline != nil {
		p.timeline.LoadProject(tlClips, time.Duration(doc.PlayheadNS), doc.ZoomPPS, doc.ScrollX)
	}
	if p.onSyncRefCounts != nil {
		p.onSyncRefCounts()
	}

	p.mu.Lock()
	p.projectPath = strings.TrimSpace(projectPath)
	p.projectDirty = dirty
	p.clearCacheOnExit = doc.ClearsCacheOnExit()
	p.exportCount = doc.ExportCount
	p.recoveredBannerOpen = recovered
	if recovered {
		p.recoveredMissing = missingCount
		p.notice = localizedMsg{}
		p.noticeDanger = false
		p.noticeActionPath = ""
	} else {
		p.recoveredMissing = 0
	}
	p.mu.Unlock()

	if p.preview != nil {
		p.preview.OnTimelineChanged()
		var restoreMode PreviewMode
		if doc.PreviewMode == "asset" {
			restoreMode = PreviewModeAsset
		}
		p.preview.RestorePlaybackState(
			doc.Volume,
			doc.Muted,
			doc.PlaybackRate,
			restoreMode,
			doc.ActiveAssetID,
			time.Duration(doc.AssetPosNS),
			doc.Playing,
		)
	}
	p.invalidate()
	return missingCount
}

// CountMissingAssets returns the count of media pool assets currently in missing state.
func (p *ProjectSession) CountMissingAssets() int {
	if p.pool == nil {
		return 0
	}
	missing := 0
	for _, a := range p.pool.Snapshot() {
		if a.IsMissing() {
			missing++
		}
	}
	return missing
}

// MarkEdited records that the active workspace was mutated and schedules debounced autosave.
func (p *ProjectSession) MarkEdited() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.suppressAutosave {
		p.mu.Unlock()
		return
	}
	projPath := p.projectPath
	p.mu.Unlock()

	hasContent := (p.pool != nil && len(p.pool.Snapshot()) > 0) || (p.timeline != nil && p.timeline.ClipCount() > 0)
	if projPath == "" && !hasContent {
		p.mu.Lock()
		p.projectDirty = false
		p.recoveredMissing = 0
		saver := p.autosaver
		p.mu.Unlock()
		if saver != nil {
			_ = saver.Clear()
		}
		p.invalidate()
		return
	}

	missing := p.CountMissingAssets()
	p.mu.Lock()
	p.projectDirty = true
	if p.recoveredBannerOpen {
		p.recoveredMissing = missing
	}
	p.mu.Unlock()

	p.ScheduleAutosave()
	p.invalidate()
}

// ScheduleAutosave writes the current document to the debounced autosaver when appropriate.
func (p *ProjectSession) ScheduleAutosave() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.suppressAutosave || p.autosaver == nil {
		p.mu.Unlock()
		return
	}
	saver := p.autosaver
	p.mu.Unlock()

	doc := p.BuildDocument()
	if !doc.ShouldAutosave() {
		_ = saver.Clear()
		return
	}
	saver.Schedule(doc)
}

// PrepareUpdateRestart flushes any active workspace session to autosave.json and instructs
// Close to preserve the autosave file across self-update relaunch.
func (p *ProjectSession) PrepareUpdateRestart() {
	if p == nil {
		return
	}
	p.mu.Lock()
	saver := p.autosaver
	p.preserveAutosaveOnClose = true
	p.mu.Unlock()

	if saver != nil {
		doc := p.BuildDocument()
		if doc.HasContent() {
			saver.Schedule(doc)
			_ = saver.Flush()
		}
	}
}

// Close flushes/preserves or clears autosave state before shutting down workers.
func (p *ProjectSession) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	saver := p.autosaver
	preserve := p.preserveAutosaveOnClose
	p.suppressAutosave = true
	p.mu.Unlock()

	if saver != nil {
		if preserve {
			_ = saver.Close(true)
		} else {
			_ = saver.Clear()
			_ = saver.Close(false)
		}
	}
}

func (p *ProjectSession) invalidate() {
	if p != nil && p.onInvalidate != nil {
		p.onInvalidate()
	}
}

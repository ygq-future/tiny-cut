package ui

import (
	mygoui "github.com/egoist/mygo/ui"
	"maps"
	"math"
	"sync"
	"time"
	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

const (
	timelineZoomButtonFactor        = 1.25
	timelineWheelZoomBase           = 1.18
	timelineScrollbarMinPx          = 28
	timelineScrubAutoScrollZonePx   = 42.0
	timelineScrubAutoScrollMinSpeed = 160.0
	timelineScrubAutoScrollMaxSpeed = 900.0
	timelineScrubAutoScrollMaxDt    = 50 * time.Millisecond
)

type mediaDragPayload struct {
	AssetIDs []string
}

type timelineAssetMeta struct {
	effectivePath string
	duration      time.Duration
	hasAudio      bool
	missing       bool
}

type timelineEditOpts struct {
	now              time.Time
	animate          bool
	recordHistory    bool
	fitOnFirstInsert bool
	clampScroll      bool
	resetAutoFollow  bool
}

// timelineRenderFrame is an immutable per-frame snapshot consumed by pure view drawing routines.
type timelineRenderFrame struct {
	pal               theme.Palette
	lang              i18n.Language
	now               time.Time
	instant           bool
	clips             []timeline.Clip
	total             time.Duration
	playhead          time.Duration
	vp                timeline.Viewport
	selected          map[string]bool
	assetMeta         map[string]timelineAssetMeta
	services          mygoui.Services
	dragActive        bool
	dragSlot          timeline.InsertSlot
	splitPoints       []timeline.SplitPoint
	trim              trimDragState
	lastTrimHUD       TrimHUDState
	reorder           reorderDragState
	hoverClipID       string
	hoverEdge         trimEdge
	hoverSplit        timeline.SplitPoint
	hasHoverSplit     bool
	lastHoverSplit    timeline.SplitPoint
	hasLastHoverSplit bool
	contextSplit      timeline.SplitPoint
	hasContextSplit   bool
	lastInsertLocalX  float32
	hasLastInsertX    bool
	clipAnims         map[string]clipVisualAnim
	exitingClips      []exitingClipAnim
	splitPulse        splitPulseAnim
	splitNudge        float32
	splitAlpha        float32
	insertAlpha       float32
	trimHUDAlpha      float32
	trimHoverAlpha    float32
	splitHoverAlpha   float32
	reorderLift       float32
	makeWayAlpha      float32
	hasDynamicLayer   bool
}

// TimelineConfig configures a TimelineState controller.
type TimelineConfig struct {
	Pool               *media.Pool
	CacheDir           string
	GetBinaries        func() media.Binaries
	FilmstripExtract   media.FilmstripExtractFunc
	WaveformExtract    media.WaveformExtractFunc
	OnClipsChanged     func()
	OnTrackInteracted  func()
	OnScrubStart       func(t time.Duration, at time.Time)
	OnScrubMove        func(t time.Duration, at time.Time)
	OnScrubEnd         func(t time.Duration, at time.Time)
	OnTrimPreviewStart func(assetID string, sourceTime time.Duration, now time.Time)
	OnTrimPreviewMove  func(assetID string, sourceTime time.Duration, now time.Time)
	OnTrimPreviewEnd   func(now time.Time)
	OnRestoreMedia     func(assets []media.Asset, selectedIDs []string, activeID string)
	OnRemoveMedia      func(assetIDs []string)
	OnOpenExport       func()
	OnPlayheadChanged  func(playhead time.Duration)
	OnViewportChanged  func()
	GetTargetFPS       func() int
	OnTargetFPSChanged func(fps int)
}

// TimelineState coordinates the single magnetic timeline domain model,
// GPU viewport zoom/scroll animations, playhead scrubbing, and async filmstrips.
type TimelineState struct {
	track              *timeline.Timeline
	pool               *media.Pool
	media              *timelineMediaCache
	history            *timeline.History[timelineHistoryEntry]
	onClipsChanged     func()
	onTrackInteracted  func()
	onScrubStart       func(t time.Duration, at time.Time)
	onScrubMove        func(t time.Duration, at time.Time)
	onScrubEnd         func(t time.Duration, at time.Time)
	onTrimPreviewStart func(assetID string, sourceTime time.Duration, now time.Time)
	onTrimPreviewMove  func(assetID string, sourceTime time.Duration, now time.Time)
	onTrimPreviewEnd   func(now time.Time)
	onRestoreMedia     func(assets []media.Asset, selectedIDs []string, activeID string)
	onRemoveMedia      func(assetIDs []string)
	onOpenExport       func()
	onPlayheadChanged  func(playhead time.Duration)
	onViewportChanged  func()
	getTargetFPS       func() int
	onTargetFPSChanged func(fps int)

	mu                sync.Mutex
	targetVP          timeline.Viewport
	displayVP         timeline.Viewport
	fitToggleActive   bool
	fitPrevPPS        float64
	fitPrevScrollX    float64
	animActive        bool
	animStart         time.Time
	animDur           time.Duration
	animFromPPS       float64
	animToPPS         float64
	animFromScrollX   float64
	animToScrollX     float64
	animAnchored      bool
	animAnchorX       float64
	animAnchorTimeSec float64

	deleteEnabled         bool
	autoFollowPaused      bool
	scrubbing             bool
	scrubPointerX         float64
	scrubAutoScrolling    bool
	lastScrubAutoScrollAt time.Time
	scrubViewportDirty    bool
	scrollbarDragging     bool
	scrollbarGrabOffset   float32
	dragInsertActive      bool
	dragInsertSlot        timeline.InsertSlot
	lastDragLocalX        float64
	lastHeldMods          mygoui.Modifiers
	services              mygoui.Services

	clipAnims         map[string]clipVisualAnim
	exitingClips      []exitingClipAnim
	splitPulse        splitPulseAnim
	trim              trimDragState
	reorder           reorderDragState
	hoverClipID       string
	hoverEdge         trimEdge
	hoverSplit        timeline.SplitPoint
	hasHoverSplit     bool
	lastHoverSplit    timeline.SplitPoint
	hasLastHoverSplit bool
	pendingSplit      splitClickState
	contextMenu       timelineContextMenuState
	selectionAnchorID string
	insertLineAnim    floatAnim
	trimHUDAnim       floatAnim
	trimHoverAnim     floatAnim
	splitHoverAnim    floatAnim
	reorderLiftAnim   floatAnim
	makeWayAnim       floatAnim
	lastInsertLocalX  float32
	hasLastInsertX    bool
	lastTrimHUD       TrimHUDState
	lastLaneTop       float32
	lastClipH         float32
	lastCanvasBounds  mygoui.Rect
}

// NewTimelineState creates a TimelineState wired to cfg.Pool and a bounded FilmstripManager.
func NewTimelineState(cfg TimelineConfig) *TimelineState {
	vp := timeline.NewViewport(800)
	s := &TimelineState{
		track:              timeline.New(),
		pool:               cfg.Pool,
		history:            timeline.NewHistory[timelineHistoryEntry](timeline.DefaultHistoryLimit),
		onClipsChanged:     cfg.OnClipsChanged,
		onTrackInteracted:  cfg.OnTrackInteracted,
		onScrubStart:       cfg.OnScrubStart,
		onScrubMove:        cfg.OnScrubMove,
		onScrubEnd:         cfg.OnScrubEnd,
		onTrimPreviewStart: cfg.OnTrimPreviewStart,
		onTrimPreviewMove:  cfg.OnTrimPreviewMove,
		onTrimPreviewEnd:   cfg.OnTrimPreviewEnd,
		onRestoreMedia:     cfg.OnRestoreMedia,
		onRemoveMedia:      cfg.OnRemoveMedia,
		onOpenExport:       cfg.OnOpenExport,
		onPlayheadChanged:  cfg.OnPlayheadChanged,
		onViewportChanged:  cfg.OnViewportChanged,
		getTargetFPS:       cfg.GetTargetFPS,
		onTargetFPSChanged: cfg.OnTargetFPSChanged,
		deleteEnabled:      true,
		targetVP:           vp,
		displayVP:          vp,
		clipAnims:          make(map[string]clipVisualAnim),
	}

	getBins := cfg.GetBinaries
	if getBins == nil && cfg.Pool != nil {
		getBins = func() media.Binaries { return media.Binaries{} }
	}
	s.media = newTimelineMediaCache(timelineMediaCacheOptions{
		CacheDir:         cfg.CacheDir,
		GetBinaries:      getBins,
		FilmstripExtract: cfg.FilmstripExtract,
		WaveformExtract:  cfg.WaveformExtract,
		OnInvalidate:     s.invalidate,
	})
	return s
}

func (s *TimelineState) commitEdit(opts timelineEditOpts, mutate func() (selectionAnchor string, ok bool)) bool {
	var before timeline.Snapshot
	if opts.recordHistory {
		before = s.track.Snapshot()
	}
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, opts.now)
	s.mu.Unlock()

	anchorID, ok := mutate()
	if !ok {
		return false
	}
	if opts.recordHistory {
		after := s.track.Snapshot()
		s.history.Push(timelineHistoryEntry{Before: before, After: after})
	}

	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	vpChanged := false
	s.mu.Lock()
	if opts.fitOnFirstInsert {
		vpChanged = s.syncViewportAfterInsertLocked(len(prevClips), total)
	} else if opts.clampScroll {
		s.targetVP.ClampScroll(total)
		s.displayVP.ClampScroll(total)
	}
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, opts.now, opts.animate)
	if anchorID != "" {
		s.selectionAnchorID = anchorID
	}
	if opts.resetAutoFollow {
		s.autoFollowPaused = false
	}
	s.mu.Unlock()

	if vpChanged {
		s.notifyViewportChanged()
	}
	s.notifyClipsChanged()
	return true
}

func (s *TimelineState) restoreHistorySnapshot(snap timeline.Snapshot, now time.Time, animate bool) {
	prevClips := s.track.Clips()
	curPlayhead := s.track.Playhead()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	snap.Playhead = curPlayhead
	s.track.Restore(snap)
	newPlayhead := s.track.Playhead()
	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.targetVP.ClampScroll(total)
	s.displayVP.ClampScroll(total)
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
	s.autoFollowPaused = false
	s.mu.Unlock()

	if newPlayhead != curPlayhead {
		s.notifyPlayheadChanged(newPlayhead)
	}
	s.notifyClipsChanged()
}

// Clips returns a value-copied slice of clips in timeline order.
func (s *TimelineState) Clips() []timeline.Clip {
	return s.track.Clips()
}

// ClipCount returns the number of clips currently on the timeline.
func (s *TimelineState) ClipCount() int {
	return s.track.ClipCount()
}

// TotalDuration returns the total gapless duration of the timeline.
func (s *TimelineState) TotalDuration() time.Duration {
	return s.track.TotalDuration()
}

// Playhead returns the current playhead timestamp on the timeline.
func (s *TimelineState) Playhead() time.Duration {
	return s.track.Playhead()
}

// MapTimelineToClip resolves a timeline timestamp onto its corresponding clip and source timestamp.
func (s *TimelineState) MapTimelineToClip(t time.Duration) (timeline.ClipLocation, bool) {
	return s.track.MapTimelineToClip(t)
}

// AssetRefCounts returns the number of timeline clips referencing each AssetID.
func (s *TimelineState) AssetRefCounts() map[string]int {
	return s.track.AssetRefCounts()
}

// SelectedClipIDs returns selected clip IDs in timeline order.
func (s *TimelineState) SelectedClipIDs() []string {
	return s.track.SelectedClipIDs()
}

// SelectAll selects all clips currently on the timeline and ensures a valid selection anchor.
func (s *TimelineState) SelectAll() int {
	n := s.track.SelectAll()
	if n > 0 {
		clips := s.track.Clips()
		s.mu.Lock()
		anchorValid := false
		if s.selectionAnchorID != "" {
			for _, c := range clips {
				if c.ID == s.selectionAnchorID {
					anchorValid = true
					break
				}
			}
		}
		if !anchorValid && len(clips) > 0 {
			s.selectionAnchorID = clips[0].ID
		}
		s.mu.Unlock()
	}
	s.invalidate()
	return n
}

// ClearSelection deselects all timeline clips and clears the range selection anchor.
func (s *TimelineState) ClearSelection() {
	s.track.ClearSelection()
	s.mu.Lock()
	s.selectionAnchorID = ""
	s.mu.Unlock()
	s.invalidate()
}

// Viewport returns a snapshot of the authoritative target viewport.
func (s *TimelineState) Viewport() timeline.Viewport {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.targetVP
}

// DisplayViewport returns a snapshot of the currently rendered (animated) viewport.
func (s *TimelineState) DisplayViewport() timeline.Viewport {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.displayVP
}

// TrackLaneVerticalSpan returns the latest rendered timeline canvas bounds and
// the local vertical position/height of the clip lane within that canvas.
func (s *TimelineState) TrackLaneVerticalSpan() (canvasBounds mygoui.Rect, laneTop, clipH float32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastCanvasBounds, s.lastLaneTop, s.lastClipH
}

// IsFitToggleActive reports whether the Fit button is currently in overview-toggle state
// with a saved local viewport ready to restore on the next Fit press.
func (s *TimelineState) IsFitToggleActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fitToggleActive
}

// DragInsertPreview reports whether a media drag is hovering the track and its target slot.
func (s *TimelineState) DragInsertPreview() (bool, timeline.InsertSlot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dragInsertActive, s.dragInsertSlot
}

// Track returns the underlying domain timeline model shared with preview playback.
func (s *TimelineState) Track() *timeline.Timeline {
	return s.track
}

// Snapshot returns a point-in-time copy of timeline clips, selection, and playhead.
func (s *TimelineState) Snapshot() timeline.Snapshot {
	return s.track.Snapshot()
}

// SetDeleteEnabled controls whether Delete/Backspace shortcuts act on timeline selection.
func (s *TimelineState) SetDeleteEnabled(enabled bool) {
	s.mu.Lock()
	s.deleteEnabled = enabled
	s.mu.Unlock()
}

// CanUndo reports whether at least one undo entry is available.
func (s *TimelineState) CanUndo() bool {
	return s.history.CanUndo()
}

// CanRedo reports whether at least one redo entry is available.
func (s *TimelineState) CanRedo() bool {
	return s.history.CanRedo()
}

// UndoLen returns the number of entries in the undo stack.
func (s *TimelineState) UndoLen() int {
	return s.history.UndoLen()
}

// RedoLen returns the number of entries in the redo stack.
func (s *TimelineState) RedoLen() int {
	return s.history.RedoLen()
}

// TrimHUD returns the current trim HUD state.
func (s *TimelineState) TrimHUD() TrimHUDState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trim.active {
		return TrimHUDState{
			Active:     true,
			ClipID:     s.trim.clipID,
			IsRight:    s.trim.edge == trimEdgeRight,
			SourceTime: s.trim.lastSource,
			Delta:      s.trim.lastDelta,
			AnchorX:    s.trim.hudAnchorX,
		}
	}
	hud := s.lastTrimHUD
	hud.Active = false
	return hud
}

// AutoFollowPaused reports whether manual scrolling has temporarily paused playhead auto-follow.
func (s *TimelineState) AutoFollowPaused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.autoFollowPaused
}

// ResumeAutoFollow re-enables playhead auto-follow (e.g. when playback starts/resumes).
func (s *TimelineState) ResumeAutoFollow() {
	s.mu.Lock()
	s.autoFollowPaused = false
	s.mu.Unlock()
}

func (s *TimelineState) waveformPathRebuilds() uint64 {
	return s.media.WaveformPathRebuilds()
}

// ActiveFilmstripPaths returns all filmstrip cache paths currently referenced in memory.
func (s *TimelineState) ActiveFilmstripPaths() []string {
	return s.media.ActiveFilmstripPaths()
}

// InvalidateFilmstrip removes cached filmstrip data for videoPath so it re-extracts on next paint.
func (s *TimelineState) InvalidateFilmstrip(videoPath string) {
	s.media.InvalidateFilmstrip(videoPath)
	s.invalidate()
}

// ResetFilmstripCache clears both decoded GPU bitmaps and in-memory filmstrip entries.
func (s *TimelineState) ResetFilmstripCache() {
	s.media.ResetFilmstripCache()
	s.invalidate()
}

// ActiveWaveformPaths returns all waveform cache paths currently referenced in memory.
func (s *TimelineState) ActiveWaveformPaths() []string {
	return s.media.ActiveWaveformPaths()
}

// InvalidateWaveform removes cached waveform data for videoPath so it re-extracts on next paint.
func (s *TimelineState) InvalidateWaveform(videoPath string) {
	s.media.InvalidateWaveform(videoPath)
	s.invalidate()
}

// ResetWaveformCache clears in-memory waveform entries so waveforms re-extract on next paint.
func (s *TimelineState) ResetWaveformCache() {
	s.media.ResetWaveformCache()
	s.invalidate()
}

// Close shuts down background filmstrip/waveform extraction and bitmap decode workers cleanly.
func (s *TimelineState) Close() {
	s.media.Close()
}

func (s *TimelineState) activeClipAnimCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clipAnims)
}

func (s *TimelineState) hasDecodedFilmstrip(stripPath string) bool {
	return s.media.HasDecodedFilmstrip(stripPath)
}

func (s *TimelineState) decodedFilmstripCount() int {
	return s.media.DecodedFilmstripCount()
}

func (s *TimelineState) setFrameInputContext(services mygoui.Services, mods mygoui.Modifiers) {
	s.mu.Lock()
	s.services = services
	s.lastHeldMods = mods
	s.mu.Unlock()
}

func (s *TimelineState) setCanvasLayout(bounds mygoui.Rect, laneTop, clipH float32) {
	s.mu.Lock()
	s.lastCanvasBounds = bounds
	s.lastLaneTop = laneTop
	s.lastClipH = clipH
	s.mu.Unlock()
}

func (s *TimelineState) shortcutGuardState() (deleteEnabled, gestureActive bool) {
	s.mu.Lock()
	deleteEnabled = s.deleteEnabled
	gestureActive = s.trim.active || s.reorder.active || s.reorder.pending || s.pendingSplit.pending
	s.mu.Unlock()
	return deleteEnabled, gestureActive
}

func (s *TimelineState) snapshotRenderFrame(
	pal theme.Palette,
	lang i18n.Language,
	now time.Time,
	instant bool,
	clips []timeline.Clip,
	total time.Duration,
	playhead time.Duration,
	vp timeline.Viewport,
	selected map[string]bool,
	assetMeta map[string]timelineAssetMeta,
	services mygoui.Services,
) timelineRenderFrame {
	splitPoints := s.track.SplitPoints()

	s.mu.Lock()
	var clipAnimCopy map[string]clipVisualAnim
	if len(s.clipAnims) > 0 {
		clipAnimCopy = make(map[string]clipVisualAnim, len(s.clipAnims))
		maps.Copy(clipAnimCopy, s.clipAnims)
	}
	exitingCopy := append([]exitingClipAnim(nil), s.exitingClips...)
	frame := timelineRenderFrame{
		pal:               pal,
		lang:              lang,
		now:               now,
		instant:           instant,
		clips:             clips,
		splitPoints:       splitPoints,
		total:             total,
		playhead:          playhead,
		vp:                vp,
		selected:          selected,
		assetMeta:         assetMeta,
		services:          services,
		dragActive:        s.dragInsertActive,
		dragSlot:          s.dragInsertSlot,
		trim:              s.trim,
		lastTrimHUD:       s.lastTrimHUD,
		reorder:           s.reorder,
		hoverClipID:       s.hoverClipID,
		hoverEdge:         s.hoverEdge,
		hoverSplit:        s.hoverSplit,
		hasHoverSplit:     s.hasHoverSplit,
		lastHoverSplit:    s.lastHoverSplit,
		hasLastHoverSplit: s.hasLastHoverSplit,
		contextSplit:      s.contextMenu.split,
		hasContextSplit:   s.contextMenu.open && s.contextMenu.hasSplit,
		lastInsertLocalX:  s.lastInsertLocalX,
		hasLastInsertX:    s.hasLastInsertX,
		clipAnims:         clipAnimCopy,
		exitingClips:      exitingCopy,
		splitPulse:        s.splitPulse,
		insertAlpha:       s.insertLineAnim.cur,
		trimHUDAlpha:      s.trimHUDAnim.cur,
		trimHoverAlpha:    s.trimHoverAnim.cur,
		splitHoverAlpha:   s.splitHoverAnim.cur,
		reorderLift:       s.reorderLiftAnim.cur,
		makeWayAlpha:      s.makeWayAnim.cur,
		hasDynamicLayer: s.animActive ||
			len(s.clipAnims) > 0 ||
			len(s.exitingClips) > 0 ||
			s.splitPulse.active ||
			s.trim.active ||
			s.reorder.active ||
			s.dragInsertActive ||
			s.insertLineAnim.cur > 0.01 ||
			s.splitHoverAnim.cur > 0.01 ||
			s.reorderLiftAnim.cur > 0.01 ||
			s.makeWayAnim.cur > 0.01,
	}
	s.mu.Unlock()

	if frame.splitPulse.active && frame.splitPulse.dur > 0 && !now.IsZero() {
		u := float64(now.Sub(frame.splitPulse.start)) / float64(frame.splitPulse.dur)
		if u >= 0 && u < 1 {
			eased := easeOutCubic(u)
			frame.splitAlpha = float32(1 - eased)
			frame.splitNudge = float32(timelineSplitNudgePx * math.Sin(u*math.Pi))
		}
	}
	return frame
}

func (s *TimelineState) contextMenuSnapshot() timelineContextMenuState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.contextMenu
}

func (s *TimelineState) closeContextMenu() {
	s.mu.Lock()
	wasOpen := s.contextMenu.open
	s.contextMenu = timelineContextMenuState{}
	s.mu.Unlock()
	if wasOpen {
		s.invalidate()
	}
}

func (s *TimelineState) notifyClipsChanged() {
	if s.onClipsChanged != nil {
		s.onClipsChanged()
	}
	s.invalidate()
}

func (s *TimelineState) notifyPlayheadChanged(playhead time.Duration) {
	if s.onPlayheadChanged != nil {
		s.onPlayheadChanged(playhead)
	}
}

func (s *TimelineState) notifyViewportChanged() {
	if s.onViewportChanged != nil {
		s.onViewportChanged()
	}
}

func (s *TimelineState) invalidate() {
	s.mu.Lock()
	svc := s.services
	s.mu.Unlock()
	svc.Invalidate()
}

func snapshotTimelineAssetMeta(pool *media.Pool, clips []timeline.Clip) map[string]timelineAssetMeta {
	if pool == nil || len(clips) == 0 {
		return nil
	}
	out := make(map[string]timelineAssetMeta, len(clips))
	for _, clip := range clips {
		if _, seen := out[clip.AssetID]; seen {
			continue
		}
		a, ok := pool.AssetByID(clip.AssetID)
		if !ok || a.IsMissing() {
			out[clip.AssetID] = timelineAssetMeta{missing: true}
			continue
		}
		if a.Probe.Duration <= 0 {
			out[clip.AssetID] = timelineAssetMeta{}
			continue
		}
		out[clip.AssetID] = timelineAssetMeta{
			effectivePath: a.EffectivePath(),
			duration:      a.Probe.Duration,
			hasAudio:      a.Probe.HasAudio,
		}
	}
	return out
}

func assetEligibleForTimeline(a media.Asset) bool {
	return a.Status != media.HealthPending && a.Status != media.HealthError && a.Probe.Duration > 0
}

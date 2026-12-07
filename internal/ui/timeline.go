package ui

import (
	"maps"
	"math"
	"sync"
	"time"

	mygoui "github.com/egoist/mygo/ui"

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

func (s *TimelineState) clearFitToggleLocked() {
	s.fitToggleActive = false
	s.fitPrevPPS = 0
	s.fitPrevScrollX = 0
}

func (s *TimelineState) applyViewportTransitionLocked(fromPPS, fromScrollX float64, dur time.Duration, now time.Time, animate bool) {
	if !animate || now.IsZero() {
		s.displayVP = s.targetVP
		s.animActive = false
		return
	}
	s.animActive = true
	s.animStart = now
	s.animDur = dur
	s.animFromPPS = fromPPS
	s.animToPPS = s.targetVP.PixelsPerSecond
	s.animFromScrollX = fromScrollX
	s.animToScrollX = s.targetVP.ScrollX
	s.animAnchored = false
}

func (s *TimelineState) syncViewportAfterInsertLocked(prevCount int, total time.Duration) bool {
	s.clearFitToggleLocked()
	if prevCount != 0 || total <= 0 {
		return false
	}
	s.targetVP.FitInitial(total)
	s.displayVP = s.targetVP
	s.animActive = false
	return true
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

// EnsurePlayheadVisible smoothly scrolls the timeline viewport when playhead nears the edges.
func (s *TimelineState) EnsurePlayheadVisible(playhead time.Duration, now time.Time, animate bool) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	if s.autoFollowPaused || s.scrubbing || s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return
	}
	if s.targetVP.Width <= 0 || total <= 0 {
		s.mu.Unlock()
		return
	}
	px := s.targetVP.TimeToX(playhead)
	rightTrigger := s.targetVP.Width * 0.92
	if s.targetVP.Width < 250 {
		rightTrigger = max(s.targetVP.Width-20, 0)
	}
	if px >= 0 && px <= rightTrigger {
		s.mu.Unlock()
		return
	}
	desiredScroll := playhead.Seconds()*timeline.ClampPPS(s.targetVP.PixelsPerSecond) - s.targetVP.Width*0.15
	maxScroll := s.targetVP.MaxScrollX(total)
	if desiredScroll < 0 {
		desiredScroll = 0
	} else if desiredScroll > maxScroll {
		desiredScroll = maxScroll
	}
	if math.Abs(desiredScroll-s.targetVP.ScrollX) < 1 {
		s.mu.Unlock()
		return
	}
	s.targetVP.ScrollX = desiredScroll
	if !animate || now.IsZero() {
		s.displayVP = s.targetVP
		s.animActive = false
	} else {
		s.animActive = true
		s.animStart = now
		s.animDur = theme.Motion.Smooth
		s.animFromPPS = s.targetVP.PixelsPerSecond
		s.animToPPS = s.targetVP.PixelsPerSecond
		s.animFromScrollX = s.displayVP.ScrollX
		s.animToScrollX = desiredScroll
		s.animAnchored = false
	}
	s.mu.Unlock()
	s.invalidate()
}

// AppendAsset appends a single ready asset from the media pool onto the end of the timeline.
func (s *TimelineState) AppendAsset(assetID string) bool {
	if s.pool == nil || assetID == "" {
		return false
	}
	a, ok := s.pool.AssetByID(assetID)
	if !ok || !assetEligibleForTimeline(a) {
		return false
	}
	return s.commitEdit(timelineEditOpts{
		now:              time.Now(),
		animate:          true,
		recordHistory:    true,
		fitOnFirstInsert: true,
		resetAutoFollow:  true,
	}, func() (string, bool) {
		inserted := s.track.Append(timeline.ClipInput{
			AssetID:        a.ID,
			Name:           a.Name,
			SourceDuration: a.Probe.Duration,
		})
		if len(inserted) == 0 {
			return "", false
		}
		s.track.SelectClip(inserted[0].ID, false)
		return inserted[0].ID, true
	})
}

// InsertAssetsAt inserts one or more ready pool assets contiguously at index.
func (s *TimelineState) InsertAssetsAt(index int, assetIDs []string) int {
	if s.pool == nil || len(assetIDs) == 0 {
		return 0
	}
	inputs := make([]timeline.ClipInput, 0, len(assetIDs))
	for _, id := range assetIDs {
		a, ok := s.pool.AssetByID(id)
		if !ok || !assetEligibleForTimeline(a) {
			continue
		}
		inputs = append(inputs, timeline.ClipInput{
			AssetID:        a.ID,
			Name:           a.Name,
			SourceDuration: a.Probe.Duration,
		})
	}
	if len(inputs) == 0 {
		return 0
	}
	insertedCount := 0
	s.commitEdit(timelineEditOpts{
		now:              time.Now(),
		animate:          true,
		recordHistory:    true,
		fitOnFirstInsert: true,
		resetAutoFollow:  true,
	}, func() (string, bool) {
		inserted := s.track.InsertAt(index, inputs...)
		if len(inserted) == 0 {
			return "", false
		}
		s.track.SelectClip(inserted[0].ID, false)
		for _, c := range inserted[1:] {
			s.track.SelectClip(c.ID, true)
		}
		insertedCount = len(inserted)
		return inserted[0].ID, true
	})
	return insertedCount
}

// RemoveByAssetIDs removes every timeline clip referencing any ID in assetIDs.
func (s *TimelineState) RemoveByAssetIDs(assetIDs []string) int {
	removed := 0
	s.commitEdit(timelineEditOpts{
		now:           time.Now(),
		animate:       true,
		recordHistory: true,
		clampScroll:   true,
	}, func() (string, bool) {
		removed = s.track.RemoveByAssetIDs(assetIDs)
		return "", removed > 0
	})
	return removed
}

// RemoveByAssetIDsNoHistory removes clips referencing assetIDs with smooth reflow without pushing undo history.
func (s *TimelineState) RemoveByAssetIDsNoHistory(assetIDs []string, now time.Time, animate bool) int {
	removed := 0
	s.commitEdit(timelineEditOpts{
		now:           now,
		animate:       animate,
		recordHistory: false,
		clampScroll:   true,
	}, func() (string, bool) {
		removed = s.track.RemoveByAssetIDs(assetIDs)
		return "", removed > 0
	})
	return removed
}

// RecordMediaRemoval pushes a single atomic undo entry combining media pool asset removal and timeline removal.
func (s *TimelineState) RecordMediaRemoval(
	beforeTL, afterTL timeline.Snapshot,
	removedAssets []media.Asset,
	mediaSelBefore []string,
	mediaActiveBefore string,
) {
	s.history.Push(timelineHistoryEntry{
		Before:              beforeTL,
		After:               afterTL,
		RemovedAssets:       append([]media.Asset(nil), removedAssets...),
		MediaSelectedBefore: append([]string(nil), mediaSelBefore...),
		MediaActiveBefore:   mediaActiveBefore,
	})
}

// TrimClipLeft updates a clip's SourceIn and records an undo entry.
func (s *TimelineState) TrimClipLeft(clipID string, newSourceIn time.Duration, now time.Time, animate bool) bool {
	return s.commitEdit(timelineEditOpts{
		now:           now,
		animate:       animate,
		recordHistory: true,
		clampScroll:   true,
	}, func() (string, bool) {
		_, ok := s.track.TrimLeft(clipID, newSourceIn)
		return "", ok
	})
}

// TrimClipRight updates a clip's SourceOut and records an undo entry.
func (s *TimelineState) TrimClipRight(clipID string, newSourceOut time.Duration, now time.Time, animate bool) bool {
	return s.commitEdit(timelineEditOpts{
		now:           now,
		animate:       animate,
		recordHistory: true,
		clampScroll:   true,
	}, func() (string, bool) {
		_, ok := s.track.TrimRight(clipID, newSourceOut)
		return "", ok
	})
}

// SplitAtPlayhead splits the clip under the playhead and triggers a subtle split seam pulse.
func (s *TimelineState) SplitAtPlayhead(now time.Time, animate bool) bool {
	return s.splitAt(s.track.Playhead(), now, animate, false)
}

// SplitAtTime splits the clip spanning timeline timestamp t and moves the playhead to t.
func (s *TimelineState) SplitAtTime(t time.Duration, now time.Time, animate bool) bool {
	return s.splitAt(t, now, animate, true)
}

func (s *TimelineState) splitAt(t time.Duration, now time.Time, animate, notifyPlayhead bool) bool {
	before := s.track.Snapshot()
	left, right, ok := s.track.SplitAt(t)
	if !ok {
		return false
	}
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	s.mu.Lock()
	s.selectionAnchorID = right.ID
	s.contextMenu = timelineContextMenuState{}
	if animate && !now.IsZero() {
		s.splitPulse = splitPulseAnim{
			active:  true,
			cutTime: t,
			leftID:  left.ID,
			rightID: right.ID,
			start:   now,
			dur:     theme.Motion.Smooth,
		}
	}
	s.mu.Unlock()

	if notifyPlayhead {
		s.notifyPlayheadChanged(s.track.Playhead())
	}
	s.notifyClipsChanged()
	return true
}

// DeleteSplitPoint removes the contiguous split boundary between leftClipID and rightClipID,
// merging both adjacent clips into one clip and recording an undo entry.
func (s *TimelineState) DeleteSplitPoint(leftClipID, rightClipID string, now time.Time, animate bool) bool {
	sp, ok := s.track.SplitPointBetween(leftClipID, rightClipID)
	if !ok {
		return false
	}
	before := s.track.Snapshot()
	merged, ok := s.track.DeleteSplitPoint(leftClipID, rightClipID)
	if !ok {
		return false
	}
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	s.mu.Lock()
	delete(s.clipAnims, leftClipID)
	delete(s.clipAnims, rightClipID)
	if s.selectionAnchorID == rightClipID {
		s.selectionAnchorID = merged.ID
	}
	s.hasHoverSplit = false
	s.hoverSplit = timeline.SplitPoint{}
	s.splitHoverAnim.setTarget(0, now, theme.Motion.Fast, animate)
	s.pendingSplit = splitClickState{}
	s.contextMenu = timelineContextMenuState{}
	if animate && !now.IsZero() {
		s.splitPulse = splitPulseAnim{
			active:  true,
			cutTime: sp.Time,
			start:   now,
			dur:     theme.Motion.Smooth,
		}
	}
	s.mu.Unlock()

	s.notifyClipsChanged()
	return true
}

// DeleteSplitAtPlayhead removes the contiguous split boundary under the current playhead.
func (s *TimelineState) DeleteSplitAtPlayhead(now time.Time, animate bool) bool {
	sp, ok := s.track.FindSplitPointAt(s.track.Playhead(), 0)
	if !ok {
		return false
	}
	return s.DeleteSplitPoint(sp.LeftClipID, sp.RightClipID, now, animate)
}

// RippleTrimLeftAtPlayhead trims the start of the clip at playhead up to playhead.
func (s *TimelineState) RippleTrimLeftAtPlayhead(now time.Time, animate bool) bool {
	ok := s.commitEdit(timelineEditOpts{
		now:             now,
		animate:         animate,
		recordHistory:   true,
		clampScroll:     true,
		resetAutoFollow: true,
	}, func() (string, bool) {
		_, trimmed := s.track.RippleTrimLeftAtPlayhead()
		return "", trimmed
	})
	if ok {
		s.EnsurePlayheadVisible(s.track.Playhead(), now, animate)
	}
	return ok
}

// RippleTrimRightAtPlayhead trims the end of the clip at playhead down to playhead.
func (s *TimelineState) RippleTrimRightAtPlayhead(now time.Time, animate bool) bool {
	ok := s.commitEdit(timelineEditOpts{
		now:             now,
		animate:         animate,
		recordHistory:   true,
		clampScroll:     true,
		resetAutoFollow: true,
	}, func() (string, bool) {
		_, trimmed := s.track.RippleTrimRightAtPlayhead()
		return "", trimmed
	})
	if ok {
		s.EnsurePlayheadVisible(s.track.Playhead(), now, animate)
	}
	return ok
}

// DeleteSelected removes all currently selected clips with smooth reflow and records an undo entry.
func (s *TimelineState) DeleteSelected(now time.Time, animate bool) int {
	removed := 0
	s.commitEdit(timelineEditOpts{
		now:           now,
		animate:       animate,
		recordHistory: true,
		clampScroll:   true,
	}, func() (string, bool) {
		removed = s.track.DeleteSelected()
		return "", removed > 0
	})
	return removed
}

// MoveClip reorders clipID to destIndex with smooth reflow and records an undo entry.
func (s *TimelineState) MoveClip(clipID string, destIndex int, now time.Time, animate bool) bool {
	return s.commitEdit(timelineEditOpts{
		now:           now,
		animate:       animate,
		recordHistory: true,
	}, func() (string, bool) {
		return "", s.track.MoveClip(clipID, destIndex)
	})
}

// Undo reverts the most recent timeline or combined media-removal action.
func (s *TimelineState) Undo(now time.Time, animate bool) bool {
	s.mu.Lock()
	dragging := s.trim.active || s.reorder.active
	s.mu.Unlock()
	if dragging {
		return false
	}
	entry, ok := s.history.Undo()
	if !ok {
		return false
	}
	if len(entry.RemovedAssets) > 0 && s.onRestoreMedia != nil {
		s.onRestoreMedia(entry.RemovedAssets, entry.MediaSelectedBefore, entry.MediaActiveBefore)
	}
	s.restoreHistorySnapshot(entry.Before, now, animate)
	return true
}

// Redo re-applies the most recently undone timeline or combined media-removal action.
func (s *TimelineState) Redo(now time.Time, animate bool) bool {
	s.mu.Lock()
	dragging := s.trim.active || s.reorder.active
	s.mu.Unlock()
	if dragging {
		return false
	}
	entry, ok := s.history.Redo()
	if !ok {
		return false
	}
	if len(entry.RemovedAssets) > 0 && s.onRemoveMedia != nil {
		ids := make([]string, len(entry.RemovedAssets))
		for i, a := range entry.RemovedAssets {
			ids[i] = a.ID
		}
		s.onRemoveMedia(ids)
	}
	s.restoreHistorySnapshot(entry.After, now, animate)
	return true
}

// ZoomAt zooms the timeline viewport around local canvas coordinate anchorX.
func (s *TimelineState) ZoomAt(anchorX, factor float64, now time.Time, animate bool) {
	total := s.track.TotalDuration()

	s.mu.Lock()
	if s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return
	}
	s.clearFitToggleLocked()
	fromPPS := s.displayVP.PixelsPerSecond
	fromScrollX := s.displayVP.ScrollX
	var anchorTimeSec float64
	if s.animActive {
		if factor <= 0 || math.IsNaN(factor) || math.IsInf(factor, 0) {
			factor = 1
		}
		curPPS := timeline.ClampPPS(fromPPS)
		anchorTimeSec = max((anchorX+fromScrollX)/curPPS, 0)
		newPPS := timeline.ClampPPS(s.targetVP.PixelsPerSecond * factor)
		s.targetVP.PixelsPerSecond = newPPS
		s.targetVP.ScrollX = anchorTimeSec*newPPS - anchorX
		s.targetVP.ClampScroll(total)
	} else {
		anchorTimeSec = s.targetVP.ZoomAt(anchorX, factor, total)
	}
	if !animate || now.IsZero() {
		s.displayVP = s.targetVP
		s.animActive = false
	} else {
		s.animActive = true
		s.animStart = now
		s.animDur = theme.Motion.Fast
		s.animFromPPS = fromPPS
		s.animToPPS = s.targetVP.PixelsPerSecond
		s.animFromScrollX = fromScrollX
		s.animToScrollX = s.targetVP.ScrollX
		s.animAnchored = true
		s.animAnchorX = anchorX
		s.animAnchorTimeSec = anchorTimeSec
	}
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

// ZoomByCenter zooms the timeline around the horizontal center of the viewport.
func (s *TimelineState) ZoomByCenter(factor float64, now time.Time, animate bool) {
	s.mu.Lock()
	anchorX := s.targetVP.Width * 0.5
	s.mu.Unlock()
	s.ZoomAt(anchorX, factor, now, animate)
}

// ScrollBy pans the timeline viewport horizontally by deltaX DIPs.
func (s *TimelineState) ScrollBy(deltaX float64) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.autoFollowPaused = true
	s.clearFitToggleLocked()
	s.targetVP.ScrollBy(deltaX, total)
	s.displayVP = s.targetVP
	s.animActive = false
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

// SetScrollX sets the horizontal scroll offset directly (e.g. from scrollbar interaction).
func (s *TimelineState) SetScrollX(scrollX float64) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.autoFollowPaused = true
	s.clearFitToggleLocked()
	s.targetVP.ScrollX = scrollX
	s.targetVP.ClampScroll(total)
	s.displayVP = s.targetVP
	s.animActive = false
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

// FitToWindow scales the timeline so the entire sequence fits within the visible viewport width.
func (s *TimelineState) FitToWindow(now time.Time, animate bool) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	if s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return
	}
	s.autoFollowPaused = false
	s.clearFitToggleLocked()
	fromPPS := s.displayVP.PixelsPerSecond
	fromScrollX := s.displayVP.ScrollX
	s.targetVP.FitToWindow(total)
	s.applyViewportTransitionLocked(fromPPS, fromScrollX, theme.Motion.Standard, now, animate)
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

// ToggleFitToWindow switches between fitting the full timeline in view and restoring
// the prior local zoom/scroll position captured before entering Fit mode.
func (s *TimelineState) ToggleFitToWindow(now time.Time, animate bool) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	if s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return
	}
	s.autoFollowPaused = false
	fromPPS := s.displayVP.PixelsPerSecond
	fromScrollX := s.displayVP.ScrollX

	switch {
	case total <= 0:
		s.clearFitToggleLocked()
		s.targetVP.FitToWindow(total)
	case s.fitToggleActive:
		s.targetVP.PixelsPerSecond = timeline.ClampPPS(s.fitPrevPPS)
		s.targetVP.ScrollX = s.fitPrevScrollX
		s.targetVP.ClampScroll(total)
		s.clearFitToggleLocked()
	default:
		fitVP := s.targetVP
		fitVP.FitToWindow(total)
		ppsDiffRatio := math.Abs(s.targetVP.PixelsPerSecond-fitVP.PixelsPerSecond) / max(fitVP.PixelsPerSecond, 1e-6)
		scrollDiff := math.Abs(s.targetVP.ScrollX - fitVP.ScrollX)
		if ppsDiffRatio > 0.02 || scrollDiff > 2.0 {
			s.fitPrevPPS = s.targetVP.PixelsPerSecond
			s.fitPrevScrollX = s.targetVP.ScrollX
			s.fitToggleActive = true
		} else {
			s.clearFitToggleLocked()
		}
		s.targetVP = fitVP
	}

	s.applyViewportTransitionLocked(fromPPS, fromScrollX, theme.Motion.Standard, now, animate)
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
}

// FocusClip zooms and centers the viewport around clipID so narrow clips are easy to inspect and trim.
func (s *TimelineState) FocusClip(clipID string, now time.Time, animate bool) bool {
	clip, ok := s.track.ClipByID(clipID)
	if !ok {
		return false
	}
	total := s.track.TotalDuration()
	s.mu.Lock()
	if s.trim.active || s.reorder.active {
		s.mu.Unlock()
		return false
	}
	s.autoFollowPaused = false
	s.clearFitToggleLocked()
	fromPPS := s.displayVP.PixelsPerSecond
	fromScrollX := s.displayVP.ScrollX
	s.targetVP.FocusRange(clip.TimelineStart, clip.Duration(), total)
	s.applyViewportTransitionLocked(fromPPS, fromScrollX, theme.Motion.Standard, now, animate)
	s.mu.Unlock()
	s.notifyViewportChanged()
	s.invalidate()
	return true
}

// SetPlayhead clamps t to [0, TotalDuration()], updates the playhead, and invalidates the UI.
func (s *TimelineState) SetPlayhead(t time.Duration) time.Duration {
	clamped := s.track.SetPlayhead(t)
	s.notifyPlayheadChanged(clamped)
	s.invalidate()
	return clamped
}

// LoadProject replaces the timeline sequence, playhead, and viewport zoom/scroll from a loaded
// or recovered project, clearing undo/redo history and active visual transitions.
func (s *TimelineState) LoadProject(clips []timeline.Clip, playhead time.Duration, zoomPPS, scrollX float64) {
	s.mu.Lock()
	clear(s.clipAnims)
	s.exitingClips = nil
	s.splitPulse = splitPulseAnim{}
	s.trim = trimDragState{}
	s.reorder = reorderDragState{}
	s.hoverClipID = ""
	s.hoverEdge = trimEdgeNone
	s.hoverSplit = timeline.SplitPoint{}
	s.hasHoverSplit = false
	s.lastHoverSplit = timeline.SplitPoint{}
	s.hasLastHoverSplit = false
	s.pendingSplit = splitClickState{}
	s.contextMenu = timelineContextMenuState{}
	s.splitHoverAnim = floatAnim{}
	s.selectionAnchorID = ""
	s.autoFollowPaused = false
	s.scrubbing = false
	s.lastInsertLocalX = 0
	s.hasLastInsertX = false
	s.mu.Unlock()

	s.history.Clear()
	s.track.Restore(timeline.Snapshot{
		Clips:    clips,
		Playhead: playhead,
	})
	total := s.track.TotalDuration()
	clampedPlayhead := s.track.Playhead()

	s.mu.Lock()
	s.clearFitToggleLocked()
	if zoomPPS > 0 {
		s.targetVP.PixelsPerSecond = timeline.ClampPPS(zoomPPS)
		s.targetVP.ScrollX = max(scrollX, 0)
	} else {
		s.targetVP.PixelsPerSecond = timeline.DefaultPixelsPerSecond
		s.targetVP.ScrollX = 0
		if clampedPlayhead > 0 && s.targetVP.Width > 0 && s.targetVP.TimeToX(clampedPlayhead) > s.targetVP.Width*0.85 {
			s.targetVP.ScrollX = max(clampedPlayhead.Seconds()*s.targetVP.PixelsPerSecond-s.targetVP.Width*0.25, 0)
		}
	}
	s.targetVP.ClampScroll(total)
	s.displayVP = s.targetVP
	s.animActive = false
	s.mu.Unlock()

	s.notifyClipsChanged()
}

// Reset clears the timeline, playhead, selection, and undo/redo history.
func (s *TimelineState) Reset() {
	s.LoadProject(nil, 0, 0, 0)
}

// RenameAssetClips updates clip labels referencing assetID (e.g. after relocating a missing file).
func (s *TimelineState) RenameAssetClips(assetID, newName string) {
	if s.track.RenameAssetClips(assetID, newName) > 0 {
		s.invalidate()
	}
}

// SyncAssetDuration reconciles clip durations after background probing completes without pushing undo history.
func (s *TimelineState) SyncAssetDuration(assetID string, dur time.Duration) {
	if s.track.SyncAssetDuration(assetID, dur) {
		s.notifyClipsChanged()
	}
}

// RemoveClipByID removes a single clip by ID with smooth reflow and records an undo entry.
func (s *TimelineState) RemoveClipByID(clipID string, now time.Time, animate bool) bool {
	if clipID == "" {
		return false
	}
	return s.commitEdit(timelineEditOpts{
		now:           now,
		animate:       animate,
		recordHistory: true,
		clampScroll:   true,
	}, func() (string, bool) {
		return "", s.track.RemoveClips([]string{clipID}) > 0
	})
}

// ScrubToX updates the playhead to the timeline timestamp corresponding to localX.
func (s *TimelineState) ScrubToX(localX float64) time.Duration {
	clamped := s.scrubToXQuiet(localX)
	s.invalidate()
	return clamped
}

func (s *TimelineState) scrubToXQuiet(localX float64) time.Duration {
	s.mu.Lock()
	s.autoFollowPaused = false
	vp := s.displayVP
	s.mu.Unlock()

	t := vp.XToTime(localX)
	return s.track.SetPlayhead(t)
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

func (s *TimelineState) setViewportWidth(w float64) {
	if w <= 0 {
		return
	}
	total := s.track.TotalDuration()
	s.mu.Lock()
	if math.Abs(s.targetVP.Width-w) > 0.5 || math.Abs(s.displayVP.Width-w) > 0.5 {
		s.targetVP.Width = w
		s.targetVP.ClampScroll(total)
		s.displayVP.Width = w
		s.displayVP.ClampScroll(total)
	}
	s.mu.Unlock()
}

func (s *TimelineState) stepAnimation(now time.Time, instant bool) bool {
	total := s.track.TotalDuration()

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.animActive {
		return false
	}
	if instant || s.animDur <= 0 {
		s.displayVP = s.targetVP
		s.animActive = false
		return false
	}
	elapsed := now.Sub(s.animStart)
	if elapsed >= s.animDur {
		s.displayVP = s.targetVP
		s.animActive = false
		return false
	}
	u := float64(elapsed) / float64(s.animDur)
	if u < 0 {
		u = 0
	}
	inv := 1 - u
	eased := 1 - inv*inv*inv

	fromPPS := timeline.ClampPPS(s.animFromPPS)
	toPPS := timeline.ClampPPS(s.animToPPS)
	curPPS := timeline.ClampPPS(math.Exp(math.Log(fromPPS) + (math.Log(toPPS)-math.Log(fromPPS))*eased))
	s.displayVP.PixelsPerSecond = curPPS

	if s.animAnchored {
		s.displayVP.ScrollX = s.animAnchorTimeSec*curPPS - s.animAnchorX
	} else {
		s.displayVP.ScrollX = s.animFromScrollX + (s.animToScrollX-s.animFromScrollX)*eased
	}
	s.displayVP.ClampScroll(total)
	return true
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

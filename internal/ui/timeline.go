package ui

import (
	"fmt"
	mygoui "github.com/egoist/mygo/ui"
	"maps"
	"math"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/components"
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
	filmstrips         *media.FilmstripManager
	waveforms          *media.WaveformManager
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
	closed                bool

	clipAnims         map[string]clipVisualAnim
	exitingClips      []exitingClipAnim
	splitPulse        splitPulseAnim
	trim              trimDragState
	reorder           reorderDragState
	hoverClipID       string
	hoverEdge         trimEdge
	selectionAnchorID string
	insertLineAnim    floatAnim
	trimHUDAnim       floatAnim
	trimHoverAnim     floatAnim
	reorderLiftAnim   floatAnim
	makeWayAnim       floatAnim
	lastInsertX       float32
	hasLastInsertX    bool
	lastTrimHUD       TrimHUDState
	lastLaneTop       float32
	lastClipH         float32
	lastCanvasBounds  mygoui.Rect

	decodeWg        sync.WaitGroup
	stripBitmaps    map[string]*mygoui.Bitmap
	stripLoading    map[string]bool
	stripFailed     map[string]bool
	stripFadeStart  map[string]time.Time
	stripDecodeSem  chan struct{}
	mediaAssetEpoch atomic.Uint64

	// Main-thread-only geometry caches paired with timeline-static-layer.Cache() so
	// playhead scrubbing/playback skips waveform path construction, text binary-search,
	// and GPU texture re-rasterization while keeping native window DPI crispness.
	wavePathCache    map[wavePathCacheKey][]*mygoui.Path
	waveCacheEpoch   uint64
	wavePathRebuilds atomic.Uint64
	headerFitCache   map[headerFitCacheKey]string
}

type wavePathCacheKey struct {
	path       string
	sourceIn   time.Duration
	sourceDur  time.Duration
	rawX0Bits  uint32
	drawX0Bits uint32
	drawX1Bits uint32
	waveTop    uint32
	waveH      uint32
	ppsBits    uint64
}

type headerFitCacheKey struct {
	name    string
	maxWInt int32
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
		stripBitmaps:       make(map[string]*mygoui.Bitmap),
		stripLoading:       make(map[string]bool),
		stripFailed:        make(map[string]bool),
		stripFadeStart:     make(map[string]time.Time),
		stripDecodeSem:     make(chan struct{}, 2),
	}

	getBins := cfg.GetBinaries
	if getBins == nil && cfg.Pool != nil {
		getBins = func() media.Binaries { return media.Binaries{} }
	}
	s.filmstrips = media.NewFilmstripManager(media.FilmstripManagerOptions{
		CacheDir:    cfg.CacheDir,
		Workers:     2,
		GetBinaries: getBins,
		ExtractFunc: cfg.FilmstripExtract,
		OnReady: func(_ string, _ media.Filmstrip) {
			s.invalidate()
		},
	})
	s.waveforms = media.NewWaveformManager(media.WaveformManagerOptions{
		CacheDir:    cfg.CacheDir,
		Workers:     2,
		GetBinaries: getBins,
		ExtractFunc: cfg.WaveformExtract,
		OnReady: func(_ string, _ media.Waveform) {
			s.mediaAssetEpoch.Add(1)
			s.invalidate()
		},
	})
	return s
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

// Snapshot returns a point-in-time copy of timeline clips, selection, and playhead.
func (s *TimelineState) Snapshot() timeline.Snapshot {
	return s.track.Snapshot()
}

// PreferredClipForAsset returns the first selected clip matching assetID if any,
// otherwise the first clip matching assetID.
func (s *TimelineState) PreferredClipForAsset(assetID string) (timeline.Clip, bool) {
	return s.track.PreferredClipForAsset(assetID)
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
	now := time.Now()
	before := s.track.Snapshot()
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	inserted := s.track.Append(timeline.ClipInput{
		AssetID:        a.ID,
		Name:           a.Name,
		SourceDuration: a.Probe.Duration,
	})
	if len(inserted) == 0 {
		return false
	}
	s.track.SelectClip(inserted[0].ID, false)
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	s.mu.Lock()
	vpChanged := s.syncViewportAfterInsertLocked(len(prevClips), total)
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, true)
	s.selectionAnchorID = inserted[0].ID
	s.autoFollowPaused = false
	s.mu.Unlock()

	if vpChanged {
		s.notifyViewportChanged()
	}
	s.notifyClipsChanged()
	return true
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
	now := time.Now()
	before := s.track.Snapshot()
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	inserted := s.track.InsertAt(index, inputs...)
	if len(inserted) == 0 {
		return 0
	}
	s.track.SelectClip(inserted[0].ID, false)
	for _, c := range inserted[1:] {
		s.track.SelectClip(c.ID, true)
	}
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	s.mu.Lock()
	vpChanged := s.syncViewportAfterInsertLocked(len(prevClips), total)
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, true)
	s.selectionAnchorID = inserted[0].ID
	s.autoFollowPaused = false
	s.mu.Unlock()

	if vpChanged {
		s.notifyViewportChanged()
	}
	s.notifyClipsChanged()
	return len(inserted)
}

// RemoveByAssetIDs removes every timeline clip referencing any ID in assetIDs.
func (s *TimelineState) RemoveByAssetIDs(assetIDs []string) int {
	now := time.Now()
	before := s.track.Snapshot()
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	removed := s.track.RemoveByAssetIDs(assetIDs)
	if removed == 0 {
		return 0
	}
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.targetVP.ClampScroll(total)
	s.displayVP.ClampScroll(total)
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, true)
	s.mu.Unlock()

	s.notifyClipsChanged()
	return removed
}

// RemoveByAssetIDsNoHistory removes clips referencing assetIDs with smooth reflow without pushing undo history.
func (s *TimelineState) RemoveByAssetIDsNoHistory(assetIDs []string, now time.Time, animate bool) int {
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	removed := s.track.RemoveByAssetIDs(assetIDs)
	if removed == 0 {
		return 0
	}
	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.targetVP.ClampScroll(total)
	s.displayVP.ClampScroll(total)
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
	s.mu.Unlock()

	s.notifyClipsChanged()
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
	before := s.track.Snapshot()
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	if _, ok := s.track.TrimLeft(clipID, newSourceIn); !ok {
		return false
	}
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.targetVP.ClampScroll(total)
	s.displayVP.ClampScroll(total)
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
	s.mu.Unlock()

	s.notifyClipsChanged()
	return true
}

// TrimClipRight updates a clip's SourceOut and records an undo entry.
func (s *TimelineState) TrimClipRight(clipID string, newSourceOut time.Duration, now time.Time, animate bool) bool {
	before := s.track.Snapshot()
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	if _, ok := s.track.TrimRight(clipID, newSourceOut); !ok {
		return false
	}
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.targetVP.ClampScroll(total)
	s.displayVP.ClampScroll(total)
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
	s.mu.Unlock()

	s.notifyClipsChanged()
	return true
}

// SplitAtPlayhead splits the clip under the playhead and triggers a subtle split seam pulse.
func (s *TimelineState) SplitAtPlayhead(now time.Time, animate bool) bool {
	before := s.track.Snapshot()
	playhead := s.track.Playhead()
	left, right, ok := s.track.SplitAtPlayhead()
	if !ok {
		return false
	}
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	s.mu.Lock()
	s.selectionAnchorID = right.ID
	if animate && !now.IsZero() {
		s.splitPulse = splitPulseAnim{
			active:  true,
			cutTime: playhead,
			leftID:  left.ID,
			rightID: right.ID,
			start:   now,
			dur:     theme.Motion.Smooth,
		}
	}
	s.mu.Unlock()

	s.notifyClipsChanged()
	return true
}

// RippleTrimLeftAtPlayhead trims the start of the clip at playhead up to playhead.
func (s *TimelineState) RippleTrimLeftAtPlayhead(now time.Time, animate bool) bool {
	before := s.track.Snapshot()
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	if _, ok := s.track.RippleTrimLeftAtPlayhead(); !ok {
		return false
	}
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	newPlayhead := s.track.Playhead()
	s.mu.Lock()
	s.targetVP.ClampScroll(total)
	s.displayVP.ClampScroll(total)
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
	s.autoFollowPaused = false
	s.mu.Unlock()

	s.EnsurePlayheadVisible(newPlayhead, now, animate)
	s.notifyClipsChanged()
	return true
}

// RippleTrimRightAtPlayhead trims the end of the clip at playhead down to playhead.
func (s *TimelineState) RippleTrimRightAtPlayhead(now time.Time, animate bool) bool {
	before := s.track.Snapshot()
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	if _, ok := s.track.RippleTrimRightAtPlayhead(); !ok {
		return false
	}
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	newPlayhead := s.track.Playhead()
	s.mu.Lock()
	s.targetVP.ClampScroll(total)
	s.displayVP.ClampScroll(total)
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
	s.autoFollowPaused = false
	s.mu.Unlock()

	s.EnsurePlayheadVisible(newPlayhead, now, animate)
	s.notifyClipsChanged()
	return true
}

// DeleteSelected removes all currently selected clips with smooth reflow and records an undo entry.
func (s *TimelineState) DeleteSelected(now time.Time, animate bool) int {
	before := s.track.Snapshot()
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	removed := s.track.DeleteSelected()
	if removed == 0 {
		return 0
	}
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.targetVP.ClampScroll(total)
	s.displayVP.ClampScroll(total)
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
	s.mu.Unlock()

	s.notifyClipsChanged()
	return removed
}

// MoveClip reorders clipID to destIndex with smooth reflow and records an undo entry.
func (s *TimelineState) MoveClip(clipID string, destIndex int, now time.Time, animate bool) bool {
	before := s.track.Snapshot()
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	if !s.track.MoveClip(clipID, destIndex) {
		return false
	}
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	newClips := s.track.Clips()
	s.mu.Lock()
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
	s.mu.Unlock()

	s.notifyClipsChanged()
	return true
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
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	s.track.Restore(entry.Before)
	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.targetVP.ClampScroll(total)
	s.displayVP.ClampScroll(total)
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
	s.autoFollowPaused = false
	s.mu.Unlock()

	s.notifyClipsChanged()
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
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	s.track.Restore(entry.After)
	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.targetVP.ClampScroll(total)
	s.displayVP.ClampScroll(total)
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
	s.autoFollowPaused = false
	s.mu.Unlock()

	s.notifyClipsChanged()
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
	s.selectionAnchorID = ""
	s.autoFollowPaused = false
	s.scrubbing = false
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
	before := s.track.Snapshot()
	prevClips := s.track.Clips()
	s.mu.Lock()
	prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
	s.mu.Unlock()

	if s.track.RemoveClips([]string{clipID}) == 0 {
		return false
	}
	after := s.track.Snapshot()
	s.history.Push(timelineHistoryEntry{Before: before, After: after})

	newClips := s.track.Clips()
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.targetVP.ClampScroll(total)
	s.displayVP.ClampScroll(total)
	s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, animate)
	s.mu.Unlock()

	s.notifyClipsChanged()
	return true
}

// SetPlayheadQuiet updates the playhead without triggering an extra invalidation
// (used inside frame ticks that already drive frame pacing via Context.After).
func (s *TimelineState) SetPlayheadQuiet(t time.Duration) time.Duration {
	return s.track.SetPlayhead(t)
}

// StepPlayhead moves the playhead by delta without triggering an extra invalidation.
func (s *TimelineState) StepPlayhead(delta time.Duration) time.Duration {
	return s.track.StepPlayhead(delta)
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
	return s.wavePathRebuilds.Load()
}

// ActiveFilmstripPaths returns all filmstrip cache paths currently referenced in memory.
func (s *TimelineState) ActiveFilmstripPaths() []string {
	if s.filmstrips == nil {
		return nil
	}
	return s.filmstrips.ActiveCachePaths()
}

// InvalidateFilmstrip removes cached filmstrip data for videoPath so it re-extracts on next paint.
func (s *TimelineState) InvalidateFilmstrip(videoPath string) {
	if s.filmstrips != nil {
		if prevStripPath := s.filmstrips.InvalidatePath(videoPath); prevStripPath != "" {
			s.mu.Lock()
			delete(s.stripBitmaps, prevStripPath)
			delete(s.stripLoading, prevStripPath)
			delete(s.stripFailed, prevStripPath)
			delete(s.stripFadeStart, prevStripPath)
			s.mu.Unlock()
		}
	}
	s.mediaAssetEpoch.Add(1)
	s.invalidate()
}

// ResetFilmstripCache clears both decoded GPU bitmaps and in-memory filmstrip entries.
func (s *TimelineState) ResetFilmstripCache() {
	s.mu.Lock()
	clear(s.stripBitmaps)
	clear(s.stripLoading)
	clear(s.stripFailed)
	clear(s.stripFadeStart)
	s.mu.Unlock()
	if s.filmstrips != nil {
		s.filmstrips.Reset()
	}
	s.mediaAssetEpoch.Add(1)
	s.invalidate()
}

// ActiveWaveformPaths returns all waveform cache paths currently referenced in memory.
func (s *TimelineState) ActiveWaveformPaths() []string {
	if s.waveforms == nil {
		return nil
	}
	return s.waveforms.ActiveCachePaths()
}

// InvalidateWaveform removes cached waveform data for videoPath so it re-extracts on next paint.
func (s *TimelineState) InvalidateWaveform(videoPath string) {
	if s.waveforms != nil {
		s.waveforms.InvalidatePath(videoPath)
	}
	s.mediaAssetEpoch.Add(1)
	s.invalidate()
}

// ResetWaveformCache clears in-memory waveform entries so waveforms re-extract on next paint.
func (s *TimelineState) ResetWaveformCache() {
	if s.waveforms != nil {
		s.waveforms.Reset()
	}
	s.mediaAssetEpoch.Add(1)
	s.invalidate()
}

// Close shuts down background filmstrip/waveform extraction and bitmap decode workers cleanly.
func (s *TimelineState) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()

	if s.filmstrips != nil {
		s.filmstrips.Close()
	}
	if s.waveforms != nil {
		s.waveforms.Close()
	}
	s.decodeWg.Wait()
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

func (s *TimelineState) getOrDecodeStrip(stripPath string, services mygoui.Services) *mygoui.Bitmap {
	if stripPath == "" {
		return nil
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	if bmp, ok := s.stripBitmaps[stripPath]; ok {
		s.mu.Unlock()
		return bmp
	}
	if s.stripFailed[stripPath] || s.stripLoading[stripPath] {
		s.mu.Unlock()
		return nil
	}
	s.stripLoading[stripPath] = true
	s.decodeWg.Add(1)
	sem := s.stripDecodeSem
	s.mu.Unlock()

	go func() {
		defer s.decodeWg.Done()
		if sem != nil {
			sem <- struct{}{}
			defer func() { <-sem }()
		}
		s.mu.Lock()
		alreadyClosed := s.closed
		s.mu.Unlock()
		if alreadyClosed {
			s.mu.Lock()
			delete(s.stripLoading, stripPath)
			s.mu.Unlock()
			return
		}

		data, err := os.ReadFile(stripPath)
		var bmp *mygoui.Bitmap
		if err == nil && len(data) > 0 {
			bmp, _ = mygoui.DecodeBitmap(data)
		}

		s.mu.Lock()
		delete(s.stripLoading, stripPath)
		closed := s.closed
		if !closed {
			if bmp != nil {
				s.stripBitmaps[stripPath] = bmp
			} else {
				s.stripFailed[stripPath] = true
			}
		}
		s.mu.Unlock()

		if !closed && bmp != nil {
			services.Invalidate()
		}
	}()
	return nil
}

// RenderTimeline renders the bottom single magnetic timeline toolbar, GPU-drawn ruler/clips/playhead,
// drag-and-drop insertion indicator, and horizontal scrollbar.
func RenderTimeline(
	c *mygoui.Context,
	s *TimelineState,
	pal theme.Palette,
	lang i18n.Language,
	allowShortcuts bool,
) {
	if s == nil {
		return
	}

	services := c.Services()
	mods := c.Modifiers()
	s.mu.Lock()
	s.services = services
	s.lastHeldMods = mods
	s.mu.Unlock()

	clips := s.track.Clips()
	total := s.track.TotalDuration()
	playhead := s.track.Playhead()
	now := c.Now()
	instant := c.Instant()

	if allowShortcuts && !c.FocusTakesText() {
		s.mu.Lock()
		delEnabled := s.deleteEnabled
		trimActive := s.trim.active
		reorderActive := s.reorder.active || s.reorder.pending
		s.mu.Unlock()

		switch {
		case (trimActive || reorderActive) && c.Shortcut(0, mygoui.KeyEscape):
			if trimActive {
				prevClips := s.track.Clips()
				s.mu.Lock()
				snap := s.trim.beforeSnap
				prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
				s.trim = trimDragState{}
				s.trimHUDAnim.setTarget(0, now, theme.Motion.Fast, !instant)
				s.mu.Unlock()
				s.track.Restore(snap)
				newClips := s.track.Clips()
				s.mu.Lock()
				s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, !instant)
				s.mu.Unlock()
				if s.onTrimPreviewEnd != nil {
					s.onTrimPreviewEnd(now)
				}
				s.notifyClipsChanged()
			} else {
				curClips := s.track.Clips()
				s.mu.Lock()
				s.reorder = reorderDragState{}
				s.insertLineAnim.setTarget(0, now, theme.Motion.Fast, !instant)
				s.reorderLiftAnim.setTarget(0, now, theme.Motion.Fast, !instant)
				prevPos := s.captureClipVisualPositionsLocked(curClips, now)
				s.scheduleClipReflowLocked(curClips, prevPos, curClips, now, !instant)
				s.mu.Unlock()
				s.invalidate()
			}
		case !trimActive && !reorderActive && len(clips) > 0 && c.Shortcut(mygoui.Ctrl, mygoui.KeyA):
			s.SelectAll()
			if s.onTrackInteracted != nil {
				s.onTrackInteracted()
			}
		case !trimActive && !reorderActive && len(s.track.SelectedClipIDs()) > 0 && c.Shortcut(0, mygoui.KeyEscape):
			s.ClearSelection()
		case c.Shortcut(0, mygoui.KeyS) || c.Shortcut(mygoui.Ctrl, mygoui.KeyK):
			s.SplitAtPlayhead(now, !instant)
		case c.Shortcut(0, mygoui.KeyQ):
			s.RippleTrimLeftAtPlayhead(now, !instant)
		case c.Shortcut(0, mygoui.KeyW):
			s.RippleTrimRightAtPlayhead(now, !instant)
		case !trimActive && !reorderActive && delEnabled && len(s.track.SelectedClipIDs()) > 0 && (c.Shortcut(0, mygoui.KeyDelete) || c.Shortcut(0, mygoui.KeyBackspace) || c.Shortcut(0, mygoui.KeyD)):
			s.DeleteSelected(now, !instant)
		case !trimActive && !reorderActive && len(clips) > 0 && c.Shortcut(0, mygoui.KeyF):
			s.ToggleFitToWindow(now, !instant)
		}

		clips = s.track.Clips()
		total = s.track.TotalDuration()
		playhead = s.track.Playhead()
	}

	animActive := s.stepTimelineAnimations(now, instant)
	scrubScrolling := s.stepScrubAutoScroll(now)
	if scrubScrolling {
		clips = s.track.Clips()
		total = s.track.TotalDuration()
		playhead = s.track.Playhead()
	}

	assetMeta := snapshotTimelineAssetMeta(s.pool, clips)
	filmstripAnimating := s.hasAnimatingFilmstrips(clips, s.DisplayViewport(), assetMeta, now, instant)
	if animActive || scrubScrolling || filmstripAnimating {
		c.AnimationFrame()
	}

	mygoui.Column(c).
		Fill().
		Background(pal.Surface).
		BorderWidth(1, 0, 0, 0).
		BorderColor(pal.Border).
		Children(func() {
			renderTimelineToolbar(c, s, pal, lang, len(clips), playhead, total)
			mygoui.Box(c).
				Key("timeline-body").
				FillWidth().
				Grow(1).
				Clip().
				Children(func() {
					renderTimelineCanvas(c, s, pal, lang, clips, total, playhead, assetMeta, services)
					renderTimelineScrollbar(c, s, pal, total)
				})
		})
}

func renderTimelineToolbar(
	c *mygoui.Context,
	s *TimelineState,
	pal theme.Palette,
	lang i18n.Language,
	clipCount int,
	playhead time.Duration,
	total time.Duration,
) {
	vp := s.DisplayViewport()

	mygoui.Row(c).
		FillWidth().
		Height(theme.Spacing.TimelineToolbarHeight).
		Padding(0, theme.Spacing.MD).
		Gap(theme.Spacing.SM).
		AlignItems(mygoui.Center).
		Background(pal.Surface).
		BorderWidth(0, 0, 1, 0).
		BorderColor(pal.Border).
		Children(func() {
			// Left: tabular playhead / total duration + clip count badge
			mygoui.Row(c).Grow(1).Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
				mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
					mygoui.Text(c, timeline.FormatTimecode(playhead)).
						SingleLine().
						Font(theme.Typography.MonoFamily).
						FontFeatures(theme.Typography.TabularNums).
						FontSize(theme.Typography.SizeSM).
						FontWeight(theme.Typography.WeightMedium).
						TextColor(pal.Text)

					mygoui.Text(c, "/").
						SingleLine().
						Font(theme.Typography.MonoFamily).
						FontSize(theme.Typography.SizeSM).
						TextColor(pal.TextMuted)

					mygoui.Text(c, timeline.FormatTimecode(total)).
						SingleLine().
						Font(theme.Typography.MonoFamily).
						FontFeatures(theme.Typography.TabularNums).
						FontSize(theme.Typography.SizeSM).
						TextColor(pal.TextMuted)
				})

				if clipCount > 0 {
					countText := i18n.Tf(lang, i18n.KeyTimelineClipCount, clipCount)
					if clipCount == 1 {
						countText = i18n.T(lang, i18n.KeyTimelineClipCountOne)
					}
					mygoui.Row(c).
						Padding(theme.Spacing.BadgePadY, theme.Spacing.BadgePadX).
						Background(pal.BadgeBg).
						Radius(theme.Radius.Pill).
						Children(func() {
							mygoui.Text(c, countText).
								SingleLine().
								Font(theme.Typography.MonoFamily).
								FontFeatures(theme.Typography.TabularNums).
								FontSize(theme.Typography.SizeXS).
								TextColor(pal.BadgeText)
						})
				}
			})

			// Center-left: core editing & undo/redo actions
			mygoui.Box(c).Width(1).Height(14).Background(pal.Border)
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineSplit), components.ButtonOptions{
					Key:      "tl-split",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: !s.track.CanSplitAt(playhead),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineSplit),
					Shortcut: "S",
				}).Clicked() {
					s.SplitAtPlayhead(c.Now(), !c.Instant())
				}

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineRippleLeft), components.ButtonOptions{
					Key:      "tl-ripple-left",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: !s.track.CanRippleTrimLeftAt(playhead),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineRippleLeft),
					Shortcut: "Q",
				}).Clicked() {
					s.RippleTrimLeftAtPlayhead(c.Now(), !c.Instant())
				}

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineRippleRight), components.ButtonOptions{
					Key:      "tl-ripple-right",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: !s.track.CanRippleTrimRightAt(playhead),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineRippleRight),
					Shortcut: "W",
				}).Clicked() {
					s.RippleTrimRightAtPlayhead(c.Now(), !c.Instant())
				}

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineDelete), components.ButtonOptions{
					Key:      "tl-delete",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: len(s.track.SelectedClipIDs()) == 0,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineDelete),
					Shortcut: "Del / D",
				}).Clicked() {
					s.DeleteSelected(c.Now(), !c.Instant())
				}

				mygoui.Box(c).Width(1).Height(14).Background(pal.Border)

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineUndo), components.ButtonOptions{
					Key:      "tl-undo",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: !s.CanUndo(),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineUndo),
					Shortcut: "Ctrl+Z",
				}).Clicked() {
					s.Undo(c.Now(), !c.Instant())
				}

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineRedo), components.ButtonOptions{
					Key:      "tl-redo",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: !s.CanRedo(),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineRedo),
					Shortcut: "Ctrl+Shift+Z",
				}).Clicked() {
					s.Redo(c.Now(), !c.Instant())
				}
			})

			// Right: zoom controls + fit-to-window button
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				ctrlWheel := i18n.T(lang, i18n.KeyShortcutCtrlWheel)
				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineZoomOut), components.ButtonOptions{
					Key:      "tl-zoom-out",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: clipCount == 0,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineZoomOut),
					Shortcut: ctrlWheel,
				}).Clicked() {
					s.ZoomByCenter(1/timelineZoomButtonFactor, c.Now(), !c.Instant())
				}

				mygoui.Text(c, formatZoomScale(vp.PixelsPerSecond)).
					SingleLine().
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineZoomIn), components.ButtonOptions{
					Key:      "tl-zoom-in",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: clipCount == 0,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineZoomIn),
					Shortcut: ctrlWheel,
				}).Clicked() {
					s.ZoomByCenter(timelineZoomButtonFactor, c.Now(), !c.Instant())
				}

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineFitWindow), components.ButtonOptions{
					Key:      "tl-fit",
					Variant:  components.ButtonDefault,
					Size:     components.ButtonSize2XS,
					Disabled: clipCount == 0,
					Active:   s.IsFitToggleActive(),
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineFitWindow),
					Shortcut: "F",
				}).Clicked() {
					s.ToggleFitToWindow(c.Now(), !c.Instant())
				}

				mygoui.Box(c).Width(1).Height(14).Background(pal.Border)

				renderTargetFPSControl(c, s, pal, lang)

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineExport), components.ButtonOptions{
					Key:      "tl-export",
					Variant:  components.ButtonPrimary,
					Size:     components.ButtonSize2XS,
					Disabled: clipCount == 0,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipTimelineExport),
					Shortcut: "Ctrl+E",
				}).Clicked() {
					if s.onOpenExport != nil {
						s.onOpenExport()
					}
				}
			})
		})
}

func renderTargetFPSControl(
	c *mygoui.Context,
	s *TimelineState,
	pal theme.Palette,
	lang i18n.Language,
) {
	curFPS := media.TargetFPSAuto
	if s.getTargetFPS != nil {
		curFPS = media.NormalizeTargetFPS(s.getTargetFPS())
	}

	badgeLabel := i18n.T(lang, i18n.KeyTargetFPSBadgeAuto)
	if curFPS > 0 {
		badgeLabel = media.FormatFPSLabel(float64(curFPS))
	}

	trigger := mygoui.Box(c).
		Key("timeline-target-fps-trigger").
		MinWidth(theme.Spacing.SpeedBtnMinWidth).
		Height(theme.Spacing.SpeedBtnHeight).
		Padding(0, theme.Spacing.BadgePadX).
		Radius(theme.Radius.SM).
		Center().
		Role(mygoui.RoleButton).
		Label(i18n.T(lang, i18n.KeyTargetFPSLabel)).
		Cursor(mygoui.CursorPointer)

	openPtr := mygoui.Local(trigger, "target-fps-open", func() bool { return false })
	activeOverride := curFPS != media.TargetFPSAuto
	hovered := trigger.Hovered()
	pressed := trigger.Pressed()
	anim := components.HoverColorAnimation(pressed)

	targetBG := mygoui.Transparent
	targetBorder := mygoui.Transparent
	targetFG := pal.TextMuted
	switch {
	case activeOverride:
		targetBG = pal.BadgeBg
		targetBorder = pal.BorderHover
		if pressed {
			targetBG = pal.ControlPressed
		} else if hovered || *openPtr {
			targetBG = pal.ControlHover
		}
		targetFG = pal.Text
	case pressed:
		targetBG = pal.ControlPressed
		targetFG = pal.Text
	case hovered || *openPtr:
		targetBG = pal.ControlHover
		targetFG = pal.Text
	}
	animBG := trigger.AnimateColor("fps-bg", targetBG, anim)
	if animBG.A > 0 {
		trigger = trigger.Background(animBG)
	}
	animBorder := trigger.AnimateColor("fps-border", targetBorder, anim)
	if animBorder.A > 0 {
		trigger = trigger.Border(1, animBorder)
	}
	fg := trigger.AnimateColor("fps-fg", targetFG, anim)
	components.Tooltip(c, pal, trigger, i18n.T(lang, i18n.KeyTooltipTargetFPS), "")

	services := c.Services()
	trigger.HandleInput(func(ev mygoui.InputEvent) bool {
		if ev.Kind == mygoui.InputPointerUp && ev.Button == 0 && !ev.Canceled {
			*openPtr = !*openPtr
			services.Invalidate()
			return true
		}
		return false
	})

	trigger.Children(func() {
		mygoui.Text(c, badgeLabel).
			SingleLine().
			Font(theme.Typography.MonoFamily).
			FontFeatures(theme.Typography.TabularNums).
			FontSize(theme.Typography.SizeXS).
			FontWeight(theme.Typography.WeightMedium).
			TextColor(fg)
	})

	target := float32(0)
	if *openPtr {
		target = 1
	}
	progress := trigger.Animate("target-fps-popover-presence", target, theme.Motion.Fast)
	if !*openPtr && progress <= 0.001 {
		return
	}

	shadowAlpha := float32(0.14)
	if pal.Dark {
		shadowAlpha = 0.28
	}
	visible := true
	mygoui.PopoverBase(c, trigger, &visible, func(panel mygoui.Element) {
		scale := 0.94 + 0.06*progress
		offsetY := (1 - progress) * 6

		panel.
			AttachTo(trigger, mygoui.AnchorTop, mygoui.AnchorBottom).
			Margin(0, 0, theme.Spacing.XS, 0).
			Width(theme.Spacing.SpeedPopoverWidth).
			Padding(theme.Spacing.XS).
			Gap(2).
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

		for _, preset := range media.TargetFPSPresets {
			presetVal := preset
			optLabel := i18n.T(lang, i18n.KeyTargetFPSAuto)
			if presetVal > 0 {
				optLabel = media.FormatFPSLabel(float64(presetVal))
			}
			selected := curFPS == presetVal

			item := mygoui.Box(c).
				Key("target-fps-opt-" + optLabel).
				FillWidth().
				Height(theme.Spacing.SpeedOptionHeight).
				Radius(theme.Radius.SM).
				Center().
				Role(mygoui.RoleButton).
				Label(optLabel).
				Cursor(mygoui.CursorPointer)

			itemHover := *openPtr && item.Hovered()
			itemPress := *openPtr && item.Pressed()
			itemAnim := components.HoverColorAnimation(itemPress)
			targetItemBG := mygoui.Transparent
			targetItemFG := pal.TextMuted
			switch {
			case selected:
				targetItemBG = pal.Accent
				targetItemFG = pal.AccentText
			case itemPress:
				targetItemBG = pal.ControlPressed
				targetItemFG = pal.Text
			case itemHover:
				targetItemBG = pal.ControlHover
				targetItemFG = pal.Text
			}
			animItemBG := item.AnimateColor("fps-opt-bg", targetItemBG, itemAnim)
			if animItemBG.A > 0 {
				item = item.Background(animItemBG)
			}
			itemFG := item.AnimateColor("fps-opt-fg", targetItemFG, itemAnim)

			item.HandleInput(func(ev mygoui.InputEvent) bool {
				if *openPtr && ev.Kind == mygoui.InputPointerUp && ev.Button == 0 && !ev.Canceled {
					if s.onTargetFPSChanged != nil {
						s.onTargetFPSChanged(presetVal)
					}
					*openPtr = false
					services.Invalidate()
					return true
				}
				return false
			})

			item.Children(func() {
				mygoui.Text(c, optLabel).
					SingleLine().
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(itemFG)
			})
		}
	})

	if !visible && *openPtr {
		*openPtr = false
		services.Invalidate()
	}
}

func renderTimelineCanvas(
	c *mygoui.Context,
	s *TimelineState,
	pal theme.Palette,
	lang i18n.Language,
	clips []timeline.Clip,
	total time.Duration,
	playhead time.Duration,
	assetMeta map[string]timelineAssetMeta,
	services mygoui.Services,
) {
	canvasEl := mygoui.Box(c).
		Key("timeline-canvas").
		Fill().
		Clip().
		Focusable().
		Background(pal.TimelineBg)

	if bounds := canvasEl.Bounds(); bounds.W > 0 {
		s.setViewportWidth(float64(bounds.W))
		_, _, _, localLaneTop, localClipH := computeTrackLaneGeometry(mygoui.Rect{W: bounds.W, H: bounds.H})
		s.mu.Lock()
		s.lastCanvasBounds = bounds
		s.lastLaneTop = localLaneTop
		s.lastClipH = localClipH
		s.mu.Unlock()
	}

	vp := s.DisplayViewport()

	s.mu.Lock()
	cursorShape := mygoui.CursorDefault
	switch {
	case s.trim.active || (s.hoverClipID != "" && s.hoverEdge != trimEdgeNone):
		cursorShape = mygoui.CursorResizeEW
	case s.reorder.active:
		cursorShape = mygoui.CursorGrabbing
	case s.hoverClipID != "":
		cursorShape = mygoui.CursorGrab
	}
	s.mu.Unlock()
	canvasEl.Cursor(cursorShape)
	frameNow := c.Now()
	instant := c.Instant()

	canvasEl.HandleInput(func(ev mygoui.InputEvent) bool {
		s.mu.Lock()
		laneTop := s.lastLaneTop
		clipH := s.lastClipH
		s.mu.Unlock()
		if clipH <= 0 {
			_, _, _, laneTop, clipH = computeTrackLaneGeometry(mygoui.Rect{W: float32(vp.Width), H: 140})
		}

		switch ev.Kind {
		case mygoui.InputScroll:
			s.mu.Lock()
			if s.trim.active || s.reorder.active {
				s.mu.Unlock()
				return false
			}
			heldMods := s.lastHeldMods
			if ev.Mods == 0 {
				s.lastHeldMods = 0
			} else {
				s.lastHeldMods = ev.Mods
			}
			s.mu.Unlock()
			ctrl := ev.Mods&mygoui.Ctrl != 0 || heldMods&mygoui.Ctrl != 0
			if ctrl {
				delta := ev.DY
				if delta == 0 {
					delta = ev.DX
				}
				if delta != 0 {
					factor := math.Pow(timelineWheelZoomBase, -float64(delta)/40.0)
					if factor < 0.5 {
						factor = 0.5
					} else if factor > 2.0 {
						factor = 2.0
					}
					s.ZoomAt(float64(ev.X), factor, ev.Time, !instant)
				}
				return true
			}
			delta := ev.DX
			if delta == 0 {
				delta = ev.DY
			}
			if delta != 0 {
				s.ScrollBy(float64(delta))
			}
			return true

		case mygoui.InputZoom:
			s.mu.Lock()
			dragging := s.trim.active || s.reorder.active
			s.mu.Unlock()
			if dragging {
				return false
			}
			if ev.Scale > 0 && ev.Scale != 1 {
				s.ZoomAt(float64(ev.X), float64(ev.Scale), ev.Time, false)
			}
			return true

		case mygoui.InputPointerDown:
			if ev.Button != 0 {
				return false
			}
			if s.onTrackInteracted != nil {
				s.onTrackInteracted()
			}
			now := scrubEventTime(ev.Time, frameNow)
			curClips := s.track.Clips()
			s.mu.Lock()
			if s.animActive {
				s.displayVP = s.targetVP
				s.animActive = false
			}
			s.mu.Unlock()
			curVP := s.DisplayViewport()
			idx, hitClip, edge, hit := hitTestClip(curClips, curVP, float64(ev.X), float64(ev.Y), laneTop, clipH)

			if hit && ev.Clicks >= 2 && ev.Mods&(mygoui.Shift|mygoui.Ctrl) == 0 && edge == trimEdgeNone {
				s.track.SelectClip(hitClip.ID, false)
				s.mu.Lock()
				s.lastHeldMods = ev.Mods
				s.selectionAnchorID = hitClip.ID
				s.reorder = reorderDragState{}
				s.mu.Unlock()
				s.FocusClip(hitClip.ID, now, !instant)
				return true
			}

			if hit && ev.Mods&(mygoui.Shift|mygoui.Ctrl) != 0 {
				if ev.Mods&mygoui.Shift != 0 {
					s.mu.Lock()
					anchorID := s.selectionAnchorID
					s.mu.Unlock()
					anchorExists := false
					if anchorID != "" {
						for _, c := range curClips {
							if c.ID == anchorID {
								anchorExists = true
								break
							}
						}
					}
					if !anchorExists {
						if sel := s.track.SelectedClipIDs(); len(sel) > 0 {
							anchorID = sel[0]
						} else {
							anchorID = hitClip.ID
						}
					}
					s.track.SelectRange(anchorID, hitClip.ID, ev.Mods&mygoui.Ctrl != 0)
					s.mu.Lock()
					s.lastHeldMods = ev.Mods
					s.selectionAnchorID = anchorID
					s.mu.Unlock()
					s.invalidate()
					return true
				}
				s.track.SelectClip(hitClip.ID, true)
				s.mu.Lock()
				s.lastHeldMods = ev.Mods
				s.selectionAnchorID = hitClip.ID
				s.mu.Unlock()
				s.invalidate()
				return true
			}

			if hit && edge != trimEdgeNone {
				s.track.SelectClip(hitClip.ID, false)
				beforeSnap := s.track.Snapshot()
				cutSource := hitClip.SourceIn
				anchorX := curVP.TimeToX(hitClip.TimelineStart)
				if edge == trimEdgeRight {
					cutSource = hitClip.SourceOut
					anchorX = curVP.TimeToX(hitClip.TimelineEnd)
				}
				lockedPPS := timeline.ClampPPS(curVP.PixelsPerSecond)
				s.mu.Lock()
				clear(s.clipAnims)
				s.lastHeldMods = ev.Mods
				s.selectionAnchorID = hitClip.ID
				s.trim = trimDragState{
					active:     true,
					clipID:     hitClip.ID,
					edge:       edge,
					origDur:    hitClip.Duration(),
					sourceDur:  hitClip.SourceDuration,
					pps:        lockedPPS,
					anchorX:    float64(ev.X),
					origIn:     hitClip.SourceIn,
					origOut:    hitClip.SourceOut,
					beforeSnap: beforeSnap,
					lastSource: cutSource,
					lastDelta:  0,
					hudAnchorX: anchorX,
				}
				s.trimHUDAnim.setTarget(1, now, theme.Motion.Fast, !instant)
				s.mu.Unlock()
				if s.onTrimPreviewStart != nil {
					s.onTrimPreviewStart(hitClip.AssetID, cutSource, now)
				}
				s.invalidate()
				return true
			}

			if hit {
				s.track.SelectClip(hitClip.ID, false)
				clipX0 := curVP.TimeToX(hitClip.TimelineStart)
				s.mu.Lock()
				s.lastHeldMods = ev.Mods
				s.selectionAnchorID = hitClip.ID
				s.reorder = reorderDragState{
					pending:     true,
					clipID:      hitClip.ID,
					pressX:      float64(ev.X),
					grabOffsetX: float64(ev.X) - clipX0,
					origIndex:   idx,
					targetSlot:  idx,
					cursorX:     float64(ev.X),
				}
				s.mu.Unlock()
				s.invalidate()
				return true
			}

			if ev.Y >= laneTop && ev.Mods&(mygoui.Ctrl|mygoui.Shift) == 0 {
				s.track.ClearSelection()
				s.mu.Lock()
				s.selectionAnchorID = ""
				s.mu.Unlock()
			}
			s.mu.Lock()
			s.lastHeldMods = ev.Mods
			s.scrubbing = true
			s.scrubPointerX = float64(ev.X)
			s.scrubAutoScrolling = false
			s.lastScrubAutoScrollAt = time.Time{}
			s.scrubViewportDirty = false
			s.mu.Unlock()
			if s.onScrubStart != nil {
				t := s.scrubToXQuiet(float64(ev.X))
				s.onScrubStart(t, now)
			} else {
				s.ScrubToX(float64(ev.X))
			}
			return true

		case mygoui.InputPointerMove:
			now := scrubEventTime(ev.Time, frameNow)
			s.mu.Lock()
			s.lastHeldMods = ev.Mods
			trimState := s.trim
			ro := s.reorder
			scrub := s.scrubbing
			s.mu.Unlock()

			if trimState.active {
				curVP := s.DisplayViewport()
				pps := trimState.pps
				if pps <= 0 {
					pps = timeline.ClampPPS(curVP.PixelsPerSecond)
				}
				deltaSec := (float64(ev.X) - trimState.anchorX) / pps
				deltaDur := time.Duration(deltaSec * float64(time.Second))
				minDur := minInteractiveTrimDuration(pps, trimState.sourceDur, trimState.origDur)
				if trimState.edge == trimEdgeLeft {
					maxIn := max(trimState.origOut-minDur, 0)
					targetIn := min(max(trimState.origIn+deltaDur, 0), maxIn)
					if updated, ok := s.track.TrimLeft(trimState.clipID, targetIn); ok {
						hudX := updated.TimelineStart.Seconds()*pps - curVP.ScrollX
						s.mu.Lock()
						s.trim.lastSource = updated.SourceIn
						s.trim.lastDelta = updated.SourceIn - trimState.origIn
						s.trim.hudAnchorX = hudX
						s.mu.Unlock()
						if s.onTrimPreviewMove != nil {
							s.onTrimPreviewMove(updated.AssetID, updated.SourceIn, now)
						}
						s.invalidate()
					}
				} else {
					minOut := min(trimState.origIn+minDur, trimState.sourceDur)
					targetOut := max(min(trimState.origOut+deltaDur, trimState.sourceDur), minOut)
					if updated, ok := s.track.TrimRight(trimState.clipID, targetOut); ok {
						hudX := updated.TimelineEnd.Seconds()*pps - curVP.ScrollX
						s.mu.Lock()
						s.trim.lastSource = updated.SourceOut
						s.trim.lastDelta = updated.SourceOut - trimState.origOut
						s.trim.hudAnchorX = hudX
						s.mu.Unlock()
						if s.onTrimPreviewMove != nil {
							s.onTrimPreviewMove(updated.AssetID, updated.SourceOut, now)
						}
						s.invalidate()
					}
				}
				return true
			}

			if ro.pending || ro.active {
				if !ro.active && math.Abs(float64(ev.X)-ro.pressX) >= timelineReorderDragThreshold {
					s.mu.Lock()
					s.reorder.active = true
					s.reorderLiftAnim.setTarget(1, now, theme.Motion.Fast, !instant)
					s.insertLineAnim.setTarget(1, now, theme.Motion.Fast, !instant)
					s.mu.Unlock()
					ro.active = true
				}
				if ro.active {
					curClips := s.track.Clips()
					curVP := s.DisplayViewport()
					draggedW := 0.0
					if ro.origIndex >= 0 && ro.origIndex < len(curClips) {
						draggedW = curClips[ro.origIndex].Duration().Seconds() * timeline.ClampPPS(curVP.PixelsPerSecond)
					}
					draggedCenterX := float64(ev.X) - ro.grabOffsetX + draggedW*0.5
					newSlot := computeReorderSlot(curClips, ro.origIndex, curVP, draggedCenterX)
					s.mu.Lock()
					s.reorder.cursorX = float64(ev.X)
					slotChanged := newSlot != s.reorder.targetSlot
					s.reorder.targetSlot = newSlot
					if slotChanged {
						s.scheduleReorderMakeWayLocked(curClips, s.reorder.clipID, newSlot, now, !instant)
					}
					s.mu.Unlock()
					s.invalidate()
				}
				return true
			}

			if scrub {
				s.mu.Lock()
				s.scrubPointerX = float64(ev.X)
				s.mu.Unlock()
				if s.onScrubMove != nil {
					t := s.scrubToXQuiet(float64(ev.X))
					s.onScrubMove(t, now)
				} else {
					s.ScrubToX(float64(ev.X))
				}
				return true
			}

			curClips := s.track.Clips()
			curVP := s.DisplayViewport()
			_, hitClip, edge, hit := hitTestClip(curClips, curVP, float64(ev.X), float64(ev.Y), laneTop, clipH)
			newHoverID := ""
			newHoverEdge := trimEdgeNone
			if hit {
				newHoverID = hitClip.ID
				newHoverEdge = edge
			}
			s.mu.Lock()
			changed := newHoverID != s.hoverClipID || newHoverEdge != s.hoverEdge
			s.hoverClipID = newHoverID
			s.hoverEdge = newHoverEdge
			targetHover := float32(0)
			if newHoverEdge != trimEdgeNone {
				targetHover = 1
			}
			s.trimHoverAnim.setTarget(targetHover, now, theme.Motion.Fast, !instant)
			s.mu.Unlock()
			if changed {
				s.invalidate()
			}
			return false

		case mygoui.InputPointerUp:
			now := scrubEventTime(ev.Time, frameNow)
			s.mu.Lock()
			trimState := s.trim
			ro := s.reorder
			scrub := s.scrubbing
			scrubVPDirty := s.scrubViewportDirty
			s.scrubbing = false
			s.scrubAutoScrolling = false
			s.lastScrubAutoScrollAt = time.Time{}
			s.scrubViewportDirty = false
			s.mu.Unlock()

			if trimState.active {
				s.mu.Lock()
				s.lastTrimHUD = TrimHUDState{
					Active:     false,
					ClipID:     trimState.clipID,
					IsRight:    trimState.edge == trimEdgeRight,
					SourceTime: trimState.lastSource,
					Delta:      trimState.lastDelta,
					AnchorX:    trimState.hudAnchorX,
				}
				s.trim = trimDragState{}
				s.trimHUDAnim.setTarget(0, now, theme.Motion.Fast, !instant)
				s.mu.Unlock()

				if ev.Canceled {
					prevClips := s.track.Clips()
					s.mu.Lock()
					prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
					s.mu.Unlock()
					s.track.Restore(trimState.beforeSnap)
					newClips := s.track.Clips()
					s.mu.Lock()
					s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, !instant)
					s.mu.Unlock()
					s.notifyClipsChanged()
				} else if curClip, ok := s.track.ClipByID(trimState.clipID); ok && (curClip.SourceIn != trimState.origIn || curClip.SourceOut != trimState.origOut) {
					after := s.track.Snapshot()
					s.history.Push(timelineHistoryEntry{Before: trimState.beforeSnap, After: after})
					totalDur := s.track.TotalDuration()
					s.mu.Lock()
					fromScrollX := s.displayVP.ScrollX
					s.targetVP.ClampScroll(totalDur)
					if math.Abs(s.targetVP.ScrollX-fromScrollX) > 0.5 {
						s.applyViewportTransitionLocked(s.displayVP.PixelsPerSecond, fromScrollX, theme.Motion.Fast, now, !instant)
					} else {
						s.displayVP.ClampScroll(totalDur)
					}
					s.mu.Unlock()
					s.notifyClipsChanged()
				}
				if s.onTrimPreviewEnd != nil {
					s.onTrimPreviewEnd(now)
				}
				s.invalidate()
				return true
			}

			if ro.active {
				s.mu.Lock()
				liftOff := timelineReorderLiftY * s.reorderLiftAnim.cur
				s.reorder = reorderDragState{}
				s.insertLineAnim.setTarget(0, now, theme.Motion.Fast, !instant)
				s.reorderLiftAnim.setTarget(0, now, theme.Motion.Fast, !instant)
				s.mu.Unlock()

				if !ev.Canceled && ro.targetSlot != ro.origIndex && ro.targetSlot != ro.origIndex+1 {
					curVP := s.DisplayViewport()
					prevClips := s.track.Clips()
					s.mu.Lock()
					prevPos := s.captureClipVisualPositionsLocked(prevClips, now)
					floatingX := ro.cursorX - ro.grabOffsetX
					floatingStartSec := max((floatingX+curVP.ScrollX)/timeline.ClampPPS(curVP.PixelsPerSecond), 0)
					if p, ok := prevPos[ro.clipID]; ok {
						prevPos[ro.clipID] = [2]float64{floatingStartSec, p[1]}
					}
					s.mu.Unlock()

					destIdx := ro.targetSlot
					if ro.targetSlot > ro.origIndex {
						destIdx--
					}
					before := s.track.Snapshot()
					if s.track.MoveClip(ro.clipID, destIdx) {
						after := s.track.Snapshot()
						s.history.Push(timelineHistoryEntry{Before: before, After: after})
						newClips := s.track.Clips()
						s.mu.Lock()
						s.scheduleClipReflowLocked(prevClips, prevPos, newClips, now, !instant)
						if anim, ok := s.clipAnims[ro.clipID]; ok && !instant && !now.IsZero() {
							anim.fromYOff = float32(liftOff)
							s.clipAnims[ro.clipID] = anim
						}
						s.mu.Unlock()
						s.notifyClipsChanged()
					}
				} else {
					curClips := s.track.Clips()
					s.mu.Lock()
					prevPos := s.captureClipVisualPositionsLocked(curClips, now)
					s.scheduleClipReflowLocked(curClips, prevPos, curClips, now, !instant)
					s.mu.Unlock()
					s.invalidate()
				}
				return true
			}

			if ro.pending {
				s.mu.Lock()
				s.reorder = reorderDragState{}
				s.mu.Unlock()
				if !ev.Canceled {
					var t time.Duration
					if s.onScrubEnd != nil {
						t = s.scrubToXQuiet(float64(ev.X))
						s.onScrubEnd(t, now)
					} else {
						t = s.ScrubToX(float64(ev.X))
					}
					s.notifyPlayheadChanged(t)
				}
				return true
			}

			if !scrub {
				return false
			}
			var t time.Duration
			if !ev.Canceled {
				vpNow := s.DisplayViewport()
				evalX := float64(ev.X)
				if vpNow.Width > 0 {
					evalX = min(max(evalX, 0), vpNow.Width)
				}
				if s.onScrubEnd != nil {
					t = s.scrubToXQuiet(evalX)
				} else {
					t = s.ScrubToX(evalX)
				}
			} else {
				t = s.track.Playhead()
			}
			if s.onScrubEnd != nil {
				s.onScrubEnd(t, now)
			}
			if scrubVPDirty {
				s.notifyViewportChanged()
			}
			s.notifyPlayheadChanged(t)
			return true
		}
		return false
	})

	_, over := mygoui.DragOver[mediaDragPayload](canvasEl)
	dropped, didDrop := mygoui.Drop[mediaDragPayload](canvasEl)
	px, _, pOver := canvasEl.PointerPosition()
	now := c.Now()

	switch {
	case over:
		s.mu.Lock()
		dragX := s.lastDragLocalX
		if pOver {
			dragX = float64(px)
		}
		slot := timeline.ComputeInsertSlot(clips, vp, dragX)
		s.dragInsertActive = true
		s.dragInsertSlot = slot
		s.lastDragLocalX = dragX
		s.insertLineAnim.setTarget(1, now, theme.Motion.Fast, !c.Instant())
		s.makeWayAnim.setTarget(1, now, theme.Motion.Fast, !c.Instant())
		s.mu.Unlock()
	case didDrop:
		s.mu.Lock()
		dropX := s.lastDragLocalX
		if pOver {
			dropX = float64(px)
		}
		slot := timeline.ComputeInsertSlot(clips, vp, dropX)
		s.dragInsertActive = false
		s.dragInsertSlot = timeline.InsertSlot{}
		s.insertLineAnim.setTarget(0, now, theme.Motion.Fast, !c.Instant())
		s.makeWayAnim.setTarget(0, now, theme.Motion.Fast, !c.Instant())
		s.mu.Unlock()
		if len(dropped.AssetIDs) > 0 && s.InsertAssetsAt(slot.Index, dropped.AssetIDs) > 0 {
			if s.onTrackInteracted != nil {
				s.onTrackInteracted()
			}
		}
		clips = s.track.Clips()
		total = s.track.TotalDuration()
		playhead = s.track.Playhead()
	default:
		s.mu.Lock()
		s.dragInsertActive = false
		s.dragInsertSlot = timeline.InsertSlot{}
		if !s.reorder.active {
			s.insertLineAnim.setTarget(0, now, theme.Motion.Fast, !c.Instant())
		}
		s.makeWayAnim.setTarget(0, now, theme.Motion.Fast, !c.Instant())
		s.mu.Unlock()
	}

	selectedIDs := s.track.SelectedClipIDs()
	selectedMap := make(map[string]bool, len(selectedIDs))
	for _, id := range selectedIDs {
		selectedMap[id] = true
	}

	dragActive, dragSlot := s.DragInsertPreview()

	s.mu.Lock()
	hasDynamicStaticLayer := s.animActive ||
		len(s.clipAnims) > 0 ||
		len(s.exitingClips) > 0 ||
		s.splitPulse.active ||
		s.trim.active ||
		s.reorder.active ||
		dragActive ||
		s.insertLineAnim.cur > 0.01 ||
		s.reorderLiftAnim.cur > 0.01 ||
		s.makeWayAnim.cur > 0.01
	s.mu.Unlock()
	canvasEl.Children(func() {
		staticLayer := mygoui.Box(c).
			Key("timeline-static-layer").
			Fill().
			IgnoreInput(true)
		if !hasDynamicStaticLayer {
			staticLayer = staticLayer.Cache()
		}
		staticLayer.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
			drawTimelineStaticLayer(
				p, r, s, pal, lang, now, instant,
				clips, vp, selectedMap, assetMeta,
				dragActive, dragSlot, services,
			)
		})

		mygoui.Box(c).
			Key("timeline-playhead-overlay").
			Absolute().
			Fill().
			IgnoreInput(true).
			Draw(func(p *mygoui.Painter, r mygoui.Rect) {
				drawTimelineDynamicOverlay(p, r, s, pal, lang, now, instant, clips, total, playhead, vp, assetMeta)
			})

		if len(clips) == 0 {
			renderTimelineEmptyOverlay(c, pal, lang, dragActive)
		}
	})
}

func renderTimelineEmptyOverlay(
	c *mygoui.Context,
	pal theme.Palette,
	lang i18n.Language,
	dragActive bool,
) {
	titleKey := i18n.KeyTimelineEmptyTitle
	if dragActive {
		titleKey = i18n.KeyTimelineDropInsertHint
	}

	mygoui.Column(c).
		Absolute().
		Left(0).
		Top(theme.Spacing.TimelineRulerHeight).
		Right(0).
		Bottom(0).
		Center().
		Padding(theme.Spacing.MD).
		Gap(theme.Spacing.XS).
		IgnoreInput(true).
		Children(func() {
			mygoui.Text(c, i18n.T(lang, titleKey)).
				FontSize(theme.Typography.SizeSM).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(pal.Text)
			if !dragActive {
				mygoui.Text(c, i18n.T(lang, i18n.KeyTimelineEmptyHint)).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)
			}
		})
}

func computeTrackLaneGeometry(r mygoui.Rect) (rulerH, waveTop, waveH, laneTop, clipH float32) {
	rulerH = min(theme.Spacing.TimelineRulerHeight, r.H)
	waveTop = r.Y + rulerH
	waveH = min(theme.Spacing.TimelineWaveformHeight, max(r.H-rulerH-40, 0))
	scrollReserve := theme.Spacing.TimelineScrollbarHeight
	trackAvail := max(r.H-rulerH-waveH-scrollReserve, 0)
	padTop := theme.Spacing.TimelineTrackPadTop
	padBottom := theme.Spacing.TimelineTrackPadBottom
	clipH = clampFloat32(
		trackAvail-padTop-padBottom,
		theme.Spacing.TimelineClipMinHeight,
		theme.Spacing.TimelineClipMaxHeight,
	)
	if trackAvail < clipH+8 {
		clipH = max(trackAvail-8, 20)
	}
	slack := trackAvail - clipH - padTop - padBottom
	laneTop = waveTop + waveH + max(padTop+slack*0.5, min(padTop, (trackAvail-clipH)*0.5))
	return rulerH, waveTop, waveH, laneTop, clipH
}

func hitTestClip(clips []timeline.Clip, vp timeline.Viewport, x, y float64, laneTop, clipH float32) (int, timeline.Clip, trimEdge, bool) {
	if y < float64(laneTop) || y > float64(laneTop+clipH) || len(clips) == 0 {
		return 0, timeline.Clip{}, trimEdgeNone, false
	}
	resolveEdge := func(x0, x1 float64) trimEdge {
		w := x1 - x0
		if w < timelineTrimHotzoneMinClipPx {
			return trimEdgeNone
		}
		hz := min(float64(theme.Spacing.TimelineTrimHotzoneWidth), max(w*0.3, 2))
		if x <= x0+hz {
			return trimEdgeLeft
		}
		if x >= x1-hz {
			return trimEdgeRight
		}
		return trimEdgeNone
	}
	for i, c := range clips {
		x0 := vp.TimeToX(c.TimelineStart)
		x1 := vp.TimeToX(c.TimelineEnd)
		if x >= x0 && x <= x1 {
			return i, c, resolveEdge(x0, x1), true
		}
	}
	first := clips[0]
	firstX0 := vp.TimeToX(first.TimelineStart)
	firstX1 := vp.TimeToX(first.TimelineEnd)
	if x >= firstX0-2 && x < firstX0 {
		return 0, first, resolveEdge(firstX0, firstX1), true
	}
	lastIdx := len(clips) - 1
	last := clips[lastIdx]
	lastX0 := vp.TimeToX(last.TimelineStart)
	lastX1 := vp.TimeToX(last.TimelineEnd)
	if x > lastX1 && x <= lastX1+2 {
		return lastIdx, last, resolveEdge(lastX0, lastX1), true
	}
	return 0, timeline.Clip{}, trimEdgeNone, false
}

func computeReorderSlot(clips []timeline.Clip, origIndex int, vp timeline.Viewport, draggedCenterX float64) int {
	destIdx := 0
	for i, c := range clips {
		if i == origIndex {
			continue
		}
		mid := (vp.TimeToX(c.TimelineStart) + vp.TimeToX(c.TimelineEnd)) * 0.5
		if draggedCenterX > mid {
			destIdx++
		}
	}
	if destIdx >= origIndex {
		return destIdx + 1
	}
	return destIdx
}

func drawTimelineStaticLayer(
	p *mygoui.Painter,
	r mygoui.Rect,
	s *TimelineState,
	pal theme.Palette,
	lang i18n.Language,
	now time.Time,
	instant bool,
	clips []timeline.Clip,
	vp timeline.Viewport,
	selected map[string]bool,
	assetMeta map[string]timelineAssetMeta,
	dragActive bool,
	dragSlot timeline.InsertSlot,
	services mygoui.Services,
) {
	if r.W <= 0 || r.H <= 0 {
		return
	}

	drawVP := vp
	if drawVP.Width <= 0 {
		drawVP.Width = float64(r.W)
	}

	rulerH, waveTop, waveH, laneTop, clipH := computeTrackLaneGeometry(r)

	// Snapshot animation state under lock
	s.mu.Lock()
	var clipAnimCopy map[string]clipVisualAnim
	if len(s.clipAnims) > 0 {
		clipAnimCopy = make(map[string]clipVisualAnim, len(s.clipAnims))
		maps.Copy(clipAnimCopy, s.clipAnims)
	}
	exitingCopy := append([]exitingClipAnim(nil), s.exitingClips...)
	splitPulse := s.splitPulse
	trimState := s.trim
	ro := s.reorder
	hoverID := s.hoverClipID
	hoverEdge := s.hoverEdge
	insertAlpha := s.insertLineAnim.cur
	trimHoverAlpha := s.trimHoverAnim.cur
	reorderLift := s.reorderLiftAnim.cur
	makeWayAlpha := s.makeWayAnim.cur
	lastInsertX := s.lastInsertX
	hasLastInsertX := s.hasLastInsertX
	s.mu.Unlock()

	// Split micro-nudge progress
	splitNudge := float32(0)
	splitAlpha := float32(0)
	if splitPulse.active && splitPulse.dur > 0 && !now.IsZero() {
		u := float64(now.Sub(splitPulse.start)) / float64(splitPulse.dur)
		if u >= 0 && u < 1 {
			eased := easeOutCubic(u)
			splitAlpha = float32(1 - eased)
			splitNudge = float32(timelineSplitNudgePx * math.Sin(u*math.Pi))
		}
	}

	drawTimelineStaticContent(
		p, r, s, pal, lang, now, instant,
		clips, drawVP, selected, assetMeta,
		dragActive, dragSlot, services,
		rulerH, waveTop, waveH, laneTop, clipH,
		clipAnimCopy, exitingCopy, splitPulse, splitNudge, splitAlpha,
		trimState, ro, hoverID, hoverEdge,
		insertAlpha, trimHoverAlpha, reorderLift, makeWayAlpha,
		lastInsertX, hasLastInsertX,
	)
}

func drawTimelineDynamicOverlay(
	p *mygoui.Painter,
	r mygoui.Rect,
	s *TimelineState,
	pal theme.Palette,
	lang i18n.Language,
	now time.Time,
	instant bool,
	clips []timeline.Clip,
	total time.Duration,
	playhead time.Duration,
	vp timeline.Viewport,
	assetMeta map[string]timelineAssetMeta,
) {
	if r.W <= 0 || r.H <= 0 {
		return
	}

	drawVP := vp
	if drawVP.Width <= 0 {
		drawVP.Width = float64(r.W)
	}

	rulerH, _, _, laneTop, clipH := computeTrackLaneGeometry(r)
	drawTimelineFilmstripOverlay(p, r, s, pal, now, instant, clips, drawVP, assetMeta, laneTop, clipH)

	// Playhead cursor (changes on every scrub/playback frame).
	if len(clips) > 0 && total >= 0 {
		px := r.X + float32(drawVP.TimeToX(playhead))
		if px >= r.X-8 && px <= r.X+r.W+8 {
			hw := theme.Spacing.TimelinePlayheadHeadW * 0.5
			hh := theme.Spacing.TimelinePlayheadHeadH
			topY := max(r.Y+rulerH-hh-2, r.Y+1)
			botY := r.Y + rulerH
			head := (&mygoui.Path{}).
				MoveTo(px-hw, topY).
				LineTo(px+hw, topY).
				LineTo(px+hw, topY+hh*0.55).
				LineTo(px, botY).
				LineTo(px-hw, topY+hh*0.55).
				Close()
			p.FillPath(head, pal.TimelinePlayhead)
			p.Line(px, botY, px, r.Y+r.H, 1.5, pal.TimelinePlayhead)
		}
	}

	s.mu.Lock()
	trimHUDAlpha := s.trimHUDAnim.cur
	trimState := s.trim
	lastHUD := s.lastTrimHUD
	s.mu.Unlock()

	// Floating tabular Trim HUD pill.
	if trimHUDAlpha > 0.01 {
		hud := lastHUD
		if trimState.active {
			hud = TrimHUDState{
				Active:     true,
				ClipID:     trimState.clipID,
				IsRight:    trimState.edge == trimEdgeRight,
				SourceTime: trimState.lastSource,
				Delta:      trimState.lastDelta,
				AnchorX:    trimState.hudAnchorX,
			}
		}
		drawTrimHUD(p, r, pal, lang, hud, laneTop, trimHUDAlpha)
	}
}
func drawTimelineStaticContent(
	p *mygoui.Painter,
	r mygoui.Rect,
	s *TimelineState,
	pal theme.Palette,
	lang i18n.Language,
	now time.Time,
	instant bool,
	clips []timeline.Clip,
	drawVP timeline.Viewport,
	selected map[string]bool,
	assetMeta map[string]timelineAssetMeta,
	dragActive bool,
	dragSlot timeline.InsertSlot,
	services mygoui.Services,
	rulerH, waveTop, waveH, laneTop, clipH float32,
	clipAnimCopy map[string]clipVisualAnim,
	exitingCopy []exitingClipAnim,
	splitPulse splitPulseAnim,
	splitNudge, splitAlpha float32,
	trimState trimDragState,
	ro reorderDragState,
	hoverID string,
	hoverEdge trimEdge,
	insertAlpha, trimHoverAlpha, reorderLift, makeWayAlpha float32,
	lastInsertX float32,
	hasLastInsertX bool,
) {
	rulerRect := mygoui.Rect{X: r.X, Y: r.Y, W: r.W, H: rulerH}
	p.Fill(rulerRect, pal.TimelineRulerBg, 0)
	p.Line(r.X, r.Y+rulerH, r.X+r.W, r.Y+rulerH, 1, pal.Border)

	// Ruler ticks and monospace labels
	ticks := timeline.ComputeRulerTicks(drawVP, float64(theme.Spacing.TimelineRulerMinMajorPx))
	for _, tk := range ticks {
		tx := r.X + float32(tk.X)
		if tx < r.X-1 || tx > r.X+r.W+1 {
			continue
		}
		if tk.Major {
			p.Line(tx, r.Y+rulerH-10, tx, r.Y+rulerH, 1, pal.TimelineTickMajor)
			if tk.Label != "" && tx+4 < r.X+r.W-18 {
				p.RichText(tx+4, r.Y+3, 0, mygoui.Span{
					Text:     tk.Label,
					Font:     theme.Typography.MonoFamily,
					Features: theme.Typography.TabularNums,
					Size:     theme.Typography.SizeXS,
					Color:    pal.TextMuted,
				})
			}
		} else {
			p.Line(tx, r.Y+rulerH-5, tx, r.Y+rulerH, 1, pal.TimelineTickMinor)
		}
	}

	pps := timeline.ClampPPS(drawVP.PixelsPerSecond)
	for _, ex := range exitingCopy {
		alpha := float32(0)
		if ex.dur > 0 && !now.IsZero() {
			u := float64(now.Sub(ex.start)) / float64(ex.dur)
			alpha = float32(1 - easeOutCubic(u))
		}
		if alpha <= 0.01 {
			continue
		}
		rawX0 := r.X + float32(ex.startSec*pps-drawVP.ScrollX)
		rawX1 := r.X + float32((ex.startSec+ex.durSec)*pps-drawVP.ScrollX)
		if rawX1 < r.X-4 || rawX0 > r.X+r.W+4 {
			continue
		}
		drawX0 := max(rawX0, r.X-2)
		drawX1 := min(rawX1, r.X+r.W+2)
		drawW := max(drawX1-drawX0, 1)
		clipRect := mygoui.Rect{X: drawX0, Y: laneTop, W: drawW, H: clipH}
		clipBg := pal.TimelineClipA
		if ex.isAltColor {
			clipBg = pal.TimelineClipB
		}
		p.Fill(clipRect, clipBg.Alpha(alpha), theme.Radius.SM)
		p.Clip(clipRect, theme.Radius.SM, func() {
			drawClipFilmstrip(p, s, pal, now, instant, ex.clip, assetMeta[ex.clip.AssetID], rawX0, drawX0, drawX1, laneTop, clipH, drawVP, services, alpha)
			drawClipHeaderOverlay(p, s, pal, lang, ex.clip, assetMeta[ex.clip.AssetID].missing, drawX0, laneTop, drawW, clipH, alpha)
		})
		p.Stroke(clipRect, pal.TimelineClipBorder.Alpha(alpha), theme.Radius.SM, theme.Spacing.TimelineClipBorderWidth)
		drawClipHalfWaveform(p, s, pal, ex.clip, assetMeta[ex.clip.AssetID], false, rawX0, drawX0, drawX1, waveTop, waveH, drawVP, alpha)
	}

	// 2. Active clips (magnetic positions stay gapless during live trim and animate on reflow)
	var (
		draggedClip     *timeline.Clip
		draggedAltColor bool
	)

	drawActiveClip := func(i int, clip timeline.Clip, startSec, durSec float64, yOff, alpha float32) {
		makeWayShift := float32(0)
		if dragActive && makeWayAlpha > 0.01 && i >= dragSlot.Index {
			makeWayShift = float32(timelineMakeWayShiftPx) * makeWayAlpha
		}

		nudge := float32(0)
		if splitNudge > 0 {
			switch clip.ID {
			case splitPulse.leftID:
				nudge = -splitNudge
			case splitPulse.rightID:
				nudge = splitNudge
			}
		}

		rawX0 := r.X + float32(startSec*pps-drawVP.ScrollX) + makeWayShift + nudge
		rawX1 := r.X + float32((startSec+durSec)*pps-drawVP.ScrollX) + makeWayShift + nudge
		if rawX1 < r.X-4 || rawX0 > r.X+r.W+4 {
			return
		}
		drawX0 := max(rawX0, r.X-2)
		drawX1 := min(rawX1, r.X+r.W+2)
		drawW := max(drawX1-drawX0, 3)
		y := laneTop + yOff

		meta := assetMeta[clip.AssetID]
		clipRect := mygoui.Rect{X: drawX0, Y: y, W: drawW, H: clipH}
		clipBg := pal.TimelineClipA
		if i%2 == 1 {
			clipBg = pal.TimelineClipB
		}
		p.Fill(clipRect, clipBg.Alpha(alpha), theme.Radius.SM)
		if meta.missing {
			p.Fill(clipRect, pal.Danger.Alpha(0.14*alpha), theme.Radius.SM)
		}

		p.Clip(clipRect, theme.Radius.SM, func() {
			drawClipFilmstrip(p, s, pal, now, instant, clip, meta, rawX0, drawX0, drawX1, y, clipH, drawVP, services, alpha)
			drawClipHeaderOverlay(p, s, pal, lang, clip, meta.missing, drawX0, y, drawW, clipH, alpha)
		})

		switch {
		case meta.missing && selected[clip.ID]:
			p.Stroke(clipRect, pal.Danger.Alpha(alpha), theme.Radius.SM, theme.Spacing.TimelineClipSelectedBorderWidth)
		case meta.missing:
			p.Stroke(clipRect, pal.Danger.Alpha(0.85*alpha), theme.Radius.SM, theme.Spacing.TimelineClipBorderWidth)
		case selected[clip.ID]:
			p.Stroke(clipRect, pal.TimelineClipSelected.Alpha(alpha), theme.Radius.SM, theme.Spacing.TimelineClipSelectedBorderWidth)
		default:
			p.Stroke(clipRect, pal.TimelineClipBorder.Alpha(alpha), theme.Radius.SM, theme.Spacing.TimelineClipBorderWidth)
		}

		// Trim handle indicator on active/hovered edge
		var edgeAlpha float32
		var activeEdge trimEdge
		if trimState.active && trimState.clipID == clip.ID {
			edgeAlpha = 1
			activeEdge = trimState.edge
		} else if !ro.active && hoverID == clip.ID && hoverEdge != trimEdgeNone && trimHoverAlpha > 0.01 {
			edgeAlpha = trimHoverAlpha
			activeEdge = hoverEdge
		}
		if edgeAlpha > 0.01 {
			barW := theme.Spacing.TimelineTrimHandleWidth
			barX := drawX0
			if activeEdge == trimEdgeRight {
				barX = drawX0 + drawW - barW
			}
			p.Clip(clipRect, theme.Radius.SM, func() {
				p.Fill(mygoui.Rect{X: barX, Y: y, W: barW, H: clipH}, pal.TimelineTrimHandle.Alpha(edgeAlpha), 0)
			})
		}

		drawClipHalfWaveform(p, s, pal, clip, meta, selected[clip.ID], rawX0, drawX0, drawX1, waveTop, waveH, drawVP, alpha)
	}

	for i, clip := range clips {
		if ro.active && clip.ID == ro.clipID {
			cCopy := clip
			draggedClip = &cCopy
			draggedAltColor = i%2 == 1
			continue
		}

		startSec := clip.TimelineStart.Seconds()
		durSec := clip.Duration().Seconds()
		yOff := float32(0)
		alpha := float32(1)
		if !trimState.active {
			if anim, ok := clipAnimCopy[clip.ID]; ok {
				startSec, durSec, yOff, alpha, _ = anim.eval(now)
			}
		}

		drawActiveClip(i, clip, startSec, durSec, yOff, alpha)
	}

	// 3. Split seam flash
	if splitAlpha > 0.01 {
		sx := r.X + float32(drawVP.TimeToX(splitPulse.cutTime))
		if sx >= r.X-4 && sx <= r.X+r.W+4 {
			p.Line(sx, laneTop-4, sx, laneTop+clipH+4, 2, pal.TimelinePlayhead.Alpha(splitAlpha))
		}
	}

	// 4. Dragged clip floating ON TOP during reorder
	if draggedClip != nil {
		clip := *draggedClip
		durPx := float32(clip.Duration().Seconds() * pps)
		rawX0 := r.X + float32(ro.cursorX-ro.grabOffsetX)
		rawX1 := rawX0 + durPx
		drawX0 := max(rawX0, r.X-2)
		drawX1 := min(rawX1, r.X+r.W+2)
		drawW := max(drawX1-drawX0, 1)
		y := laneTop + float32(timelineReorderLiftY)*reorderLift

		p.Fill(mygoui.Rect{X: drawX0 + 1, Y: y + 4, W: drawW, H: clipH}, pal.Background.Alpha(0.35*reorderLift), theme.Radius.SM)

		clipRect := mygoui.Rect{X: drawX0, Y: y, W: drawW, H: clipH}
		clipBg := pal.TimelineClipA
		if draggedAltColor {
			clipBg = pal.TimelineClipB
		}
		p.Fill(clipRect, clipBg, theme.Radius.SM)
		dragMeta := assetMeta[clip.AssetID]
		if dragMeta.missing {
			p.Fill(clipRect, pal.Danger.Alpha(0.14), theme.Radius.SM)
		}
		p.Clip(clipRect, theme.Radius.SM, func() {
			drawClipFilmstrip(p, s, pal, now, instant, clip, dragMeta, rawX0, drawX0, drawX1, y, clipH, drawVP, services, 1)
			drawClipHeaderOverlay(p, s, pal, lang, clip, dragMeta.missing, drawX0, y, drawW, clipH, 1)
		})
		dragBorder := pal.TimelineClipSelected
		if dragMeta.missing {
			dragBorder = pal.Danger
		}
		p.Stroke(clipRect, dragBorder, theme.Radius.SM, theme.Spacing.TimelineClipSelectedBorderWidth)

		drawClipHalfWaveform(p, s, pal, clip, dragMeta, true, rawX0, drawX0, drawX1, waveTop, waveH, drawVP, 1)
	}

	// 5. Insertion indicator line (MediaBin drag-over OR clip reorder)
	if insertAlpha > 0.01 {
		var ix float32
		showLine := false
		switch {
		case dragActive:
			ix = clampFloat32(r.X+float32(dragSlot.X), r.X+1, r.X+r.W-1)
			showLine = true
		case ro.active:
			destIdx := ro.targetSlot
			if ro.targetSlot > ro.origIndex {
				destIdx--
			}
			boundarySec := 0.0
			cnt := 0
			for i, c := range clips {
				if i == ro.origIndex {
					continue
				}
				if cnt >= destIdx {
					break
				}
				boundarySec += c.Duration().Seconds()
				cnt++
			}
			ix = clampFloat32(r.X+float32(boundarySec*pps-drawVP.ScrollX), r.X+1, r.X+r.W-1)
			showLine = true
		case hasLastInsertX:
			ix = clampFloat32(lastInsertX, r.X+1, r.X+r.W-1)
			showLine = true
		}
		if showLine {
			if dragActive || ro.active {
				s.mu.Lock()
				s.lastInsertX = ix
				s.hasLastInsertX = true
				s.mu.Unlock()
			}
			lineCol := pal.TimelineInsertLine.Alpha(insertAlpha)
			p.Line(ix, laneTop-4, ix, laneTop+clipH+4, 2, lineCol)
			p.Fill(mygoui.Rect{X: ix - 3, Y: laneTop - 6, W: 6, H: 3}, lineCol, 1)
			p.Fill(mygoui.Rect{X: ix - 3, Y: laneTop + clipH + 3, W: 6, H: 3}, lineCol, 1)
		}
	}

}

func drawTrimHUD(
	p *mygoui.Painter,
	r mygoui.Rect,
	pal theme.Palette,
	lang i18n.Language,
	hud TrimHUDState,
	laneTop float32,
	alpha float32,
) {
	labelKey := i18n.KeyTimelineTrimIn
	if hud.IsRight {
		labelKey = i18n.KeyTimelineTrimOut
	}
	text := fmt.Sprintf("%s: %s (%s)",
		i18n.T(lang, labelKey),
		timeline.FormatTimecode(hud.SourceTime),
		timeline.FormatTrimDelta(hud.Delta),
	)
	span := mygoui.Span{
		Text:     text,
		Font:     theme.Typography.MonoFamily,
		Features: theme.Typography.TabularNums,
		Size:     theme.Typography.SizeXS,
		Weight:   theme.Typography.WeightMedium,
		Color:    pal.PreviewOverlayText.Alpha(alpha),
	}
	tw, th := p.MeasureText(0, span)
	padX := float32(7)
	padY := float32(3)
	pillW := tw + padX*2
	pillH := th + padY*2
	slideY := (1 - alpha) * 4

	pillX := clampFloat32(r.X+float32(hud.AnchorX)-pillW*0.5, r.X+4, max(r.X+r.W-pillW-4, r.X+4))
	pillY := max(laneTop-pillH-6+slideY, r.Y+2)

	pillRect := mygoui.Rect{X: pillX, Y: pillY, W: pillW, H: pillH}
	p.Fill(pillRect, pal.PreviewOverlayBg.Alpha(alpha), theme.Radius.SM)
	p.Stroke(pillRect, pal.Border.Alpha(alpha), theme.Radius.SM, 1)
	p.RichText(pillX+padX, pillY+padY, 0, span)
}

func (s *TimelineState) stepScrubAutoScroll(now time.Time) bool {
	total := s.track.TotalDuration()

	s.mu.Lock()
	if !s.scrubbing {
		s.scrubAutoScrolling = false
		s.lastScrubAutoScrollAt = time.Time{}
		s.mu.Unlock()
		return false
	}
	vp := s.displayVP
	contentW := vp.ContentWidth(total)
	maxScroll := vp.MaxScrollX(total)
	if vp.Width <= 0 || contentW <= vp.Width+1 || maxScroll <= 0.5 {
		s.scrubAutoScrolling = false
		s.lastScrubAutoScrollAt = time.Time{}
		s.mu.Unlock()
		return false
	}

	zone := min(timelineScrubAutoScrollZonePx, vp.Width*0.18)
	localX := s.scrubPointerX
	var dir, strength float64
	switch {
	case localX >= vp.Width-zone && vp.ScrollX < maxScroll-0.5:
		dir = 1.0
		strength = min(max((localX-(vp.Width-zone))/zone, 0.05), 2.0)
	case localX <= zone && vp.ScrollX > 0.5:
		dir = -1.0
		strength = min(max((zone-localX)/zone, 0.05), 2.0)
	default:
		s.scrubAutoScrolling = false
		s.lastScrubAutoScrollAt = time.Time{}
		s.mu.Unlock()
		return false
	}

	if !s.scrubAutoScrolling || s.lastScrubAutoScrollAt.IsZero() {
		s.scrubAutoScrolling = true
		s.lastScrubAutoScrollAt = now
		s.mu.Unlock()
		return true
	}
	dt := now.Sub(s.lastScrubAutoScrollAt)
	if dt <= 0 {
		s.mu.Unlock()
		return true
	}
	if dt > timelineScrubAutoScrollMaxDt {
		dt = timelineScrubAutoScrollMaxDt
	}
	s.lastScrubAutoScrollAt = now

	tNorm := min(strength, 1.0)
	speed := timelineScrubAutoScrollMinSpeed + (timelineScrubAutoScrollMaxSpeed-timelineScrubAutoScrollMinSpeed)*tNorm*tNorm
	if strength > 1.0 {
		speed += (strength - 1.0) * 450.0
	}
	newScroll := min(max(vp.ScrollX+dir*speed*dt.Seconds(), 0), maxScroll)
	if math.Abs(newScroll-vp.ScrollX) < 0.01 {
		s.scrubAutoScrolling = false
		s.mu.Unlock()
		return false
	}

	s.targetVP.ScrollX = newScroll
	s.displayVP.ScrollX = newScroll
	s.animActive = false
	s.autoFollowPaused = false
	s.clearFitToggleLocked()
	s.scrubViewportDirty = true
	evalVP := s.displayVP
	onMove := s.onScrubMove
	s.mu.Unlock()

	evalX := min(max(localX, 0), evalVP.Width)
	playhead := s.track.SetPlayhead(evalVP.XToTime(evalX))
	if onMove != nil {
		onMove(playhead, now)
	}
	return true
}

func (s *TimelineState) hasAnimatingFilmstrips(
	clips []timeline.Clip,
	vp timeline.Viewport,
	assetMeta map[string]timelineAssetMeta,
	now time.Time,
	instant bool,
) bool {
	if instant || s.filmstrips == nil || len(clips) == 0 {
		return false
	}
	checked := make(map[string]bool, len(assetMeta))
	for _, clip := range clips {
		if vp.Width > 0 {
			x0 := vp.TimeToX(clip.TimelineStart)
			x1 := vp.TimeToX(clip.TimelineEnd)
			if x1 < -4 || x0 > vp.Width+4 {
				continue
			}
		}
		meta := assetMeta[clip.AssetID]
		if meta.missing || meta.effectivePath == "" || meta.duration <= 0 || clip.SourceDuration <= 0 {
			continue
		}
		if checked[meta.effectivePath] {
			continue
		}
		checked[meta.effectivePath] = true

		strip, status := s.filmstrips.RequestStatus(meta.effectivePath, meta.duration)
		switch status {
		case media.FilmstripPending:
			return true
		case media.FilmstripReady:
			s.mu.Lock()
			_, hasBmp := s.stripBitmaps[strip.Path]
			failed := s.stripFailed[strip.Path]
			fadeStart, hasFade := s.stripFadeStart[strip.Path]
			s.mu.Unlock()
			if !hasBmp && !failed {
				return true
			}
			if hasBmp && !now.IsZero() {
				if !hasFade {
					return true
				}
				if now.Sub(fadeStart) < theme.Motion.Standard {
					return true
				}
			}
		}
	}
	return false
}

func (s *TimelineState) filmstripFadeAlpha(stripPath string, now time.Time, instant bool) float32 {
	if instant || now.IsZero() {
		return 1
	}
	s.mu.Lock()
	start, ok := s.stripFadeStart[stripPath]
	if !ok {
		s.stripFadeStart[stripPath] = now
		s.mu.Unlock()
		return 0.02
	}
	s.mu.Unlock()
	dur := theme.Motion.Standard
	if dur <= 0 {
		return 1
	}
	u := float64(now.Sub(start)) / float64(dur)
	if u >= 1 {
		return 1
	}
	if u <= 0 {
		return 0.02
	}
	return float32(easeOutCubic(u))
}

func (s *TimelineState) markFilmstripFadeStart(stripPath string, now time.Time, instant bool) {
	if instant || now.IsZero() {
		return
	}
	s.mu.Lock()
	if _, ok := s.stripFadeStart[stripPath]; !ok {
		s.stripFadeStart[stripPath] = now
	}
	s.mu.Unlock()
}

func drawTimelineFilmstripOverlay(
	p *mygoui.Painter,
	r mygoui.Rect,
	s *TimelineState,
	pal theme.Palette,
	now time.Time,
	instant bool,
	clips []timeline.Clip,
	vp timeline.Viewport,
	assetMeta map[string]timelineAssetMeta,
	laneTop, clipH float32,
) {
	if instant || now.IsZero() || s.filmstrips == nil || len(clips) == 0 || clipH <= 2 {
		return
	}
	const periodSec = 1.15
	phase := math.Mod(float64(now.UnixNano())/1e9, periodSec) / periodSec
	if phase < 0 {
		phase += 1
	}
	peakAlpha := float32(0.09)
	if !pal.Dark {
		peakAlpha = 0.08
	}

	for i, clip := range clips {
		rawX0 := r.X + float32(vp.TimeToX(clip.TimelineStart))
		rawX1 := r.X + float32(vp.TimeToX(clip.TimelineEnd))
		if rawX1 < r.X-4 || rawX0 > r.X+r.W+4 {
			continue
		}
		drawX0 := max(rawX0, r.X)
		drawX1 := min(rawX1, r.X+r.W)
		span := drawX1 - drawX0
		if span < 8 {
			continue
		}

		meta := assetMeta[clip.AssetID]
		if meta.missing || meta.effectivePath == "" || meta.duration <= 0 || clip.SourceDuration <= 0 {
			continue
		}
		strip, status := s.filmstrips.RequestStatus(meta.effectivePath, meta.duration)
		if status == media.FilmstripFailed {
			continue
		}

		veilAlpha := float32(1)
		if status == media.FilmstripReady {
			s.mu.Lock()
			_, hasBmp := s.stripBitmaps[strip.Path]
			failed := s.stripFailed[strip.Path]
			s.mu.Unlock()
			if failed {
				continue
			}
			if hasBmp {
				fadeAlpha := s.filmstripFadeAlpha(strip.Path, now, instant)
				if fadeAlpha >= 0.999 {
					continue
				}
				veilAlpha = 1 - fadeAlpha
			}
		}

		clipRect := mygoui.Rect{X: drawX0, Y: laneTop, W: span, H: clipH}
		clipBg := pal.TimelineClipA
		if i%2 == 1 {
			clipBg = pal.TimelineClipB
		}
		p.Clip(clipRect, theme.Radius.SM, func() {
			if status == media.FilmstripReady && veilAlpha < 0.999 {
				headerH := min(float32(20), clipH)
				if clipH > headerH {
					p.Fill(mygoui.Rect{
						X: drawX0,
						Y: laneTop + headerH,
						W: span,
						H: clipH - headerH,
					}, clipBg.Alpha(veilAlpha), 0)
				}
			}
			bandW := clampFloat32(span*0.42, 40, 160)
			bandCenter := (drawX0 - bandW*0.6) + float32(phase)*(span+bandW*1.2)
			const slicesCount = 3
			sliceW := bandW / slicesCount
			for k := range slicesCount {
				sx0 := bandCenter - bandW*0.5 + float32(k)*sliceW
				sx1 := sx0 + sliceW
				clamped0 := max(sx0, drawX0)
				clamped1 := min(sx1, drawX1)
				if clamped1 <= clamped0 {
					continue
				}
				u := (float64(k) + 0.5) / float64(slicesCount)
				bell := float32(math.Sin(u * math.Pi))
				p.Fill(mygoui.Rect{
					X: clamped0,
					Y: laneTop,
					W: clamped1 - clamped0,
					H: clipH,
				}, pal.Text.Alpha(peakAlpha*bell*veilAlpha), 0)
			}
		})
	}
}

func drawClipFilmstripPlaceholders(
	p *mygoui.Painter,
	pal theme.Palette,
	rawX0, drawX0, drawX1, laneTop, clipH float32,
	alpha float32,
) {
	span := drawX1 - drawX0
	if span <= 1 || clipH <= 2 || alpha <= 0.01 {
		return
	}
	tileW := max(clipH*16.0/9.0, 24)
	firstTile := max(int(math.Floor(float64((drawX0-rawX0)/tileW))), 0)
	lastTile := max(int(math.Ceil(float64((drawX1-rawX0)/tileW))), firstTile)
	cellLineCol := pal.Text.Alpha(0.06 * alpha)
	for tileIdx := firstTile + 1; tileIdx < lastTile; tileIdx++ {
		lx := rawX0 + float32(tileIdx)*tileW
		if lx > drawX0+1 && lx < drawX1-1 {
			p.Line(lx, laneTop+1, lx, laneTop+clipH-1, 1, cellLineCol)
		}
	}
}

func drawClipFilmstrip(
	p *mygoui.Painter,
	s *TimelineState,
	pal theme.Palette,
	now time.Time,
	instant bool,
	clip timeline.Clip,
	meta timelineAssetMeta,
	rawX0, drawX0, drawX1, laneTop, clipH float32,
	vp timeline.Viewport,
	services mygoui.Services,
	alpha float32,
) {
	if s.filmstrips == nil || meta.missing || meta.effectivePath == "" || meta.duration <= 0 || clip.SourceDuration <= 0 {
		return
	}
	strip, status := s.filmstrips.RequestStatus(meta.effectivePath, meta.duration)
	if status == media.FilmstripFailed {
		return
	}
	if status == media.FilmstripPending || strip.FrameCount <= 0 {
		drawClipFilmstripPlaceholders(p, pal, rawX0, drawX0, drawX1, laneTop, clipH, alpha)
		return
	}
	bmp := s.getOrDecodeStrip(strip.Path, services)
	if bmp == nil {
		s.mu.Lock()
		failed := s.stripFailed[strip.Path]
		s.mu.Unlock()
		if !failed {
			drawClipFilmstripPlaceholders(p, pal, rawX0, drawX0, drawX1, laneTop, clipH, alpha)
		}
		return
	}
	bw, bh := bmp.Size()
	if bw <= 0 || bh <= 0 {
		return
	}

	s.markFilmstripFadeStart(strip.Path, now, instant)
	var imgOpts mygoui.ImageOptions
	if alpha < 0.999 {
		imgOpts.Tint = mygoui.RGBA(255, 255, 255, alpha)
	}
	frameW := float32(bw) / float32(strip.FrameCount)
	frameH := float32(bh)
	tileW := clipH * float32(strip.FrameWidth) / float32(max(strip.FrameHeight, 1))
	if tileW < 24 {
		tileW = 24
	}

	firstTile := max(int(math.Floor(float64((drawX0-rawX0)/tileW))), 0)
	lastTile := max(int(math.Ceil(float64((drawX1-rawX0)/tileW))), firstTile)
	srcDurSec := clip.SourceDuration.Seconds()
	if srcDurSec <= 0 {
		return
	}

	pps := timeline.ClampPPS(vp.PixelsPerSecond)
	for tileIdx := firstTile; tileIdx < lastTile; tileIdx++ {
		tx := rawX0 + float32(tileIdx)*tileW
		localOffsetSec := float64(tx+tileW*0.5-rawX0) / pps
		srcTime := clip.SourceIn + time.Duration(localOffsetSec*float64(time.Second))
		ratio := srcTime.Seconds() / srcDurSec
		if ratio < 0 {
			ratio = 0
		} else if ratio >= 1 {
			ratio = 0.9999
		}
		frameIdx := min(max(int(ratio*float64(strip.FrameCount)), 0), strip.FrameCount-1)
		srcR := mygoui.Rect{
			X: float32(frameIdx) * frameW,
			Y: 0,
			W: frameW,
			H: frameH,
		}
		dstR := mygoui.Rect{
			X: tx,
			Y: laneTop,
			W: tileW + 0.5,
			H: clipH,
		}
		p.ImageRegion(bmp, srcR, dstR, imgOpts)
	}
}

func drawClipHalfWaveform(
	p *mygoui.Painter,
	s *TimelineState,
	pal theme.Palette,
	clip timeline.Clip,
	meta timelineAssetMeta,
	isSelected bool,
	rawX0, drawX0, drawX1, waveTop, waveH float32,
	vp timeline.Viewport,
	alpha float32,
) {
	if waveH <= 1 || drawX1 <= drawX0 || s.waveforms == nil || !meta.hasAudio || meta.missing || meta.effectivePath == "" || meta.duration <= 0 || clip.SourceDuration <= 0 {
		return
	}
	wf, ready := s.waveforms.Request(meta.effectivePath, meta.duration)
	if !ready || !wf.HasAudio || len(wf.Peaks) == 0 {
		return
	}

	nPeaks := len(wf.Peaks)
	srcDurSec := clip.SourceDuration.Seconds()
	if srcDurSec <= 0 {
		return
	}
	pps := timeline.ClampPPS(vp.PixelsPerSecond)
	span := drawX1 - drawX0
	if span <= 0.5 {
		return
	}

	epoch := s.mediaAssetEpoch.Load()
	if s.wavePathCache == nil || s.waveCacheEpoch != epoch || len(s.wavePathCache) > 256 {
		s.wavePathCache = make(map[wavePathCacheKey][]*mygoui.Path)
		s.waveCacheEpoch = epoch
	}
	cacheKey := wavePathCacheKey{
		path:       meta.effectivePath,
		sourceIn:   clip.SourceIn,
		sourceDur:  clip.SourceDuration,
		rawX0Bits:  math.Float32bits(rawX0),
		drawX0Bits: math.Float32bits(drawX0),
		drawX1Bits: math.Float32bits(drawX1),
		waveTop:    math.Float32bits(waveTop),
		waveH:      math.Float32bits(waveH),
		ppsBits:    math.Float64bits(pps),
	}
	paths, hit := s.wavePathCache[cacheKey]
	if !hit {
		maxH := max(waveH-1, 1.0)
		const stepPx = float32(2.0)
		type wavePt struct {
			x   float32
			amp float32
		}
		pts := make([]wavePt, 0, int(span/stepPx)+2)

		sampleAt := func(x0, x1 float32) float32 {
			t0 := clip.SourceIn.Seconds() + float64(x0-rawX0)/pps
			t1 := clip.SourceIn.Seconds() + float64(x1-rawX0)/pps
			f0 := min(max((t0/srcDurSec)*float64(nPeaks), 0), float64(nPeaks-1))
			f1 := min(max((t1/srcDurSec)*float64(nPeaks), f0), float64(nPeaks-1))
			b0 := int(f0)
			b1 := int(f1)
			var norm float64
			if b1 > b0 {
				var maxPeak uint8
				for b := b0; b <= b1; b++ {
					if wf.Peaks[b] > maxPeak {
						maxPeak = wf.Peaks[b]
					}
				}
				norm = float64(maxPeak) / 255.0
			} else {
				frac := f0 - float64(b0)
				v0 := float64(wf.Peaks[b0])
				v1 := float64(wf.Peaks[min(b0+1, nPeaks-1)])
				norm = (v0 + (v1-v0)*frac) / 255.0
			}
			return float32(norm) * maxH
		}

		for x := drawX0; x < drawX1-0.5; x += stepPx {
			nx := min(x+stepPx, drawX1)
			pts = append(pts, wavePt{x: x, amp: sampleAt(x, nx)})
		}
		lastAmp := sampleAt(max(drawX1-stepPx, drawX0), drawX1)
		if len(pts) == 0 {
			pts = append(pts, wavePt{x: drawX0, amp: lastAmp}, wavePt{x: drawX1, amp: lastAmp})
		} else {
			pts = append(pts, wavePt{x: drawX1, amp: lastAmp})
		}

		const minDrawAmp = float32(0.4)
		for i := 0; i < len(pts); {
			if pts[i].amp < minDrawAmp {
				i++
				continue
			}
			start := i
			end := i
			for end+1 < len(pts) && pts[end+1].amp >= minDrawAmp {
				end++
			}

			path := &mygoui.Path{}
			if start > 0 {
				path.MoveTo(pts[start-1].x, waveTop)
			} else {
				path.MoveTo(pts[start].x, waveTop)
			}
			for k := start; k <= end; k++ {
				path.LineTo(pts[k].x, waveTop+max(pts[k].amp, 0.8))
			}
			if end+1 < len(pts) {
				path.LineTo(pts[end+1].x, waveTop)
			} else {
				path.LineTo(pts[end].x, waveTop)
			}
			path.Close()
			paths = append(paths, path)

			i = end + 1
		}
		s.wavePathCache[cacheKey] = paths
		s.wavePathRebuilds.Add(1)
	}

	waveCol := pal.TimelineWaveformFill
	if isSelected {
		waveCol = pal.TimelineWaveformSelected
	}
	col := waveCol.Alpha(alpha)

	p.Clip(mygoui.Rect{X: drawX0, Y: waveTop, W: span, H: waveH}, 0, func() {
		for _, path := range paths {
			p.FillPath(path, col)
		}
	})
}

func drawClipHeaderOverlay(
	p *mygoui.Painter,
	s *TimelineState,
	pal theme.Palette,
	lang i18n.Language,
	clip timeline.Clip,
	missing bool,
	drawX0, laneTop, drawW, clipH float32,
	alpha float32,
) {
	if drawW < 36 {
		return
	}

	scrimH := min(float32(20), clipH)
	p.Fill(mygoui.Rect{X: drawX0, Y: laneTop, W: drawW, H: scrimH}, pal.TimelineClipScrim.Alpha(alpha), 0)

	padX := float32(6)
	textY := laneTop + 3
	rightText := timeline.FormatTimecode(clip.Duration())
	rightColor := pal.TextMuted.Alpha(alpha)
	if missing {
		rightText = i18n.T(lang, i18n.KeyMediaMissingBadge)
		rightColor = pal.Danger.Alpha(alpha)
	}
	durSpan := mygoui.Span{
		Text:     rightText,
		Font:     theme.Typography.MonoFamily,
		Features: theme.Typography.TabularNums,
		Size:     theme.Typography.SizeXS,
		Weight:   theme.Typography.WeightMedium,
		Color:    rightColor,
	}
	if missing {
		durSpan.Font = theme.Typography.SansFamily
		durSpan.Features = ""
	}
	durW, _ := p.MeasureText(0, durSpan)
	showDur := drawW >= durW+48
	nameMaxW := drawW - padX*2
	if showDur {
		p.RichText(drawX0+drawW-padX-durW, textY, 0, durSpan)
		nameMaxW -= durW + 8
	}

	if nameMaxW >= 18 && clip.Name != "" {
		if s.headerFitCache == nil || len(s.headerFitCache) > 256 {
			s.headerFitCache = make(map[headerFitCacheKey]string)
		}
		fitKey := headerFitCacheKey{name: clip.Name, maxWInt: int32(math.Round(float64(nameMaxW)))}
		fitted, ok := s.headerFitCache[fitKey]
		if !ok {
			fitted = fitTextToWidth(p, clip.Name, nameMaxW, theme.Typography.SizeXS, theme.Typography.WeightMedium)
			s.headerFitCache[fitKey] = fitted
		}
		if fitted != "" {
			nameColor := pal.Text.Alpha(alpha)
			if missing {
				nameColor = pal.Danger.Alpha(alpha)
			}
			p.RichText(drawX0+padX, textY, 0, mygoui.Span{
				Text:   fitted,
				Size:   theme.Typography.SizeXS,
				Weight: theme.Typography.WeightMedium,
				Color:  nameColor,
			})
		}
	}
}

func renderTimelineScrollbar(
	c *mygoui.Context,
	s *TimelineState,
	pal theme.Palette,
	total time.Duration,
) {
	vp := s.DisplayViewport()
	contentW := vp.ContentWidth(total)
	if vp.Width <= 0 || contentW <= vp.Width+1 {
		s.mu.Lock()
		s.scrollbarDragging = false
		s.mu.Unlock()
		return
	}

	bar := mygoui.Box(c).
		Key("timeline-scrollbar").
		Absolute().
		Left(0).
		Right(0).
		Bottom(0).
		Height(theme.Spacing.TimelineScrollbarHeight).
		Background(pal.TimelineScrollbarTrack).
		Cursor(mygoui.CursorPointer)

	barBounds := bar.Bounds()
	bar.HandleInput(func(ev mygoui.InputEvent) bool {
		curVP := s.DisplayViewport()
		curContentW := curVP.ContentWidth(total)
		trackW := float64(barBounds.W)
		if trackW <= 0 {
			trackW = curVP.Width
		}
		if trackW <= 0 || curContentW <= trackW {
			return false
		}

		thumbW := max(trackW*(trackW/curContentW), timelineScrollbarMinPx)
		if thumbW > trackW {
			thumbW = trackW
		}
		maxThumbX := max(trackW-thumbW, 1)
		maxScroll := max(curContentW-trackW, 1)
		curThumbX := (curVP.ScrollX / maxScroll) * maxThumbX
		switch ev.Kind {
		case mygoui.InputPointerDown:
			if ev.Button != 0 {
				return false
			}
			localX := float64(ev.X)
			var grabOff float32
			if localX >= curThumbX && localX <= curThumbX+thumbW {
				grabOff = float32(localX - curThumbX)
			} else {
				grabOff = float32(thumbW * 0.5)
				targetThumbX := min(max(localX-float64(grabOff), 0), maxThumbX)
				s.SetScrollX((targetThumbX / maxThumbX) * maxScroll)
			}
			s.mu.Lock()
			s.scrollbarDragging = true
			s.scrollbarGrabOffset = grabOff
			s.mu.Unlock()
			return true

		case mygoui.InputPointerMove:
			s.mu.Lock()
			dragging := s.scrollbarDragging
			grabOff := float64(s.scrollbarGrabOffset)
			s.mu.Unlock()
			if !dragging {
				return false
			}
			targetThumbX := min(max(float64(ev.X)-grabOff, 0), maxThumbX)
			s.SetScrollX((targetThumbX / maxThumbX) * maxScroll)
			return true

		case mygoui.InputPointerUp:
			s.mu.Lock()
			dragging := s.scrollbarDragging
			s.scrollbarDragging = false
			s.mu.Unlock()
			return dragging
		}
		return false
	})

	hovered := bar.Hovered()
	s.mu.Lock()
	dragging := s.scrollbarDragging
	s.mu.Unlock()

	targetThumb := pal.TimelineScrollbarThumb
	if hovered || dragging {
		targetThumb = pal.TimelineScrollbarThumbHover
	}
	thumbColor := bar.AnimateColor("tl-scrollbar-thumb", targetThumb, components.HoverColorAnimation(dragging))

	bar.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
		if r.W <= 0 || contentW <= float64(r.W) {
			return
		}
		trackW := float64(r.W)
		thumbW := max(trackW*(trackW/contentW), timelineScrollbarMinPx)
		if thumbW > trackW {
			thumbW = trackW
		}
		maxThumbX := max(trackW-thumbW, 1)
		maxScroll := max(contentW-trackW, 1)
		thumbX := min(max((vp.ScrollX/maxScroll)*maxThumbX, 0), maxThumbX)

		p.Fill(mygoui.Rect{
			X: r.X + float32(thumbX),
			Y: r.Y + 2,
			W: float32(thumbW),
			H: max(r.H-4, 2),
		}, thumbColor, theme.Radius.Pill)
	})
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

func formatZoomScale(pps float64) string {
	pps = timeline.ClampPPS(pps)
	if pps >= 10 {
		return fmt.Sprintf("%.0f px/s", pps)
	}
	if pps >= 1 {
		return fmt.Sprintf("%.1f px/s", pps)
	}
	return fmt.Sprintf("%.2f px/s", pps)
}

func fitTextToWidth(p *mygoui.Painter, text string, maxW, size float32, weight int) string {
	span := mygoui.Span{Text: text, Size: size, Weight: weight}
	if w, _ := p.MeasureText(0, span); w <= maxW {
		return text
	}
	runes := []rune(text)
	lo, hi := 0, len(runes)
	best := ""
	for lo <= hi {
		mid := (lo + hi) / 2
		if mid == 0 {
			lo = mid + 1
			continue
		}
		cand := string(runes[:mid]) + "…"
		if w, _ := p.MeasureText(0, mygoui.Span{Text: cand, Size: size, Weight: weight}); w <= maxW {
			best = cand
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

func clampFloat32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func scrubEventTime(evTime, fallback time.Time) time.Time {
	if !evTime.IsZero() {
		return evTime
	}
	if !fallback.IsZero() {
		return fallback
	}
	return time.Now()
}

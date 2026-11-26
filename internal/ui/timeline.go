package ui

import (
	"fmt"
	"math"
	"os"
	"sync"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
)

const (
	timelineZoomButtonFactor = 1.25
	timelineWheelZoomBase    = 1.18
	timelineScrollbarMinPx   = 28
)

type mediaDragPayload struct {
	AssetIDs []string
}

type timelineAssetMeta struct {
	effectivePath string
	duration      time.Duration
}

// TimelineConfig configures a TimelineState controller.
type TimelineConfig struct {
	Pool              *media.Pool
	CacheDir          string
	GetBinaries       func() media.Binaries
	FilmstripExtract  media.FilmstripExtractFunc
	OnClipsChanged    func()
	OnTrackInteracted func()
	OnScrubStart      func(t time.Duration, at time.Time)
	OnScrubMove       func(t time.Duration, at time.Time)
	OnScrubEnd        func(t time.Duration, at time.Time)
}

// TimelineState coordinates the single magnetic timeline domain model,
// GPU viewport zoom/scroll animations, playhead scrubbing, and async filmstrips.
type TimelineState struct {
	track             *timeline.Timeline
	pool              *media.Pool
	filmstrips        *media.FilmstripManager
	onClipsChanged    func()
	onTrackInteracted func()
	onScrubStart      func(t time.Duration, at time.Time)
	onScrubMove       func(t time.Duration, at time.Time)
	onScrubEnd        func(t time.Duration, at time.Time)

	mu                sync.Mutex
	targetVP          timeline.Viewport
	displayVP         timeline.Viewport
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

	scrubbing           bool
	scrollbarDragging   bool
	scrollbarGrabOffset float32
	dragInsertActive    bool
	dragInsertSlot      timeline.InsertSlot
	lastDragLocalX      float64
	lastHeldMods        mygoui.Modifiers
	services            mygoui.Services
	closed              bool

	decodeWg     sync.WaitGroup
	stripBitmaps map[string]*mygoui.Bitmap
	stripLoading map[string]bool
	stripFailed  map[string]bool
}

// NewTimelineState creates a TimelineState wired to cfg.Pool and a bounded FilmstripManager.
func NewTimelineState(cfg TimelineConfig) *TimelineState {
	vp := timeline.NewViewport(800)
	s := &TimelineState{
		track:             timeline.New(),
		pool:              cfg.Pool,
		onClipsChanged:    cfg.OnClipsChanged,
		onTrackInteracted: cfg.OnTrackInteracted,
		onScrubStart:      cfg.OnScrubStart,
		onScrubMove:       cfg.OnScrubMove,
		onScrubEnd:        cfg.OnScrubEnd,
		targetVP:          vp,
		displayVP:         vp,
		stripBitmaps:      make(map[string]*mygoui.Bitmap),
		stripLoading:      make(map[string]bool),
		stripFailed:       make(map[string]bool),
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

// DragInsertPreview reports whether a media drag is hovering the track and its target slot.
func (s *TimelineState) DragInsertPreview() (bool, timeline.InsertSlot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dragInsertActive, s.dragInsertSlot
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
	inserted := s.track.Append(timeline.ClipInput{
		AssetID:        a.ID,
		Name:           a.Name,
		SourceDuration: a.Probe.Duration,
	})
	if len(inserted) == 0 {
		return false
	}
	s.track.SelectClip(inserted[0].ID, false)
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
	inserted := s.track.InsertAt(index, inputs...)
	if len(inserted) == 0 {
		return 0
	}
	s.track.SelectClip(inserted[0].ID, false)
	for _, c := range inserted[1:] {
		s.track.SelectClip(c.ID, true)
	}
	s.notifyClipsChanged()
	return len(inserted)
}

// RemoveByAssetIDs removes every timeline clip referencing any ID in assetIDs.
func (s *TimelineState) RemoveByAssetIDs(assetIDs []string) int {
	removed := s.track.RemoveByAssetIDs(assetIDs)
	if removed == 0 {
		return 0
	}
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.targetVP.ClampScroll(total)
	s.displayVP.ClampScroll(total)
	s.mu.Unlock()

	s.notifyClipsChanged()
	return removed
}

// ZoomAt zooms the timeline viewport around local canvas coordinate anchorX.
func (s *TimelineState) ZoomAt(anchorX, factor float64, now time.Time, animate bool) {
	total := s.track.TotalDuration()

	s.mu.Lock()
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
	s.targetVP.ScrollBy(deltaX, total)
	s.displayVP = s.targetVP
	s.animActive = false
	s.mu.Unlock()
	s.invalidate()
}

// SetScrollX sets the horizontal scroll offset directly (e.g. from scrollbar interaction).
func (s *TimelineState) SetScrollX(scrollX float64) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	s.targetVP.ScrollX = scrollX
	s.targetVP.ClampScroll(total)
	s.displayVP = s.targetVP
	s.animActive = false
	s.mu.Unlock()
	s.invalidate()
}

// FitToWindow scales the timeline so the entire sequence fits within the visible viewport width.
func (s *TimelineState) FitToWindow(now time.Time, animate bool) {
	total := s.track.TotalDuration()
	s.mu.Lock()
	fromPPS := s.displayVP.PixelsPerSecond
	fromScrollX := s.displayVP.ScrollX
	s.targetVP.FitToWindow(total)
	if !animate || now.IsZero() {
		s.displayVP = s.targetVP
		s.animActive = false
	} else {
		s.animActive = true
		s.animStart = now
		s.animDur = theme.Motion.Standard
		s.animFromPPS = fromPPS
		s.animToPPS = s.targetVP.PixelsPerSecond
		s.animFromScrollX = fromScrollX
		s.animToScrollX = s.targetVP.ScrollX
		s.animAnchored = false
	}
	s.mu.Unlock()
	s.invalidate()
}

// SetPlayhead clamps t to [0, TotalDuration()], updates the playhead, and invalidates the UI.
func (s *TimelineState) SetPlayhead(t time.Duration) time.Duration {
	clamped := s.track.SetPlayhead(t)
	s.invalidate()
	return clamped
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
	s.mu.Lock()
	vp := s.displayVP
	s.mu.Unlock()

	t := vp.XToTime(localX)
	clamped := s.track.SetPlayhead(t)
	s.invalidate()
	return clamped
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
			s.mu.Unlock()
		}
	}
	s.invalidate()
}

// ResetFilmstripCache clears both decoded GPU bitmaps and in-memory filmstrip entries.
func (s *TimelineState) ResetFilmstripCache() {
	s.mu.Lock()
	clear(s.stripBitmaps)
	clear(s.stripLoading)
	clear(s.stripFailed)
	s.mu.Unlock()
	if s.filmstrips != nil {
		s.filmstrips.Reset()
	}
	s.invalidate()
}

// Close shuts down background filmstrip extraction and bitmap decode workers cleanly.
func (s *TimelineState) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()

	if s.filmstrips != nil {
		s.filmstrips.Close()
	}
	s.decodeWg.Wait()
}

func (s *TimelineState) notifyClipsChanged() {
	if s.onClipsChanged != nil {
		s.onClipsChanged()
	}
	s.invalidate()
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
	s.mu.Unlock()

	go func() {
		defer s.decodeWg.Done()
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

	if allowShortcuts && !c.FocusTakesText() && len(clips) > 0 && c.Shortcut(0, mygoui.KeyF) {
		s.FitToWindow(c.Now(), !c.Instant())
	}

	if s.stepAnimation(c.Now(), c.Instant()) {
		c.AnimationFrame()
	}

	assetMeta := snapshotTimelineAssetMeta(s.pool, clips)

	mygoui.Column(c).
		Fill().
		Background(pal.Surface).
		BorderWidth(1, 0, 0, 0).
		BorderColor(pal.Border).
		Children(func() {
			renderTimelineToolbar(c, s, pal, lang, len(clips), playhead, total)
			renderTimelineCanvas(c, s, pal, lang, clips, total, playhead, assetMeta, services)
			renderTimelineScrollbar(c, s, pal, total)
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

			// Right: zoom controls + fit-to-window button
			mygoui.Row(c).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineZoomOut), components.ButtonOptions{
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: clipCount == 0,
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
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSize2XS,
					Disabled: clipCount == 0,
				}).Clicked() {
					s.ZoomByCenter(timelineZoomButtonFactor, c.Now(), !c.Instant())
				}

				if components.Button(c, pal, i18n.T(lang, i18n.KeyTimelineFitWindow), components.ButtonOptions{
					Variant:  components.ButtonDefault,
					Size:     components.ButtonSize2XS,
					Disabled: clipCount == 0,
				}).Clicked() {
					s.FitToWindow(c.Now(), !c.Instant())
				}
			})
		})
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
		FillWidth().
		Grow(1).
		Clip().
		Focusable().
		Background(pal.TimelineBg)

	if bounds := canvasEl.Bounds(); bounds.W > 0 {
		s.setViewportWidth(float64(bounds.W))
	}

	vp := s.DisplayViewport()

	canvasEl.HandleInput(func(ev mygoui.InputEvent) bool {
		switch ev.Kind {
		case mygoui.InputScroll:
			s.mu.Lock()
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
					s.ZoomAt(float64(ev.X), factor, ev.Time, !c.Instant())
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
			if ev.Y >= theme.Spacing.TimelineRulerHeight {
				s.selectClipAtX(float64(ev.X), ev.Mods&mygoui.Ctrl != 0)
			}
			s.mu.Lock()
			s.lastHeldMods = ev.Mods
			s.scrubbing = true
			s.mu.Unlock()
			t := s.ScrubToX(float64(ev.X))
			if s.onScrubStart != nil {
				s.onScrubStart(t, scrubEventTime(ev.Time, c.Now()))
			}
			return true

		case mygoui.InputPointerMove:
			s.mu.Lock()
			s.lastHeldMods = ev.Mods
			scrub := s.scrubbing
			s.mu.Unlock()
			if !scrub {
				return false
			}
			t := s.ScrubToX(float64(ev.X))
			if s.onScrubMove != nil {
				s.onScrubMove(t, scrubEventTime(ev.Time, c.Now()))
			}
			return true

		case mygoui.InputPointerUp:
			s.mu.Lock()
			scrub := s.scrubbing
			s.scrubbing = false
			s.mu.Unlock()
			if !scrub {
				return false
			}
			var t time.Duration
			if !ev.Canceled {
				t = s.ScrubToX(float64(ev.X))
			} else {
				t = s.track.Playhead()
			}
			if s.onScrubEnd != nil {
				s.onScrubEnd(t, scrubEventTime(ev.Time, c.Now()))
			}
			return true
		}
		return false
	})

	_, over := mygoui.DragOver[mediaDragPayload](canvasEl)
	dropped, didDrop := mygoui.Drop[mediaDragPayload](canvasEl)
	px, _, pOver := canvasEl.PointerPosition()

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
		s.mu.Unlock()
		if len(dropped.AssetIDs) > 0 {
			s.InsertAssetsAt(slot.Index, dropped.AssetIDs)
		}
		clips = s.track.Clips()
		total = s.track.TotalDuration()
		playhead = s.track.Playhead()
	default:
		s.mu.Lock()
		s.dragInsertActive = false
		s.dragInsertSlot = timeline.InsertSlot{}
		s.mu.Unlock()
	}

	selectedIDs := s.track.SelectedClipIDs()
	selectedMap := make(map[string]bool, len(selectedIDs))
	for _, id := range selectedIDs {
		selectedMap[id] = true
	}

	dragActive, dragSlot := s.DragInsertPreview()

	canvasEl.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
		drawTimelineSurface(
			p, r, s, pal,
			clips, total, playhead, vp,
			selectedMap, assetMeta,
			dragActive, dragSlot,
			services,
		)
	})

	if len(clips) == 0 {
		canvasEl.Children(func() {
			renderTimelineEmptyOverlay(c, pal, lang, dragActive)
		})
	}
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

func drawTimelineSurface(
	p *mygoui.Painter,
	r mygoui.Rect,
	s *TimelineState,
	pal theme.Palette,
	clips []timeline.Clip,
	total time.Duration,
	playhead time.Duration,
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

	rulerH := min(theme.Spacing.TimelineRulerHeight, r.H)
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

	// Track lane geometry
	trackAvail := max(r.H-rulerH, 0)
	clipH := clampFloat32(
		trackAvail-2*theme.Spacing.TimelineTrackPadY,
		theme.Spacing.TimelineClipMinHeight,
		theme.Spacing.TimelineClipMaxHeight,
	)
	if trackAvail < clipH+8 {
		clipH = max(trackAvail-8, 20)
	}
	laneTop := r.Y + rulerH + max((trackAvail-clipH)*0.5, 4)

	// Visible clips
	visStart := drawVP.XToTime(-4)
	visEnd := drawVP.XToTime(float64(r.W) + 4)

	for i, clip := range clips {
		if clip.TimelineEnd < visStart {
			continue
		}
		if clip.TimelineStart > visEnd {
			break
		}

		rawX0 := r.X + float32(drawVP.TimeToX(clip.TimelineStart))
		rawX1 := r.X + float32(drawVP.TimeToX(clip.TimelineEnd))
		drawX0 := max(rawX0, r.X-2)
		drawX1 := min(rawX1, r.X+r.W+2)
		drawW := max(drawX1-drawX0, 1)

		clipRect := mygoui.Rect{X: drawX0, Y: laneTop, W: drawW, H: clipH}
		clipBg := pal.TimelineClipA
		if i%2 == 1 {
			clipBg = pal.TimelineClipB
		}
		p.Fill(clipRect, clipBg, theme.Radius.SM)

		p.Clip(clipRect, theme.Radius.SM, func() {
			drawClipFilmstrip(p, r, s, clip, assetMeta[clip.AssetID], rawX0, drawX0, drawX1, laneTop, clipH, drawVP, services)
			drawClipHeaderOverlay(p, pal, clip, drawX0, laneTop, drawW, clipH)
		})

		if selected[clip.ID] {
			p.Stroke(clipRect, pal.TimelineClipSelected, theme.Radius.SM, 2)
		} else {
			p.Stroke(clipRect, pal.TimelineClipBorder, theme.Radius.SM, 1)
		}
	}

	// Drag-and-drop insertion indicator line
	if dragActive {
		ix := clampFloat32(r.X+float32(dragSlot.X), r.X+1, r.X+r.W-1)
		p.Line(ix, laneTop-4, ix, laneTop+clipH+4, 2, pal.TimelineInsertLine)
		p.Fill(mygoui.Rect{X: ix - 3, Y: laneTop - 6, W: 6, H: 3}, pal.TimelineInsertLine, 1)
		p.Fill(mygoui.Rect{X: ix - 3, Y: laneTop + clipH + 3, W: 6, H: 3}, pal.TimelineInsertLine, 1)
	}

	// Playhead cursor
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
}

func drawClipFilmstrip(
	p *mygoui.Painter,
	canvasRect mygoui.Rect,
	s *TimelineState,
	clip timeline.Clip,
	meta timelineAssetMeta,
	rawX0, drawX0, drawX1, laneTop, clipH float32,
	vp timeline.Viewport,
	services mygoui.Services,
) {
	if s.filmstrips == nil || meta.effectivePath == "" || meta.duration <= 0 || clip.SourceDuration <= 0 {
		return
	}
	strip, ready := s.filmstrips.Request(meta.effectivePath, meta.duration)
	if !ready || strip.FrameCount <= 0 {
		return
	}
	bmp := s.getOrDecodeStrip(strip.Path, services)
	if bmp == nil {
		return
	}
	bw, bh := bmp.Size()
	if bw <= 0 || bh <= 0 {
		return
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

	for tileIdx := firstTile; tileIdx < lastTile; tileIdx++ {
		tx := rawX0 + float32(tileIdx)*tileW
		centerLocalX := float64(tx + tileW*0.5 - canvasRect.X)
		tGlobal := vp.XToTime(centerLocalX)
		srcTime := clip.SourceIn + (tGlobal - clip.TimelineStart)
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
		p.ImageRegion(bmp, srcR, dstR, mygoui.ImageOptions{})
	}
}

func drawClipHeaderOverlay(
	p *mygoui.Painter,
	pal theme.Palette,
	clip timeline.Clip,
	drawX0, laneTop, drawW, clipH float32,
) {
	if drawW < 36 {
		return
	}

	scrimH := min(float32(20), clipH)
	p.Fill(mygoui.Rect{X: drawX0, Y: laneTop, W: drawW, H: scrimH}, pal.TimelineClipScrim, 0)

	padX := float32(6)
	textY := laneTop + 3
	durSpan := mygoui.Span{
		Text:     timeline.FormatTimecode(clip.Duration()),
		Font:     theme.Typography.MonoFamily,
		Features: theme.Typography.TabularNums,
		Size:     theme.Typography.SizeXS,
		Color:    pal.TextMuted,
	}
	durW, _ := p.MeasureText(0, durSpan)
	showDur := drawW >= durW+48
	nameMaxW := drawW - padX*2
	if showDur {
		p.RichText(drawX0+drawW-padX-durW, textY, 0, durSpan)
		nameMaxW -= durW + 8
	}

	if nameMaxW >= 18 && clip.Name != "" {
		fitted := fitTextToWidth(p, clip.Name, nameMaxW, theme.Typography.SizeXS, theme.Typography.WeightMedium)
		if fitted != "" {
			p.RichText(drawX0+padX, textY, 0, mygoui.Span{
				Text:   fitted,
				Size:   theme.Typography.SizeXS,
				Weight: theme.Typography.WeightMedium,
				Color:  pal.Text,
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
		FillWidth().
		Height(theme.Spacing.TimelineScrollbarHeight).
		Background(pal.TimelineScrollbarTrack).
		Cursor(mygoui.CursorPointer)

	bar.HandleInput(func(ev mygoui.InputEvent) bool {
		b := bar.Bounds()
		trackW := float64(b.W)
		if trackW <= 0 {
			trackW = vp.Width
		}
		if trackW <= 0 || contentW <= trackW {
			return false
		}

		thumbW := max(trackW*(trackW/contentW), timelineScrollbarMinPx)
		if thumbW > trackW {
			thumbW = trackW
		}
		maxThumbX := max(trackW-thumbW, 1)
		maxScroll := max(contentW-trackW, 1)
		curThumbX := (vp.ScrollX / maxScroll) * maxThumbX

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

		thumbColor := pal.TimelineScrollbarThumb
		if hovered || dragging {
			thumbColor = pal.TimelineScrollbarThumbHover
		}
		p.Fill(mygoui.Rect{
			X: r.X + float32(thumbX),
			Y: r.Y + 2,
			W: float32(thumbW),
			H: max(r.H-4, 2),
		}, thumbColor, theme.Radius.Pill)
	})
}

func (s *TimelineState) selectClipAtX(localX float64, toggle bool) {
	s.mu.Lock()
	vp := s.displayVP
	s.mu.Unlock()

	clips := s.track.Clips()
	if len(clips) == 0 {
		return
	}
	t := vp.XToTime(localX)
	if localX+vp.ScrollX < 0 || t > s.track.TotalDuration() {
		if !toggle {
			s.track.ClearSelection()
		}
		return
	}

	loc, ok := s.track.MapTimelineToClip(t)
	if !ok {
		return
	}
	s.track.SelectClip(loc.Clip.ID, toggle)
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
		if !ok || a.Probe.Duration <= 0 {
			out[clip.AssetID] = timelineAssetMeta{}
			continue
		}
		out[clip.AssetID] = timelineAssetMeta{
			effectivePath: a.EffectivePath(),
			duration:      a.Probe.Duration,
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

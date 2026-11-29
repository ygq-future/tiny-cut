package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"

	"tiny-cut/internal/applog"
	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
)

const (
	previewScrubThrottle            = 40 * time.Millisecond
	previewScrubSettleDelay         = 120 * time.Millisecond
	previewFineJumpStep             = 1 * time.Second
	previewJumpStep                 = 5 * time.Second
	previewPrewarmLead              = 2 * time.Second
	previewSameFileContiguousEps    = 40 * time.Millisecond
	previewMaxBoundaryOvershoot     = 50 * time.Millisecond
	previewStandbySeekTolerance     = 20 * time.Millisecond
	previewMonotonicJitterGuard     = 100 * time.Millisecond
	previewTickInterval             = 16 * time.Millisecond
	previewVolumeStep               = 0.05
	previewMinRate                  = 0.5
	previewMaxRate                  = 4.0
	previewNativeMaxRate            = 3.0
	previewFastForwardFrameInterval = 33 * time.Millisecond
	previewFastForwardMaxTickDt     = 100 * time.Millisecond
	previewFastForwardStallTimeout  = 300 * time.Millisecond
)

// PlaybackRatePresets defines the standard monochrome speed selector presets.
var PlaybackRatePresets = []float64{0.5, 0.75, 1.0, 1.25, 1.5, 2.0, 3.0, 4.0}

// FormatPlaybackRate formats a playback speed multiplier concisely (e.g. "1.0x", "0.75x", "1.5x").
func FormatPlaybackRate(r float64) string {
	r = normalizePlaybackRate(r)
	hundredths := math.Round(r * 100)
	if int(hundredths)%10 != 0 {
		return fmt.Sprintf("%.2fx", hundredths/100)
	}
	return fmt.Sprintf("%.1fx", hundredths/100)
}

func normalizePlaybackRate(r float64) float64 {
	if r <= 0 || math.IsNaN(r) || math.IsInf(r, 0) {
		return 1.0
	}
	return min(max(r, previewMinRate), previewMaxRate)
}

// PreviewMode selects whether the center preview targets the stitched timeline
// or a standalone asset from the left media pool.
type PreviewMode uint8

const (
	PreviewModeTrack PreviewMode = iota
	PreviewModeAsset
)

// PreviewPlayer abstracts video playback so Media Foundation can be used in production
// while deterministic fake players drive headless unit tests.
type PreviewPlayer interface {
	Play()
	Pause()
	Playing() bool
	Ended() bool
	Ready() bool
	Buffering() bool
	Err() error
	Duration() time.Duration
	Position() time.Duration
	Seek(d time.Duration)
	SetVolume(v float64)
	Volume() float64
	SetRate(r float64)
	Rate() float64
	Size() (w, h int)
	Close()
	VideoPlayer() *mygoui.VideoPlayer
}

// PreviewPlayerOpener opens a video path as a paused PreviewPlayer.
type PreviewPlayerOpener func(path string) (PreviewPlayer, error)

type mfPreviewPlayer struct {
	vp *mygoui.VideoPlayer
}

// OpenMediaFoundationPlayer opens path using MyGo's Windows Media Foundation backend
// in a paused initial state so playback never starts before an initial seek lands.
func OpenMediaFoundationPlayer(path string) (PreviewPlayer, error) {
	vp, err := video.Open(path)
	if err != nil {
		return nil, err
	}
	vp.Pause()
	return &mfPreviewPlayer{vp: vp}, nil
}

func (p *mfPreviewPlayer) Play()                            { p.vp.Play() }
func (p *mfPreviewPlayer) Pause()                           { p.vp.Pause() }
func (p *mfPreviewPlayer) Playing() bool                    { return p.vp.Playing() }
func (p *mfPreviewPlayer) Ended() bool                      { return p.vp.Ended() }
func (p *mfPreviewPlayer) Ready() bool                      { return p.vp.Ready() }
func (p *mfPreviewPlayer) Buffering() bool                  { return p.vp.Buffering() }
func (p *mfPreviewPlayer) Err() error                       { return p.vp.Err() }
func (p *mfPreviewPlayer) Duration() time.Duration          { return p.vp.Duration() }
func (p *mfPreviewPlayer) Position() time.Duration          { return p.vp.Position() }
func (p *mfPreviewPlayer) Seek(d time.Duration)             { p.vp.Seek(d) }
func (p *mfPreviewPlayer) SetVolume(v float64)              { p.vp.SetVolume(v) }
func (p *mfPreviewPlayer) Volume() float64                  { return p.vp.Volume() }
func (p *mfPreviewPlayer) SetRate(r float64)                { p.vp.SetRate(r) }
func (p *mfPreviewPlayer) Rate() float64                    { return p.vp.Rate() }
func (p *mfPreviewPlayer) Size() (w, h int)                 { return p.vp.Size() }
func (p *mfPreviewPlayer) Close()                           { p.vp.Close() }
func (p *mfPreviewPlayer) VideoPlayer() *mygoui.VideoPlayer { return p.vp }

// SnapshotSource identifies the active video file and source timestamp for frame snapshot capture.
type SnapshotSource struct {
	VideoPath  string
	SourcePath string
	Name       string
	Timestamp  time.Duration
	Duration   time.Duration
}

// PreviewConfig configures a PreviewState controller.
type PreviewConfig struct {
	Pool                   *media.Pool
	Track                  *timeline.Timeline
	OpenVideo              PreviewPlayerOpener
	NewScrubDecoder        func() media.ScrubDecoder
	NewAudioScrubber       func() media.AudioScrubber
	OnInvalidate           func()
	OnTrackPlaybackTick    func(playhead time.Duration, now time.Time)
	OnResumeAutoFollow     func()
	OnPlayheadSettled      func(playhead time.Duration)
	OnPlaybackStateChanged func()
	OnRelocateAsset        func(assetID string)
	OnRemoveMissingClip    func(clipID string)
	OnRemoveMissingAsset   func(assetID string)
	OnSnapshot             func()
	IsSnapshotBusy         func() bool
}

// PreviewState coordinates dual-mode video preview across the Media Foundation player deck,
// asynchronous scrub stage, and >3x fast-forward driver.
type PreviewState struct {
	pool                   *media.Pool
	track                  *timeline.Timeline
	onInvalidate           func()
	onTrackPlaybackTick    func(playhead time.Duration, now time.Time)
	onResumeAutoFollow     func()
	onPlayheadSettled      func(playhead time.Duration)
	onRelocateAsset        func(assetID string)
	onPlaybackStateChanged func()
	onRemoveMissingClip    func(clipID string)
	onRemoveMissingAsset   func(assetID string)
	onSnapshot             func()
	isSnapshotBusy         func() bool

	mu       sync.Mutex
	mode     PreviewMode
	assetID  string
	assetPos time.Duration

	playing bool
	volume  float64
	muted   bool
	rate    float64

	deck  playerDeck
	scrub *scrubStage
	ff    fastForwardDriver

	scrubbing          bool
	lastScrubSeekAt    time.Time
	scrubDeferred      bool
	scrubTarget        time.Duration
	assetScrubbing     bool
	lastAssetScrubAt   time.Time
	assetScrubDeferred bool
	assetScrubTarget   time.Duration

	trimPreviewActive bool
	trimAssetID       string
	trimSourceTime    time.Duration
	lastTrimSeekAt    time.Time
	trimDeferred      bool

	closed              bool
	pendingAutoPlay     bool
	suppressStateNotify bool
}

// NewPreviewState creates a PreviewState wired to cfg.Pool and cfg.Track.
func NewPreviewState(cfg PreviewConfig) *PreviewState {
	opener := cfg.OpenVideo
	scrubFactory := cfg.NewScrubDecoder
	audioFactory := cfg.NewAudioScrubber
	if opener == nil {
		opener = OpenMediaFoundationPlayer
		if scrubFactory == nil {
			scrubFactory = media.NewScrubDecoder
		}
		if audioFactory == nil {
			audioFactory = media.NewAudioScrubber
		}
	}
	s := &PreviewState{
		pool:                   cfg.Pool,
		track:                  cfg.Track,
		deck:                   playerDeck{opener: opener},
		onInvalidate:           cfg.OnInvalidate,
		onTrackPlaybackTick:    cfg.OnTrackPlaybackTick,
		onResumeAutoFollow:     cfg.OnResumeAutoFollow,
		onPlayheadSettled:      cfg.OnPlayheadSettled,
		onPlaybackStateChanged: cfg.OnPlaybackStateChanged,
		onRelocateAsset:        cfg.OnRelocateAsset,
		onRemoveMissingClip:    cfg.OnRemoveMissingClip,
		onRemoveMissingAsset:   cfg.OnRemoveMissingAsset,
		onSnapshot:             cfg.OnSnapshot,
		isSnapshotBusy:         cfg.IsSnapshotBusy,
		mode:                   PreviewModeTrack,
		volume:                 1.0,
		rate:                   1.0,
	}
	s.scrub = newScrubStage(scrubFactory, audioFactory, s.onScrubFrameReady, s.onScrubFrameError)
	return s
}

// Mode returns the current preview mode (track timeline vs standalone asset).
func (s *PreviewState) Mode() PreviewMode {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode
}

// Playing reports whether playback is currently active.
func (s *PreviewState) Playing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.playing
}

// Volume returns the stored unmuted volume level in [0, 1].
func (s *PreviewState) Volume() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.volume
}

// Muted reports whether preview audio is currently muted.
func (s *PreviewState) Muted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.muted
}

// EffectiveVolume returns 0 when muted, otherwise Volume().
func (s *PreviewState) EffectiveVolume() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.effectiveVolumeLocked()
}

// Rate returns the current playback speed multiplier.
func (s *PreviewState) Rate() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rate
}

// SetRate updates the playback speed multiplier and propagates it to active/standby players.
func (s *PreviewState) SetRate(r float64) {
	norm := normalizePlaybackRate(r)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.applyRateChangeLocked(norm)
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// StepRate advances (dir > 0) or reduces (dir < 0) the playback speed along PlaybackRatePresets.
func (s *PreviewState) StepRate(dir int) float64 {
	if dir == 0 {
		return s.Rate()
	}
	s.mu.Lock()
	if s.closed {
		rate := s.rate
		s.mu.Unlock()
		return rate
	}
	const eps = 1e-6
	var next float64
	if dir > 0 {
		next = PlaybackRatePresets[len(PlaybackRatePresets)-1]
		for _, preset := range PlaybackRatePresets {
			if preset > s.rate+eps {
				next = preset
				break
			}
		}
	} else {
		next = PlaybackRatePresets[0]
		for _, preset := range slices.Backward(PlaybackRatePresets) {
			if preset < s.rate-eps {
				next = preset
				break
			}
		}
	}
	s.applyRateChangeLocked(next)
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
	return next
}

func (s *PreviewState) applyRateChangeLocked(next float64) {
	s.rate = next
	s.deck.applyRate(next)
	if !s.playing {
		return
	}
	if !s.ff.active {
		if s.deck.active != nil && !s.deck.active.hasPendingSeek && s.deck.active.player.Ready() {
			if s.mode == PreviewModeAsset {
				dur := s.assetDurationLocked(s.assetID)
				pos := max(s.deck.active.player.Position(), 0)
				if dur > 0 {
					pos = min(pos, dur)
				}
				s.assetPos = pos
			} else if s.track != nil {
				if loc, ok := s.track.MapTimelineToClip(s.track.Playhead()); ok && loc.Clip.ID == s.deck.active.clipID {
					srcPos := min(max(s.deck.active.player.Position(), loc.Clip.SourceIn), loc.Clip.SourceOut)
					s.track.SetPlayhead(loc.Clip.TimelineStart + (srcPos - loc.Clip.SourceIn))
				}
			}
		}
		if effPath, clipID, srcTime, ok := s.resolveCurrentFastForwardTargetLocked(); ok && s.ff.shouldUse(s.rate, s.scrub.canUseVideo(effPath)) {
			s.enterFastForwardLocked(effPath, clipID, srcTime, time.Time{})
		}
		return
	}
	if next <= previewNativeMaxRate {
		s.ff.clear()
		s.scrub.cancelVideo()
		s.scrub.playerSyncDirty = false
		if s.mode == PreviewModeAsset {
			s.syncAssetToTimeLocked(s.assetPos)
		} else if s.track != nil {
			s.syncTrackToTimeLocked(s.track.Playhead())
		}
		if s.deck.playIfReady() {
			s.scrub.showingFrame = false
		}
	}
}

// PlaybackError returns the latest playback error message, if any.
func (s *PreviewState) PlaybackError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deck.errorMessage()
}

// ActiveAssetID returns the asset ID currently selected for standalone Asset Mode preview.
func (s *PreviewState) ActiveAssetID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mode != PreviewModeAsset {
		return ""
	}
	return s.assetID
}

// CurrentSnapshotSource resolves the active video path and source timestamp for a full-res snapshot.
func (s *PreviewState) CurrentSnapshotSource() (SnapshotSource, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.pool == nil {
		return SnapshotSource{}, false
	}

	var assetID string
	var ts time.Duration
	if s.mode == PreviewModeAsset {
		assetID = s.assetID
		ts = s.assetPos
		if s.playing && !s.ff.active && s.deck.active != nil && s.deck.active.assetID == assetID && !s.deck.active.hasPendingSeek && s.deck.active.player.Ready() {
			ts = s.deck.active.player.Position()
		}
	} else {
		if s.track == nil || s.track.ClipCount() == 0 {
			return SnapshotSource{}, false
		}
		loc, ok := s.track.MapTimelineToClip(s.track.Playhead())
		if !ok {
			return SnapshotSource{}, false
		}
		assetID = loc.Clip.AssetID
		ts = loc.SourceTime
	}

	a, ok := s.pool.AssetByID(assetID)
	if !ok || a.IsMissing() || !assetEligibleForTimeline(a) {
		return SnapshotSource{}, false
	}
	effPath := a.EffectivePath()
	if strings.TrimSpace(effPath) == "" {
		return SnapshotSource{}, false
	}
	if ts < 0 {
		ts = 0
	}
	if a.Probe.Duration > 0 && ts > a.Probe.Duration {
		ts = a.Probe.Duration
	}
	srcPath := a.Path
	if strings.TrimSpace(srcPath) == "" {
		srcPath = effPath
	}
	return SnapshotSource{
		VideoPath:  effPath,
		SourcePath: srcPath,
		Name:       a.Name,
		Timestamp:  ts,
		Duration:   a.Probe.Duration,
	}, true
}

// SnapshotBusy reports whether a background frame snapshot operation is currently running.
func (s *PreviewState) SnapshotBusy() bool {
	s.mu.Lock()
	fn := s.isSnapshotBusy
	s.mu.Unlock()
	return fn != nil && fn()
}

// TriggerSnapshot invokes the configured snapshot capture callback for the active preview frame.
func (s *PreviewState) TriggerSnapshot() {
	s.mu.Lock()
	closed := s.closed
	fn := s.onSnapshot
	s.mu.Unlock()
	if !closed && fn != nil {
		fn()
	}
}

// PlaybackSnapshot returns a consistent snapshot of mode, active asset, asset position,
// volume, muted state, playback speed multiplier, and active playing flag.
func (s *PreviewState) PlaybackSnapshot() (
	mode PreviewMode,
	assetID string,
	assetPos time.Duration,
	volume float64,
	muted bool,
	rate float64,
	playing bool,
) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pos := s.assetPos
	if s.mode == PreviewModeAsset && s.playing && !s.ff.active && s.deck.active != nil && s.deck.active.assetID == s.assetID && !s.deck.active.hasPendingSeek && s.deck.active.player.Ready() {
		pos = max(s.deck.active.player.Position(), 0)
	}
	return s.mode, s.assetID, pos, s.volume, s.muted, s.rate, s.playing || s.pendingAutoPlay
}

// RestorePlaybackState applies persisted volume, muted, playback speed, mode, and playing state
// from a loaded or recovered project without firing spurious autosave notifications.
func (s *PreviewState) RestorePlaybackState(
	volume *float64,
	muted bool,
	rate float64,
	mode PreviewMode,
	activeAssetID string,
	assetPos time.Duration,
	playing bool,
) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.suppressStateNotify = true

	vol := 1.0
	if volume != nil {
		vol = min(max(*volume, 0), 1)
	}
	s.volume = vol
	s.muted = muted
	normRate := 1.0
	if rate > 0 {
		normRate = normalizePlaybackRate(rate)
	}
	s.rate = normRate
	s.deck.applyVolume(s.effectiveVolumeLocked())
	s.deck.applyRate(normRate)
	s.mu.Unlock()

	if mode == PreviewModeAsset && activeAssetID != "" {
		s.EnterAssetMode(activeAssetID)
		if assetPos > 0 {
			s.ScrubAsset(assetPos, time.Now(), true)
		}
	}
	s.mu.Lock()
	s.pendingAutoPlay = playing
	s.mu.Unlock()
	if playing {
		s.Play()
	}

	s.mu.Lock()
	s.suppressStateNotify = false
	s.mu.Unlock()
}

// CurrentTime returns the current position and total duration for the active preview mode.
func (s *PreviewState) CurrentTime() (pos, total time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mode == PreviewModeAsset {
		return s.assetPos, s.assetDurationLocked(s.assetID)
	}
	if s.track == nil {
		return 0, 0
	}
	return s.track.Playhead(), s.track.TotalDuration()
}

// EnterAssetMode switches the center preview to standalone preview of assetID,
// syncing the initial frame to the timeline playhead or preferred clip when present.
func (s *PreviewState) EnterAssetMode(assetID string) {
	if assetID == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.pauseLocked()
	s.ff.clear()
	s.pendingAutoPlay = false
	s.deck.closeStandby()
	s.scrub.prepareEngineFallback()
	s.mode = PreviewModeAsset
	s.assetID = assetID
	s.deck.clearError()
	s.scrubbing = false
	s.scrubDeferred = false
	s.assetScrubbing = false
	s.assetScrubDeferred = false
	s.trimPreviewActive = false
	s.trimDeferred = false
	s.trimAssetID = ""
	startPos := s.resolveAssetInitialPosLocked(assetID)
	s.assetPos = startPos
	s.syncAssetToTimeLocked(startPos)
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
}

func (s *PreviewState) resolveAssetInitialPosLocked(assetID string) time.Duration {
	if s.track == nil || s.track.ClipCount() == 0 {
		return 0
	}
	dur := s.assetDurationLocked(assetID)
	clampPos := func(t time.Duration) time.Duration {
		if t < 0 {
			return 0
		}
		if dur > 0 && t > dur {
			return dur
		}
		return t
	}
	playhead := s.track.Playhead()
	if loc, ok := s.track.MapTimelineToClip(playhead); ok && loc.Clip.AssetID == assetID {
		return clampPos(loc.SourceTime)
	}
	if clip, ok := s.track.PreferredClipForAsset(assetID); ok {
		return clampPos(clip.SourceIn)
	}
	return 0
}

// EnterTrackMode switches the center preview back to the stitched timeline at the current playhead.
func (s *PreviewState) EnterTrackMode() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.pendingAutoPlay = false
	wasAsset := s.mode == PreviewModeAsset
	if wasAsset {
		s.pauseLocked()
		s.ff.clear()
		s.deck.closeStandby()
	} else if s.playing {
		s.mode = PreviewModeTrack
		s.deck.clearError()
		s.mu.Unlock()
		return
	}
	s.scrub.playerSyncDirty = false
	s.mode = PreviewModeTrack
	s.deck.clearError()
	s.assetScrubbing = false
	s.assetScrubDeferred = false
	s.trimPreviewActive = false
	s.trimDeferred = false
	s.trimAssetID = ""
	if s.track != nil {
		s.syncTrackToTimeLocked(s.track.Playhead())
	}
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// TogglePlay toggles play/pause for the active preview mode.
func (s *PreviewState) TogglePlay() {
	s.mu.Lock()
	playing := s.playing
	s.mu.Unlock()
	if playing {
		s.Pause()
	} else {
		s.Play()
	}
}

// Play starts or resumes playback in the active preview mode, rewinding if at the end.
func (s *PreviewState) Play() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.deck.clearError()
	s.scrub.cancelVideo()
	s.scrub.stopAudio()

	if s.mode == PreviewModeAsset {
		dur := s.assetDurationLocked(s.assetID)
		if dur <= 0 {
			s.mu.Unlock()
			return
		}
		if s.assetPos >= dur {
			s.assetPos = 0
		}
		if effPath, ok := s.effectiveAssetPath(s.assetID); ok && s.ff.shouldUse(s.rate, s.scrub.canUseVideo(effPath)) {
			s.playing = true
			s.pendingAutoPlay = false
			s.enterFastForwardLocked(effPath, "", s.assetPos, time.Time{})
			notify := s.playbackNotifyLocked()
			s.mu.Unlock()
			if notify != nil {
				notify()
			}
			s.invalidate()
			return
		}
		s.ff.clear()
		if s.assetPos == 0 || s.deck.active == nil || s.deck.active.assetID != s.assetID || s.scrub.playerSyncDirty {
			s.scrub.playerSyncDirty = false
			s.syncAssetToTimeLocked(s.assetPos)
		}
		if s.deck.active == nil {
			s.scrub.showingFrame = false
			s.mu.Unlock()
			s.invalidate()
			return
		}
		s.playing = true
		s.pendingAutoPlay = false
		if s.deck.playIfReady() {
			s.scrub.showingFrame = false
		}
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}

	if s.track == nil || s.track.ClipCount() == 0 {
		s.mu.Unlock()
		return
	}
	total := s.track.TotalDuration()
	if total <= 0 {
		s.mu.Unlock()
		return
	}
	playhead := s.track.Playhead()
	if playhead >= total {
		playhead = 0
		s.track.SetPlayhead(0)
	}
	loc, ok := s.track.MapTimelineToClip(playhead)
	if !ok {
		s.mu.Unlock()
		return
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		s.mu.Unlock()
		return
	}
	if s.ff.shouldUse(s.rate, s.scrub.canUseVideo(effPath)) {
		s.playing = true
		s.pendingAutoPlay = false
		s.enterFastForwardLocked(effPath, loc.Clip.ID, loc.SourceTime, time.Time{})
		onResume := s.onResumeAutoFollow
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if onResume != nil {
			onResume()
		}
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}
	s.ff.clear()
	slotPos := time.Duration(0)
	if s.deck.active != nil {
		if s.deck.active.hasPendingSeek {
			slotPos = s.deck.active.pendingSeek
		} else {
			slotPos = s.deck.active.player.Position()
		}
	}
	if playhead == 0 || s.deck.active == nil || s.deck.active.clipID != loc.Clip.ID || s.deck.active.path != effPath || s.scrub.playerSyncDirty || absDuration(slotPos-loc.SourceTime) > previewSameFileContiguousEps {
		s.scrub.playerSyncDirty = false
		s.syncTrackToTimeLocked(playhead)
	}
	if s.deck.active == nil {
		s.scrub.showingFrame = false
		s.mu.Unlock()
		s.invalidate()
		return
	}
	s.playing = true
	s.pendingAutoPlay = false
	if s.deck.playIfReady() {
		s.scrub.showingFrame = false
	}
	onResume := s.onResumeAutoFollow
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if onResume != nil {
		onResume()
	}
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// Pause pauses active playback while holding the current frame.
func (s *PreviewState) Pause() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	wasTrack := s.mode == PreviewModeTrack
	wasPlaying := s.playing
	wasFastForward := s.ff.active
	s.pendingAutoPlay = false
	s.pauseLocked()
	s.ff.clear()
	if wasFastForward {
		if s.mode == PreviewModeAsset {
			s.requestAssetScrubExactLocked(s.assetPos)
		} else if s.track != nil {
			s.requestTrackScrubExactLocked(s.track.Playhead())
		}
	}
	s.scrub.stopAudio()
	onSettled := s.onPlayheadSettled
	notify := s.playbackNotifyLocked()
	var playhead time.Duration
	if wasTrack && wasPlaying && s.track != nil {
		playhead = s.track.Playhead()
	}
	s.mu.Unlock()
	if wasTrack && wasPlaying && onSettled != nil {
		onSettled(playhead)
	}
	if wasPlaying && notify != nil {
		notify()
	}
	s.invalidate()
}

// Reset stops playback, releases active/standby players, and returns to empty Track Mode.
func (s *PreviewState) Reset() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.pendingAutoPlay = false
	s.pauseLocked()
	s.ff.clear()
	s.deck.closeAll()
	s.scrub.resetAll()
	s.mode = PreviewModeTrack
	s.assetID = ""
	s.assetPos = 0
	s.deck.clearError()
	s.scrubbing = false
	s.scrubDeferred = false
	s.assetScrubbing = false
	s.assetScrubDeferred = false
	s.trimPreviewActive = false
	s.trimDeferred = false
	s.trimAssetID = ""
	s.mu.Unlock()
	s.invalidate()
}

// StepFrame pauses playback and steps forward (dir > 0) or backward (dir < 0) by one frame.
func (s *PreviewState) StepFrame(dir int) {
	if dir == 0 {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.pauseLocked()
	s.ff.clear()
	s.deck.closeStandby()
	s.deck.clearError()

	sign := time.Duration(1)
	if dir < 0 {
		sign = -1
	}

	if s.mode == PreviewModeAsset {
		dur := s.assetDurationLocked(s.assetID)
		if dur <= 0 {
			s.mu.Unlock()
			return
		}
		step := timeline.FrameDuration(s.assetFPSLocked(s.assetID))
		next := min(max(s.assetPos+sign*step, 0), dur)
		s.assetPos = next
		if !s.requestAssetScrubExactLocked(next) {
			s.scrub.prepareEngineFallback()
			s.syncAssetToTimeLocked(next)
		}
		s.requestAssetAudioScrubLocked(next)
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}

	if s.track == nil || s.track.ClipCount() == 0 {
		s.mu.Unlock()
		return
	}
	playhead := s.track.Playhead()
	var fps float64
	if loc, ok := s.track.MapTimelineToClip(playhead); ok {
		fps = s.assetFPSLocked(loc.Clip.AssetID)
	}
	step := timeline.FrameDuration(fps)
	next := s.track.StepPlayhead(sign * step)
	if !s.requestTrackScrubExactLocked(next) {
		s.scrub.prepareEngineFallback()
		s.syncTrackToTimeLocked(next)
	}
	s.requestTrackAudioScrubLocked(next)
	onResume := s.onResumeAutoFollow
	onTick := s.onTrackPlaybackTick
	onSettled := s.onPlayheadSettled
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if onResume != nil {
		onResume()
	}
	if onTick != nil {
		onTick(next, time.Now())
	}
	if onSettled != nil {
		onSettled(next)
	}
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// Jump moves the playhead by delta (e.g. ±5s), preserving playing state unless clamped at end.
func (s *PreviewState) Jump(delta time.Duration) {
	if delta == 0 {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	wasPlaying := s.playing
	wasFastForward := s.ff.active
	s.deck.closeStandby()
	s.deck.clearError()

	if s.mode == PreviewModeAsset {
		dur := s.assetDurationLocked(s.assetID)
		if dur <= 0 {
			s.mu.Unlock()
			return
		}
		next := min(max(s.assetPos+delta, 0), dur)
		s.assetPos = next
		if next >= dur && wasPlaying {
			s.pauseLocked()
			s.ff.clear()
			wasPlaying = false
		}
		if wasPlaying {
			if p, ok := s.effectiveAssetPath(s.assetID); ok && s.ff.shouldUse(s.rate, s.scrub.canUseVideo(p)) {
				s.enterFastForwardLocked(p, "", next, time.Time{})
				notify := s.playbackNotifyLocked()
				s.mu.Unlock()
				if notify != nil {
					notify()
				}
				s.invalidate()
				return
			}
			if wasFastForward {
				s.ff.clear()
			}
		}
		s.requestAssetAudioScrubLocked(next)
		if !wasPlaying && s.requestAssetScrubExactLocked(next) {
			notify := s.playbackNotifyLocked()
			s.mu.Unlock()
			if notify != nil {
				notify()
			}
			s.invalidate()
			return
		}
		s.scrub.prepareEngineFallback()
		s.syncAssetToTimeLocked(next)
		if wasPlaying {
			s.deck.playIfReady()
		}
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}

	if s.track == nil || s.track.ClipCount() == 0 {
		s.mu.Unlock()
		return
	}
	total := s.track.TotalDuration()
	next := s.track.StepPlayhead(delta)
	if next >= total && wasPlaying {
		s.pauseLocked()
		s.ff.clear()
		wasPlaying = false
	}
	if wasPlaying {
		if loc, ok := s.track.MapTimelineToClip(next); ok {
			if p, pathOK := s.effectiveAssetPath(loc.Clip.AssetID); pathOK && s.ff.shouldUse(s.rate, s.scrub.canUseVideo(p)) {
				s.enterFastForwardLocked(p, loc.Clip.ID, loc.SourceTime, time.Time{})
				onResume := s.onResumeAutoFollow
				onTick := s.onTrackPlaybackTick
				onSettled := s.onPlayheadSettled
				notify := s.playbackNotifyLocked()
				s.mu.Unlock()
				if onResume != nil {
					onResume()
				}
				if onTick != nil {
					onTick(next, time.Now())
				}
				if onSettled != nil {
					onSettled(next)
				}
				if notify != nil {
					notify()
				}
				s.invalidate()
				return
			}
		}
		if wasFastForward {
			s.ff.clear()
		}
	}
	s.requestTrackAudioScrubLocked(next)
	if !wasPlaying && s.requestTrackScrubExactLocked(next) {
		onResume := s.onResumeAutoFollow
		onTick := s.onTrackPlaybackTick
		onSettled := s.onPlayheadSettled
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if onResume != nil {
			onResume()
		}
		if onTick != nil {
			onTick(next, time.Now())
		}
		if onSettled != nil {
			onSettled(next)
		}
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}
	s.scrub.prepareEngineFallback()
	s.syncTrackToTimeLocked(next)
	if wasPlaying {
		s.deck.playIfReady()
	}
	onResume := s.onResumeAutoFollow
	onTick := s.onTrackPlaybackTick
	onSettled := s.onPlayheadSettled
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if onResume != nil {
		onResume()
	}
	if onTick != nil {
		onTick(next, time.Now())
	}
	if onSettled != nil {
		onSettled(next)
	}
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// SetVolume updates the stored volume in [0, 1], automatically unmuting when v > 0.
func (s *PreviewState) SetVolume(v float64) {
	v = min(max(v, 0), 1)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.volume = v
	if v > 0 && s.muted {
		s.muted = false
	}
	eff := s.effectiveVolumeLocked()
	s.deck.applyVolume(eff)
	if eff <= 0 {
		s.scrub.stopAudio()
	}
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// StepVolume adjusts effective playback volume by delta, unmuting smoothly when raising above 0.
func (s *PreviewState) StepVolume(delta float64) float64 {
	if delta == 0 {
		return s.EffectiveVolume()
	}
	s.mu.Lock()
	if s.closed {
		eff := s.effectiveVolumeLocked()
		s.mu.Unlock()
		return eff
	}
	next := math.Round(min(max(s.effectiveVolumeLocked()+delta, 0), 1)*100) / 100
	if next > 0 {
		s.muted = false
		s.volume = next
	} else if !s.muted {
		s.volume = 0
	}
	eff := s.effectiveVolumeLocked()
	s.deck.applyVolume(eff)
	if eff <= 0 {
		s.scrub.stopAudio()
	}
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
	return next
}

// ToggleMute toggles the muted state while retaining the stored volume level.
func (s *PreviewState) ToggleMute() {
	s.mu.Lock()
	muted := s.muted
	s.mu.Unlock()
	s.SetMuted(!muted)
}

// SetMuted sets the muted state while retaining the stored volume level.
func (s *PreviewState) SetMuted(m bool) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.muted = m
	if !m && s.volume == 0 {
		s.volume = 0.5
	}
	eff := s.effectiveVolumeLocked()
	s.deck.applyVolume(eff)
	if eff <= 0 {
		s.scrub.stopAudio()
	}
	notify := s.playbackNotifyLocked()
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
}

// BeginTrackScrub starts a timeline scrub gesture, switching to track mode and seeking immediately.
func (s *PreviewState) BeginTrackScrub(t time.Duration, now time.Time) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.deck.pauseActive()
	s.ff.clear()
	s.deck.closeStandby()
	s.mode = PreviewModeTrack
	s.deck.clearError()
	s.scrubbing = true
	s.scrubDeferred = false
	s.trimPreviewActive = false
	s.trimDeferred = false
	s.trimAssetID = ""
	s.lastScrubSeekAt = now
	s.scrubTarget = t
	if !s.requestTrackScrubFastLocked(t, now) {
		s.scrub.prepareEngineFallback()
		s.syncTrackToTimeLocked(t)
	}
	s.requestTrackAudioScrubLocked(t)
	s.mu.Unlock()
	s.invalidate()
}

// UpdateTrackScrub updates playhead scrubbing via async latest-wins decoding (or 40ms fallback throttle).
func (s *PreviewState) UpdateTrackScrub(t time.Duration, now time.Time) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if !s.scrubbing {
		s.mu.Unlock()
		s.BeginTrackScrub(t, now)
		return
	}
	s.mode = PreviewModeTrack
	s.scrubTarget = t
	s.requestTrackAudioScrubLocked(t)
	if s.requestTrackScrubFastLocked(t, now) {
		s.scrubDeferred = false
		s.lastScrubSeekAt = now
		s.mu.Unlock()
		s.invalidate()
		return
	}
	s.scrub.prepareEngineFallback()
	if s.lastScrubSeekAt.IsZero() || now.Sub(s.lastScrubSeekAt) >= previewScrubThrottle {
		s.lastScrubSeekAt = now
		s.scrubDeferred = false
		s.syncTrackToTimeLocked(t)
	} else {
		s.scrubDeferred = true
		if s.track != nil {
			s.track.SetPlayhead(t)
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

// EndTrackScrub completes a timeline scrub gesture with an unconditional exact seek to t,
// resuming active playback if the timeline was playing prior to the scrub.
func (s *PreviewState) EndTrackScrub(t time.Duration, now time.Time) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	wasPlaying := s.playing
	s.mode = PreviewModeTrack
	s.scrubbing = false
	s.scrubDeferred = false
	s.scrub.settlePending = false
	s.lastScrubSeekAt = now
	s.scrubTarget = t
	if wasPlaying {
		s.scrub.stopAudio()
		if s.track == nil || s.track.ClipCount() == 0 {
			s.pauseLocked()
		} else {
			total := s.track.TotalDuration()
			clamped := s.track.SetPlayhead(t)
			if total <= 0 || clamped >= total {
				s.ff.clear()
				s.pauseLocked()
				s.syncTrackToTimeLocked(total)
			} else if loc, ok := s.track.MapTimelineToClip(clamped); ok {
				if effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID); pathOK && s.ff.shouldUse(s.rate, s.scrub.canUseVideo(effPath)) {
					s.enterFastForwardLocked(effPath, loc.Clip.ID, loc.SourceTime, now)
				} else {
					s.ff.clear()
					s.scrub.prepareEngineFallback()
					s.syncTrackToTimeLocked(clamped)
					s.deck.playIfReady()
				}
			} else {
				s.ff.clear()
				s.scrub.prepareEngineFallback()
				s.syncTrackToTimeLocked(clamped)
				s.deck.playIfReady()
			}
		}
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}
	s.requestTrackAudioScrubLocked(t)
	if !s.requestTrackScrubExactLocked(t) {
		s.scrub.prepareEngineFallback()
		s.syncTrackToTimeLocked(t)
	}
	s.mu.Unlock()
	s.invalidate()
}

// BeginTrimPreview starts a live cut-point preview in Track Mode for assetID at sourceTime.
func (s *PreviewState) BeginTrimPreview(assetID string, sourceTime time.Duration, now time.Time) {
	if assetID == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.pauseLocked()
	s.ff.clear()
	s.deck.closeStandby()
	s.mode = PreviewModeTrack
	s.deck.clearError()
	s.scrubbing = false
	s.scrubDeferred = false
	s.trimPreviewActive = true
	s.trimAssetID = assetID
	s.trimSourceTime = max(sourceTime, 0)
	s.trimDeferred = false
	s.lastTrimSeekAt = now
	if !s.requestTrimScrubFastLocked(assetID, s.trimSourceTime, now) {
		s.scrub.prepareEngineFallback()
		s.syncTrimPreviewLocked(assetID, s.trimSourceTime)
	}
	s.mu.Unlock()
	s.invalidate()
}

// UpdateTrimPreview updates the live cut-point preview via async decoding (or 40ms fallback throttle).
func (s *PreviewState) UpdateTrimPreview(assetID string, sourceTime time.Duration, now time.Time) {
	if assetID == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if !s.trimPreviewActive {
		s.mu.Unlock()
		s.BeginTrimPreview(assetID, sourceTime, now)
		return
	}
	s.trimAssetID = assetID
	s.trimSourceTime = max(sourceTime, 0)
	if s.requestTrimScrubFastLocked(assetID, s.trimSourceTime, now) {
		s.trimDeferred = false
		s.lastTrimSeekAt = now
		s.mu.Unlock()
		s.invalidate()
		return
	}
	s.scrub.prepareEngineFallback()
	if s.lastTrimSeekAt.IsZero() || now.Sub(s.lastTrimSeekAt) >= previewScrubThrottle {
		s.lastTrimSeekAt = now
		s.trimDeferred = false
		s.syncTrimPreviewLocked(assetID, s.trimSourceTime)
	} else {
		s.trimDeferred = true
	}
	s.mu.Unlock()
	s.invalidate()
}

// EndTrimPreview ends a live trim cut-point preview and restores the track playhead frame.
func (s *PreviewState) EndTrimPreview(now time.Time) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.trimPreviewActive = false
	s.trimDeferred = false
	s.scrub.settlePending = false
	s.trimAssetID = ""
	s.lastTrimSeekAt = now
	if s.mode == PreviewModeTrack && s.track != nil {
		playhead := s.track.Playhead()
		if !s.requestTrackScrubExactLocked(playhead) {
			s.scrub.prepareEngineFallback()
			s.syncTrackToTimeLocked(playhead)
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

// TrimPreviewActive reports whether a live trim cut-point preview is currently active.
func (s *PreviewState) TrimPreviewActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.trimPreviewActive
}

// ScrubAsset scrubs standalone Asset Mode playback via async decoding (or 40ms fallback throttle) and exact release seek.
func (s *PreviewState) ScrubAsset(t time.Duration, now time.Time, final bool) {
	s.mu.Lock()
	if s.closed || s.mode != PreviewModeAsset {
		s.mu.Unlock()
		return
	}
	dur := s.assetDurationLocked(s.assetID)
	if dur <= 0 {
		s.mu.Unlock()
		return
	}
	t = min(max(t, 0), dur)
	s.deck.pauseActive()
	s.assetPos = t
	s.assetScrubTarget = t

	if final {
		wasPlaying := s.playing
		s.assetScrubbing = false
		s.assetScrubDeferred = false
		s.scrub.settlePending = false
		s.lastAssetScrubAt = now
		if wasPlaying {
			s.scrub.stopAudio()
			if t >= dur {
				s.ff.clear()
				s.pauseLocked()
				s.syncAssetToTimeLocked(dur)
			} else if effPath, ok := s.effectiveAssetPath(s.assetID); ok && s.ff.shouldUse(s.rate, s.scrub.canUseVideo(effPath)) {
				s.enterFastForwardLocked(effPath, "", t, now)
			} else {
				s.ff.clear()
				s.scrub.prepareEngineFallback()
				s.syncAssetToTimeLocked(t)
				s.deck.playIfReady()
			}
			notify := s.playbackNotifyLocked()
			s.mu.Unlock()
			if notify != nil {
				notify()
			}
			s.invalidate()
			return
		}
		s.requestAssetAudioScrubLocked(t)
		if !s.requestAssetScrubExactLocked(t) {
			s.scrub.prepareEngineFallback()
			s.syncAssetToTimeLocked(t)
		}
		notify := s.playbackNotifyLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
		s.invalidate()
		return
	}

	s.assetScrubbing = true
	s.ff.clear()
	s.requestAssetAudioScrubLocked(t)
	if s.requestAssetScrubFastLocked(t, now) {
		s.lastAssetScrubAt = now
		s.mu.Unlock()
		s.invalidate()
		return
	}

	s.scrub.prepareEngineFallback()
	if s.lastAssetScrubAt.IsZero() || now.Sub(s.lastAssetScrubAt) >= previewScrubThrottle {
		s.assetScrubDeferred = false
		s.lastAssetScrubAt = now
		s.syncAssetToTimeLocked(t)
	} else {
		s.assetScrubDeferred = true
	}
	s.mu.Unlock()
	s.invalidate()
}

// OnTimelineChanged reconciles active/standby preview players after clips are added or removed.
func (s *PreviewState) OnTimelineChanged() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.mode == PreviewModeAsset {
		if s.pendingAutoPlay && !s.playing && s.assetDurationLocked(s.assetID) > 0 {
			s.mu.Unlock()
			s.Play()
			return
		}
		s.mu.Unlock()
		return
	}
	if s.mode != PreviewModeTrack {
		s.mu.Unlock()
		return
	}
	if s.trimPreviewActive {
		s.deck.closeStandby()
		s.mu.Unlock()
		return
	}
	s.deck.closeStandby()
	if s.track == nil || s.track.ClipCount() == 0 {
		s.ff.clear()
		s.pauseLocked()
		s.deck.closeActive()
		s.scrub.prepareEngineFallback()
		s.deck.clearError()
		s.mu.Unlock()
		s.invalidate()
		return
	}
	wasPlaying := s.playing
	playhead := s.track.Playhead()
	loc, ok := s.track.MapTimelineToClip(playhead)
	if !ok {
		s.ff.clear()
		s.pauseLocked()
		s.deck.closeActive()
		s.scrub.prepareEngineFallback()
		s.mu.Unlock()
		s.invalidate()
		return
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		s.ff.clear()
		s.pauseLocked()
		s.deck.closeActive()
		s.scrub.prepareEngineFallback()
		s.mu.Unlock()
		s.invalidate()
		return
	}
	if s.pendingAutoPlay && !wasPlaying {
		s.mu.Unlock()
		s.Play()
		return
	}
	if wasPlaying && s.ff.active {
		if s.ff.shouldUse(s.rate, s.scrub.canUseVideo(effPath)) {
			s.enterFastForwardLocked(effPath, loc.Clip.ID, loc.SourceTime, time.Time{})
			s.mu.Unlock()
			s.invalidate()
			return
		}
		s.ff.clear()
	}
	if !wasPlaying && s.requestTrackScrubExactLocked(playhead) {
		s.mu.Unlock()
		s.invalidate()
		return
	}
	if wasPlaying && !s.scrub.playerSyncDirty && s.deck.active != nil && s.deck.active.path == effPath &&
		absDuration(s.deck.active.player.Position()-loc.SourceTime) <= previewSameFileContiguousEps {
		s.deck.active.clipID = loc.Clip.ID
		s.deck.active.assetID = loc.Clip.AssetID
	} else {
		s.scrub.prepareEngineFallback()
		s.syncTrackToTimeLocked(playhead)
		if wasPlaying {
			s.deck.playIfReady()
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

// OnAssetsRemoved closes preview playback if an asset currently shown in Asset Mode was deleted.
func (s *PreviewState) OnAssetsRemoved(assetIDs []string) {
	if len(assetIDs) == 0 {
		return
	}
	drop := make(map[string]struct{}, len(assetIDs))
	for _, id := range assetIDs {
		drop[id] = struct{}{}
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.pool != nil {
		for id := range drop {
			if a, ok := s.pool.AssetByID(id); ok {
				s.scrub.evictPaths(a.Path, a.PreprocessedPath)
			}
		}
	}
	if s.mode == PreviewModeAsset {
		if _, removed := drop[s.assetID]; removed {
			s.pauseLocked()
			s.deck.closeAll()
			s.scrub.prepareEngineFallback()
			s.assetID = ""
			s.assetPos = 0
			if s.track != nil && s.track.ClipCount() > 0 {
				s.mode = PreviewModeTrack
				s.syncTrackToTimeLocked(s.track.Playhead())
			}
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

// OnSourceReplaced swaps active or standby players to effectivePath when background preprocessing finishes,
// preserving the current playhead/position and playing state.
func (s *PreviewState) OnSourceReplaced(assetID, effectivePath string) {
	if assetID == "" || effectivePath == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	var activeOldPath string
	if s.deck.active != nil && s.deck.active.assetID == assetID {
		activeOldPath = s.deck.active.path
	}
	s.scrub.evictPaths(activeOldPath, effectivePath)
	s.scrub.clearFailure(effectivePath)
	s.deck.evictStandbyForAsset(assetID)

	handledFastForward := false
	if s.playing && s.ff.active {
		if s.mode == PreviewModeAsset && s.assetID == assetID {
			s.scrub.prepareEngineFallback()
			s.deck.closeActive()
			if s.ff.shouldUse(s.rate, s.scrub.canUseVideo(effectivePath)) {
				s.enterFastForwardLocked(effectivePath, "", s.assetPos, time.Time{})
			} else {
				s.ff.clear()
				s.syncAssetToTimeLocked(s.assetPos)
				s.deck.playIfReady()
			}
			handledFastForward = true
		} else if s.mode != PreviewModeAsset && s.track != nil {
			pos := s.track.Playhead()
			if loc, ok := s.track.MapTimelineToClip(pos); ok && loc.Clip.AssetID == assetID {
				s.scrub.prepareEngineFallback()
				s.deck.closeActive()
				if s.ff.shouldUse(s.rate, s.scrub.canUseVideo(effectivePath)) {
					s.enterFastForwardLocked(effectivePath, loc.Clip.ID, loc.SourceTime, time.Time{})
				} else {
					s.ff.clear()
					s.syncTrackToTimeLocked(pos)
					s.deck.playIfReady()
				}
				handledFastForward = true
			}
		}
	}

	if !handledFastForward && s.deck.active != nil && s.deck.active.assetID == assetID && s.deck.active.path != effectivePath {
		wasPlaying := s.playing
		s.scrub.prepareEngineFallback()
		if s.mode == PreviewModeAsset {
			pos := s.assetPos
			s.deck.closeActive()
			s.syncAssetToTimeLocked(pos)
			if wasPlaying {
				s.deck.playIfReady()
			}
		} else if s.track != nil {
			pos := s.track.Playhead()
			s.deck.closeActive()
			s.syncTrackToTimeLocked(pos)
			if wasPlaying {
				s.deck.playIfReady()
			}
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

// Tick advances continuous playback, flushes deferred scrub/pending seeks, pre-warms
// upcoming clips, and performs seamless cross-clip boundary transitions.
func (s *PreviewState) Tick(now time.Time) (bool, time.Duration) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false, 0
	}

	allowSettle := !s.playing || s.scrubbing || s.assetScrubbing
	if needWait, wait := s.scrub.tickSettle(now, allowSettle); needWait {
		s.mu.Unlock()
		return true, wait
	}

	if s.scrubbing && s.scrubDeferred {
		elapsed := now.Sub(s.lastScrubSeekAt)
		if elapsed >= previewScrubThrottle {
			s.scrubDeferred = false
			s.lastScrubSeekAt = now
			s.syncTrackToTimeLocked(s.scrubTarget)
		} else {
			s.mu.Unlock()
			return true, previewScrubThrottle - elapsed
		}
	}

	if s.trimPreviewActive && s.trimDeferred {
		elapsed := now.Sub(s.lastTrimSeekAt)
		if elapsed >= previewScrubThrottle {
			s.trimDeferred = false
			s.lastTrimSeekAt = now
			s.syncTrimPreviewLocked(s.trimAssetID, s.trimSourceTime)
		} else {
			s.mu.Unlock()
			return true, previewScrubThrottle - elapsed
		}
	}

	if s.assetScrubbing && s.assetScrubDeferred {
		elapsed := now.Sub(s.lastAssetScrubAt)
		if elapsed >= previewScrubThrottle {
			s.assetScrubDeferred = false
			s.lastAssetScrubAt = now
			s.syncAssetToTimeLocked(s.assetScrubTarget)
		} else {
			s.mu.Unlock()
			return true, previewScrubThrottle - elapsed
		}
	}

	if !s.playing {
		if s.deck.active != nil {
			if err := s.deck.active.player.Err(); err != nil && s.deck.playErr == "" {
				s.deck.recordError(s.deck.active.path, err)
			}
			if s.deck.active.hasPendingSeek {
				if s.deck.flushPendingSeek(s.deck.active, s.rate) {
					s.mu.Unlock()
					return false, 0
				}
				s.mu.Unlock()
				return true, previewTickInterval
			}
		}
		s.mu.Unlock()
		return false, 0
	}

	if s.mode == PreviewModeAsset {
		var needNext bool
		var nextIn time.Duration
		if s.ff.active {
			needNext, nextIn = s.tickFastForwardAssetLocked(now)
		} else {
			needNext, nextIn = s.tickAssetLocked()
		}
		s.mu.Unlock()
		return needNext, nextIn
	}

	var prevPlayhead time.Duration
	if s.track != nil {
		prevPlayhead = s.track.Playhead()
	}
	wasPlaying := s.playing
	var needNext bool
	var nextIn time.Duration
	if s.ff.active {
		needNext, nextIn = s.tickFastForwardTrackLocked(now)
	} else {
		needNext, nextIn = s.tickTrackLocked()
	}
	var onTick func(time.Duration, time.Time)
	var onSettled func(time.Duration)
	var newPlayhead time.Duration
	if s.track != nil {
		newPlayhead = s.track.Playhead()
		if needNext || newPlayhead != prevPlayhead {
			onTick = s.onTrackPlaybackTick
		}
		if wasPlaying && !s.playing {
			onSettled = s.onPlayheadSettled
		}
	}
	s.mu.Unlock()
	if onTick != nil {
		onTick(newPlayhead, now)
	}
	if onSettled != nil {
		onSettled(newPlayhead)
	}
	return needNext, nextIn
}

// Close pauses and releases all active and standby video players.
func (s *PreviewState) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.playing = false
	s.ff.clear()
	worker, audioWorker := s.scrub.detachForClose()
	s.deck.closeAll()
	s.mu.Unlock()
	if worker != nil {
		worker.Close()
	}
	if audioWorker != nil {
		audioWorker.Close()
	}
}

func (s *PreviewState) enterFastForwardLocked(effPath, clipID string, srcTime time.Duration, now time.Time) {
	s.deck.pauseActive()
	s.deck.closeStandby()
	s.ff.enter(effPath, clipID, srcTime, now, s.scrub)
}

func (s *PreviewState) resolveCurrentFastForwardTargetLocked() (effPath, clipID string, srcTime time.Duration, ok bool) {
	if s.mode == PreviewModeAsset {
		p, pathOK := s.effectiveAssetPath(s.assetID)
		if !pathOK {
			return "", "", 0, false
		}
		return p, "", s.assetPos, true
	}
	if s.track == nil {
		return "", "", 0, false
	}
	loc, locOK := s.track.MapTimelineToClip(s.track.Playhead())
	if !locOK {
		return "", "", 0, false
	}
	p, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		return "", "", 0, false
	}
	return p, loc.Clip.ID, loc.SourceTime, true
}

func (s *PreviewState) tickFastForwardAssetLocked(now time.Time) (bool, time.Duration) {
	dur := s.assetDurationLocked(s.assetID)
	if s.assetScrubbing {
		return true, previewFastForwardFrameInterval
	}
	if dur <= 0 {
		s.ff.clear()
		s.pauseLocked()
		return false, 0
	}
	effPath, ok := s.effectiveAssetPath(s.assetID)
	if !ok || !s.ff.shouldUse(s.rate, s.scrub.canUseVideo(effPath)) {
		s.ff.clear()
		s.scrub.playerSyncDirty = false
		s.syncAssetToTimeLocked(s.assetPos)
		s.deck.playIfReady()
		return s.tickAssetLocked()
	}
	if advance := s.ff.stepDelta(now, s.rate); advance > 0 {
		s.assetPos = min(s.assetPos+advance, dur)
	}
	if s.assetPos >= dur {
		s.ff.clear()
		s.playing = false
		s.assetPos = dur
		s.requestAssetScrubExactLocked(dur)
		return false, 0
	}
	s.ff.dispatch(effPath, "", s.assetPos, now, s.scrub)
	return true, previewFastForwardFrameInterval
}

func (s *PreviewState) tickFastForwardTrackLocked(now time.Time) (bool, time.Duration) {
	if s.scrubbing {
		return true, previewFastForwardFrameInterval
	}
	if s.track == nil {
		s.ff.clear()
		s.pauseLocked()
		return false, 0
	}
	clips := s.track.Clips()
	if len(clips) == 0 {
		s.ff.clear()
		s.pauseLocked()
		s.deck.closeAll()
		return false, 0
	}
	total := s.track.TotalDuration()
	playhead := s.track.Playhead()
	if advance := s.ff.stepDelta(now, s.rate); advance > 0 {
		playhead = min(playhead+advance, total)
		s.track.SetPlayhead(playhead)
	}
	if playhead >= total {
		s.ff.clear()
		s.playing = false
		s.track.SetPlayhead(total)
		s.requestTrackScrubExactLocked(total)
		return false, 0
	}
	loc, ok := s.track.MapTimelineToClip(playhead)
	if !ok {
		s.ff.clear()
		s.pauseLocked()
		return false, 0
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		s.ff.clear()
		s.pauseLocked()
		return false, 0
	}
	if !s.ff.shouldUse(s.rate, s.scrub.canUseVideo(effPath)) {
		s.ff.clear()
		s.scrub.playerSyncDirty = false
		s.syncTrackToLocationLocked(loc, effPath)
		s.deck.playIfReady()
		return s.tickTrackLocked()
	}
	s.ff.dispatch(effPath, loc.Clip.ID, loc.SourceTime, now, s.scrub)
	return true, previewFastForwardFrameInterval
}

func (s *PreviewState) tickAssetLocked() (bool, time.Duration) {
	dur := s.assetDurationLocked(s.assetID)
	if s.assetScrubbing {
		return true, previewTickInterval
	}
	if dur <= 0 {
		s.pauseLocked()
		return false, 0
	}
	if s.deck.active == nil || s.deck.active.assetID != s.assetID {
		s.syncAssetToTimeLocked(s.assetPos)
	}
	if s.deck.active == nil {
		s.playing = false
		return false, 0
	}
	if s.deck.active.hasPendingSeek {
		if s.deck.flushPendingSeek(s.deck.active, s.rate) {
			if s.deck.playIfReady() {
				s.scrub.showingFrame = false
			}
		}
		return true, previewTickInterval
	}
	if s.scrub.showingFrame && s.deck.active.player.Ready() {
		s.scrub.showingFrame = false
	}
	if err := s.deck.active.player.Err(); err != nil {
		s.deck.recordError(s.deck.active.path, err)
		s.pauseLocked()
		return false, 0
	}
	if !s.deck.active.player.Playing() && !s.deck.active.player.Ended() {
		s.deck.active.player.Play()
	}

	pos := s.deck.active.player.Position()
	if s.deck.active.player.Ended() || pos >= dur {
		s.playing = false
		s.deck.pauseActive()
		s.assetPos = dur
		return false, 0
	}
	if pos >= s.assetPos || s.assetPos-pos >= previewMonotonicJitterGuard {
		s.assetPos = min(max(pos, 0), dur)
	}
	return true, previewTickInterval
}

func (s *PreviewState) tickTrackLocked() (bool, time.Duration) {
	if s.scrubbing {
		return true, previewTickInterval
	}
	if s.track == nil {
		s.pauseLocked()
		return false, 0
	}
	clips := s.track.Clips()
	if len(clips) == 0 {
		s.pauseLocked()
		s.deck.closeAll()
		return false, 0
	}

	total := s.track.TotalDuration()
	playhead := s.track.Playhead()
	loc, ok := s.track.MapTimelineToClip(playhead)
	if !ok {
		s.pauseLocked()
		return false, 0
	}

	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		s.pauseLocked()
		return false, 0
	}
	if s.deck.active == nil || s.deck.active.clipID != loc.Clip.ID || s.deck.active.path != effPath {
		s.syncTrackToLocationLocked(loc, effPath)
	}
	if s.deck.active == nil {
		s.playing = false
		return false, 0
	}

	if s.deck.active.hasPendingSeek {
		if s.deck.flushPendingSeek(s.deck.active, s.rate) {
			if s.deck.playIfReady() {
				s.scrub.showingFrame = false
			}
		}
		return true, previewTickInterval
	}
	if s.scrub.showingFrame && s.deck.active.player.Ready() {
		s.scrub.showingFrame = false
	}
	if err := s.deck.active.player.Err(); err != nil {
		s.deck.recordError(s.deck.active.path, err)
		s.pauseLocked()
		return false, 0
	}

	if !s.deck.active.player.Playing() && !s.deck.active.player.Ended() {
		s.deck.active.player.Play()
	}

	srcPos := s.deck.active.player.Position()
	ended := s.deck.active.player.Ended()

	if loc.ClipIndex+1 < len(clips) {
		nextClip := clips[loc.ClipIndex+1]
		nextPath, _ := s.effectiveAssetPath(nextClip.AssetID)
		s.deck.prewarmStandby(nextClip, nextPath, s.deck.active.path, loc.Clip.SourceOut-srcPos, s.effectiveVolumeLocked(), s.rate)
	} else {
		s.deck.closeStandby()
	}

	if ended || srcPos >= loc.Clip.SourceOut {
		if loc.ClipIndex+1 < len(clips) {
			s.transitionToNextClipLocked(loc.Clip, clips[loc.ClipIndex+1], srcPos, ended)
			return true, previewTickInterval
		}
		s.playing = false
		s.deck.pauseActive()
		s.deck.closeStandby()
		s.track.SetPlayhead(total)
		if !ended && srcPos > loc.Clip.SourceOut {
			s.deck.seekSlot(s.deck.active, loc.Clip.SourceOut)
		}
		return false, 0
	}

	clampedSrc := min(max(srcPos, loc.Clip.SourceIn), loc.Clip.SourceOut)
	newPlayhead := loc.Clip.TimelineStart + (clampedSrc - loc.Clip.SourceIn)
	if newPlayhead >= playhead || playhead-newPlayhead >= previewMonotonicJitterGuard {
		s.track.SetPlayhead(newPlayhead)
	}
	return true, previewTickInterval
}

func (s *PreviewState) transitionToNextClipLocked(prevClip, nextClip timeline.Clip, prevSrcPos time.Duration, prevEnded bool) {
	var overshoot time.Duration
	if !prevEnded && prevSrcPos > prevClip.SourceOut {
		maxOvershoot := time.Duration(float64(previewMaxBoundaryOvershoot) * max(s.rate, 1.0))
		overshoot = min(prevSrcPos-prevClip.SourceOut, min(maxOvershoot, nextClip.Duration()))
	}

	nextTimelinePos := nextClip.TimelineStart + overshoot
	nextSourcePos := nextClip.SourceIn + overshoot
	s.track.SetPlayhead(nextTimelinePos)

	nextPath, _ := s.effectiveAssetPath(nextClip.AssetID)
	if !s.deck.transitionToNextClip(nextClip, nextPath, prevSrcPos, nextSourcePos, prevEnded, s.effectiveVolumeLocked(), s.rate) {
		s.playing = false
	}
}

func (s *PreviewState) syncTrackToTimeLocked(t time.Duration) {
	if s.track == nil {
		return
	}
	clamped := s.track.SetPlayhead(t)
	loc, ok := s.track.MapTimelineToClip(clamped)
	if !ok {
		s.deck.closeAll()
		return
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		s.deck.closeAll()
		return
	}
	s.syncTrackToLocationLocked(loc, effPath)
}

func (s *PreviewState) syncTrackToLocationLocked(loc timeline.ClipLocation, effPath string) {
	s.deck.syncFile(effPath, loc.Clip.ID, loc.Clip.AssetID, loc.SourceTime, s.effectiveVolumeLocked(), s.rate, true)
}

func (s *PreviewState) syncAssetToTimeLocked(t time.Duration) {
	if s.assetID == "" {
		s.deck.closeActive()
		return
	}
	effPath, ok := s.effectiveAssetPath(s.assetID)
	if !ok {
		s.deck.closeActive()
		return
	}
	s.deck.syncFile(effPath, "", s.assetID, t, s.effectiveVolumeLocked(), s.rate, false)
}

func (s *PreviewState) syncTrimPreviewLocked(assetID string, sourceTime time.Duration) {
	effPath, ok := s.effectiveAssetPath(assetID)
	if !ok {
		s.deck.closeActive()
		return
	}
	s.deck.syncFile(effPath, "", assetID, sourceTime, s.effectiveVolumeLocked(), s.rate, false)
}

func (s *PreviewState) pauseLocked() {
	s.playing = false
	s.deck.pauseActive()
}

func (s *PreviewState) effectiveVolumeLocked() float64 {
	if s.muted {
		return 0
	}
	return s.volume
}

func (s *PreviewState) effectiveAssetPath(assetID string) (string, bool) {
	if s.pool == nil || assetID == "" {
		return "", false
	}
	a, ok := s.pool.AssetByID(assetID)
	if !ok || !assetEligibleForTimeline(a) {
		return "", false
	}
	eff := a.EffectivePath()
	if eff == "" {
		return "", false
	}
	return eff, true
}

func (s *PreviewState) assetDurationLocked(assetID string) time.Duration {
	if s.pool == nil || assetID == "" {
		return 0
	}
	a, ok := s.pool.AssetByID(assetID)
	if !ok || !assetEligibleForTimeline(a) {
		return 0
	}
	return a.Probe.Duration
}

func (s *PreviewState) assetFPSLocked(assetID string) float64 {
	if s.pool == nil || assetID == "" {
		return 0
	}
	a, ok := s.pool.AssetByID(assetID)
	if !ok {
		return 0
	}
	return media.EffectiveFPS(a.Probe)
}

func (s *PreviewState) requestTrackScrubFastLocked(t time.Duration, now time.Time) bool {
	if s.track == nil {
		return false
	}
	clamped := s.track.SetPlayhead(t)
	loc, ok := s.track.MapTimelineToClip(clamped)
	if !ok {
		return false
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		return false
	}
	return s.scrub.requestFast(effPath, loc.SourceTime, now)
}

func (s *PreviewState) requestTrackScrubExactLocked(t time.Duration) bool {
	if s.track == nil {
		return false
	}
	clamped := s.track.SetPlayhead(t)
	loc, ok := s.track.MapTimelineToClip(clamped)
	if !ok {
		return false
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		return false
	}
	return s.scrub.requestExact(effPath, loc.SourceTime)
}

func (s *PreviewState) requestAssetScrubFastLocked(t time.Duration, now time.Time) bool {
	effPath, ok := s.effectiveAssetPath(s.assetID)
	if !ok {
		return false
	}
	return s.scrub.requestFast(effPath, t, now)
}

func (s *PreviewState) requestAssetScrubExactLocked(t time.Duration) bool {
	effPath, ok := s.effectiveAssetPath(s.assetID)
	if !ok {
		return false
	}
	return s.scrub.requestExact(effPath, t)
}

func (s *PreviewState) requestTrimScrubFastLocked(assetID string, sourceTime time.Duration, now time.Time) bool {
	effPath, ok := s.effectiveAssetPath(assetID)
	if !ok {
		return false
	}
	return s.scrub.requestFast(effPath, sourceTime, now)
}

func (s *PreviewState) requestTrackAudioScrubLocked(t time.Duration) {
	if s.track == nil {
		return
	}
	vol := s.effectiveVolumeLocked()
	if vol <= 0 {
		s.scrub.stopAudio()
		return
	}
	clamped := min(max(t, 0), s.track.TotalDuration())
	loc, ok := s.track.MapTimelineToClip(clamped)
	if !ok {
		s.scrub.stopAudio()
		return
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		s.scrub.stopAudio()
		return
	}
	s.scrub.requestAudio(effPath, loc.SourceTime, vol)
}

func (s *PreviewState) requestAssetAudioScrubLocked(t time.Duration) {
	vol := s.effectiveVolumeLocked()
	if vol <= 0 {
		s.scrub.stopAudio()
		return
	}
	effPath, ok := s.effectiveAssetPath(s.assetID)
	if !ok {
		s.scrub.stopAudio()
		return
	}
	s.scrub.requestAudio(effPath, t, vol)
}

func (s *PreviewState) onScrubFrameReady(frame media.ScrubFrame, gen uint64) {
	s.mu.Lock()
	if s.closed || (s.playing && !s.scrubbing && !s.assetScrubbing && !s.ff.active) || !s.scrub.matchesGeneration(gen) {
		s.mu.Unlock()
		s.scrub.recycleFrame(frame)
		return
	}
	s.ff.onFrameArrived()
	s.scrub.acceptFrame(frame)
	s.mu.Unlock()
	s.invalidate()
}

func (s *PreviewState) onScrubFrameError(path string, gen uint64, err error) {
	s.mu.Lock()
	if s.closed || !s.scrub.matchesGeneration(gen) {
		s.mu.Unlock()
		return
	}
	s.scrub.markFailed(path)
	wasFastForward := s.ff.onDecodeError()
	applog.Warn("fast scrub decoder fell back to media engine", "path", path, "err", err)
	if !s.playing || s.scrubbing || s.assetScrubbing || wasFastForward {
		switch {
		case s.trimPreviewActive && s.trimAssetID != "":
			s.syncTrimPreviewLocked(s.trimAssetID, s.trimSourceTime)
		case s.mode == PreviewModeAsset:
			s.syncAssetToTimeLocked(s.assetPos)
		case s.track != nil:
			s.syncTrackToTimeLocked(s.track.Playhead())
		}
		if s.playing && wasFastForward {
			s.deck.playIfReady()
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

func (s *PreviewState) consumeScrubBitmap() *mygoui.Bitmap {
	return s.scrub.consumeBitmap(&s.mu)
}

// ShowingScrubFrame reports whether the preview stage is currently presenting a fast-scrub YUV frame.
func (s *PreviewState) ShowingScrubFrame() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scrub.showingFrame
}

func (s *PreviewState) activeVideoSnapshot() (vp *mygoui.VideoPlayer, ready bool, playing bool, fastForward bool, playErr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	playing = s.playing
	fastForward = s.ff.active
	vp, ready, playErr = s.deck.activeVideoSnapshot()
	return vp, ready, playing, fastForward, playErr
}

func (s *PreviewState) invalidate() {
	if s.onInvalidate != nil {
		s.onInvalidate()
	}
}

func (s *PreviewState) playbackNotifyLocked() func() {
	if s.closed || s.suppressStateNotify {
		return nil
	}
	return s.onPlaybackStateChanged
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

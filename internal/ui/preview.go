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
	previewJumpBurstWindow          = 400 * time.Millisecond
	previewJumpBurstSettle          = 140 * time.Millisecond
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
	h := math.Round(normalizePlaybackRate(r) * 100)
	if int(h)%10 != 0 {
		return fmt.Sprintf("%.2fx", h/100)
	}
	return fmt.Sprintf("%.1fx", h/100)
}

func normalizePlaybackRate(r float64) float64 {
	if r <= 0 || math.IsNaN(r) || math.IsInf(r, 0) {
		return 1.0
	}
	return min(max(r, previewMinRate), previewMaxRate)
}

// PreviewMode selects whether the center preview targets the stitched timeline or a standalone asset.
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

type mfPreviewPlayer struct{ vp *mygoui.VideoPlayer }

// OpenMediaFoundationPlayer opens path using MyGo's Windows Media Foundation backend paused.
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
	VideoPath, SourcePath, Name string
	Timestamp, Duration         time.Duration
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

type throttleScrubState struct {
	active, deferred bool
	lastAt           time.Time
	target           time.Duration
	assetID          string
}

func (ts *throttleScrubState) flushDue(now time.Time, syncFn func()) (bool, time.Duration) {
	if !ts.active || !ts.deferred {
		return false, 0
	}
	if elapsed := now.Sub(ts.lastAt); elapsed < previewScrubThrottle {
		return true, previewScrubThrottle - elapsed
	}
	ts.deferred, ts.lastAt = false, now
	syncFn()
	return false, 0
}

func (ts *throttleScrubState) updateFallback(now time.Time, syncFn func()) {
	if ts.lastAt.IsZero() || now.Sub(ts.lastAt) >= previewScrubThrottle {
		ts.lastAt, ts.deferred = now, false
		syncFn()
		return
	}
	ts.deferred = true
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

	mu                                   sync.Mutex
	mode                                 PreviewMode
	assetID                              string
	assetPos                             time.Duration
	playing, muted, closed               bool
	pendingAutoPlay, suppressStateNotify bool
	volume, rate                         float64

	deck                                  playerDeck
	scrub                                 *scrubStage
	ff                                    fastForwardDriver
	trackScrub, assetScrub, trimScrub     throttleScrubState
	jumpCoalesceActive                    bool
	lastTickNow, jumpLastAt, jumpSettleAt time.Time
}

// NewPreviewState creates a PreviewState wired to cfg.Pool and cfg.Track.
func NewPreviewState(cfg PreviewConfig) *PreviewState {
	opener, scrubF, audioF := cfg.OpenVideo, cfg.NewScrubDecoder, cfg.NewAudioScrubber
	if opener == nil {
		opener = OpenMediaFoundationPlayer
		if scrubF == nil {
			scrubF = media.NewScrubDecoder
		}
		if audioF == nil {
			audioF = media.NewAudioScrubber
		}
	}
	s := &PreviewState{
		pool: cfg.Pool, track: cfg.Track, deck: playerDeck{opener: opener},
		onInvalidate: cfg.OnInvalidate, onTrackPlaybackTick: cfg.OnTrackPlaybackTick,
		onResumeAutoFollow: cfg.OnResumeAutoFollow, onPlayheadSettled: cfg.OnPlayheadSettled,
		onPlaybackStateChanged: cfg.OnPlaybackStateChanged, onRelocateAsset: cfg.OnRelocateAsset,
		onRemoveMissingClip: cfg.OnRemoveMissingClip, onRemoveMissingAsset: cfg.OnRemoveMissingAsset,
		onSnapshot: cfg.OnSnapshot, isSnapshotBusy: cfg.IsSnapshotBusy,
		mode: PreviewModeTrack, volume: 1.0, rate: 1.0,
	}
	s.scrub = newScrubStage(scrubF, audioF, s.onScrubFrameReady, s.onScrubFrameError)
	return s
}

func (s *PreviewState) Mode() PreviewMode { s.mu.Lock(); defer s.mu.Unlock(); return s.mode }
func (s *PreviewState) Playing() bool     { s.mu.Lock(); defer s.mu.Unlock(); return s.playing }
func (s *PreviewState) Volume() float64   { s.mu.Lock(); defer s.mu.Unlock(); return s.volume }
func (s *PreviewState) Muted() bool       { s.mu.Lock(); defer s.mu.Unlock(); return s.muted }
func (s *PreviewState) EffectiveVolume() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.effectiveVolumeLocked()
}
func (s *PreviewState) Rate() float64 { s.mu.Lock(); defer s.mu.Unlock(); return s.rate }
func (s *PreviewState) PlaybackError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deck.errorMessage()
}
func (s *PreviewState) TrimPreviewActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.trimScrub.active
}
func (s *PreviewState) ShowingScrubFrame() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scrub.showingFrame
}
func (s *PreviewState) ToggleMute() { s.SetMuted(!s.Muted()) }
func (s *PreviewState) TogglePlay() {
	if s.Playing() {
		s.Pause()
	} else {
		s.Play()
	}
}

func (s *PreviewState) ActiveAssetID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mode != PreviewModeAsset {
		return ""
	}
	return s.assetID
}

func (s *PreviewState) SnapshotBusy() bool {
	s.mu.Lock()
	fn := s.isSnapshotBusy
	s.mu.Unlock()
	return fn != nil && fn()
}

func (s *PreviewState) TriggerSnapshot() {
	s.mu.Lock()
	closed, fn := s.closed, s.onSnapshot
	s.mu.Unlock()
	if !closed && fn != nil {
		fn()
	}
}

func (s *PreviewState) SetRate(r float64) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.applyRateChangeLocked(normalizePlaybackRate(r))
	s.unlockNotifyInvalidate(s.playbackNotifyLocked())
}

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
	next := PlaybackRatePresets[len(PlaybackRatePresets)-1]
	if dir > 0 {
		for _, p := range PlaybackRatePresets {
			if p > s.rate+eps {
				next = p
				break
			}
		}
	} else {
		next = PlaybackRatePresets[0]
		for _, p := range slices.Backward(PlaybackRatePresets) {
			if p < s.rate-eps {
				next = p
				break
			}
		}
	}
	s.applyRateChangeLocked(next)
	s.unlockNotifyInvalidate(s.playbackNotifyLocked())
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
				pos := max(s.deck.active.player.Position(), 0)
				if dur := s.assetDurationLocked(s.assetID); dur > 0 {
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
		if eff, cid, st, ok := s.resolveCurrentTargetLocked(); ok && s.ff.shouldUse(s.rate, s.scrub.canUseVideo(eff)) {
			s.enterFastForwardLocked(eff, cid, st, time.Time{})
		}
		return
	}
	if next <= previewNativeMaxRate {
		s.ff.clear()
		s.scrub.cancelVideo()
		s.scrub.playerSyncDirty = false
		s.syncCurrentModeLocked()
		if s.deck.playIfReady() {
			s.scrub.showingFrame = false
		}
	}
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
		assetID, ts = s.assetID, s.assetPos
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
		assetID, ts = loc.Clip.AssetID, loc.SourceTime
	}
	a, ok := s.pool.AssetByID(assetID)
	if !ok || a.IsMissing() || !assetEligibleForTimeline(a) {
		return SnapshotSource{}, false
	}
	effPath := a.EffectivePath()
	if strings.TrimSpace(effPath) == "" {
		return SnapshotSource{}, false
	}
	ts = max(ts, 0)
	if a.Probe.Duration > 0 {
		ts = min(ts, a.Probe.Duration)
	}
	srcPath := a.Path
	if strings.TrimSpace(srcPath) == "" {
		srcPath = effPath
	}
	return SnapshotSource{VideoPath: effPath, SourcePath: srcPath, Name: a.Name, Timestamp: ts, Duration: a.Probe.Duration}, true
}

func (s *PreviewState) PlaybackSnapshot() (mode PreviewMode, assetID string, assetPos time.Duration, volume float64, muted bool, rate float64, playing bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pos := s.assetPos
	if s.mode == PreviewModeAsset && s.playing && !s.ff.active && s.deck.active != nil && s.deck.active.assetID == s.assetID && !s.deck.active.hasPendingSeek && s.deck.active.player.Ready() {
		pos = max(s.deck.active.player.Position(), 0)
	}
	return s.mode, s.assetID, pos, s.volume, s.muted, s.rate, s.playing || s.pendingAutoPlay
}

func (s *PreviewState) RestorePlaybackState(volume *float64, muted bool, rate float64, mode PreviewMode, activeAssetID string, assetPos time.Duration, playing bool) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.suppressStateNotify, s.muted = true, muted
	if volume != nil {
		s.volume = min(max(*volume, 0), 1)
	} else {
		s.volume = 1.0
	}
	if rate > 0 {
		s.rate = normalizePlaybackRate(rate)
	} else {
		s.rate = 1.0
	}
	s.deck.applyVolume(s.effectiveVolumeLocked())
	s.deck.applyRate(s.rate)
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
	s.mode, s.assetID = PreviewModeAsset, assetID
	s.deck.clearError()
	s.clearAllScrubsLocked()
	s.assetPos = s.resolveAssetInitialPosLocked(assetID)
	s.syncAssetToTimeLocked(s.assetPos)
	s.unlockNotifyInvalidate(s.playbackNotifyLocked())
}

func (s *PreviewState) resolveAssetInitialPosLocked(assetID string) time.Duration {
	if s.track == nil || s.track.ClipCount() == 0 {
		return 0
	}
	dur := s.assetDurationLocked(assetID)
	clamp := func(t time.Duration) time.Duration {
		t = max(t, 0)
		if dur > 0 {
			return min(t, dur)
		}
		return t
	}
	if loc, ok := s.track.MapTimelineToClip(s.track.Playhead()); ok && loc.Clip.AssetID == assetID {
		return clamp(loc.SourceTime)
	}
	if clip, ok := s.track.PreferredClipForAsset(assetID); ok {
		return clamp(clip.SourceIn)
	}
	return 0
}

func (s *PreviewState) EnterTrackMode() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.pendingAutoPlay = false
	if s.mode == PreviewModeAsset {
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
	s.assetScrub, s.trimScrub = throttleScrubState{}, throttleScrubState{}
	if s.track != nil {
		s.syncTrackToTimeLocked(s.track.Playhead())
	}
	s.unlockNotifyInvalidate(s.playbackNotifyLocked())
}

// startOrResumeCurrentLocked starts native or >3x fast-forward playback at current position.
func (s *PreviewState) startOrResumeCurrentLocked(forceSync bool) bool {
	if s.mode == PreviewModeAsset {
		eff, ok := s.effectiveAssetPath(s.assetID)
		if !ok {
			return false
		}
		if s.ff.shouldUse(s.rate, s.scrub.canUseVideo(eff)) {
			s.enterFastForwardLocked(eff, "", s.assetPos, time.Time{})
			return true
		}
		s.ff.clear()
		if forceSync || s.assetPos == 0 || s.deck.active == nil || s.deck.active.assetID != s.assetID || s.scrub.playerSyncDirty {
			s.scrub.playerSyncDirty = false
			s.syncAssetToTimeLocked(s.assetPos)
		}
		if s.deck.active == nil {
			s.scrub.showingFrame = false
			return false
		}
		if s.deck.playIfReady() {
			s.scrub.showingFrame = false
		}
		return true
	}
	if s.track == nil {
		return false
	}
	playhead := s.track.Playhead()
	loc, ok := s.track.MapTimelineToClip(playhead)
	if !ok {
		return false
	}
	eff, ok := s.effectiveAssetPath(loc.Clip.AssetID)
	if !ok {
		return false
	}
	if s.ff.shouldUse(s.rate, s.scrub.canUseVideo(eff)) {
		s.enterFastForwardLocked(eff, loc.Clip.ID, loc.SourceTime, time.Time{})
		return true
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
	if forceSync || playhead == 0 || s.deck.active == nil || s.deck.active.clipID != loc.Clip.ID || s.deck.active.path != eff || s.scrub.playerSyncDirty || absDuration(slotPos-loc.SourceTime) > previewSameFileContiguousEps {
		s.scrub.playerSyncDirty = false
		s.syncTrackToLocationLocked(loc, eff)
	}
	if s.deck.active == nil {
		s.scrub.showingFrame = false
		return false
	}
	if s.deck.playIfReady() {
		s.scrub.showingFrame = false
	}
	return true
}

func (s *PreviewState) Play() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.jumpCoalesceActive = false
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
		if !s.startOrResumeCurrentLocked(false) {
			s.mu.Unlock()
			s.invalidate()
			return
		}
		s.playing, s.pendingAutoPlay = true, false
		s.unlockNotifyInvalidate(s.playbackNotifyLocked())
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
	if s.track.Playhead() >= total {
		s.track.SetPlayhead(0)
	}
	if !s.startOrResumeCurrentLocked(false) {
		s.mu.Unlock()
		s.invalidate()
		return
	}
	s.playing, s.pendingAutoPlay = true, false
	onResume, notify := s.onResumeAutoFollow, s.playbackNotifyLocked()
	s.mu.Unlock()
	if onResume != nil {
		onResume()
	}
	if notify != nil {
		notify()
	}
	s.invalidate()
}

func (s *PreviewState) Pause() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	wasTrack, wasPlaying, wasFF := s.mode == PreviewModeTrack, s.playing, s.ff.active
	s.pendingAutoPlay = false
	s.pauseLocked()
	s.ff.clear()
	if wasFF {
		s.requestCurrentExactScrubLocked()
	}
	s.scrub.stopAudio()
	onSettled, notify := s.onPlayheadSettled, s.playbackNotifyLocked()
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
	s.mode, s.assetID, s.assetPos = PreviewModeTrack, "", 0
	s.deck.clearError()
	s.clearAllScrubsLocked()
	s.mu.Unlock()
	s.invalidate()
}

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
		next := min(max(s.assetPos+sign*timeline.FrameDuration(s.assetFPSLocked(s.assetID)), 0), dur)
		s.assetPos = next
		s.seekPausedAssetLocked(next, true)
		s.unlockNotifyInvalidate(s.playbackNotifyLocked())
		return
	}
	if s.track == nil || s.track.ClipCount() == 0 {
		s.mu.Unlock()
		return
	}
	var fps float64
	if loc, ok := s.track.MapTimelineToClip(s.track.Playhead()); ok {
		fps = s.assetFPSLocked(loc.Clip.AssetID)
	}
	next := s.track.StepPlayhead(sign * timeline.FrameDuration(fps))
	s.seekPausedTrackLocked(next, true)
	s.unlockNotifyTrackNav(next)
}

func (s *PreviewState) Jump(delta time.Duration) {
	s.jumpWithMeta(delta, false, time.Time{})
}

func (s *PreviewState) jumpWithMeta(delta time.Duration, repeated bool, now time.Time) {
	if delta == 0 {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if now.IsZero() {
		if !s.lastTickNow.IsZero() {
			now = s.lastTickNow
		} else {
			now = time.Now()
		}
	}
	wasPlaying := s.playing
	inBurst := s.jumpCoalesceActive || repeated || (!s.jumpLastAt.IsZero() && now.Sub(s.jumpLastAt) <= previewJumpBurstWindow)
	s.jumpLastAt = now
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
			s.jumpCoalesceActive = false
			s.pauseLocked()
			s.ff.clear()
			wasPlaying = false
		}
		if wasPlaying {
			if inBurst && !s.ff.active && s.enterJumpBurstAssetLocked(next, now) {
				s.requestAssetAudioScrubLocked(next)
				s.unlockNotifyInvalidate(s.playbackNotifyLocked())
				return
			}
			s.jumpCoalesceActive = false
			if !s.startOrResumeCurrentLocked(true) {
				s.ff.clear()
			}
			s.requestAssetAudioScrubLocked(next)
		} else {
			s.jumpCoalesceActive = false
			if inBurst && s.requestAssetScrubFastLocked(next, now) {
				s.requestAssetAudioScrubLocked(next)
			} else {
				s.seekPausedAssetLocked(next, true)
			}
		}
		s.unlockNotifyInvalidate(s.playbackNotifyLocked())
		return
	}

	if s.track == nil || s.track.ClipCount() == 0 {
		s.mu.Unlock()
		return
	}
	total := s.track.TotalDuration()
	next := s.track.StepPlayhead(delta)
	if next >= total && wasPlaying {
		s.jumpCoalesceActive = false
		s.pauseLocked()
		s.ff.clear()
		wasPlaying = false
	}
	if wasPlaying {
		if inBurst && !s.ff.active && s.enterJumpBurstTrackLocked(next, now) {
			s.requestTrackAudioScrubLocked(next)
			s.unlockNotifyTrackNav(next)
			return
		}
		s.jumpCoalesceActive = false
		if !s.startOrResumeCurrentLocked(true) {
			s.ff.clear()
		}
		s.requestTrackAudioScrubLocked(next)
	} else {
		s.jumpCoalesceActive = false
		if inBurst && s.requestTrackScrubFastLocked(next, now) {
			s.requestTrackAudioScrubLocked(next)
		} else {
			s.seekPausedTrackLocked(next, true)
		}
	}
	s.unlockNotifyTrackNav(next)
}

func (s *PreviewState) armJumpBurstLocked(eff string, srcTime time.Duration, now time.Time) bool {
	if !s.scrub.canUseVideo(eff) {
		return false
	}
	s.deck.pauseActive()
	s.jumpCoalesceActive = true
	s.jumpSettleAt = now.Add(previewJumpBurstSettle)
	s.scrub.settlePending = false
	s.scrub.playerSyncDirty = true
	s.scrub.requestDirect(eff, srcTime, media.ScrubFast)
	return true
}

func (s *PreviewState) enterJumpBurstAssetLocked(target time.Duration, now time.Time) bool {
	eff, ok := s.effectiveAssetPath(s.assetID)
	return ok && s.armJumpBurstLocked(eff, target, now)
}

func (s *PreviewState) enterJumpBurstTrackLocked(target time.Duration, now time.Time) bool {
	eff, loc, ok := s.resolveTrackAtLocked(target, false)
	return ok && s.armJumpBurstLocked(eff, loc.SourceTime, now)
}

func (s *PreviewState) seekPausedAssetLocked(t time.Duration, audio bool) {
	if audio {
		s.requestAssetAudioScrubLocked(t)
	}
	if !s.requestAssetScrubExactLocked(t) {
		s.scrub.prepareEngineFallback()
		s.syncAssetToTimeLocked(t)
	}
}

func (s *PreviewState) seekPausedTrackLocked(t time.Duration, audio bool) {
	if audio {
		s.requestTrackAudioScrubLocked(t)
	}
	if !s.requestTrackScrubExactLocked(t) {
		s.scrub.prepareEngineFallback()
		s.syncTrackToTimeLocked(t)
	}
}

func (s *PreviewState) applyAudioLevelLocked() {
	eff := s.effectiveVolumeLocked()
	s.deck.applyVolume(eff)
	if eff <= 0 {
		s.scrub.stopAudio()
	}
}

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
	s.applyAudioLevelLocked()
	s.unlockNotifyInvalidate(s.playbackNotifyLocked())
}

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
		s.muted, s.volume = false, next
	} else if !s.muted {
		s.volume = 0
	}
	s.applyAudioLevelLocked()
	s.unlockNotifyInvalidate(s.playbackNotifyLocked())
	return next
}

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
	s.applyAudioLevelLocked()
	s.unlockNotifyInvalidate(s.playbackNotifyLocked())
}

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
	s.jumpCoalesceActive = false
	s.deck.clearError()
	s.trimScrub = throttleScrubState{}
	s.trackScrub = throttleScrubState{active: true, lastAt: now, target: t}
	if !s.requestTrackScrubFastLocked(t, now) {
		s.scrub.prepareEngineFallback()
		s.syncTrackToTimeLocked(t)
	}
	s.requestTrackAudioScrubLocked(t)
	s.mu.Unlock()
	s.invalidate()
}

func (s *PreviewState) UpdateTrackScrub(t time.Duration, now time.Time) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if !s.trackScrub.active {
		s.mu.Unlock()
		s.BeginTrackScrub(t, now)
		return
	}
	s.mode, s.trackScrub.target = PreviewModeTrack, t
	if effPath, loc, ok := s.resolveTrackAtLocked(t, true); ok {
		s.requestAudioIfAudibleLocked(effPath, loc.SourceTime)
		if s.scrub.requestFast(effPath, loc.SourceTime, now) {
			s.trackScrub.deferred, s.trackScrub.lastAt = false, now
			s.mu.Unlock()
			s.invalidate()
			return
		}
		s.scrub.prepareEngineFallback()
		s.trackScrub.updateFallback(now, func() { s.syncTrackToLocationLocked(loc, effPath) })
		s.mu.Unlock()
		s.invalidate()
		return
	}
	s.scrub.stopAudio()
	s.scrub.prepareEngineFallback()
	s.trackScrub.updateFallback(now, func() { s.syncTrackToTimeLocked(t) })
	s.mu.Unlock()
	s.invalidate()
}

func (s *PreviewState) EndTrackScrub(t time.Duration, now time.Time) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	wasPlaying := s.playing
	s.mode = PreviewModeTrack
	s.jumpCoalesceActive = false
	s.trackScrub = throttleScrubState{lastAt: now, target: t}
	s.scrub.settlePending = false
	if wasPlaying {
		s.scrub.stopAudio()
		if s.track == nil || s.track.ClipCount() == 0 {
			s.pauseLocked()
		} else {
			total := s.track.TotalDuration()
			clamped, loc, ok := s.track.SetPlayheadAndLocate(t)
			switch {
			case total <= 0 || clamped >= total:
				s.ff.clear()
				s.pauseLocked()
				s.syncTrackToTimeLocked(total)
			case ok:
				if effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID); pathOK && s.ff.shouldUse(s.rate, s.scrub.canUseVideo(effPath)) {
					s.enterFastForwardLocked(effPath, loc.Clip.ID, loc.SourceTime, now)
				} else {
					s.ff.clear()
					s.scrub.prepareEngineFallback()
					s.syncTrackToLocationLocked(loc, effPath)
					s.deck.playIfReady()
				}
			default:
				s.ff.clear()
				s.scrub.prepareEngineFallback()
				s.syncTrackToTimeLocked(clamped)
				s.deck.playIfReady()
			}
		}
		s.unlockNotifyInvalidate(s.playbackNotifyLocked())
		return
	}
	s.seekPausedTrackLocked(t, true)
	s.mu.Unlock()
	s.invalidate()
}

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
	s.trackScrub = throttleScrubState{}
	src := max(sourceTime, 0)
	s.trimScrub = throttleScrubState{active: true, assetID: assetID, target: src, lastAt: now}
	if !s.requestTrimScrubFastLocked(assetID, src, now) {
		s.scrub.prepareEngineFallback()
		s.syncTrimPreviewLocked(assetID, src)
	}
	s.mu.Unlock()
	s.invalidate()
}

func (s *PreviewState) UpdateTrimPreview(assetID string, sourceTime time.Duration, now time.Time) {
	if assetID == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if !s.trimScrub.active {
		s.mu.Unlock()
		s.BeginTrimPreview(assetID, sourceTime, now)
		return
	}
	src := max(sourceTime, 0)
	s.trimScrub.assetID, s.trimScrub.target = assetID, src
	if s.requestTrimScrubFastLocked(assetID, src, now) {
		s.trimScrub.deferred, s.trimScrub.lastAt = false, now
		s.mu.Unlock()
		s.invalidate()
		return
	}
	s.scrub.prepareEngineFallback()
	s.trimScrub.updateFallback(now, func() { s.syncTrimPreviewLocked(assetID, src) })
	s.mu.Unlock()
	s.invalidate()
}

func (s *PreviewState) EndTrimPreview(now time.Time) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.trimScrub = throttleScrubState{lastAt: now}
	s.scrub.settlePending = false
	if s.mode == PreviewModeTrack && s.track != nil {
		s.seekPausedTrackLocked(s.track.Playhead(), false)
	}
	s.mu.Unlock()
	s.invalidate()
}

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
	s.assetPos, s.assetScrub.target = t, t

	if final {
		wasPlaying := s.playing
		s.assetScrub = throttleScrubState{lastAt: now, target: t}
		s.scrub.settlePending = false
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
			s.unlockNotifyInvalidate(s.playbackNotifyLocked())
			return
		}
		s.seekPausedAssetLocked(t, true)
		s.unlockNotifyInvalidate(s.playbackNotifyLocked())
		return
	}

	s.assetScrub.active = true
	s.ff.clear()
	s.requestAssetAudioScrubLocked(t)
	if s.requestAssetScrubFastLocked(t, now) {
		s.assetScrub.lastAt = now
		s.mu.Unlock()
		s.invalidate()
		return
	}
	s.scrub.prepareEngineFallback()
	s.assetScrub.updateFallback(now, func() { s.syncAssetToTimeLocked(t) })
	s.mu.Unlock()
	s.invalidate()
}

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
	if s.mode != PreviewModeTrack || s.trimScrub.active {
		if s.trimScrub.active {
			s.deck.closeStandby()
		}
		s.mu.Unlock()
		return
	}
	s.jumpCoalesceActive = false
	s.deck.closeStandby()
	stop := func(clearErr bool) {
		s.ff.clear()
		s.pauseLocked()
		s.deck.closeActive()
		s.scrub.prepareEngineFallback()
		if clearErr {
			s.deck.clearError()
		}
		s.mu.Unlock()
		s.invalidate()
	}
	if s.track == nil || s.track.ClipCount() == 0 {
		stop(true)
		return
	}
	wasPlaying := s.playing
	playhead := s.track.Playhead()
	loc, ok := s.track.MapTimelineToClip(playhead)
	if !ok {
		stop(false)
		return
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		stop(false)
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
		s.deck.active.clipID, s.deck.active.assetID = loc.Clip.ID, loc.Clip.AssetID
	} else {
		s.scrub.prepareEngineFallback()
		s.syncTrackToLocationLocked(loc, effPath)
		if wasPlaying {
			s.deck.playIfReady()
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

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
			s.assetID, s.assetPos = "", 0
			if s.track != nil && s.track.ClipCount() > 0 {
				s.mode = PreviewModeTrack
				s.syncTrackToTimeLocked(s.track.Playhead())
			}
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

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
	s.jumpCoalesceActive = false
	s.deck.evictStandbyForAsset(assetID)

	handledFF := false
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
			handledFF = true
		} else if s.mode != PreviewModeAsset && s.track != nil {
			if loc, ok := s.track.MapTimelineToClip(s.track.Playhead()); ok && loc.Clip.AssetID == assetID {
				s.scrub.prepareEngineFallback()
				s.deck.closeActive()
				if s.ff.shouldUse(s.rate, s.scrub.canUseVideo(effectivePath)) {
					s.enterFastForwardLocked(effectivePath, loc.Clip.ID, loc.SourceTime, time.Time{})
				} else {
					s.ff.clear()
					s.syncTrackToLocationLocked(loc, effectivePath)
					s.deck.playIfReady()
				}
				handledFF = true
			}
		}
	}
	if !handledFF && s.deck.active != nil && s.deck.active.assetID == assetID && s.deck.active.path != effectivePath {
		wasPlaying := s.playing
		s.scrub.prepareEngineFallback()
		s.deck.closeActive()
		s.syncCurrentModeLocked()
		if wasPlaying {
			s.deck.playIfReady()
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

// Tick advances continuous playback, flushes deferred scrub/pending seeks, pre-warms
// upcoming clips, and performs seamless cross-clip boundary transitions with zero allocations.
func (s *PreviewState) Tick(now time.Time) (bool, time.Duration) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false, 0
	}
	if !now.IsZero() {
		s.lastTickNow = now
	}
	if s.jumpCoalesceActive {
		switch {
		case !s.playing:
			s.jumpCoalesceActive = false
		case now.Before(s.jumpSettleAt):
			wait := min(s.jumpSettleAt.Sub(now), previewTickInterval)
			s.mu.Unlock()
			return true, max(wait, time.Millisecond)
		default:
			s.jumpCoalesceActive = false
			s.scrub.stopAudio()
			if !s.startOrResumeCurrentLocked(true) {
				s.ff.clear()
			}
			s.mu.Unlock()
			return true, previewTickInterval
		}
	}
	allowSettle := !s.playing || s.trackScrub.active || s.assetScrub.active
	if needWait, wait := s.scrub.tickSettle(now, allowSettle); needWait {
		s.mu.Unlock()
		return true, wait
	}
	if wait, rem := s.trackScrub.flushDue(now, func() { s.syncTrackToTimeLocked(s.trackScrub.target) }); wait {
		s.mu.Unlock()
		return true, rem
	}
	if wait, rem := s.trimScrub.flushDue(now, func() { s.syncTrimPreviewLocked(s.trimScrub.assetID, s.trimScrub.target) }); wait {
		s.mu.Unlock()
		return true, rem
	}
	if wait, rem := s.assetScrub.flushDue(now, func() { s.syncAssetToTimeLocked(s.assetScrub.target) }); wait {
		s.mu.Unlock()
		return true, rem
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
	wasPlaying := s.playing
	var needNext bool
	var nextIn, prevPH, newPH time.Duration
	if s.ff.active {
		needNext, nextIn, prevPH, newPH = s.tickFastForwardTrackLocked(now)
	} else {
		needNext, nextIn, prevPH, newPH = s.tickTrackLocked()
	}
	var onTick func(time.Duration, time.Time)
	var onSettled func(time.Duration)
	if s.track != nil {
		if needNext || newPH != prevPH {
			onTick = s.onTrackPlaybackTick
		}
		if wasPlaying && !s.playing {
			onSettled = s.onPlayheadSettled
		}
	}
	s.mu.Unlock()
	if onTick != nil {
		onTick(newPH, now)
	}
	if onSettled != nil {
		onSettled(newPH)
	}
	return needNext, nextIn
}

func (s *PreviewState) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed, s.playing = true, false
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

func (s *PreviewState) resolveCurrentTargetLocked() (effPath, clipID string, srcTime time.Duration, ok bool) {
	if s.mode == PreviewModeAsset {
		p, pathOK := s.effectiveAssetPath(s.assetID)
		return p, "", s.assetPos, pathOK
	}
	if s.track == nil {
		return "", "", 0, false
	}
	loc, locOK := s.track.MapTimelineToClip(s.track.Playhead())
	if !locOK {
		return "", "", 0, false
	}
	p, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	return p, loc.Clip.ID, loc.SourceTime, pathOK
}

func (s *PreviewState) tickFastForwardAssetLocked(now time.Time) (bool, time.Duration) {
	dur := s.assetDurationLocked(s.assetID)
	if s.assetScrub.active {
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
	if adv := s.ff.stepDelta(now, s.rate); adv > 0 {
		s.assetPos = min(s.assetPos+adv, dur)
	}
	if s.assetPos >= dur {
		s.ff.clear()
		s.playing, s.assetPos = false, dur
		s.requestAssetScrubExactLocked(dur)
		return false, 0
	}
	s.ff.dispatch(effPath, "", s.assetPos, now, s.scrub)
	return true, previewFastForwardFrameInterval
}

func (s *PreviewState) tickFastForwardTrackLocked(now time.Time) (bool, time.Duration, time.Duration, time.Duration) {
	if s.trackScrub.active {
		var ph time.Duration
		if s.track != nil {
			ph = s.track.Playhead()
		}
		return true, previewFastForwardFrameInterval, ph, ph
	}
	if s.track == nil {
		s.ff.clear()
		s.pauseLocked()
		return false, 0, 0, 0
	}
	adv := s.ff.stepDelta(now, s.rate)
	playhead, total, loc, hasClips, ok := s.track.AdvanceAndLocate(adv)
	prevPH := max(playhead-adv, 0)
	if !hasClips {
		s.ff.clear()
		s.pauseLocked()
		s.deck.closeAll()
		return false, 0, prevPH, playhead
	}
	if playhead >= total {
		s.ff.clear()
		s.playing = false
		s.requestTrackScrubExactLocked(total)
		return false, 0, prevPH, total
	}
	effPath, pathOK := "", false
	if ok {
		effPath, pathOK = s.effectiveAssetPath(loc.Clip.AssetID)
	}
	if !pathOK {
		s.ff.clear()
		s.pauseLocked()
		return false, 0, prevPH, playhead
	}
	if !s.ff.shouldUse(s.rate, s.scrub.canUseVideo(effPath)) {
		s.ff.clear()
		s.scrub.playerSyncDirty = false
		s.syncTrackToLocationLocked(loc, effPath)
		s.deck.playIfReady()
		return s.tickTrackLocked()
	}
	s.ff.dispatch(effPath, loc.Clip.ID, loc.SourceTime, now, s.scrub)
	return true, previewFastForwardFrameInterval, prevPH, playhead
}

func (s *PreviewState) tickAssetLocked() (bool, time.Duration) {
	dur := s.assetDurationLocked(s.assetID)
	if s.assetScrub.active {
		return true, previewTickInterval
	}
	if dur <= 0 {
		s.pauseLocked()
		return false, 0
	}
	if s.deck.active == nil || s.deck.active.assetID != s.assetID {
		s.syncAssetToTimeLocked(s.assetPos)
	}
	if !s.prepareActivePlayerForTickLocked() {
		return s.playing, previewTickInterval
	}
	pos := s.deck.active.player.Position()
	if s.deck.active.player.Ended() || pos >= dur {
		s.playing, s.assetPos = false, dur
		s.deck.pauseActive()
		return false, 0
	}
	if pos >= s.assetPos || s.assetPos-pos >= previewMonotonicJitterGuard {
		s.assetPos = min(max(pos, 0), dur)
	}
	return true, previewTickInterval
}

func (s *PreviewState) tickTrackLocked() (bool, time.Duration, time.Duration, time.Duration) {
	if s.trackScrub.active {
		var ph time.Duration
		if s.track != nil {
			ph = s.track.Playhead()
		}
		return true, previewTickInterval, ph, ph
	}
	if s.track == nil {
		s.pauseLocked()
		return false, 0, 0, 0
	}
	playhead, total, loc, nextClip, hasNext, ok := s.track.TrackTickState()
	if !ok {
		s.pauseLocked()
		s.deck.closeAll()
		return false, 0, playhead, playhead
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	if !pathOK {
		s.pauseLocked()
		return false, 0, playhead, playhead
	}
	if s.deck.active == nil || s.deck.active.clipID != loc.Clip.ID || s.deck.active.path != effPath {
		s.syncTrackToLocationLocked(loc, effPath)
	}
	if !s.prepareActivePlayerForTickLocked() {
		if !s.playing {
			return false, 0, playhead, playhead
		}
		return true, previewTickInterval, playhead, playhead
	}
	srcPos, ended := s.deck.active.player.Position(), s.deck.active.player.Ended()
	if hasNext {
		rem := loc.Clip.SourceOut - srcPos
		if rem <= time.Duration(float64(previewPrewarmLead)*max(s.rate, 1.0)) {
			nextPath, _ := s.effectiveAssetPath(nextClip.AssetID)
			s.deck.prewarmStandby(nextClip, nextPath, s.deck.active.path, rem, s.effectiveVolumeLocked(), s.rate)
		}
	} else {
		s.deck.closeStandby()
	}
	if ended || srcPos >= loc.Clip.SourceOut {
		if hasNext {
			return true, previewTickInterval, playhead, s.transitionToNextClipLocked(loc.Clip, nextClip, srcPos, ended)
		}
		s.playing = false
		s.deck.pauseActive()
		s.deck.closeStandby()
		s.track.SetPlayhead(total)
		if !ended && srcPos > loc.Clip.SourceOut {
			s.deck.seekSlot(s.deck.active, loc.Clip.SourceOut)
		}
		return false, 0, playhead, total
	}
	newPH := loc.Clip.TimelineStart + (min(max(srcPos, loc.Clip.SourceIn), loc.Clip.SourceOut) - loc.Clip.SourceIn)
	if newPH >= playhead || playhead-newPH >= previewMonotonicJitterGuard {
		s.track.SetPlayhead(newPH)
		return true, previewTickInterval, playhead, newPH
	}
	return true, previewTickInterval, playhead, playhead
}

// prepareActivePlayerForTickLocked handles pending seek flush, scrub handoff, error check, and Play resume.
// Returns true when active player is ready to sample Position().
func (s *PreviewState) prepareActivePlayerForTickLocked() bool {
	if s.deck.active == nil {
		s.playing = false
		return false
	}
	if s.deck.active.hasPendingSeek {
		if s.deck.flushPendingSeek(s.deck.active, s.rate) && s.deck.playIfReady() {
			s.scrub.showingFrame = false
		}
		return false
	}
	if s.scrub.showingFrame && s.deck.active.player.Ready() {
		s.scrub.showingFrame = false
	}
	if err := s.deck.active.player.Err(); err != nil {
		s.deck.recordError(s.deck.active.path, err)
		s.pauseLocked()
		return false
	}
	if !s.deck.active.player.Playing() && !s.deck.active.player.Ended() {
		s.deck.active.player.Play()
	}
	return true
}

func (s *PreviewState) transitionToNextClipLocked(prevClip, nextClip timeline.Clip, prevSrcPos time.Duration, prevEnded bool) time.Duration {
	var overshoot time.Duration
	if !prevEnded && prevSrcPos > prevClip.SourceOut {
		maxOver := time.Duration(float64(previewMaxBoundaryOvershoot) * max(s.rate, 1.0))
		overshoot = min(prevSrcPos-prevClip.SourceOut, min(maxOver, nextClip.Duration()))
	}
	nextTL := nextClip.TimelineStart + overshoot
	s.track.SetPlayhead(nextTL)
	nextPath, _ := s.effectiveAssetPath(nextClip.AssetID)
	if !s.deck.transitionToNextClip(nextClip, nextPath, prevSrcPos, nextClip.SourceIn+overshoot, prevEnded, s.effectiveVolumeLocked(), s.rate) {
		s.playing = false
	}
	return nextTL
}

func (s *PreviewState) resolveTrackAtLocked(t time.Duration, setPlayhead bool) (string, timeline.ClipLocation, bool) {
	if s.track == nil {
		return "", timeline.ClipLocation{}, false
	}
	var loc timeline.ClipLocation
	var ok bool
	if setPlayhead {
		_, loc, ok = s.track.SetPlayheadAndLocate(t)
	} else {
		loc, ok = s.track.MapTimelineToClip(t)
	}
	if !ok {
		return "", timeline.ClipLocation{}, false
	}
	effPath, pathOK := s.effectiveAssetPath(loc.Clip.AssetID)
	return effPath, loc, pathOK
}

func (s *PreviewState) syncCurrentModeLocked() {
	if s.mode == PreviewModeAsset {
		s.syncAssetToTimeLocked(s.assetPos)
	} else if s.track != nil {
		s.syncTrackToTimeLocked(s.track.Playhead())
	}
}

func (s *PreviewState) requestCurrentExactScrubLocked() {
	if s.mode == PreviewModeAsset {
		s.requestAssetScrubExactLocked(s.assetPos)
	} else if s.track != nil {
		s.requestTrackScrubExactLocked(s.track.Playhead())
	}
}

func (s *PreviewState) syncTrackToTimeLocked(t time.Duration) {
	if effPath, loc, ok := s.resolveTrackAtLocked(t, true); ok {
		s.syncTrackToLocationLocked(loc, effPath)
	} else {
		s.deck.closeAll()
	}
}

func (s *PreviewState) syncTrackToLocationLocked(loc timeline.ClipLocation, effPath string) {
	s.deck.syncFile(effPath, loc.Clip.ID, loc.Clip.AssetID, loc.SourceTime, s.effectiveVolumeLocked(), s.rate, true)
}

func (s *PreviewState) syncAssetToTimeLocked(t time.Duration) {
	if effPath, ok := s.effectiveAssetPath(s.assetID); ok {
		s.deck.syncFile(effPath, "", s.assetID, t, s.effectiveVolumeLocked(), s.rate, false)
	} else {
		s.deck.closeActive()
	}
}

func (s *PreviewState) syncTrimPreviewLocked(assetID string, sourceTime time.Duration) {
	if effPath, ok := s.effectiveAssetPath(assetID); ok {
		s.deck.syncFile(effPath, "", assetID, sourceTime, s.effectiveVolumeLocked(), s.rate, false)
	} else {
		s.deck.closeActive()
	}
}

func (s *PreviewState) clearAllScrubsLocked() {
	s.trackScrub, s.assetScrub, s.trimScrub = throttleScrubState{}, throttleScrubState{}, throttleScrubState{}
	s.jumpCoalesceActive = false
}

func (s *PreviewState) pauseLocked() {
	s.playing = false
	s.jumpCoalesceActive = false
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
	eff, _, _, _, _, eligible := s.pool.AssetPreviewInfo(assetID)
	return eff, eligible && eff != ""
}

func (s *PreviewState) assetDurationLocked(assetID string) time.Duration {
	if s.pool == nil || assetID == "" {
		return 0
	}
	_, dur, _, _, _, eligible := s.pool.AssetPreviewInfo(assetID)
	if !eligible {
		return 0
	}
	return dur
}

func (s *PreviewState) assetFPSLocked(assetID string) float64 {
	if s.pool == nil || assetID == "" {
		return 0
	}
	_, _, fps, _, _, _ := s.pool.AssetPreviewInfo(assetID)
	return fps
}

func (s *PreviewState) requestTrackScrubFastLocked(t time.Duration, now time.Time) bool {
	eff, loc, ok := s.resolveTrackAtLocked(t, true)
	return ok && s.scrub.requestFast(eff, loc.SourceTime, now)
}

func (s *PreviewState) requestTrackScrubExactLocked(t time.Duration) bool {
	eff, loc, ok := s.resolveTrackAtLocked(t, true)
	return ok && s.scrub.requestExact(eff, loc.SourceTime)
}

func (s *PreviewState) requestAssetScrubFastLocked(t time.Duration, now time.Time) bool {
	eff, ok := s.effectiveAssetPath(s.assetID)
	return ok && s.scrub.requestFast(eff, t, now)
}

func (s *PreviewState) requestAssetScrubExactLocked(t time.Duration) bool {
	eff, ok := s.effectiveAssetPath(s.assetID)
	return ok && s.scrub.requestExact(eff, t)
}

func (s *PreviewState) requestTrimScrubFastLocked(assetID string, sourceTime time.Duration, now time.Time) bool {
	eff, ok := s.effectiveAssetPath(assetID)
	return ok && s.scrub.requestFast(eff, sourceTime, now)
}

func (s *PreviewState) requestAudioIfAudibleLocked(effPath string, srcTime time.Duration) {
	if vol := s.effectiveVolumeLocked(); vol > 0 && effPath != "" {
		s.scrub.requestAudio(effPath, srcTime, vol)
	} else {
		s.scrub.stopAudio()
	}
}

func (s *PreviewState) requestTrackAudioScrubLocked(t time.Duration) {
	if s.track == nil || s.effectiveVolumeLocked() <= 0 {
		s.scrub.stopAudio()
		return
	}
	if eff, loc, ok := s.resolveTrackAtLocked(t, false); ok {
		s.scrub.requestAudio(eff, loc.SourceTime, s.effectiveVolumeLocked())
	} else {
		s.scrub.stopAudio()
	}
}

func (s *PreviewState) requestAssetAudioScrubLocked(t time.Duration) {
	if s.effectiveVolumeLocked() <= 0 {
		s.scrub.stopAudio()
		return
	}
	if eff, ok := s.effectiveAssetPath(s.assetID); ok {
		s.scrub.requestAudio(eff, t, s.effectiveVolumeLocked())
	} else {
		s.scrub.stopAudio()
	}
}

func (s *PreviewState) onScrubFrameReady(frame media.ScrubFrame, gen uint64) {
	s.mu.Lock()
	if s.closed || (s.playing && !s.trackScrub.active && !s.assetScrub.active && !s.ff.active && !s.jumpCoalesceActive) || !s.scrub.matchesGeneration(gen) {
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
	wasFF := s.ff.onDecodeError()
	wasJumpBurst := s.jumpCoalesceActive
	s.jumpCoalesceActive = false
	applog.Warn("fast scrub decoder fell back to media engine", "path", path, "err", err)
	if !s.playing || s.trackScrub.active || s.assetScrub.active || wasFF || wasJumpBurst {
		if s.trimScrub.active && s.trimScrub.assetID != "" {
			s.syncTrimPreviewLocked(s.trimScrub.assetID, s.trimScrub.target)
		} else {
			s.syncCurrentModeLocked()
		}
		if s.playing && (wasFF || wasJumpBurst) {
			s.deck.playIfReady()
		}
	}
	s.mu.Unlock()
	s.invalidate()
}

func (s *PreviewState) consumeScrubBitmap() *mygoui.Bitmap { return s.scrub.consumeBitmap(&s.mu) }

func (s *PreviewState) activeVideoSnapshot() (vp *mygoui.VideoPlayer, ready, playing, fastForward bool, playErr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vp, ready, playErr = s.deck.activeVideoSnapshot()
	return vp, ready, s.playing, s.ff.active, playErr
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

func (s *PreviewState) unlockNotifyInvalidate(notify func()) {
	s.mu.Unlock()
	if notify != nil {
		notify()
	}
	s.invalidate()
}

func (s *PreviewState) unlockNotifyTrackNav(next time.Duration) {
	onResume, onTick, onSettled, notify := s.onResumeAutoFollow, s.onTrackPlaybackTick, s.onPlayheadSettled, s.playbackNotifyLocked()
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

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

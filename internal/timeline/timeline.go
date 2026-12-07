package timeline

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MinClipDuration is the minimum allowed duration of a timeline clip when trimming or splitting.
const MinClipDuration = 100 * time.Millisecond

// Snapshot captures a point-in-time copy of timeline clips, selection, and playhead.
type Snapshot struct {
	Clips    []Clip
	Selected []string
	Playhead time.Duration
}

// ClipInput describes a source asset slice to append or insert into the magnetic timeline.
type ClipInput struct {
	AssetID        string
	Name           string
	SourceDuration time.Duration
	SourceIn       time.Duration
	SourceOut      time.Duration
}

// Clip represents a single contiguous clip segment placed on the magnetic timeline.
type Clip struct {
	ID             string
	AssetID        string
	Name           string
	SourceDuration time.Duration
	SourceIn       time.Duration
	SourceOut      time.Duration
	TimelineStart  time.Duration
	TimelineEnd    time.Duration
}

// Duration returns the active trimmed duration of the clip on the timeline.
func (c Clip) Duration() time.Duration {
	if c.TimelineEnd > c.TimelineStart {
		return c.TimelineEnd - c.TimelineStart
	}
	if c.SourceOut > c.SourceIn {
		return c.SourceOut - c.SourceIn
	}
	return 0
}

// ClipLocation maps a global timeline timestamp onto a concrete clip and its source offset.
type ClipLocation struct {
	ClipIndex   int
	Clip        Clip
	LocalOffset time.Duration
	SourceTime  time.Duration
}

// Timeline manages a gapless, single-track magnetic sequence of clips, selection, and playhead.
type Timeline struct {
	mu       sync.Mutex
	clips    []Clip
	selected map[string]bool
	playhead time.Duration
	total    time.Duration
	nextSeq  uint64
}

// New creates an empty single magnetic Timeline.
func New() *Timeline {
	return &Timeline{
		selected: make(map[string]bool),
	}
}

// Append adds one or more valid clips to the end of the magnetic timeline.
func (tl *Timeline) Append(inputs ...ClipInput) []Clip {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	return tl.insertAtLocked(len(tl.clips), inputs...)
}

// InsertAt inserts one or more valid clips at index (clamped to [0, len]),
// preserving the gapless magnetic invariant across all clips.
func (tl *Timeline) InsertAt(index int, inputs ...ClipInput) []Clip {
	if len(inputs) == 0 {
		return nil
	}
	tl.mu.Lock()
	defer tl.mu.Unlock()
	return tl.insertAtLocked(index, inputs...)
}

func (tl *Timeline) insertAtLocked(index int, inputs ...ClipInput) []Clip {
	if len(inputs) == 0 {
		return nil
	}
	if index < 0 {
		index = 0
	}
	if index > len(tl.clips) {
		index = len(tl.clips)
	}

	valid := make([]Clip, 0, len(inputs))
	for _, in := range inputs {
		clip, ok := tl.normalizeInputLocked(in)
		if !ok {
			continue
		}
		valid = append(valid, clip)
	}
	if len(valid) == 0 {
		return nil
	}

	tl.clips = slices.Insert(tl.clips, index, valid...)
	tl.recomputeLocked()

	inserted := make([]Clip, len(valid))
	copy(inserted, tl.clips[index:index+len(valid)])
	return inserted
}

// RemoveByAssetIDs removes every clip referencing any ID in assetIDs and reflows the track gaplessly.
func (tl *Timeline) RemoveByAssetIDs(assetIDs []string) int {
	if len(assetIDs) == 0 {
		return 0
	}
	drop := make(map[string]struct{}, len(assetIDs))
	for _, id := range assetIDs {
		if id != "" {
			drop[id] = struct{}{}
		}
	}
	if len(drop) == 0 {
		return 0
	}

	tl.mu.Lock()
	defer tl.mu.Unlock()

	kept := make([]Clip, 0, len(tl.clips))
	removed := 0
	for _, c := range tl.clips {
		if _, ok := drop[c.AssetID]; ok {
			delete(tl.selected, c.ID)
			removed++
			continue
		}
		kept = append(kept, c)
	}
	if removed == 0 {
		return 0
	}
	tl.clips = kept
	tl.recomputeLocked()
	return removed
}

// Clips returns a value-copied slice of all clips in timeline order.
func (tl *Timeline) Clips() []Clip {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	out := make([]Clip, len(tl.clips))
	copy(out, tl.clips)
	return out
}

// ClipCount returns the number of clips currently on the timeline.
func (tl *Timeline) ClipCount() int {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	return len(tl.clips)
}

// ClipByID returns a copy of the clip matching id if present.
func (tl *Timeline) ClipByID(id string) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	for _, c := range tl.clips {
		if c.ID == id {
			return c, true
		}
	}
	return Clip{}, false
}

// TotalDuration returns the total gapless duration of the timeline.
func (tl *Timeline) TotalDuration() time.Duration {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	return tl.total
}

// Playhead returns the current playhead timestamp on the timeline.
func (tl *Timeline) Playhead() time.Duration {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	return tl.playhead
}

// SetPlayhead clamps t to [0, TotalDuration()] and updates the playhead position.
func (tl *Timeline) SetPlayhead(t time.Duration) time.Duration {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	tl.playhead = clampDuration(t, 0, tl.total)
	return tl.playhead
}

// StepPlayhead moves the playhead by delta, clamped to [0, TotalDuration()].
func (tl *Timeline) StepPlayhead(delta time.Duration) time.Duration {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	tl.playhead = clampDuration(tl.playhead+delta, 0, tl.total)
	return tl.playhead
}

// FrameDuration returns the single-frame duration for fps, falling back to 30fps
// when fps is invalid or out of range.
func FrameDuration(fps float64) time.Duration {
	if fps > 0 && fps <= 240 && !math.IsNaN(fps) && !math.IsInf(fps, 0) {
		d := time.Duration(math.Round(float64(time.Second) / fps))
		if d > 0 {
			return d
		}
	}
	return time.Second / 30
}

// SelectClip selects clipID, either replacing selection or toggling it when toggle is true.
func (tl *Timeline) SelectClip(clipID string, toggle bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	exists := false
	for _, c := range tl.clips {
		if c.ID == clipID {
			exists = true
			break
		}
	}
	if !exists {
		if !toggle {
			clear(tl.selected)
		}
		return
	}

	if toggle {
		if tl.selected[clipID] {
			delete(tl.selected, clipID)
		} else {
			tl.selected[clipID] = true
		}
		return
	}
	clear(tl.selected)
	tl.selected[clipID] = true
}

// SelectedClipIDs returns selected clip IDs in timeline order.
func (tl *Timeline) SelectedClipIDs() []string {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	out := make([]string, 0, len(tl.selected))
	for _, c := range tl.clips {
		if tl.selected[c.ID] {
			out = append(out, c.ID)
		}
	}
	return out
}

// IsSelected reports whether clipID is currently selected.
func (tl *Timeline) IsSelected(clipID string) bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	return tl.selected[clipID]
}

// ClearSelection deselects all timeline clips.
func (tl *Timeline) ClearSelection() {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	clear(tl.selected)
}

// SelectAll selects every clip currently on the timeline and returns the selected count.
func (tl *Timeline) SelectAll() int {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	clear(tl.selected)
	for _, c := range tl.clips {
		tl.selected[c.ID] = true
	}
	return len(tl.clips)
}

// SelectRange selects the contiguous range of clips between anchorID and targetID.
// When additive is false, existing selection is replaced; when true, the range is added.
func (tl *Timeline) SelectRange(anchorID, targetID string, additive bool) bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	anchorIdx, targetIdx := -1, -1
	for i, c := range tl.clips {
		if c.ID == anchorID {
			anchorIdx = i
		}
		if c.ID == targetID {
			targetIdx = i
		}
	}
	if targetIdx < 0 {
		return false
	}
	if !additive {
		clear(tl.selected)
	}
	if anchorIdx < 0 {
		tl.selected[targetID] = true
		return true
	}
	lo, hi := min(anchorIdx, targetIdx), max(anchorIdx, targetIdx)
	for i := lo; i <= hi; i++ {
		tl.selected[tl.clips[i].ID] = true
	}
	return true
}

// AssetRefCounts returns the number of timeline clips referencing each AssetID.
func (tl *Timeline) AssetRefCounts() map[string]int {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	counts := make(map[string]int, len(tl.clips))
	for _, c := range tl.clips {
		counts[c.AssetID]++
	}
	return counts
}

// MapTimelineToClip resolves a timeline timestamp onto its corresponding clip and source timestamp.
// Exact internal boundaries map to the right-hand clip at its SourceIn.
func (tl *Timeline) MapTimelineToClip(t time.Duration) (ClipLocation, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	if len(tl.clips) == 0 {
		return ClipLocation{}, false
	}
	if t <= 0 {
		first := tl.clips[0]
		return ClipLocation{
			ClipIndex:   0,
			Clip:        first,
			LocalOffset: 0,
			SourceTime:  first.SourceIn,
		}, true
	}
	if t >= tl.total {
		lastIdx := len(tl.clips) - 1
		last := tl.clips[lastIdx]
		dur := last.Duration()
		return ClipLocation{
			ClipIndex:   lastIdx,
			Clip:        last,
			LocalOffset: dur,
			SourceTime:  last.SourceOut,
		}, true
	}

	idx := sort.Search(len(tl.clips), func(i int) bool {
		return tl.clips[i].TimelineEnd > t
	})
	if idx >= len(tl.clips) {
		idx = len(tl.clips) - 1
	}
	c := tl.clips[idx]
	offset := clampDuration(t-c.TimelineStart, 0, c.Duration())
	return ClipLocation{
		ClipIndex:   idx,
		Clip:        c,
		LocalOffset: offset,
		SourceTime:  c.SourceIn + offset,
	}, true
}

// MapClipToTimeline maps a source timestamp within clipID back to a global timeline timestamp.
func (tl *Timeline) MapClipToTimeline(clipID string, sourceTime time.Duration) (time.Duration, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	for _, c := range tl.clips {
		if c.ID != clipID {
			continue
		}
		clamped := clampDuration(sourceTime, c.SourceIn, c.SourceOut)
		return c.TimelineStart + (clamped - c.SourceIn), true
	}
	return 0, false
}

// FormatTimecode formats a duration as tabular HH:MM:SS.cc (centiseconds).
func FormatTimecode(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalCentis := int64((d + 5*time.Millisecond) / (10 * time.Millisecond))
	cc := totalCentis % 100
	totalSec := totalCentis / 100
	sec := totalSec % 60
	totalMin := totalSec / 60
	minPart := totalMin % 60
	hours := totalMin / 60
	return fmt.Sprintf("%02d:%02d:%02d.%02d", hours, minPart, sec, cc)
}

// FormatRulerLabel formats a concise ruler tick label adapted to the active major tick step.
func FormatRulerLabel(d time.Duration, step time.Duration) string {
	if d < 0 {
		d = 0
	}
	if step > 0 && step < time.Second {
		tenths := int64((d + 50*time.Millisecond) / (100 * time.Millisecond))
		tPart := tenths % 10
		totalSec := tenths / 10
		sec := totalSec % 60
		totalMin := totalSec / 60
		minPart := totalMin % 60
		hours := totalMin / 60
		if hours > 0 {
			return fmt.Sprintf("%02d:%02d:%02d.%d", hours, minPart, sec, tPart)
		}
		return fmt.Sprintf("%02d:%02d.%d", minPart, sec, tPart)
	}

	totalSec := int64((d + 500*time.Millisecond) / time.Second)
	sec := totalSec % 60
	totalMin := totalSec / 60
	minPart := totalMin % 60
	hours := totalMin / 60
	if hours > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", hours, minPart, sec)
	}
	return fmt.Sprintf("%02d:%02d", minPart, sec)
}

func (tl *Timeline) normalizeInputLocked(in ClipInput) (Clip, bool) {
	if in.AssetID == "" || in.SourceDuration <= 0 {
		return Clip{}, false
	}
	srcIn := max(in.SourceIn, 0)
	srcOut := in.SourceOut
	if srcOut <= 0 || srcOut > in.SourceDuration {
		srcOut = in.SourceDuration
	}
	if srcOut <= srcIn {
		return Clip{}, false
	}

	tl.nextSeq++
	return Clip{
		ID:             fmt.Sprintf("clip-%d", tl.nextSeq),
		AssetID:        in.AssetID,
		Name:           in.Name,
		SourceDuration: in.SourceDuration,
		SourceIn:       srcIn,
		SourceOut:      srcOut,
	}, true
}

func (tl *Timeline) recomputeLocked() {
	var cursor time.Duration
	for i := range tl.clips {
		dur := max(tl.clips[i].SourceOut-tl.clips[i].SourceIn, 0)
		tl.clips[i].TimelineStart = cursor
		cursor += dur
		tl.clips[i].TimelineEnd = cursor
	}
	tl.total = cursor
	tl.playhead = clampDuration(tl.playhead, 0, tl.total)
}

func clampDuration(v, lo, hi time.Duration) time.Duration {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func minClipDurFor(sourceDur time.Duration) time.Duration {
	if sourceDur <= 0 {
		return 0
	}
	d := min(MinClipDuration, sourceDur)
	if d < time.Millisecond {
		return time.Millisecond
	}
	return d
}

// Snapshot returns a thread-safe deep copy of clips, selected clip IDs in timeline order, and playhead.
func (tl *Timeline) Snapshot() Snapshot {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	clips := make([]Clip, len(tl.clips))
	copy(clips, tl.clips)
	selected := make([]string, 0, len(tl.selected))
	for _, c := range tl.clips {
		if tl.selected[c.ID] {
			selected = append(selected, c.ID)
		}
	}
	return Snapshot{
		Clips:    clips,
		Selected: selected,
		Playhead: tl.playhead,
	}
}

// Restore replaces the timeline state from snap, recomputes timings, and ensures future clip IDs never collide.
func (tl *Timeline) Restore(snap Snapshot) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	clips := make([]Clip, len(snap.Clips))
	copy(clips, snap.Clips)
	present := make(map[string]struct{}, len(clips))
	for _, c := range clips {
		present[c.ID] = struct{}{}
		if after, ok := strings.CutPrefix(c.ID, "clip-"); ok {
			if n, err := strconv.ParseUint(after, 10, 64); err == nil && n > tl.nextSeq {
				tl.nextSeq = n
			}
		}
	}

	tl.clips = clips
	clear(tl.selected)
	for _, id := range snap.Selected {
		if _, ok := present[id]; ok {
			tl.selected[id] = true
		}
	}
	tl.recomputeLocked()
	tl.playhead = clampDuration(snap.Playhead, 0, tl.total)
}

// TrimLeft updates a clip's SourceIn, clamping to [0, SourceOut-minDur] and reflowing the track.
func (tl *Timeline) TrimLeft(clipID string, newSourceIn time.Duration) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	for i := range tl.clips {
		if tl.clips[i].ID != clipID {
			continue
		}
		c := tl.clips[i]
		minDur := minClipDurFor(c.SourceDuration)
		maxIn := max(c.SourceOut-minDur, 0)
		clamped := clampDuration(newSourceIn, 0, maxIn)
		if clamped == c.SourceIn {
			return c, false
		}
		tl.clips[i].SourceIn = clamped
		tl.recomputeLocked()
		return tl.clips[i], true
	}
	return Clip{}, false
}

// TrimRight updates a clip's SourceOut, clamping to [SourceIn+minDur, SourceDuration] and reflowing the track.
func (tl *Timeline) TrimRight(clipID string, newSourceOut time.Duration) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	for i := range tl.clips {
		if tl.clips[i].ID != clipID {
			continue
		}
		c := tl.clips[i]
		minDur := minClipDurFor(c.SourceDuration)
		minOut := min(c.SourceIn+minDur, c.SourceDuration)
		clamped := clampDuration(newSourceOut, minOut, c.SourceDuration)
		if clamped == c.SourceOut {
			return c, false
		}
		tl.clips[i].SourceOut = clamped
		tl.recomputeLocked()
		return tl.clips[i], true
	}
	return Clip{}, false
}

// CanSplitAt reports whether a clip can be split at timeline timestamp t.
func (tl *Timeline) CanSplitAt(t time.Duration) bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	_, _, ok := tl.findSplitTargetLocked(t)
	return ok
}

func (tl *Timeline) findSplitTargetLocked(t time.Duration) (int, time.Duration, bool) {
	for i, c := range tl.clips {
		if c.TimelineStart < t && t < c.TimelineEnd {
			localOffset := t - c.TimelineStart
			minDur := minClipDurFor(c.SourceDuration)
			if localOffset >= minDur && (c.Duration()-localOffset) >= minDur {
				return i, localOffset, true
			}
			return -1, 0, false
		}
	}
	return -1, 0, false
}

// SplitAt splits the clip spanning timeline timestamp t into two adjacent clips and selects the right clip.
func (tl *Timeline) SplitAt(t time.Duration) (left, right Clip, ok bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	idx, localOffset, found := tl.findSplitTargetLocked(t)
	if !found {
		return Clip{}, Clip{}, false
	}
	orig := tl.clips[idx]
	splitSource := orig.SourceIn + localOffset

	leftClip := orig
	leftClip.SourceOut = splitSource

	tl.nextSeq++
	rightClip := Clip{
		ID:             fmt.Sprintf("clip-%d", tl.nextSeq),
		AssetID:        orig.AssetID,
		Name:           orig.Name,
		SourceDuration: orig.SourceDuration,
		SourceIn:       splitSource,
		SourceOut:      orig.SourceOut,
	}

	tl.clips[idx] = leftClip
	tl.clips = slices.Insert(tl.clips, idx+1, rightClip)
	tl.recomputeLocked()

	clear(tl.selected)
	tl.selected[rightClip.ID] = true
	tl.playhead = clampDuration(t, 0, tl.total)

	return tl.clips[idx], tl.clips[idx+1], true
}

// SplitAtPlayhead splits the clip under the current playhead.
func (tl *Timeline) SplitAtPlayhead() (left, right Clip, ok bool) {
	tl.mu.Lock()
	t := tl.playhead
	tl.mu.Unlock()
	return tl.SplitAt(t)
}

// SplitPoint identifies a contiguous split boundary between two adjacent clips from the same source asset.
type SplitPoint struct {
	Index       int
	LeftClipID  string
	RightClipID string
	Time        time.Duration
	SourceTime  time.Duration
	AssetID     string
}

func isJoinablePair(left, right Clip) bool {
	return left.AssetID != "" &&
		left.AssetID == right.AssetID &&
		left.SourceIn < left.SourceOut &&
		right.SourceIn < right.SourceOut &&
		left.SourceOut == right.SourceIn
}

func makeSplitPoint(index int, left, right Clip) SplitPoint {
	return SplitPoint{
		Index:       index,
		LeftClipID:  left.ID,
		RightClipID: right.ID,
		Time:        left.TimelineEnd,
		SourceTime:  left.SourceOut,
		AssetID:     left.AssetID,
	}
}

// SplitPoints returns all contiguous split boundaries in timeline order.
func (tl *Timeline) SplitPoints() []SplitPoint {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	if len(tl.clips) < 2 {
		return nil
	}
	var out []SplitPoint
	for i := range len(tl.clips) - 1 {
		left, right := tl.clips[i], tl.clips[i+1]
		if !isJoinablePair(left, right) {
			continue
		}
		out = append(out, makeSplitPoint(i, left, right))
	}
	return out
}

// SplitPointBetween returns the contiguous split point between leftClipID and rightClipID if valid.
func (tl *Timeline) SplitPointBetween(leftClipID, rightClipID string) (SplitPoint, bool) {
	if leftClipID == "" || rightClipID == "" {
		return SplitPoint{}, false
	}
	tl.mu.Lock()
	defer tl.mu.Unlock()

	if len(tl.clips) < 2 {
		return SplitPoint{}, false
	}
	for i := range len(tl.clips) - 1 {
		left, right := tl.clips[i], tl.clips[i+1]
		if left.ID == leftClipID && right.ID == rightClipID && isJoinablePair(left, right) {
			return makeSplitPoint(i, left, right), true
		}
	}
	return SplitPoint{}, false
}

// FindSplitPointAt returns the closest contiguous split point within tolerance of timeline timestamp t.
func (tl *Timeline) FindSplitPointAt(t, tolerance time.Duration) (SplitPoint, bool) {
	if tolerance < 0 {
		tolerance = 0
	}
	tl.mu.Lock()
	defer tl.mu.Unlock()

	if len(tl.clips) < 2 {
		return SplitPoint{}, false
	}
	var (
		best     SplitPoint
		bestDiff time.Duration
		found    bool
	)
	for i := range len(tl.clips) - 1 {
		left, right := tl.clips[i], tl.clips[i+1]
		if !isJoinablePair(left, right) {
			continue
		}
		diff := left.TimelineEnd - t
		if diff < 0 {
			diff = -diff
		}
		if diff <= tolerance && (!found || diff < bestDiff) {
			best = makeSplitPoint(i, left, right)
			bestDiff = diff
			found = true
		}
	}
	return best, found
}

// CanDeleteSplitAt reports whether a contiguous split point exists exactly at timeline timestamp t.
func (tl *Timeline) CanDeleteSplitAt(t time.Duration) bool {
	_, ok := tl.FindSplitPointAt(t, 0)
	return ok
}

// DeleteSplitPoint removes the contiguous split boundary between leftClipID and rightClipID,
// merging both adjacent clips back into a single clip without changing total duration or playhead.
func (tl *Timeline) DeleteSplitPoint(leftClipID, rightClipID string) (Clip, bool) {
	if leftClipID == "" || rightClipID == "" {
		return Clip{}, false
	}
	tl.mu.Lock()
	defer tl.mu.Unlock()

	if len(tl.clips) < 2 {
		return Clip{}, false
	}
	for i := range len(tl.clips) - 1 {
		if tl.clips[i].ID == leftClipID && tl.clips[i+1].ID == rightClipID {
			return tl.deleteSplitAtIndexLocked(i)
		}
	}
	return Clip{}, false
}

// DeleteSplitAt removes the contiguous split boundary exactly at timeline timestamp t.
func (tl *Timeline) DeleteSplitAt(t time.Duration) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	if len(tl.clips) < 2 {
		return Clip{}, false
	}
	for i := range len(tl.clips) - 1 {
		left, right := tl.clips[i], tl.clips[i+1]
		if left.TimelineEnd == t && isJoinablePair(left, right) {
			return tl.deleteSplitAtIndexLocked(i)
		}
	}
	return Clip{}, false
}

// DeleteSplitAtPlayhead removes the contiguous split boundary under the current playhead.
func (tl *Timeline) DeleteSplitAtPlayhead() (Clip, bool) {
	tl.mu.Lock()
	t := tl.playhead
	tl.mu.Unlock()
	return tl.DeleteSplitAt(t)
}

func (tl *Timeline) deleteSplitAtIndexLocked(i int) (Clip, bool) {
	if i < 0 || i+1 >= len(tl.clips) {
		return Clip{}, false
	}
	left := tl.clips[i]
	right := tl.clips[i+1]
	if !isJoinablePair(left, right) {
		return Clip{}, false
	}

	merged := left
	merged.SourceOut = right.SourceOut
	if right.SourceDuration > merged.SourceDuration {
		merged.SourceDuration = right.SourceDuration
	}
	tl.clips[i] = merged
	tl.clips = slices.Delete(tl.clips, i+1, i+2)

	_, leftSel := tl.selected[left.ID]
	_, rightSel := tl.selected[right.ID]
	delete(tl.selected, right.ID)
	if leftSel || rightSel {
		tl.selected[merged.ID] = true
	}

	tl.recomputeLocked()
	return tl.clips[i], true
}

// CanRippleTrimLeftAt reports whether ripple-trimming left at t would shorten a clip.
func (tl *Timeline) CanRippleTrimLeftAt(t time.Duration) bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	_, _, ok := tl.findRippleLeftLocked(t)
	return ok
}

func (tl *Timeline) findRippleLeftLocked(t time.Duration) (int, time.Duration, bool) {
	for i, c := range tl.clips {
		if c.TimelineStart < t && t < c.TimelineEnd {
			minDur := minClipDurFor(c.SourceDuration)
			cutSource := min(c.SourceIn+(t-c.TimelineStart), c.SourceOut-minDur)
			if cutSource <= c.SourceIn {
				return -1, 0, false
			}
			return i, cutSource, true
		}
	}
	return -1, 0, false
}

// RippleTrimLeft trims the start of the clip at t up to t (respecting MinClipDuration),
// reflows the track, and keeps the cut frame under the playhead.
func (tl *Timeline) RippleTrimLeft(t time.Duration) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	idx, cutSource, ok := tl.findRippleLeftLocked(t)
	if !ok {
		return Clip{}, false
	}
	tl.clips[idx].SourceIn = cutSource
	tl.recomputeLocked()
	tl.playhead = tl.clips[idx].TimelineStart
	clear(tl.selected)
	tl.selected[tl.clips[idx].ID] = true
	return tl.clips[idx], true
}

// RippleTrimLeftAtPlayhead performs RippleTrimLeft at the current playhead.
func (tl *Timeline) RippleTrimLeftAtPlayhead() (Clip, bool) {
	tl.mu.Lock()
	t := tl.playhead
	tl.mu.Unlock()
	return tl.RippleTrimLeft(t)
}

// CanRippleTrimRightAt reports whether ripple-trimming right at t would shorten a clip.
func (tl *Timeline) CanRippleTrimRightAt(t time.Duration) bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	_, _, ok := tl.findRippleRightLocked(t)
	return ok
}

func (tl *Timeline) findRippleRightLocked(t time.Duration) (int, time.Duration, bool) {
	for i, c := range tl.clips {
		if c.TimelineStart < t && t < c.TimelineEnd {
			minDur := minClipDurFor(c.SourceDuration)
			cutSource := max(c.SourceIn+(t-c.TimelineStart), c.SourceIn+minDur)
			if cutSource >= c.SourceOut {
				return -1, 0, false
			}
			return i, cutSource, true
		}
	}
	return -1, 0, false
}

// RippleTrimRight trims the end of the clip at t down to t (respecting MinClipDuration),
// reflows the track, and keeps the playhead at the new clip end.
func (tl *Timeline) RippleTrimRight(t time.Duration) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	idx, cutSource, ok := tl.findRippleRightLocked(t)
	if !ok {
		return Clip{}, false
	}
	tl.clips[idx].SourceOut = cutSource
	tl.recomputeLocked()
	tl.playhead = clampDuration(tl.clips[idx].TimelineEnd, 0, tl.total)
	clear(tl.selected)
	tl.selected[tl.clips[idx].ID] = true
	return tl.clips[idx], true
}

// RippleTrimRightAtPlayhead performs RippleTrimRight at the current playhead.
func (tl *Timeline) RippleTrimRightAtPlayhead() (Clip, bool) {
	tl.mu.Lock()
	t := tl.playhead
	tl.mu.Unlock()
	return tl.RippleTrimRight(t)
}

// RemoveClips removes clips matching clipIDs, cleans up selection, and reflows the track gaplessly.
func (tl *Timeline) RemoveClips(clipIDs []string) int {
	if len(clipIDs) == 0 {
		return 0
	}
	drop := make(map[string]struct{}, len(clipIDs))
	for _, id := range clipIDs {
		if id != "" {
			drop[id] = struct{}{}
		}
	}
	if len(drop) == 0 {
		return 0
	}

	tl.mu.Lock()
	defer tl.mu.Unlock()
	return tl.removeClipsLocked(drop)
}

// DeleteSelected removes all currently selected clips and reflows the track gaplessly.
func (tl *Timeline) DeleteSelected() int {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	if len(tl.selected) == 0 {
		return 0
	}
	drop := make(map[string]struct{}, len(tl.selected))
	for id := range tl.selected {
		drop[id] = struct{}{}
	}
	return tl.removeClipsLocked(drop)
}

func (tl *Timeline) removeClipsLocked(drop map[string]struct{}) int {
	kept := make([]Clip, 0, len(tl.clips))
	removed := 0
	for _, c := range tl.clips {
		if _, ok := drop[c.ID]; ok {
			delete(tl.selected, c.ID)
			removed++
			continue
		}
		kept = append(kept, c)
	}
	if removed == 0 {
		return 0
	}
	tl.clips = kept
	tl.recomputeLocked()
	return removed
}

// MoveClip moves clipID to final index destIndex (clamped to [0, len(clips)-1]).
func (tl *Timeline) MoveClip(clipID string, destIndex int) bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	if len(tl.clips) <= 1 {
		return false
	}
	fromIdx := -1
	for i, c := range tl.clips {
		if c.ID == clipID {
			fromIdx = i
			break
		}
	}
	if fromIdx < 0 {
		return false
	}
	if destIndex < 0 {
		destIndex = 0
	}
	if destIndex >= len(tl.clips) {
		destIndex = len(tl.clips) - 1
	}
	if destIndex == fromIdx {
		return false
	}
	return tl.moveClipLocked(fromIdx, destIndex)
}

// MoveClipToSlot moves clipID to a magnetic gap slotIndex in [0, len(clips)].
func (tl *Timeline) MoveClipToSlot(clipID string, slotIndex int) bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	if len(tl.clips) <= 1 {
		return false
	}
	fromIdx := -1
	for i, c := range tl.clips {
		if c.ID == clipID {
			fromIdx = i
			break
		}
	}
	if fromIdx < 0 {
		return false
	}
	if slotIndex < 0 {
		slotIndex = 0
	}
	if slotIndex > len(tl.clips) {
		slotIndex = len(tl.clips)
	}
	if slotIndex == fromIdx || slotIndex == fromIdx+1 {
		return false
	}
	dest := slotIndex
	if slotIndex > fromIdx {
		dest = slotIndex - 1
	}
	return tl.moveClipLocked(fromIdx, dest)
}

func (tl *Timeline) moveClipLocked(fromIdx, destIdx int) bool {
	if destIdx == fromIdx {
		return false
	}
	c := tl.clips[fromIdx]
	without := slices.Delete(tl.clips, fromIdx, fromIdx+1)
	tl.clips = slices.Insert(without, destIdx, c)
	tl.recomputeLocked()
	return true
}

// FirstClipForAsset returns the first clip in timeline order whose AssetID matches assetID.
func (tl *Timeline) FirstClipForAsset(assetID string) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	for _, c := range tl.clips {
		if c.AssetID == assetID {
			return c, true
		}
	}
	return Clip{}, false
}

// PreferredClipForAsset returns the first selected clip matching assetID if any,
// otherwise the first clip matching assetID.
func (tl *Timeline) PreferredClipForAsset(assetID string) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	var first Clip
	foundFirst := false
	for _, c := range tl.clips {
		if c.AssetID != assetID {
			continue
		}
		if tl.selected[c.ID] {
			return c, true
		}
		if !foundFirst {
			first = c
			foundFirst = true
		}
	}
	return first, foundFirst
}

// RenameAssetClips updates the display Name of every clip referencing assetID.
func (tl *Timeline) RenameAssetClips(assetID, newName string) int {
	if assetID == "" || newName == "" {
		return 0
	}
	tl.mu.Lock()
	defer tl.mu.Unlock()
	updated := 0
	for i := range tl.clips {
		if tl.clips[i].AssetID == assetID && tl.clips[i].Name != newName {
			tl.clips[i].Name = newName
			updated++
		}
	}
	return updated
}

// SyncAssetDuration reconciles SourceDuration and cut bounds for clips referencing assetID
// once media inspection resolves an authoritative duration, returning true if any clip changed.
func (tl *Timeline) SyncAssetDuration(assetID string, newDuration time.Duration) bool {
	if assetID == "" || newDuration <= 0 {
		return false
	}
	tl.mu.Lock()
	defer tl.mu.Unlock()

	changed := false
	minDur := minClipDurFor(newDuration)
	for i := range tl.clips {
		if tl.clips[i].AssetID != assetID {
			continue
		}
		c := &tl.clips[i]
		origDur, origIn, origOut := c.SourceDuration, c.SourceIn, c.SourceOut
		c.SourceDuration = newDuration
		if c.SourceOut > newDuration || c.SourceOut <= 0 {
			c.SourceOut = newDuration
		}
		if c.SourceIn >= c.SourceOut {
			c.SourceIn = max(c.SourceOut-minDur, 0)
		}
		if c.SourceDuration != origDur || c.SourceIn != origIn || c.SourceOut != origOut {
			changed = true
		}
	}
	if changed {
		tl.recomputeLocked()
	}
	return changed
}

// FormatTrimDelta formats a signed trim delta in seconds with 2 decimal places (e.g. "+2.10s", "-1.50s", "+0.00s").
func FormatTrimDelta(delta time.Duration) string {
	sign := "+"
	abs := delta
	if delta < 0 {
		sign = "-"
		abs = -delta
	}
	centis := int64((abs + 5*time.Millisecond) / (10 * time.Millisecond))
	if centis == 0 {
		sign = "+"
	}
	secs := centis / 100
	frac := centis % 100
	return fmt.Sprintf("%s%d.%02ds", sign, secs, frac)
}

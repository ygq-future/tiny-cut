package timeline

import (
	"math"
	"slices"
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
	AssetID, Name                       string
	SourceDuration, SourceIn, SourceOut time.Duration
}

// Clip represents a single contiguous clip segment placed on the magnetic timeline.
type Clip struct {
	ID, AssetID, Name                   string
	SourceDuration, SourceIn, SourceOut time.Duration
	TimelineStart, TimelineEnd          time.Duration
}

// Duration returns the active trimmed duration of the clip on the timeline.
func (c Clip) Duration() time.Duration {
	if c.TimelineEnd > c.TimelineStart {
		return c.TimelineEnd - c.TimelineStart
	}
	return max(c.SourceOut-c.SourceIn, 0)
}

// ClipLocation maps a global timeline timestamp onto a concrete clip and its source offset.
type ClipLocation struct {
	ClipIndex               int
	Clip                    Clip
	LocalOffset, SourceTime time.Duration
}

// SplitPoint identifies a contiguous split boundary between two adjacent clips from the same source asset.
type SplitPoint struct {
	Index                   int
	LeftClipID, RightClipID string
	Time, SourceTime        time.Duration
	AssetID                 string
}

// Timeline manages a gapless, single-track magnetic sequence of clips, selection, and playhead.
// Internally it maintains a Fenwick tree over clip durations plus an ID->index map so lookups,
// trims, split queries, and playback ticks run in O(1)/O(log N) time.
type Timeline struct {
	mu       sync.Mutex
	clips    []Clip
	bit      []time.Duration // 1-indexed Fenwick tree of clip durations
	bitPow   int             // highest power of two <= len(clips)
	byID     map[string]int  // clip.ID -> index in clips
	selected map[string]bool
	playhead time.Duration
	total    time.Duration
	nextSeq  uint64
}

// New creates an empty single magnetic Timeline.
func New() *Timeline {
	return &Timeline{byID: make(map[string]int), selected: make(map[string]bool)}
}

func (tl *Timeline) bitPrefixLocked(n int) time.Duration {
	var s time.Duration
	for i := n; i > 0; i -= i & -i {
		s += tl.bit[i]
	}
	return s
}

func (tl *Timeline) bitFindLocked(t time.Duration) (int, time.Duration) {
	n, pos := len(tl.clips), 0
	var acc time.Duration
	for step := tl.bitPow; step > 0; step >>= 1 {
		if next := pos + step; next <= n && acc+tl.bit[next] <= t {
			pos, acc = next, acc+tl.bit[next]
		}
	}
	if pos >= n {
		pos = n - 1
		acc = tl.bitPrefixLocked(pos)
	}
	return pos, acc
}

func (tl *Timeline) clipAtLocked(i int, start time.Duration) Clip {
	c := tl.clips[i]
	c.TimelineStart = start
	c.TimelineEnd = start + max(c.SourceOut-c.SourceIn, 0)
	return c
}

func (tl *Timeline) rebuildIndexLocked() {
	n := len(tl.clips)
	if cap(tl.bit) < n+1 {
		tl.bit = make([]time.Duration, n+1)
	} else {
		tl.bit = tl.bit[:n+1]
		clear(tl.bit)
	}
	clear(tl.byID)
	var cursor time.Duration
	for i := range n {
		dur := max(tl.clips[i].SourceOut-tl.clips[i].SourceIn, 0)
		tl.clips[i].TimelineStart = cursor
		cursor += dur
		tl.clips[i].TimelineEnd = cursor
		tl.byID[tl.clips[i].ID] = i
		tl.bit[i+1] += dur
		if j := i + 1 + ((i + 1) & -(i + 1)); j <= n {
			tl.bit[j] += tl.bit[i+1]
		}
	}
	p := 0
	if n > 0 {
		for p = 1; p<<1 <= n; p <<= 1 {
		}
	}
	tl.bitPow, tl.total = p, cursor
	tl.playhead = min(max(tl.playhead, 0), tl.total)
}

func (tl *Timeline) updateDurLocked(i int, oldDur, newDur time.Duration) {
	delta := newDur - oldDur
	if delta == 0 {
		return
	}
	for k := i + 1; k <= len(tl.clips); k += k & -k {
		tl.bit[k] += delta
	}
	tl.total += delta
	tl.playhead = min(max(tl.playhead, 0), tl.total)
}

func (tl *Timeline) nextClipIDLocked() string {
	tl.nextSeq++
	return "clip-" + strconv.FormatUint(tl.nextSeq, 10)
}

func (tl *Timeline) locateLocked(t time.Duration) (ClipLocation, bool) {
	n := len(tl.clips)
	if n == 0 {
		return ClipLocation{}, false
	}
	if t <= 0 {
		first := tl.clipAtLocked(0, 0)
		return ClipLocation{Clip: first, SourceTime: first.SourceIn}, true
	}
	if t >= tl.total {
		lastIdx := n - 1
		dur := max(tl.clips[lastIdx].SourceOut-tl.clips[lastIdx].SourceIn, 0)
		last := tl.clipAtLocked(lastIdx, tl.total-dur)
		return ClipLocation{ClipIndex: lastIdx, Clip: last, LocalOffset: dur, SourceTime: last.SourceOut}, true
	}
	idx, start := tl.bitFindLocked(t)
	c := tl.clipAtLocked(idx, start)
	off := min(max(t-start, 0), c.Duration())
	return ClipLocation{ClipIndex: idx, Clip: c, LocalOffset: off, SourceTime: c.SourceIn + off}, true
}

func (tl *Timeline) materializeClipsLocked() []Clip {
	out := make([]Clip, len(tl.clips))
	var cursor time.Duration
	for i, c := range tl.clips {
		dur := max(c.SourceOut-c.SourceIn, 0)
		c.TimelineStart, c.TimelineEnd = cursor, cursor+dur
		cursor += dur
		out[i] = c
	}
	return out
}

// Append adds one or more valid clips to the end of the magnetic timeline.
func (tl *Timeline) Append(inputs ...ClipInput) []Clip {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	return tl.insertAtLocked(len(tl.clips), inputs...)
}

// InsertAt inserts one or more valid clips at index (clamped to [0, len]).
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
	index = min(max(index, 0), len(tl.clips))
	valid := make([]Clip, 0, len(inputs))
	for _, in := range inputs {
		if in.AssetID == "" || in.SourceDuration <= 0 {
			continue
		}
		srcIn, srcOut := max(in.SourceIn, 0), in.SourceOut
		if srcOut <= 0 || srcOut > in.SourceDuration {
			srcOut = in.SourceDuration
		}
		if srcOut <= srcIn {
			continue
		}
		valid = append(valid, Clip{
			ID: tl.nextClipIDLocked(), AssetID: in.AssetID, Name: in.Name,
			SourceDuration: in.SourceDuration, SourceIn: srcIn, SourceOut: srcOut,
		})
	}
	if len(valid) == 0 {
		return nil
	}
	tl.clips = slices.Insert(tl.clips, index, valid...)
	tl.rebuildIndexLocked()
	inserted := make([]Clip, len(valid))
	copy(inserted, tl.clips[index:index+len(valid)])
	return inserted
}

func (tl *Timeline) filterOutLocked(dropFn func(Clip) bool) int {
	kept := make([]Clip, 0, len(tl.clips))
	removed := 0
	for _, c := range tl.clips {
		if dropFn(c) {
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
	tl.rebuildIndexLocked()
	return removed
}

// RemoveByAssetIDs removes every clip referencing any ID in assetIDs and reflows gaplessly.
func (tl *Timeline) RemoveByAssetIDs(assetIDs []string) int {
	drop := toIDSet(assetIDs)
	if len(drop) == 0 {
		return 0
	}
	tl.mu.Lock()
	defer tl.mu.Unlock()
	return tl.filterOutLocked(func(c Clip) bool { _, ok := drop[c.AssetID]; return ok })
}

// RemoveClips removes clips matching clipIDs, cleans up selection, and reflows gaplessly.
func (tl *Timeline) RemoveClips(clipIDs []string) int {
	drop := toIDSet(clipIDs)
	if len(drop) == 0 {
		return 0
	}
	tl.mu.Lock()
	defer tl.mu.Unlock()
	return tl.filterOutLocked(func(c Clip) bool { _, ok := drop[c.ID]; return ok })
}

// DeleteSelected removes all currently selected clips and reflows gaplessly.
func (tl *Timeline) DeleteSelected() int {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	if len(tl.selected) == 0 {
		return 0
	}
	return tl.filterOutLocked(func(c Clip) bool { return tl.selected[c.ID] })
}

// Clips returns a value-copied slice of all clips in timeline order.
func (tl *Timeline) Clips() []Clip {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	return tl.materializeClipsLocked()
}

// ClipCount returns the number of clips currently on the timeline.
func (tl *Timeline) ClipCount() int { tl.mu.Lock(); defer tl.mu.Unlock(); return len(tl.clips) }

// ClipByID returns a copy of the clip matching id if present.
func (tl *Timeline) ClipByID(id string) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	if i, ok := tl.byID[id]; ok {
		return tl.clipAtLocked(i, tl.bitPrefixLocked(i)), true
	}
	return Clip{}, false
}

// ClipAt returns the clip at index with authoritative timeline bounds in O(log N).
func (tl *Timeline) ClipAt(index int) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	if index < 0 || index >= len(tl.clips) {
		return Clip{}, false
	}
	return tl.clipAtLocked(index, tl.bitPrefixLocked(index)), true
}

// TotalDuration returns the total gapless duration of the timeline.
func (tl *Timeline) TotalDuration() time.Duration {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	return tl.total
}

// Playhead returns the current playhead timestamp on the timeline.
func (tl *Timeline) Playhead() time.Duration { tl.mu.Lock(); defer tl.mu.Unlock(); return tl.playhead }

// SetPlayhead clamps t to [0, TotalDuration()] and updates the playhead position.
func (tl *Timeline) SetPlayhead(t time.Duration) time.Duration {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	tl.playhead = min(max(t, 0), tl.total)
	return tl.playhead
}

// StepPlayhead moves the playhead by delta, clamped to [0, TotalDuration()].
func (tl *Timeline) StepPlayhead(delta time.Duration) time.Duration {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	tl.playhead = min(max(tl.playhead+delta, 0), tl.total)
	return tl.playhead
}

// TrackTickState atomically reads playhead, total, active clip location, and optional next clip in one lock.
func (tl *Timeline) TrackTickState() (playhead, total time.Duration, loc ClipLocation, next Clip, hasNext, ok bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	if len(tl.clips) == 0 {
		return tl.playhead, tl.total, ClipLocation{}, Clip{}, false, false
	}
	loc, ok = tl.locateLocked(tl.playhead)
	if ok && loc.ClipIndex+1 < len(tl.clips) {
		next = tl.clipAtLocked(loc.ClipIndex+1, loc.Clip.TimelineEnd)
		hasNext = true
	}
	return tl.playhead, tl.total, loc, next, hasNext, ok
}

// AdvanceAndLocate advances playhead by advance (clamped to total) and resolves its clip location in one lock.
func (tl *Timeline) AdvanceAndLocate(advance time.Duration) (playhead, total time.Duration, loc ClipLocation, hasClips, ok bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	if len(tl.clips) == 0 {
		return tl.playhead, tl.total, ClipLocation{}, false, false
	}
	if advance > 0 {
		tl.playhead = min(tl.playhead+advance, tl.total)
	}
	loc, ok = tl.locateLocked(tl.playhead)
	return tl.playhead, tl.total, loc, true, ok
}

// SetPlayheadAndLocate clamps t, updates playhead, and resolves its ClipLocation in one lock.
func (tl *Timeline) SetPlayheadAndLocate(t time.Duration) (clamped time.Duration, loc ClipLocation, ok bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	tl.playhead = min(max(t, 0), tl.total)
	loc, ok = tl.locateLocked(tl.playhead)
	return tl.playhead, loc, ok
}

// FrameDuration returns the single-frame duration for fps, falling back to 30fps when invalid.
func FrameDuration(fps float64) time.Duration {
	if fps > 0 && fps <= 240 && !math.IsNaN(fps) && !math.IsInf(fps, 0) {
		if d := time.Duration(math.Round(float64(time.Second) / fps)); d > 0 {
			return d
		}
	}
	return time.Second / 30
}

// SelectClip selects clipID, either replacing selection or toggling it when toggle is true.
func (tl *Timeline) SelectClip(clipID string, toggle bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	if _, ok := tl.byID[clipID]; !ok {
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
	if len(tl.selected) == 0 {
		return out
	}
	for _, c := range tl.clips {
		if tl.selected[c.ID] {
			out = append(out, c.ID)
		}
	}
	return out
}

// SelectedCount returns the number of currently selected clips in O(1).
func (tl *Timeline) SelectedCount() int { tl.mu.Lock(); defer tl.mu.Unlock(); return len(tl.selected) }

// SelectedSet returns a shallow copy of the selected clip ID set.
func (tl *Timeline) SelectedSet() map[string]bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	if len(tl.selected) == 0 {
		return nil
	}
	out := make(map[string]bool, len(tl.selected))
	for id := range tl.selected {
		out[id] = true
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
func (tl *Timeline) ClearSelection() { tl.mu.Lock(); defer tl.mu.Unlock(); clear(tl.selected) }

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
func (tl *Timeline) SelectRange(anchorID, targetID string, additive bool) bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	targetIdx, ok := tl.byID[targetID]
	if !ok {
		return false
	}
	if !additive {
		clear(tl.selected)
	}
	anchorIdx, ok := tl.byID[anchorID]
	if !ok {
		tl.selected[targetID] = true
		return true
	}
	for i := min(anchorIdx, targetIdx); i <= max(anchorIdx, targetIdx); i++ {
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
func (tl *Timeline) MapTimelineToClip(t time.Duration) (ClipLocation, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	return tl.locateLocked(t)
}

// MapClipToTimeline maps a source timestamp within clipID back to a global timeline timestamp.
func (tl *Timeline) MapClipToTimeline(clipID string, sourceTime time.Duration) (time.Duration, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	i, ok := tl.byID[clipID]
	if !ok {
		return 0, false
	}
	c := tl.clips[i]
	return tl.bitPrefixLocked(i) + (min(max(sourceTime, c.SourceIn), c.SourceOut) - c.SourceIn), true
}

// Snapshot returns a thread-safe deep copy of clips, selected clip IDs in timeline order, and playhead.
func (tl *Timeline) Snapshot() Snapshot {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	clips := tl.materializeClipsLocked()
	selected := make([]string, 0, len(tl.selected))
	for _, c := range clips {
		if tl.selected[c.ID] {
			selected = append(selected, c.ID)
		}
	}
	return Snapshot{Clips: clips, Selected: selected, Playhead: tl.playhead}
}

// Restore replaces the timeline state from snap, recomputes timings, and prevents clip ID collisions.
func (tl *Timeline) Restore(snap Snapshot) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	clips := make([]Clip, len(snap.Clips))
	copy(clips, snap.Clips)
	for _, c := range clips {
		if after, ok := strings.CutPrefix(c.ID, "clip-"); ok {
			if n, err := strconv.ParseUint(after, 10, 64); err == nil && n > tl.nextSeq {
				tl.nextSeq = n
			}
		}
	}
	tl.clips = clips
	tl.rebuildIndexLocked()
	clear(tl.selected)
	for _, id := range snap.Selected {
		if _, ok := tl.byID[id]; ok {
			tl.selected[id] = true
		}
	}
	tl.playhead = min(max(snap.Playhead, 0), tl.total)
}

// TrimLeft updates a clip's SourceIn, clamping to [0, SourceOut-minDur] and reflowing in O(log N).
func (tl *Timeline) TrimLeft(clipID string, newSourceIn time.Duration) (Clip, bool) {
	return tl.trimEdge(clipID, newSourceIn, false)
}

// TrimRight updates a clip's SourceOut, clamping to [SourceIn+minDur, SourceDuration] and reflowing in O(log N).
func (tl *Timeline) TrimRight(clipID string, newSourceOut time.Duration) (Clip, bool) {
	return tl.trimEdge(clipID, newSourceOut, true)
}

func (tl *Timeline) trimEdge(clipID string, target time.Duration, right bool) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	i, ok := tl.byID[clipID]
	if !ok {
		return Clip{}, false
	}
	c := tl.clips[i]
	oldDur := max(c.SourceOut-c.SourceIn, 0)
	minDur := minClipDurFor(c.SourceDuration)
	if right {
		clamped := min(max(target, min(c.SourceIn+minDur, c.SourceDuration)), c.SourceDuration)
		if clamped == c.SourceOut {
			return tl.clipAtLocked(i, tl.bitPrefixLocked(i)), false
		}
		tl.clips[i].SourceOut = clamped
	} else {
		clamped := min(max(target, 0), max(c.SourceOut-minDur, 0))
		if clamped == c.SourceIn {
			return tl.clipAtLocked(i, tl.bitPrefixLocked(i)), false
		}
		tl.clips[i].SourceIn = clamped
	}
	tl.updateDurLocked(i, oldDur, max(tl.clips[i].SourceOut-tl.clips[i].SourceIn, 0))
	return tl.clipAtLocked(i, tl.bitPrefixLocked(i)), true
}

func (tl *Timeline) findInteriorLocked(t time.Duration) (int, time.Duration, bool) {
	if len(tl.clips) == 0 || t <= 0 || t >= tl.total {
		return -1, 0, false
	}
	idx, start := tl.bitFindLocked(t)
	dur := max(tl.clips[idx].SourceOut-tl.clips[idx].SourceIn, 0)
	if t <= start || t >= start+dur {
		return -1, 0, false
	}
	return idx, t - start, true
}

func (tl *Timeline) findSplitTargetLocked(t time.Duration) (int, time.Duration, bool) {
	idx, off, ok := tl.findInteriorLocked(t)
	if !ok {
		return -1, 0, false
	}
	c := tl.clips[idx]
	dur := max(c.SourceOut-c.SourceIn, 0)
	if minDur := minClipDurFor(c.SourceDuration); off >= minDur && dur-off >= minDur {
		return idx, off, true
	}
	return -1, 0, false
}

// CanSplitAt reports whether a clip can be split at timeline timestamp t.
func (tl *Timeline) CanSplitAt(t time.Duration) bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	_, _, ok := tl.findSplitTargetLocked(t)
	return ok
}

// SplitAt splits the clip spanning timeline timestamp t into two adjacent clips and selects the right clip.
func (tl *Timeline) SplitAt(t time.Duration) (left, right Clip, ok bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	idx, off, found := tl.findSplitTargetLocked(t)
	if !found {
		return Clip{}, Clip{}, false
	}
	orig := tl.clips[idx]
	splitSrc := orig.SourceIn + off
	leftClip := orig
	leftClip.SourceOut = splitSrc
	rightClip := Clip{
		ID: tl.nextClipIDLocked(), AssetID: orig.AssetID, Name: orig.Name,
		SourceDuration: orig.SourceDuration, SourceIn: splitSrc, SourceOut: orig.SourceOut,
	}
	tl.clips[idx] = leftClip
	tl.clips = slices.Insert(tl.clips, idx+1, rightClip)
	tl.rebuildIndexLocked()
	clear(tl.selected)
	tl.selected[rightClip.ID] = true
	tl.playhead = min(max(t, 0), tl.total)
	return tl.clips[idx], tl.clips[idx+1], true
}

// SplitAtPlayhead splits the clip under the current playhead.
func (tl *Timeline) SplitAtPlayhead() (left, right Clip, ok bool) { return tl.SplitAt(tl.Playhead()) }

func isJoinablePair(l, r Clip) bool {
	return l.AssetID != "" && l.AssetID == r.AssetID && l.SourceIn < l.SourceOut && r.SourceIn < r.SourceOut && l.SourceOut == r.SourceIn
}

func makeSplitPoint(i int, l, r Clip, boundary time.Duration) SplitPoint {
	return SplitPoint{Index: i, LeftClipID: l.ID, RightClipID: r.ID, Time: boundary, SourceTime: l.SourceOut, AssetID: l.AssetID}
}

// SplitPoints returns all contiguous split boundaries in timeline order.
func (tl *Timeline) SplitPoints() []SplitPoint {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	if len(tl.clips) < 2 {
		return nil
	}
	var out []SplitPoint
	var cursor time.Duration
	for i := range len(tl.clips) - 1 {
		l, r := tl.clips[i], tl.clips[i+1]
		cursor += max(l.SourceOut-l.SourceIn, 0)
		if isJoinablePair(l, r) {
			out = append(out, makeSplitPoint(i, l, r, cursor))
		}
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
	i, ok := tl.byID[leftClipID]
	if !ok || i+1 >= len(tl.clips) || tl.clips[i+1].ID != rightClipID || !isJoinablePair(tl.clips[i], tl.clips[i+1]) {
		return SplitPoint{}, false
	}
	return makeSplitPoint(i, tl.clips[i], tl.clips[i+1], tl.bitPrefixLocked(i+1)), true
}

// FindSplitPointAt returns the closest contiguous split point within tolerance of t in O(log N).
func (tl *Timeline) FindSplitPointAt(t, tolerance time.Duration) (SplitPoint, bool) {
	tolerance = max(tolerance, 0)
	tl.mu.Lock()
	defer tl.mu.Unlock()
	n := len(tl.clips)
	if n < 2 {
		return SplitPoint{}, false
	}
	loT, hiT := max(t-tolerance, 0), min(t+tolerance, tl.total)
	if loT > tl.total || hiT < 0 {
		return SplitPoint{}, false
	}
	var startIdx int
	var cursor time.Duration
	if loT >= tl.total {
		startIdx = n - 2
		cursor = tl.bitPrefixLocked(startIdx)
	} else if startIdx, cursor = tl.bitFindLocked(loT); startIdx > 0 {
		startIdx--
		cursor -= max(tl.clips[startIdx].SourceOut-tl.clips[startIdx].SourceIn, 0)
	}
	var best SplitPoint
	var bestDiff time.Duration
	found := false
	for i := startIdx; i < n-1; i++ {
		l, r := tl.clips[i], tl.clips[i+1]
		cursor += max(l.SourceOut-l.SourceIn, 0)
		if cursor > hiT {
			break
		}
		if cursor < loT || !isJoinablePair(l, r) {
			continue
		}
		diff := cursor - t
		if diff < 0 {
			diff = -diff
		}
		if diff <= tolerance && (!found || diff < bestDiff) {
			best, bestDiff, found = makeSplitPoint(i, l, r, cursor), diff, true
		}
	}
	return best, found
}

// CanDeleteSplitAt reports whether a contiguous split point exists exactly at timeline timestamp t.
func (tl *Timeline) CanDeleteSplitAt(t time.Duration) bool {
	_, ok := tl.FindSplitPointAt(t, 0)
	return ok
}

// DeleteSplitPoint removes the contiguous split boundary between leftClipID and rightClipID.
func (tl *Timeline) DeleteSplitPoint(leftClipID, rightClipID string) (Clip, bool) {
	if leftClipID == "" || rightClipID == "" {
		return Clip{}, false
	}
	tl.mu.Lock()
	defer tl.mu.Unlock()
	i, ok := tl.byID[leftClipID]
	if !ok || i+1 >= len(tl.clips) || tl.clips[i+1].ID != rightClipID || !isJoinablePair(tl.clips[i], tl.clips[i+1]) {
		return Clip{}, false
	}
	l, r := tl.clips[i], tl.clips[i+1]
	merged := l
	merged.SourceOut = r.SourceOut
	merged.SourceDuration = max(merged.SourceDuration, r.SourceDuration)
	tl.clips[i] = merged
	tl.clips = slices.Delete(tl.clips, i+1, i+2)
	_, lSel := tl.selected[l.ID]
	_, rSel := tl.selected[r.ID]
	delete(tl.selected, r.ID)
	if lSel || rSel {
		tl.selected[merged.ID] = true
	}
	tl.rebuildIndexLocked()
	return tl.clips[i], true
}

// DeleteSplitAt removes the contiguous split boundary exactly at timeline timestamp t.
func (tl *Timeline) DeleteSplitAt(t time.Duration) (Clip, bool) {
	if sp, ok := tl.FindSplitPointAt(t, 0); ok {
		return tl.DeleteSplitPoint(sp.LeftClipID, sp.RightClipID)
	}
	return Clip{}, false
}

// DeleteSplitAtPlayhead removes the contiguous split boundary under the current playhead.
func (tl *Timeline) DeleteSplitAtPlayhead() (Clip, bool) { return tl.DeleteSplitAt(tl.Playhead()) }

func (tl *Timeline) findRippleLocked(t time.Duration, right bool) (int, time.Duration, bool) {
	idx, off, ok := tl.findInteriorLocked(t)
	if !ok {
		return -1, 0, false
	}
	c := tl.clips[idx]
	minDur := minClipDurFor(c.SourceDuration)
	if right {
		if cut := max(c.SourceIn+off, c.SourceIn+minDur); cut < c.SourceOut {
			return idx, cut, true
		}
		return -1, 0, false
	}
	if cut := min(c.SourceIn+off, c.SourceOut-minDur); cut > c.SourceIn {
		return idx, cut, true
	}
	return -1, 0, false
}

func (tl *Timeline) rippleTrim(t time.Duration, right bool) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	idx, cut, ok := tl.findRippleLocked(t, right)
	if !ok {
		return Clip{}, false
	}
	oldDur := max(tl.clips[idx].SourceOut-tl.clips[idx].SourceIn, 0)
	if right {
		tl.clips[idx].SourceOut = cut
	} else {
		tl.clips[idx].SourceIn = cut
	}
	tl.updateDurLocked(idx, oldDur, max(tl.clips[idx].SourceOut-tl.clips[idx].SourceIn, 0))
	c := tl.clipAtLocked(idx, tl.bitPrefixLocked(idx))
	if right {
		tl.playhead = min(max(c.TimelineEnd, 0), tl.total)
	} else {
		tl.playhead = c.TimelineStart
	}
	clear(tl.selected)
	tl.selected[c.ID] = true
	return c, true
}

// CanRippleTrimLeftAt reports whether ripple-trimming left at t would shorten a clip.
func (tl *Timeline) CanRippleTrimLeftAt(t time.Duration) bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	_, _, ok := tl.findRippleLocked(t, false)
	return ok
}

// RippleTrimLeft trims the start of the clip at t up to t and keeps the cut frame under the playhead.
func (tl *Timeline) RippleTrimLeft(t time.Duration) (Clip, bool) { return tl.rippleTrim(t, false) }

// RippleTrimLeftAtPlayhead performs RippleTrimLeft at the current playhead.
func (tl *Timeline) RippleTrimLeftAtPlayhead() (Clip, bool) {
	return tl.rippleTrim(tl.Playhead(), false)
}

// CanRippleTrimRightAt reports whether ripple-trimming right at t would shorten a clip.
func (tl *Timeline) CanRippleTrimRightAt(t time.Duration) bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	_, _, ok := tl.findRippleLocked(t, true)
	return ok
}

// RippleTrimRight trims the end of the clip at t down to t and keeps the playhead at the new clip end.
func (tl *Timeline) RippleTrimRight(t time.Duration) (Clip, bool) { return tl.rippleTrim(t, true) }

// RippleTrimRightAtPlayhead performs RippleTrimRight at the current playhead.
func (tl *Timeline) RippleTrimRightAtPlayhead() (Clip, bool) {
	return tl.rippleTrim(tl.Playhead(), true)
}

// MoveClip moves clipID to final index destIndex (clamped to [0, len(clips)-1]).
func (tl *Timeline) MoveClip(clipID string, destIndex int) bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	fromIdx, ok := tl.byID[clipID]
	if !ok || len(tl.clips) <= 1 {
		return false
	}
	return tl.moveClipLocked(fromIdx, min(max(destIndex, 0), len(tl.clips)-1))
}

// MoveClipToSlot moves clipID to a magnetic gap slotIndex in [0, len(clips)].
func (tl *Timeline) MoveClipToSlot(clipID string, slotIndex int) bool {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	fromIdx, ok := tl.byID[clipID]
	if !ok || len(tl.clips) <= 1 {
		return false
	}
	slotIndex = min(max(slotIndex, 0), len(tl.clips))
	if slotIndex == fromIdx || slotIndex == fromIdx+1 {
		return false
	}
	if slotIndex > fromIdx {
		slotIndex--
	}
	return tl.moveClipLocked(fromIdx, slotIndex)
}

func (tl *Timeline) moveClipLocked(fromIdx, destIdx int) bool {
	if destIdx == fromIdx {
		return false
	}
	c := tl.clips[fromIdx]
	tl.clips = slices.Insert(slices.Delete(tl.clips, fromIdx, fromIdx+1), destIdx, c)
	tl.rebuildIndexLocked()
	return true
}

// FirstClipForAsset returns the first clip in timeline order whose AssetID matches assetID.
func (tl *Timeline) FirstClipForAsset(assetID string) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	for i, c := range tl.clips {
		if c.AssetID == assetID {
			return tl.clipAtLocked(i, tl.bitPrefixLocked(i)), true
		}
	}
	return Clip{}, false
}

// PreferredClipForAsset returns the first selected clip matching assetID if any, otherwise the first match.
func (tl *Timeline) PreferredClipForAsset(assetID string) (Clip, bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	firstIdx := -1
	for i, c := range tl.clips {
		if c.AssetID != assetID {
			continue
		}
		if tl.selected[c.ID] {
			return tl.clipAtLocked(i, tl.bitPrefixLocked(i)), true
		}
		if firstIdx < 0 {
			firstIdx = i
		}
	}
	if firstIdx >= 0 {
		return tl.clipAtLocked(firstIdx, tl.bitPrefixLocked(firstIdx)), true
	}
	return Clip{}, false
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

// SyncAssetDuration reconciles SourceDuration and cut bounds for clips referencing assetID.
func (tl *Timeline) SyncAssetDuration(assetID string, newDuration time.Duration) bool {
	if assetID == "" || newDuration <= 0 {
		return false
	}
	tl.mu.Lock()
	defer tl.mu.Unlock()
	changed, minDur := false, minClipDurFor(newDuration)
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
		tl.rebuildIndexLocked()
	}
	return changed
}

// FormatTimecode formats a duration as tabular HH:MM:SS.cc (centiseconds).
func FormatTimecode(d time.Duration) string {
	centis := int64((max(d, 0) + 5*time.Millisecond) / (10 * time.Millisecond))
	cc, totalSec := centis%100, centis/100
	sec, totalMin := totalSec%60, totalSec/60
	var buf [24]byte
	pos := appendTwoOrMoreDigits(buf[:0], totalMin/60)
	pos = append(pos, ':', byte('0'+totalMin%60/10), byte('0'+totalMin%60%10), ':', byte('0'+sec/10), byte('0'+sec%10), '.', byte('0'+cc/10), byte('0'+cc%10))
	return string(pos)
}

func appendRulerLabel(dst []byte, d, step time.Duration) []byte {
	d = max(d, 0)
	if step > 0 && step < time.Second {
		tenths := int64((d + 50*time.Millisecond) / (100 * time.Millisecond))
		totalSec := tenths / 10
		totalMin := totalSec / 60
		if hours := totalMin / 60; hours > 0 {
			dst = append(appendTwoOrMoreDigits(dst, hours), ':')
		}
		return append(dst, byte('0'+totalMin%60/10), byte('0'+totalMin%60%10), ':', byte('0'+totalSec%60/10), byte('0'+totalSec%60%10), '.', byte('0'+tenths%10))
	}
	totalSec := int64((d + 500*time.Millisecond) / time.Second)
	totalMin := totalSec / 60
	if hours := totalMin / 60; hours > 0 {
		dst = append(appendTwoOrMoreDigits(dst, hours), ':')
	}
	return append(dst, byte('0'+totalMin%60/10), byte('0'+totalMin%60%10), ':', byte('0'+totalSec%60/10), byte('0'+totalSec%60%10))
}

// FormatRulerLabel formats a concise ruler tick label adapted to the active major tick step.
func FormatRulerLabel(d time.Duration, step time.Duration) string {
	var buf [24]byte
	return string(appendRulerLabel(buf[:0], d, step))
}

// FormatTrimDelta formats a signed trim delta in seconds with 2 decimal places.
func FormatTrimDelta(delta time.Duration) string {
	sign, abs := byte('+'), delta
	if delta < 0 {
		sign, abs = '-', -delta
	}
	centis := int64((abs + 5*time.Millisecond) / (10 * time.Millisecond))
	if centis == 0 {
		sign = '+'
	}
	var buf [24]byte
	pos := strconv.AppendInt(append(buf[:0], sign), centis/100, 10)
	return string(append(pos, '.', byte('0'+centis%100/10), byte('0'+centis%100%10), 's'))
}

func appendTwoOrMoreDigits(dst []byte, v int64) []byte {
	if v < 100 {
		return append(dst, byte('0'+v/10), byte('0'+v%10))
	}
	return strconv.AppendInt(dst, v, 10)
}

func toIDSet(ids []string) map[string]struct{} {
	if len(ids) == 0 {
		return nil
	}
	m := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id != "" {
			m[id] = struct{}{}
		}
	}
	return m
}

func minClipDurFor(sourceDur time.Duration) time.Duration {
	if sourceDur <= 0 {
		return 0
	}
	return max(min(MinClipDuration, sourceDur), time.Millisecond)
}

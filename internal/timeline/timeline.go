package timeline

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"sync"
	"time"
)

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

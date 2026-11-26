package media

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Asset represents an imported video item in the media pool.
type Asset struct {
	ID           string
	Path         string
	NormKey      string
	Name         string
	Status       HealthStatus
	Probe        ProbeResult
	SpecMismatch bool
	ThumbPath    string
	ErrKind      ProbeErrorKind
	ErrDetail    string
	RawLog       string
	RefCount     int
}

// ImportSummary reports the outcome of adding raw files or directories to the pool.
type ImportSummary struct {
	Added            int
	SkippedDuplicate int
	IgnoredNonVideo  int
	AddedIDs         []string
}

// PoolOptions configures a concurrent media inspection Pool.
type PoolOptions struct {
	CacheDir    string
	Workers     int
	GetBinaries func() Binaries
	ProbeFunc   func(ctx context.Context, ffprobePath, filePath string) (ProbeResult, error)
	ThumbFunc   func(ctx context.Context, ffmpegPath, videoPath, destPath string, duration time.Duration) (string, error)
	OnChange    func()
}

type poolJob struct {
	assetID  string
	filePath string
	ctx      context.Context
}

// Pool manages imported media assets and executes ffprobe inspection and thumbnail
// extraction on a bounded background worker pool.
type Pool struct {
	opts PoolOptions

	rootCtx    context.Context
	rootCancel context.CancelFunc

	mu         sync.Mutex
	cond       *sync.Cond
	idleCond   *sync.Cond
	closed     bool
	assets     []*Asset
	byID       map[string]*Asset
	byKey      map[string]*Asset
	jobCancels map[string]context.CancelFunc
	queue      []poolJob
	inFlight   int
	nextSeq    atomic.Uint64
	wg         sync.WaitGroup
}

// NewPool creates and starts a background media inspection Pool.
func NewPool(opts PoolOptions) *Pool {
	if opts.Workers <= 0 {
		opts.Workers = min(max(runtime.NumCPU(), 2), 4)
	}
	if opts.ProbeFunc == nil {
		opts.ProbeFunc = ProbeFile
	}
	if opts.ThumbFunc == nil {
		opts.ThumbFunc = ExtractThumbnail
	}

	rootCtx, rootCancel := context.WithCancel(context.Background())
	p := &Pool{
		opts:       opts,
		rootCtx:    rootCtx,
		rootCancel: rootCancel,
		byID:       make(map[string]*Asset),
		byKey:      make(map[string]*Asset),
		jobCancels: make(map[string]context.CancelFunc),
	}
	p.cond = sync.NewCond(&p.mu)
	p.idleCond = sync.NewCond(&p.mu)

	for range opts.Workers {
		p.wg.Add(1)
		go p.workerLoop()
	}

	return p
}

// AddPaths scans rawInputs for video files, deduplicates against existing pool entries,
// merges new pending assets in natural filename order, and enqueues background inspection.
func (p *Pool) AddPaths(rawInputs []string) ImportSummary {
	collected, intraDups, ignored := CollectVideoFiles(rawInputs)
	summary := ImportSummary{
		SkippedDuplicate: intraDups,
		IgnoredNonVideo:  ignored,
	}
	if len(collected) == 0 {
		return summary
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return summary
	}

	for _, filePath := range collected {
		key := NormalizePathKey(filePath)
		if _, exists := p.byKey[key]; exists {
			summary.SkippedDuplicate++
			continue
		}

		seq := p.nextSeq.Add(1)
		id := fmt.Sprintf("asset-%d", seq)
		jobCtx, jobCancel := context.WithCancel(p.rootCtx)

		asset := &Asset{
			ID:      id,
			Path:    filePath,
			NormKey: key,
			Name:    filepath.Base(filePath),
			Status:  HealthPending,
		}
		p.assets = append(p.assets, asset)
		p.byID[id] = asset
		p.byKey[key] = asset
		p.jobCancels[id] = jobCancel
		p.queue = append(p.queue, poolJob{
			assetID:  id,
			filePath: filePath,
			ctx:      jobCtx,
		})

		summary.Added++
		summary.AddedIDs = append(summary.AddedIDs, id)
	}

	if summary.Added > 0 {
		slices.SortFunc(p.assets, func(a, b *Asset) int {
			if NaturalLess(a.Name, b.Name) {
				return -1
			}
			if NaturalLess(b.Name, a.Name) {
				return 1
			}
			if NaturalLess(a.Path, b.Path) {
				return -1
			}
			if NaturalLess(b.Path, a.Path) {
				return 1
			}
			return 0
		})
		p.cond.Broadcast()
	}
	p.mu.Unlock()

	if summary.Added > 0 {
		p.notifyChange()
	}
	return summary
}

// ImportAsync runs AddPaths in the background and optionally delivers the summary via onDone.
func (p *Pool) ImportAsync(rawInputs []string, onDone func(ImportSummary)) {
	inputsCopy := append([]string(nil), rawInputs...)
	go func() {
		if p.rootCtx.Err() != nil {
			return
		}
		summary := p.AddPaths(inputsCopy)
		if onDone != nil && p.rootCtx.Err() == nil {
			onDone(summary)
		}
	}()
}

// Snapshot returns a thread-safe value copy of all assets in display order.
func (p *Pool) Snapshot() []Asset {
	p.mu.Lock()
	defer p.mu.Unlock()

	out := make([]Asset, len(p.assets))
	for i, a := range p.assets {
		cp := *a
		if len(a.Probe.Reasons) > 0 {
			cp.Probe.Reasons = append([]HealthReason(nil), a.Probe.Reasons...)
		}
		out[i] = cp
	}
	return out
}

// AssetByID returns a copy of a single asset if present in the pool.
func (p *Pool) AssetByID(id string) (Asset, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	a, ok := p.byID[id]
	if !ok {
		return Asset{}, false
	}
	cp := *a
	if len(a.Probe.Reasons) > 0 {
		cp.Probe.Reasons = append([]HealthReason(nil), a.Probe.Reasons...)
	}
	return cp, true
}

// HasSpecMismatch reports whether healthy assets in the pool have mixed specs.
func (p *Pool) HasSpecMismatch() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, a := range p.assets {
		if a.SpecMismatch {
			return true
		}
	}
	return false
}

// SetRefCount sets the timeline reference count for assetID (clamped to >= 0).
func (p *Pool) SetRefCount(assetID string, count int) {
	if count < 0 {
		count = 0
	}
	p.mu.Lock()
	a, ok := p.byID[assetID]
	changed := ok && a.RefCount != count
	if changed {
		a.RefCount = count
	}
	p.mu.Unlock()

	if changed {
		p.notifyChange()
	}
}

// RefCount returns the current timeline reference count for assetID.
func (p *Pool) RefCount(assetID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if a, ok := p.byID[assetID]; ok {
		return a.RefCount
	}
	return 0
}

// HasReferenced returns the subset of ids currently referenced by the timeline
// along with their summed reference count.
func (p *Pool) HasReferenced(ids []string) (referencedIDs []string, totalRefs int) {
	p.mu.Lock()
	defer p.mu.Unlock()

	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		if a, ok := p.byID[id]; ok && a.RefCount > 0 {
			referencedIDs = append(referencedIDs, id)
			totalRefs += a.RefCount
		}
	}
	return referencedIDs, totalRefs
}

// Remove deletes the specified asset IDs from the pool, canceling any pending work for them.
func (p *Pool) Remove(ids []string) int {
	if len(ids) == 0 {
		return 0
	}
	target := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		target[id] = struct{}{}
	}

	p.mu.Lock()
	var cancels []context.CancelFunc
	kept := make([]*Asset, 0, len(p.assets))
	removed := 0

	for _, a := range p.assets {
		if _, drop := target[a.ID]; drop {
			delete(p.byID, a.ID)
			delete(p.byKey, a.NormKey)
			if cancel, ok := p.jobCancels[a.ID]; ok {
				cancels = append(cancels, cancel)
				delete(p.jobCancels, a.ID)
			}
			removed++
			continue
		}
		kept = append(kept, a)
	}

	if removed > 0 {
		p.assets = kept
		filteredQ := p.queue[:0]
		for _, job := range p.queue {
			if _, drop := target[job.assetID]; !drop {
				filteredQ = append(filteredQ, job)
			}
		}
		p.queue = filteredQ
		p.recomputeSpecMismatchLocked()
		p.idleCond.Broadcast()
	}
	p.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	if removed > 0 {
		p.notifyChange()
	}
	return removed
}

// RemoveUnused removes all assets whose RefCount == 0.
func (p *Pool) RemoveUnused() int {
	p.mu.Lock()
	var unused []string
	for _, a := range p.assets {
		if a.RefCount == 0 {
			unused = append(unused, a.ID)
		}
	}
	p.mu.Unlock()

	return p.Remove(unused)
}

// WaitIdle blocks until all queued and in-flight inspection jobs finish or ctx is canceled.
func (p *Pool) WaitIdle(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.mu.Lock()
		for !p.closed && ctx.Err() == nil && (len(p.queue) > 0 || p.inFlight > 0) {
			p.idleCond.Wait()
		}
		p.mu.Unlock()
	}()

	select {
	case <-done:
		return ctx.Err()
	case <-ctx.Done():
		p.mu.Lock()
		p.idleCond.Broadcast()
		p.mu.Unlock()
		<-done
		return ctx.Err()
	}
}

// Close cancels all pending/active jobs and waits for background workers to exit.
func (p *Pool) Close() {
	p.rootCancel()

	p.mu.Lock()
	p.closed = true
	p.queue = nil
	for id, cancel := range p.jobCancels {
		cancel()
		delete(p.jobCancels, id)
	}
	p.cond.Broadcast()
	p.idleCond.Broadcast()
	p.mu.Unlock()

	p.wg.Wait()
}

func (p *Pool) workerLoop() {
	defer p.wg.Done()

	for {
		p.mu.Lock()
		for !p.closed && len(p.queue) == 0 {
			p.cond.Wait()
		}
		if p.closed {
			p.mu.Unlock()
			return
		}
		job := p.queue[0]
		p.queue = p.queue[1:]
		p.inFlight++
		p.mu.Unlock()

		p.processJob(job)

		p.mu.Lock()
		p.inFlight--
		delete(p.jobCancels, job.assetID)
		if len(p.queue) == 0 && p.inFlight == 0 {
			p.idleCond.Broadcast()
		}
		p.mu.Unlock()
	}
}

func (p *Pool) processJob(job poolJob) {
	if job.ctx.Err() != nil {
		return
	}

	var bins Binaries
	if p.opts.GetBinaries != nil {
		bins = p.opts.GetBinaries()
	}

	res, probeErr := p.opts.ProbeFunc(job.ctx, bins.FFprobe, job.filePath)
	if job.ctx.Err() != nil {
		return
	}

	if probeErr != nil {
		kind := ProbeErrExecFailed
		rawLog := probeErr.Error()
		if pErr, ok := errors.AsType[*ProbeError](probeErr); ok {
			kind = pErr.Kind
			if pErr.RawLog != "" {
				rawLog = pErr.RawLog
			}
		}

		p.mu.Lock()
		if a, ok := p.byID[job.assetID]; ok {
			a.Status = HealthError
			a.ErrKind = kind
			a.ErrDetail = probeErr.Error()
			a.RawLog = rawLog
			p.recomputeSpecMismatchLocked()
		}
		p.mu.Unlock()
		p.notifyChange()
		return
	}

	p.mu.Lock()
	if a, ok := p.byID[job.assetID]; ok {
		a.Probe = res
		a.Status = res.Health
		a.ErrKind = ""
		a.ErrDetail = ""
		a.RawLog = ""
		p.recomputeSpecMismatchLocked()
	}
	p.mu.Unlock()
	p.notifyChange()

	if p.opts.CacheDir == "" || p.opts.ThumbFunc == nil || bins.FFmpeg == "" {
		return
	}

	info, statErr := os.Stat(job.filePath)
	if statErr != nil {
		return
	}
	destPath := ThumbnailCachePath(p.opts.CacheDir, job.filePath, info.ModTime().Unix(), info.Size())
	thumbPath, thumbErr := p.opts.ThumbFunc(job.ctx, bins.FFmpeg, job.filePath, destPath, res.Duration)
	if thumbErr != nil || thumbPath == "" || job.ctx.Err() != nil {
		return
	}

	p.mu.Lock()
	updated := false
	if a, ok := p.byID[job.assetID]; ok {
		a.ThumbPath = thumbPath
		updated = true
	}
	p.mu.Unlock()

	if updated {
		p.notifyChange()
	}
}

func (p *Pool) recomputeSpecMismatchLocked() {
	var baseline *ProbeResult
	mismatch := false

	for _, a := range p.assets {
		if a.Status == HealthPending || a.Status == HealthError {
			continue
		}
		if baseline == nil {
			cp := a.Probe
			baseline = &cp
			continue
		}
		if SpecsDiffer(*baseline, a.Probe) {
			mismatch = true
			break
		}
	}

	for _, a := range p.assets {
		if a.Status == HealthPending || a.Status == HealthError {
			a.SpecMismatch = false
			continue
		}
		a.SpecMismatch = mismatch
	}
}

func (p *Pool) notifyChange() {
	if p.opts.OnChange != nil && p.rootCtx.Err() == nil {
		p.opts.OnChange()
	}
}

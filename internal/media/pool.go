package media

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tiny-cut/internal/applog"
)

// Asset represents an imported video item in the media pool.
type Asset struct {
	ID                string
	ImportOrder       uint64
	Path              string
	NormKey           string
	Name              string
	Status            HealthStatus
	Probe             ProbeResult
	SpecMismatch      bool
	NeedsUnify        bool
	ThumbPath         string
	ErrKind           ProbeErrorKind
	ErrDetail         string
	RawLog            string
	RefCount          int
	PreprocessedPath  string
	PreprocessMode    PreprocessMode
	PreprocessState   PreprocessState
	PreprocessPercent float64
	PreprocessEncoder string
	PreprocessErr     string
	PreprocessRawLog  string
}

// EffectivePath returns the preprocessed cache path if available, otherwise the original Path.
func (a Asset) EffectivePath() string {
	if a.PreprocessedPath != "" {
		return a.PreprocessedPath
	}
	return a.Path
}

// IsMissing reports whether the asset failed inspection because its source file is missing.
func (a Asset) IsMissing() bool {
	return a.Status == HealthError && a.ErrKind == ProbeErrFileNotFound
}

var (
	// ErrAssetNotFound indicates the target asset ID is not present in the pool.
	ErrAssetNotFound = errors.New("media asset not found")
	// ErrDuplicateAssetPath indicates another asset in the pool already references the target path.
	ErrDuplicateAssetPath = errors.New("media asset path already exists in pool")
	// ErrMissingAssetFile indicates the target file path does not exist or is a directory.
	ErrMissingAssetFile = errors.New("media file does not exist")
)

// ProjectAssetSpec describes a serialized project asset to restore into a Pool.
type ProjectAssetSpec struct {
	ID               string
	Path             string
	Name             string
	Duration         time.Duration
	PreprocessedPath string
	PreprocessMode   PreprocessMode
}

// ImportSummary reports the outcome of adding raw files or directories to the pool.
type ImportSummary struct {
	Added            int
	SkippedDuplicate int
	IgnoredNonVideo  int
	AddedIDs         []string
}

// PreprocessSummary aggregates asset convertibility and active preprocessing queue progress.
type PreprocessSummary struct {
	NeedsRemux     int
	NeedsTranscode int
	NeedsUnify     int
	Queued         int
	Running        int
	Completed      int
	BatchTotal     int
	CurrentPercent float64
	OverallPercent float64
}

// AssetPreprocessProgress captures live aggregated preprocessing progress for a target asset subset.
type AssetPreprocessProgress struct {
	Total     int
	Completed int
	Running   int
	Queued    int
	Processed time.Duration
	TotalDur  time.Duration
	Speed     float64
	Percent   float64 // 0..100, or -1 if indeterminate
	Encoder   string
}

// PoolOptions configures a concurrent media inspection and preprocessing Pool.
type PoolOptions struct {
	CacheDir          string
	Workers           int
	PreprocessWorkers int
	AutoRemux         bool
	GetBinaries       func() Binaries
	ProbeFunc         func(ctx context.Context, ffprobePath, filePath string) (ProbeResult, error)
	ThumbFunc         func(ctx context.Context, ffmpegPath, videoPath, destPath string, duration time.Duration) (string, error)
	PreprocessFunc    func(ctx context.Context, req PreprocessRequest, onProgress func(PreprocessProgress)) (PreprocessResult, error)
	DetectEncoders    func(ctx context.Context, ffmpegPath string) []string
	OnAssetProbed     func(asset Asset)
	OnSourceReplaced  func(assetID, effectivePath string)
	OnChange          func()
}

type poolJob struct {
	assetID              string
	filePath             string
	hintPreprocessedPath string
	hintPreprocessMode   PreprocessMode
	ctx                  context.Context
}

type preprocessJob struct {
	jobID     uint64
	assetID   string
	inputPath string
	mode      PreprocessMode
	source    ProbeResult
	target    TargetSpec
	ctx       context.Context
}

type prepCancelEntry struct {
	jobID  uint64
	cancel context.CancelFunc
}

// Pool manages imported media assets, background ffprobe/thumbnail inspection,
// and bounded background preprocessing (remuxing and CFR transcoding).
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

	prepCond        *sync.Cond
	prepIdleCond    *sync.Cond
	prepEventCond   *sync.Cond
	prepQueue       []preprocessJob
	prepCancels     map[string]prepCancelEntry
	prepLive        map[string]PreprocessProgress
	prepInFlight    int
	prepBatchTotal  int
	prepBatchDone   int
	cachedEncFFmpeg string
	cachedEncoders  []string
	targetFPS       int

	obsAssetProbed    func(asset Asset)
	obsSourceReplaced func(assetID, effectivePath string)

	nextSeq   atomic.Uint64
	nextOrder uint64
	wg        sync.WaitGroup
	prepWg    sync.WaitGroup
}

// NewPool creates and starts a background media inspection and preprocessing Pool.
func NewPool(opts PoolOptions) *Pool {
	if opts.Workers <= 0 {
		opts.Workers = min(max(runtime.NumCPU(), 2), 4)
	}
	if opts.PreprocessWorkers <= 0 {
		opts.PreprocessWorkers = 1
	}
	if opts.ProbeFunc == nil {
		opts.ProbeFunc = ProbeFile
	}
	if opts.ThumbFunc == nil {
		opts.ThumbFunc = ExtractThumbnail
	}
	if opts.PreprocessFunc == nil {
		opts.PreprocessFunc = RunPreprocess
	}
	if opts.DetectEncoders == nil {
		opts.DetectEncoders = DetectAvailableEncoders
	}

	rootCtx, rootCancel := context.WithCancel(context.Background())
	p := &Pool{
		opts:        opts,
		rootCtx:     rootCtx,
		rootCancel:  rootCancel,
		byID:        make(map[string]*Asset),
		byKey:       make(map[string]*Asset),
		jobCancels:  make(map[string]context.CancelFunc),
		prepCancels: make(map[string]prepCancelEntry),
		prepLive:    make(map[string]PreprocessProgress),
	}
	p.cond = sync.NewCond(&p.mu)
	p.idleCond = sync.NewCond(&p.mu)
	p.prepCond = sync.NewCond(&p.mu)
	p.prepIdleCond = sync.NewCond(&p.mu)
	p.prepEventCond = sync.NewCond(&p.mu)
	for range opts.Workers {
		p.wg.Add(1)
		go p.workerLoop()
	}
	for range opts.PreprocessWorkers {
		p.prepWg.Add(1)
		go p.preprocessLoop()
	}

	return p
}

// AddPaths scans rawInputs for video files, deduplicates against existing pool entries,
// prepends newly imported assets in drag-in order (newest first), and enqueues background inspection.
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

	addedAssets := make([]*Asset, 0, len(collected))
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
		p.byID[id] = asset
		p.byKey[key] = asset
		p.jobCancels[id] = jobCancel
		p.queue = append(p.queue, poolJob{
			assetID:  id,
			filePath: filePath,
			ctx:      jobCtx,
		})

		addedAssets = append(addedAssets, asset)
		summary.Added++
		summary.AddedIDs = append(summary.AddedIDs, id)
	}

	if summary.Added > 0 {
		// Assign descending ImportOrder within this batch so the batch keeps its
		// drag-in order while placing the newest batch ahead of all prior assets.
		base := p.nextOrder
		n := len(addedAssets)
		p.nextOrder += uint64(n)
		for i, asset := range addedAssets {
			asset.ImportOrder = base + uint64(n-i)
		}
		p.assets = append(p.assets, addedAssets...)
		p.sortAssetsLocked()
		p.cond.Broadcast()
	}
	p.mu.Unlock()

	if summary.Added > 0 {
		p.notifyChange()
	}
	return summary
}

func (p *Pool) sortAssetsLocked() {
	slices.SortFunc(p.assets, func(a, b *Asset) int {
		if a.ImportOrder != b.ImportOrder {
			if a.ImportOrder > b.ImportOrder {
				return -1
			}
			return 1
		}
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

// EffectivePath returns the active playback/editing path for assetID.
func (p *Pool) EffectivePath(assetID string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.byID[assetID]
	if !ok {
		return "", false
	}
	return a.EffectivePath(), true
}

// AssetPreviewInfo returns the hot playback metadata for assetID without cloning Probe.Reasons.
func (p *Pool) AssetPreviewInfo(assetID string) (effPath string, duration time.Duration, fps float64, hasAudio, missing, eligible bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.byID[assetID]
	if !ok {
		return "", 0, 0, false, true, false
	}
	missing = a.IsMissing()
	duration = a.Probe.Duration
	hasAudio = a.Probe.HasAudio
	fps = EffectiveFPS(a.Probe)
	eligible = a.Status != HealthPending && a.Status != HealthError && duration > 0
	effPath = a.EffectivePath()
	return effPath, duration, fps, hasAudio, missing, eligible
}

// ActiveCachePaths returns all thumbnail and preprocessed cache paths currently referenced by pool assets.
func (p *Pool) ActiveCachePaths() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	paths := make([]string, 0, len(p.assets)*2)
	for _, a := range p.assets {
		if a.ThumbPath != "" {
			paths = append(paths, a.ThumbPath)
		}
		if a.PreprocessedPath != "" {
			paths = append(paths, a.PreprocessedPath)
		}
	}
	return paths
}

// HasSpecMismatch reports whether healthy assets in the pool have mixed specs
// or differ from the project target frame rate.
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

// TargetFPS returns the active project target frame rate (0 = Auto, or 24/30/60).
func (p *Pool) TargetFPS() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.targetFPS
}

// SetTargetFPS sets the shared project target frame rate (Auto, 24, 30, 60),
// recomputes asset unification flags, and notifies listeners if changed.
func (p *Pool) SetTargetFPS(fps int) {
	norm := NormalizeTargetFPS(fps)
	p.mu.Lock()
	if p.closed || p.targetFPS == norm {
		p.mu.Unlock()
		return
	}
	p.targetFPS = norm
	p.recomputeSpecMismatchLocked()
	p.mu.Unlock()
	p.notifyChange()
}

// PreprocessSummary returns aggregate counts and live progress for preprocessing.
func (p *Pool) PreprocessSummary() PreprocessSummary {
	p.mu.Lock()
	defer p.mu.Unlock()

	var sum PreprocessSummary
	var runningSum float64
	var indeterminateRunning int
	for _, a := range p.assets {
		switch a.PreprocessState {
		case PreprocessQueued:
			sum.Queued++
		case PreprocessRunning:
			sum.Running++
			if a.PreprocessPercent < 0 {
				indeterminateRunning++
			} else {
				runningSum += a.PreprocessPercent
			}
		default:
			switch a.Status {
			case HealthRemux:
				sum.NeedsRemux++
			case HealthTranscode:
				sum.NeedsTranscode++
			case HealthNative:
				if a.NeedsUnify {
					sum.NeedsUnify++
				}
			}
		}
	}

	if sum.Queued > 0 || sum.Running > 0 {
		sum.Completed = p.prepBatchDone
		sum.BatchTotal = max(p.prepBatchTotal, sum.Completed+sum.Running+sum.Queued)
		if sum.Running > 0 {
			if indeterminateRunning == sum.Running {
				sum.CurrentPercent = -1
			} else {
				sum.CurrentPercent = min(max(runningSum/float64(sum.Running), 0), 100)
			}
		}
		if sum.BatchTotal > 0 {
			if indeterminateRunning == sum.Running && sum.Completed == 0 && sum.Running > 0 {
				sum.OverallPercent = -1
			} else {
				sum.OverallPercent = min(max((float64(sum.Completed)*100+runningSum)/float64(sum.BatchTotal), 0), 100)
			}
		}
	}
	return sum
}

// PreprocessAsset enqueues preprocessing for a single asset based on its health status
// and returns true if a job was queued.
func (p *Pool) PreprocessAsset(assetID string) bool {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return false
	}
	a, ok := p.byID[assetID]
	if !ok || a.PreprocessState == PreprocessQueued || a.PreprocessState == PreprocessRunning {
		p.mu.Unlock()
		return false
	}

	baseline := p.baselineProbeLocked()
	mode, target, eligible := p.singleAssetPreprocessPlanLocked(a, baseline)
	if !eligible {
		p.mu.Unlock()
		return false
	}

	p.enqueuePreprocessLocked(a, mode, target)
	p.mu.Unlock()

	p.notifyChange()
	return true
}

// PreprocessAll enqueues preprocessing for all assets that need remuxing, CFR transcoding,
// or spec unification, returning the number of newly queued jobs.
func (p *Pool) PreprocessAll() int {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0
	}

	baseline := p.baselineProbeLocked()
	baselineTarget := p.targetSpecFromProbeLocked(baseline)
	hasMismatch := false
	for _, a := range p.assets {
		if a.SpecMismatch {
			hasMismatch = true
			break
		}
	}

	queued := 0
	for _, a := range p.assets {
		if a.PreprocessState == PreprocessQueued || a.PreprocessState == PreprocessRunning {
			continue
		}

		var mode PreprocessMode
		var target TargetSpec
		switch a.Status {
		case HealthRemux:
			if (hasMismatch && baseline != nil && SpecsDiffer(*baseline, a.Probe)) || p.fpsDiffersFromTargetLocked(a.Probe) {
				mode = PreprocessTranscode
				target = p.targetForAssetLocked(a, baseline, baselineTarget)
			} else {
				mode = PreprocessRemux
			}
		case HealthTranscode:
			mode = PreprocessTranscode
			if hasMismatch && baseline != nil {
				target = baselineTarget
			} else {
				target = p.targetSpecFromProbeLocked(&a.Probe)
			}
		case HealthNative:
			if a.NeedsUnify {
				mode = PreprocessTranscode
				target = p.targetForAssetLocked(a, baseline, baselineTarget)
			}
		}

		if mode == PreprocessNone {
			continue
		}
		p.enqueuePreprocessLocked(a, mode, target)
		queued++
	}
	p.mu.Unlock()

	if queued > 0 {
		p.notifyChange()
	}
	return queued
}

// CancelPreprocess cancels a queued or running preprocessing job for assetID.
func (p *Pool) CancelPreprocess(assetID string) bool {
	p.mu.Lock()
	a, ok := p.byID[assetID]
	if !ok {
		p.mu.Unlock()
		return false
	}
	entry, hasCancel := p.prepCancels[assetID]
	wasQueued := a.PreprocessState == PreprocessQueued
	wasRunning := a.PreprocessState == PreprocessRunning
	if !hasCancel && !wasQueued && !wasRunning {
		p.mu.Unlock()
		return false
	}

	delete(p.prepCancels, assetID)
	if wasQueued {
		filtered := p.prepQueue[:0]
		for _, job := range p.prepQueue {
			if job.assetID != assetID {
				filtered = append(filtered, job)
			}
		}
		p.prepQueue = filtered
	}
	if p.prepBatchTotal > p.prepBatchDone {
		p.prepBatchTotal--
	}

	delete(p.prepLive, assetID)
	resetAssetPreprocessIdleLocked(a)
	if len(p.prepQueue) == 0 && p.prepInFlight == 0 {
		p.prepBatchTotal = 0
		p.prepBatchDone = 0
		p.prepIdleCond.Broadcast()
	}
	p.prepEventCond.Broadcast()
	p.mu.Unlock()

	if entry.cancel != nil {
		entry.cancel()
	}
	p.notifyChange()
	return true
}

// CancelAllPreprocess cancels all queued and running preprocessing jobs.
func (p *Pool) CancelAllPreprocess() int {
	p.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(p.prepCancels))
	for id, entry := range p.prepCancels {
		cancels = append(cancels, entry.cancel)
		delete(p.prepCancels, id)
	}
	canceled := 0
	for _, a := range p.assets {
		if a.PreprocessState == PreprocessQueued || a.PreprocessState == PreprocessRunning {
			resetAssetPreprocessIdleLocked(a)
			canceled++
		}
	}
	p.prepQueue = nil
	clear(p.prepLive)
	p.prepBatchTotal = 0
	p.prepBatchDone = 0
	p.prepIdleCond.Broadcast()
	p.prepEventCond.Broadcast()
	p.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	if canceled > 0 {
		p.notifyChange()
	}
	return canceled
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
	return len(p.RemoveReturning(ids))
}

// RemoveReturning deletes the specified asset IDs from the pool, canceling any pending work,
// and returns value copies of the removed assets in their original display order.
func (p *Pool) RemoveReturning(ids []string) []Asset {
	if len(ids) == 0 {
		return nil
	}
	target := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		target[id] = struct{}{}
	}

	p.mu.Lock()
	var cancels []context.CancelFunc
	kept := make([]*Asset, 0, len(p.assets))
	var removed []Asset

	for _, a := range p.assets {
		if _, drop := target[a.ID]; drop {
			cp := *a
			if len(a.Probe.Reasons) > 0 {
				cp.Probe.Reasons = append([]HealthReason(nil), a.Probe.Reasons...)
			}
			if cp.PreprocessState == PreprocessQueued || cp.PreprocessState == PreprocessRunning {
				cp.PreprocessState = PreprocessIdle
				cp.PreprocessPercent = 0
			}
			removed = append(removed, cp)

			delete(p.byID, a.ID)
			delete(p.byKey, a.NormKey)
			if cancel, ok := p.jobCancels[a.ID]; ok {
				cancels = append(cancels, cancel)
				delete(p.jobCancels, a.ID)
			}
			if entry, ok := p.prepCancels[a.ID]; ok {
				cancels = append(cancels, entry.cancel)
				delete(p.prepCancels, a.ID)
			}
			delete(p.prepLive, a.ID)
			if (a.PreprocessState == PreprocessQueued || a.PreprocessState == PreprocessRunning) && p.prepBatchTotal > p.prepBatchDone {
				p.prepBatchTotal--
			}
			continue
		}
		kept = append(kept, a)
	}

	if len(removed) > 0 {
		p.assets = kept
		filteredQ := p.queue[:0]
		for _, job := range p.queue {
			if _, drop := target[job.assetID]; !drop {
				filteredQ = append(filteredQ, job)
			}
		}
		p.queue = filteredQ

		filteredPrepQ := p.prepQueue[:0]
		for _, job := range p.prepQueue {
			if _, drop := target[job.assetID]; !drop {
				filteredPrepQ = append(filteredPrepQ, job)
			}
		}
		p.prepQueue = filteredPrepQ

		p.recomputeSpecMismatchLocked()
		p.idleCond.Broadcast()
		p.prepIdleCond.Broadcast()
		p.prepEventCond.Broadcast()
	}
	p.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	if len(removed) > 0 {
		p.notifyChange()
	}
	return removed
}

// Restore re-inserts previously removed assets into the pool, preserving their IDs, metadata,
// and original import order, and re-enqueuing any HealthPending assets for inspection.
func (p *Pool) Restore(assets []Asset) int {
	p.mu.Lock()
	if p.closed || len(assets) == 0 {
		p.mu.Unlock()
		return 0
	}

	restored := 0
	needBroadcast := false
	for _, a := range assets {
		if a.ID == "" {
			continue
		}
		if _, exists := p.byID[a.ID]; exists {
			continue
		}
		if a.NormKey == "" && a.Path != "" {
			a.NormKey = NormalizePathKey(a.Path)
		}
		if a.NormKey != "" {
			if _, exists := p.byKey[a.NormKey]; exists {
				continue
			}
		}

		if after, ok := strings.CutPrefix(a.ID, "asset-"); ok {
			if n, err := strconv.ParseUint(after, 10, 64); err == nil {
				for {
					cur := p.nextSeq.Load()
					if cur >= n || p.nextSeq.CompareAndSwap(cur, n) {
						break
					}
				}
			}
		}

		cp := a
		if cp.ImportOrder == 0 {
			p.nextOrder++
			cp.ImportOrder = p.nextOrder
		} else if cp.ImportOrder > p.nextOrder {
			p.nextOrder = cp.ImportOrder
		}
		if len(a.Probe.Reasons) > 0 {
			cp.Probe.Reasons = append([]HealthReason(nil), a.Probe.Reasons...)
		}
		if cp.PreprocessState == PreprocessQueued || cp.PreprocessState == PreprocessRunning {
			cp.PreprocessState = PreprocessIdle
			cp.PreprocessPercent = 0
		}

		p.assets = append(p.assets, &cp)
		p.byID[cp.ID] = &cp
		if cp.NormKey != "" {
			p.byKey[cp.NormKey] = &cp
		}

		if cp.Status == HealthPending {
			jobCtx, jobCancel := context.WithCancel(p.rootCtx)
			p.jobCancels[cp.ID] = jobCancel
			p.queue = append(p.queue, poolJob{
				assetID:  cp.ID,
				filePath: cp.Path,
				ctx:      jobCtx,
			})
			needBroadcast = true
		}
		restored++
	}

	if restored > 0 {
		p.sortAssetsLocked()
		p.recomputeSpecMismatchLocked()
		if needBroadcast {
			p.cond.Broadcast()
		}
	}
	p.mu.Unlock()

	if restored > 0 {
		p.notifyChange()
	}
	return restored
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

// SetProjectObserver registers additional callbacks for asset probe completion and
// preprocessed source replacement (used by the shell to persist project state).
func (p *Pool) SetProjectObserver(onProbed func(asset Asset), onSourceReplaced func(assetID, effectivePath string)) {
	p.mu.Lock()
	p.obsAssetProbed = onProbed
	p.obsSourceReplaced = onSourceReplaced
	p.mu.Unlock()
}

// Clear cancels active work and resets the pool to an empty state.
func (p *Pool) Clear() {
	p.ReplaceWithProject(nil, TargetFPSAuto)
}

// ReplaceWithProject replaces the pool contents with saved project asset specs,
// marking missing source files immediately without dropping them and queuing available
// files for background inspection/cache verification.
func (p *Pool) ReplaceWithProject(specs []ProjectAssetSpec, targetFPS int) (missingCount int) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0
	}

	cancels := make([]context.CancelFunc, 0, len(p.jobCancels)+len(p.prepCancels))
	for id, cancel := range p.jobCancels {
		cancels = append(cancels, cancel)
		delete(p.jobCancels, id)
	}
	for id, entry := range p.prepCancels {
		cancels = append(cancels, entry.cancel)
		delete(p.prepCancels, id)
	}

	p.assets = nil
	clear(p.byID)
	clear(p.byKey)
	p.queue = nil
	p.prepQueue = nil
	p.prepBatchTotal = 0
	p.prepBatchDone = 0
	p.targetFPS = NormalizeTargetFPS(targetFPS)
	p.nextOrder = uint64(len(specs))

	needBroadcast := false
	for i, spec := range specs {
		order := uint64(len(specs) - i)
		id := strings.TrimSpace(spec.ID)
		rawPath := strings.TrimSpace(spec.Path)
		if id == "" || rawPath == "" {
			continue
		}
		if _, dup := p.byID[id]; dup {
			continue
		}
		cleaned := filepath.Clean(rawPath)
		key := NormalizePathKey(cleaned)
		if _, dup := p.byKey[key]; dup {
			continue
		}

		if after, ok := strings.CutPrefix(id, "asset-"); ok {
			if n, err := strconv.ParseUint(after, 10, 64); err == nil {
				for {
					cur := p.nextSeq.Load()
					if cur >= n || p.nextSeq.CompareAndSwap(cur, n) {
						break
					}
				}
			}
		}

		name := strings.TrimSpace(spec.Name)
		if name == "" {
			name = filepath.Base(cleaned)
		}

		var prepPath string
		var prepMode PreprocessMode
		if hint := strings.TrimSpace(spec.PreprocessedPath); hint != "" {
			if st, err := os.Stat(hint); err == nil && !st.IsDir() && st.Size() > 0 {
				prepPath = filepath.Clean(hint)
				prepMode = spec.PreprocessMode
			}
		}

		info, statErr := os.Stat(cleaned)
		if statErr != nil || info.IsDir() {
			missingCount++
			asset := &Asset{
				ID:          id,
				ImportOrder: order,
				Path:        cleaned,
				NormKey:     key,
				Name:        name,
				Status:      HealthError,
				ErrKind:     ProbeErrFileNotFound,
				ErrDetail: func() string {
					if statErr != nil {
						return statErr.Error()
					}
					return "path is a directory"
				}(),
				Probe: ProbeResult{
					Duration: max(spec.Duration, 0),
				},
			}
			p.assets = append(p.assets, asset)
			p.byID[id] = asset
			p.byKey[key] = asset
			continue
		}

		jobCtx, jobCancel := context.WithCancel(p.rootCtx)
		asset := &Asset{
			ID:               id,
			ImportOrder:      order,
			Path:             cleaned,
			NormKey:          key,
			Name:             name,
			Status:           HealthPending,
			PreprocessedPath: prepPath,
			PreprocessMode:   prepMode,
			Probe: ProbeResult{
				Duration: max(spec.Duration, 0),
			},
		}
		p.assets = append(p.assets, asset)
		p.byID[id] = asset
		p.byKey[key] = asset
		p.jobCancels[id] = jobCancel
		p.queue = append(p.queue, poolJob{
			assetID:              id,
			filePath:             cleaned,
			hintPreprocessedPath: prepPath,
			hintPreprocessMode:   prepMode,
			ctx:                  jobCtx,
		})
		needBroadcast = true
	}

	p.sortAssetsLocked()
	p.recomputeSpecMismatchLocked()
	if needBroadcast {
		p.cond.Broadcast()
	}
	p.idleCond.Broadcast()
	p.prepIdleCond.Broadcast()
	p.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	p.notifyChange()
	return missingCount
}

// RelocateAsset updates an existing asset's source path to newPath, resets stale errors/cache,
// and queues fresh background inspection.
func (p *Pool) RelocateAsset(assetID, newPath string) (Asset, error) {
	trimmed := strings.TrimSpace(newPath)
	info, statErr := os.Stat(trimmed)
	if statErr != nil || info.IsDir() {
		return Asset{}, fmt.Errorf("%w: %q", ErrMissingAssetFile, trimmed)
	}

	cleaned := filepath.Clean(trimmed)
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	newKey := NormalizePathKey(cleaned)

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return Asset{}, errors.New("media pool is closed")
	}
	a, ok := p.byID[assetID]
	if !ok {
		p.mu.Unlock()
		return Asset{}, fmt.Errorf("%w: %q", ErrAssetNotFound, assetID)
	}
	if existing, dup := p.byKey[newKey]; dup && existing.ID != assetID {
		p.mu.Unlock()
		return Asset{}, fmt.Errorf("%w: %q", ErrDuplicateAssetPath, cleaned)
	}

	var cancels []context.CancelFunc
	if cancel, hasJob := p.jobCancels[assetID]; hasJob {
		cancels = append(cancels, cancel)
		delete(p.jobCancels, assetID)
	}
	if entry, hasPrep := p.prepCancels[assetID]; hasPrep {
		cancels = append(cancels, entry.cancel)
		delete(p.prepCancels, assetID)
		if (a.PreprocessState == PreprocessQueued || a.PreprocessState == PreprocessRunning) && p.prepBatchTotal > p.prepBatchDone {
			p.prepBatchTotal--
		}
	}

	filteredQ := p.queue[:0]
	for _, job := range p.queue {
		if job.assetID != assetID {
			filteredQ = append(filteredQ, job)
		}
	}
	p.queue = filteredQ

	filteredPrepQ := p.prepQueue[:0]
	for _, job := range p.prepQueue {
		if job.assetID != assetID {
			filteredPrepQ = append(filteredPrepQ, job)
		}
	}
	p.prepQueue = filteredPrepQ

	if a.NormKey != "" {
		delete(p.byKey, a.NormKey)
	}
	a.Path = cleaned
	a.NormKey = newKey
	a.Name = filepath.Base(cleaned)
	a.Status = HealthPending
	a.Probe = ProbeResult{}
	a.SpecMismatch = false
	a.NeedsUnify = false
	a.ThumbPath = ""
	a.ErrKind = ""
	a.ErrDetail = ""
	a.RawLog = ""
	a.PreprocessedPath = ""
	a.PreprocessMode = PreprocessNone
	a.PreprocessState = PreprocessIdle
	a.PreprocessPercent = 0
	a.PreprocessEncoder = ""
	a.PreprocessErr = ""
	a.PreprocessRawLog = ""
	p.byKey[newKey] = a

	jobCtx, jobCancel := context.WithCancel(p.rootCtx)
	p.jobCancels[assetID] = jobCancel
	p.queue = append(p.queue, poolJob{
		assetID:  assetID,
		filePath: cleaned,
		ctx:      jobCtx,
	})
	p.sortAssetsLocked()
	p.recomputeSpecMismatchLocked()
	p.cond.Broadcast()
	cp := *a
	p.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	p.notifyChange()
	return cp, nil
}

// WaitIdle blocks until all queued and in-flight inspection jobs finish or ctx is canceled.
func (p *Pool) WaitIdle(ctx context.Context) error {
	return p.waitCondIdle(ctx, p.idleCond, func() bool {
		return len(p.queue) > 0 || p.inFlight > 0
	})
}

// WaitPreprocessIdle blocks until all queued and in-flight preprocessing jobs finish or ctx is canceled.
func (p *Pool) WaitPreprocessIdle(ctx context.Context) error {
	return p.waitCondIdle(ctx, p.prepIdleCond, func() bool {
		return len(p.prepQueue) > 0 || p.prepInFlight > 0
	})
}

type trackedPrepAsset struct {
	id  string
	dur time.Duration
}

// ActivePreprocessAssets returns the deduplicated subset of assetIDs currently queued or running preprocessing,
// along with whether any of them requires transcoding (vs remux-only).
func (p *Pool) ActivePreprocessAssets(assetIDs []string) (activeIDs []string, hasTranscode bool) {
	if len(assetIDs) == 0 {
		return nil, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	seen := make(map[string]struct{}, len(assetIDs))
	for _, id := range assetIDs {
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		a, ok := p.byID[id]
		if !ok || (a.PreprocessState != PreprocessQueued && a.PreprocessState != PreprocessRunning) {
			continue
		}
		activeIDs = append(activeIDs, id)
		if a.PreprocessMode != PreprocessRemux {
			hasTranscode = true
		}
	}
	return activeIDs, hasTranscode
}

// WaitAssetsPreprocess waits until all currently queued/running preprocessing jobs among assetIDs finish
// (or are canceled/removed), streaming live aggregated progress to onProgress until completion or ctx cancellation.
func (p *Pool) WaitAssetsPreprocess(ctx context.Context, assetIDs []string, onProgress func(AssetPreprocessProgress)) error {
	if len(assetIDs) == 0 {
		return nil
	}
	p.mu.Lock()
	seen := make(map[string]struct{}, len(assetIDs))
	tracked := make([]trackedPrepAsset, 0, len(assetIDs))
	for _, id := range assetIDs {
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		if a, ok := p.byID[id]; ok && (a.PreprocessState == PreprocessQueued || a.PreprocessState == PreprocessRunning) {
			tracked = append(tracked, trackedPrepAsset{id: id, dur: max(a.Probe.Duration, 0)})
		}
	}
	if len(tracked) == 0 {
		p.mu.Unlock()
		return nil
	}

	stopWake := context.AfterFunc(ctx, func() {
		p.mu.Lock()
		p.prepEventCond.Broadcast()
		p.mu.Unlock()
	})
	defer stopWake()

	for {
		if ctx.Err() != nil {
			p.mu.Unlock()
			return ctx.Err()
		}
		agg := p.aggregateAssetsPreprocessLocked(tracked)
		done := p.closed || (agg.Running == 0 && agg.Queued == 0)
		p.mu.Unlock()

		if onProgress != nil {
			onProgress(agg)
		}
		if done {
			return ctx.Err()
		}

		p.mu.Lock()
		if ctx.Err() != nil {
			p.mu.Unlock()
			return ctx.Err()
		}
		if !p.closed && p.anyAssetPrepPendingLocked(tracked) {
			p.prepEventCond.Wait()
		}
	}
}

func (p *Pool) anyAssetPrepPendingLocked(tracked []trackedPrepAsset) bool {
	for _, t := range tracked {
		if a, ok := p.byID[t.id]; ok && (a.PreprocessState == PreprocessQueued || a.PreprocessState == PreprocessRunning) {
			return true
		}
	}
	return false
}

func (p *Pool) aggregateAssetsPreprocessLocked(tracked []trackedPrepAsset) AssetPreprocessProgress {
	agg := AssetPreprocessProgress{Total: len(tracked)}
	var totalWeight, doneWeight float64
	var indeterminateRunning int
	for _, t := range tracked {
		w := t.dur.Seconds()
		if w <= 0 {
			w = 1
		}
		totalWeight += w
		agg.TotalDur += t.dur

		a, ok := p.byID[t.id]
		if !ok || (a.PreprocessState != PreprocessQueued && a.PreprocessState != PreprocessRunning) {
			agg.Completed++
			doneWeight += w
			agg.Processed += t.dur
			continue
		}
		switch a.PreprocessState {
		case PreprocessQueued:
			agg.Queued++
		case PreprocessRunning:
			agg.Running++
			if live, hasLive := p.prepLive[t.id]; hasLive {
				if live.Processed > 0 {
					if t.dur > 0 {
						agg.Processed += min(live.Processed, t.dur)
					} else {
						agg.Processed += live.Processed
					}
				}
				if live.Speed > 0 {
					agg.Speed = live.Speed
				}
			} else if t.dur > 0 && a.PreprocessPercent > 0 {
				agg.Processed += time.Duration(float64(t.dur) * min(max(a.PreprocessPercent, 0), 100) / 100)
			}
			if a.PreprocessPercent < 0 {
				indeterminateRunning++
			} else {
				doneWeight += w * min(max(a.PreprocessPercent, 0), 100) / 100
			}
			if agg.Encoder == "" {
				if a.PreprocessEncoder != "" {
					agg.Encoder = a.PreprocessEncoder
				} else if a.PreprocessMode == PreprocessRemux {
					agg.Encoder = "copy"
				}
			}
		}
	}
	if agg.Running > 0 && indeterminateRunning == agg.Running && agg.Completed == 0 {
		agg.Percent = -1
	} else if totalWeight > 0 {
		agg.Percent = min(max((doneWeight/totalWeight)*100, 0), 100)
	}
	return agg
}

func (p *Pool) waitCondIdle(ctx context.Context, cond *sync.Cond, isBusy func() bool) error {
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.mu.Lock()
		for !p.closed && ctx.Err() == nil && isBusy() {
			cond.Wait()
		}
		p.mu.Unlock()
	}()

	select {
	case <-done:
		return ctx.Err()
	case <-ctx.Done():
		p.mu.Lock()
		cond.Broadcast()
		p.mu.Unlock()
		<-done
		return ctx.Err()
	}
}

// Close cancels all pending/active inspection and preprocessing jobs and waits for workers to exit.
func (p *Pool) Close() {
	p.rootCancel()

	p.mu.Lock()
	p.closed = true
	p.queue = nil
	p.prepQueue = nil
	for id, cancel := range p.jobCancels {
		cancel()
		delete(p.jobCancels, id)
	}
	for id, entry := range p.prepCancels {
		entry.cancel()
		delete(p.prepCancels, id)
	}
	clear(p.prepLive)
	p.cond.Broadcast()
	p.idleCond.Broadcast()
	p.prepCond.Broadcast()
	p.prepIdleCond.Broadcast()
	p.prepEventCond.Broadcast()
	p.mu.Unlock()

	p.wg.Wait()
	p.prepWg.Wait()
}

func (p *Pool) workerLoop() {
	defer p.wg.Done()
	defer applog.Recover("media.probe_worker")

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

func (p *Pool) preprocessLoop() {
	defer p.prepWg.Done()
	defer applog.Recover("media.preprocess_worker")

	for {
		p.mu.Lock()
		for !p.closed && len(p.prepQueue) == 0 {
			p.prepCond.Wait()
		}
		if p.closed {
			p.mu.Unlock()
			return
		}
		job := p.prepQueue[0]
		p.prepQueue = p.prepQueue[1:]
		p.prepInFlight++
		p.mu.Unlock()

		p.processPreprocessJob(job)

		p.mu.Lock()
		p.prepInFlight--
		delete(p.prepLive, job.assetID)
		if entry, ok := p.prepCancels[job.assetID]; ok && entry.jobID == job.jobID {
			delete(p.prepCancels, job.assetID)
		}
		if len(p.prepQueue) == 0 && p.prepInFlight == 0 {
			p.prepBatchTotal = 0
			p.prepBatchDone = 0
			p.prepIdleCond.Broadcast()
		}
		p.prepEventCond.Broadcast()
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

		if kind == ProbeErrFileNotFound {
			applog.Warn("media file missing during probe", "path", job.filePath)
		} else {
			applog.Error("media probe failed", "path", job.filePath, "err_kind", string(kind), "err", probeErr, "raw_log", applog.TruncateTail(rawLog, 1024))
		}

		var probedCopy Asset
		var hasProbed bool
		p.mu.Lock()
		if a, ok := p.byID[job.assetID]; ok {
			a.Status = HealthError
			a.ErrKind = kind
			a.ErrDetail = probeErr.Error()
			a.RawLog = rawLog
			p.recomputeSpecMismatchLocked()
			probedCopy = copyAssetSnapshot(*a)
			hasProbed = true
		}
		p.mu.Unlock()
		if hasProbed {
			p.notifyAssetProbed(probedCopy)
		}
		p.notifyChange()
		return
	}

	info, statErr := os.Stat(job.filePath)
	var cachedPath string
	var cachedMode PreprocessMode
	var cachedProbe ProbeResult
	var cacheHit bool
	if statErr == nil && job.hintPreprocessedPath != "" {
		if st, err := os.Stat(job.hintPreprocessedPath); err == nil && !st.IsDir() && st.Size() > 0 {
			if hintedProbe, hErr := p.opts.ProbeFunc(job.ctx, bins.FFprobe, job.hintPreprocessedPath); hErr == nil {
				p.mu.Lock()
				targetFPS := p.targetFPS
				p.mu.Unlock()
				if hintedProbe.Health != HealthError && hintedProbe.Health != HealthTranscode && !fpsDiffersFromTarget(hintedProbe, targetFPS) {
					cachedPath = job.hintPreprocessedPath
					cachedMode = job.hintPreprocessMode
					if cachedMode == PreprocessNone {
						cachedMode = PreprocessTranscode
					}
					cachedProbe = hintedProbe
					cacheHit = true
				}
			}
			if job.ctx.Err() != nil {
				return
			}
		}
	}
	if !cacheHit && statErr == nil && p.opts.CacheDir != "" {
		cachedPath, cachedMode, cachedProbe, cacheHit = p.tryAttachExistingPreprocessCache(job.ctx, bins, job.filePath, info, res)
		if job.ctx.Err() != nil {
			return
		}
	}

	var probedCopy Asset
	var hasProbed bool
	p.mu.Lock()
	if a, ok := p.byID[job.assetID]; ok {
		if cacheHit {
			if cachedProbe.Health == "" || cachedProbe.Health == HealthPending {
				cachedProbe.Health = HealthNative
			}
			a.Probe = cachedProbe
			a.Status = cachedProbe.Health
			a.PreprocessedPath = cachedPath
			a.PreprocessMode = cachedMode
			a.PreprocessState = PreprocessDone
			a.PreprocessPercent = 100
			a.PreprocessEncoder = "cached"
			a.PreprocessErr = ""
			a.PreprocessRawLog = ""
		} else {
			a.Probe = res
			a.Status = res.Health
			a.PreprocessedPath = ""
			a.PreprocessMode = PreprocessNone
		}
		a.ErrKind = ""
		a.ErrDetail = ""
		a.RawLog = ""
		p.recomputeSpecMismatchLocked()
		if !cacheHit && p.opts.AutoRemux && p.opts.CacheDir != "" && strings.TrimSpace(bins.FFmpeg) != "" &&
			a.Status == HealthRemux && a.PreprocessState == PreprocessIdle {
			p.enqueuePreprocessLocked(a, PreprocessRemux, TargetSpec{})
		}
		probedCopy = copyAssetSnapshot(*a)
		hasProbed = true
	}
	p.mu.Unlock()
	if hasProbed {
		p.notifyAssetProbed(probedCopy)
	}
	p.notifyChange()

	if p.opts.CacheDir == "" || p.opts.ThumbFunc == nil || bins.FFmpeg == "" || statErr != nil {
		return
	}

	thumbSource := job.filePath
	if cacheHit {
		thumbSource = cachedPath
	}
	destPath := ThumbnailCachePath(p.opts.CacheDir, job.filePath, info.ModTime().Unix(), info.Size())
	thumbPath, thumbErr := p.opts.ThumbFunc(job.ctx, bins.FFmpeg, thumbSource, destPath, res.Duration)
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

type preprocessCandidate struct {
	mode   PreprocessMode
	target TargetSpec
}

func (p *Pool) tryAttachExistingPreprocessCache(
	ctx context.Context,
	bins Binaries,
	filePath string,
	info os.FileInfo,
	src ProbeResult,
) (string, PreprocessMode, ProbeResult, bool) {
	p.mu.Lock()
	baseline := p.baselineProbeLocked()
	targetFPS := p.targetFPS
	p.mu.Unlock()

	targetSpecFor := func(r *ProbeResult) TargetSpec {
		return targetSpecWithTargetFPS(r, targetFPS)
	}

	candidates := make([]preprocessCandidate, 0, 8)
	seen := make(map[preprocessCandidate]struct{}, 8)
	addCandidate := func(mode PreprocessMode, target TargetSpec) {
		cand := preprocessCandidate{
			mode: mode,
			target: TargetSpec{
				Width:  evenDimension(target.Width),
				Height: evenDimension(target.Height),
				FPS:    target.FPS,
			},
		}
		if mode == PreprocessRemux {
			cand.target = TargetSpec{}
		}
		if _, dup := seen[cand]; dup {
			return
		}
		seen[cand] = struct{}{}
		candidates = append(candidates, cand)
	}

	addSourceTranscodeCandidates := func() {
		addCandidate(PreprocessTranscode, targetSpecFor(&src))
		// Also probe standard CFR frame rates at the source dimensions in case this clip
		// was previously converted alongside a baseline clip of the same resolution.
		if src.Width > 0 && src.Height > 0 {
			if targetFPS == TargetFPSAuto && src.RealFrameRate >= 15 && src.RealFrameRate <= 120 {
				rCopy := src
				rCopy.AvgFrameRate = src.RealFrameRate
				addCandidate(PreprocessTranscode, TargetSpec{
					Width:  src.Width,
					Height: src.Height,
					FPS:    NormalizeCFRFrameRate(rCopy),
				})
			}
			for _, stdFPS := range []float64{30, 60, 24, 25, 50} {
				if targetFPS > 0 && math.Abs(stdFPS-float64(targetFPS)) > 0.5 {
					continue
				}
				addCandidate(PreprocessTranscode, TargetSpec{
					Width:  src.Width,
					Height: src.Height,
					FPS:    stdFPS,
				})
			}
		}
	}

	switch src.Health {
	case HealthRemux:
		if !fpsDiffersFromTarget(src, targetFPS) {
			addCandidate(PreprocessRemux, TargetSpec{})
		}
		if baseline != nil {
			addCandidate(PreprocessTranscode, targetSpecFor(baseline))
		}
		addSourceTranscodeCandidates()
	case HealthTranscode:
		addSourceTranscodeCandidates()
		if baseline != nil && SpecsDiffer(*baseline, src) {
			addCandidate(PreprocessTranscode, targetSpecFor(baseline))
		}
	case HealthNative:
		if baseline != nil && (SpecsDiffer(*baseline, src) || fpsDiffersFromTarget(src, targetFPS)) {
			addCandidate(PreprocessTranscode, targetSpecFor(baseline))
		} else if fpsDiffersFromTarget(src, targetFPS) {
			addCandidate(PreprocessTranscode, targetSpecFor(&src))
		}
	}

	if len(candidates) == 0 {
		return "", PreprocessNone, ProbeResult{}, false
	}

	absInput := filePath
	if abs, err := filepath.Abs(filePath); err == nil {
		absInput = abs
	}

	for _, cand := range candidates {
		if ctx.Err() != nil {
			return "", PreprocessNone, ProbeResult{}, false
		}
		candidatePath := PreprocessCachePath(p.opts.CacheDir, absInput, info.ModTime().Unix(), info.Size(), cand.mode, cand.target)
		st, err := os.Stat(candidatePath)
		if err != nil || st.IsDir() || st.Size() == 0 {
			continue
		}
		cachedProbe, probeErr := p.opts.ProbeFunc(ctx, bins.FFprobe, candidatePath)
		if probeErr != nil {
			if ctx.Err() == nil {
				removeFileWithRetry(candidatePath)
			}
			continue
		}
		if cachedProbe.Health == HealthError || cachedProbe.Health == HealthTranscode {
			continue
		}
		if fpsDiffersFromTarget(cachedProbe, targetFPS) {
			continue
		}
		return candidatePath, cand.mode, cachedProbe, true
	}

	return "", PreprocessNone, ProbeResult{}, false
}

func (p *Pool) processPreprocessJob(job preprocessJob) {
	if job.ctx.Err() != nil {
		return
	}

	p.mu.Lock()
	a, ok := p.byID[job.assetID]
	entry, hasEntry := p.prepCancels[job.assetID]
	if !ok || !hasEntry || entry.jobID != job.jobID || a.PreprocessState != PreprocessQueued {
		p.mu.Unlock()
		return
	}
	a.PreprocessState = PreprocessRunning
	if job.source.Duration <= 0 {
		a.PreprocessPercent = -1
	} else {
		a.PreprocessPercent = 0
	}
	if job.mode == PreprocessRemux {
		a.PreprocessEncoder = "copy"
	} else {
		a.PreprocessEncoder = ""
	}
	a.PreprocessErr = ""
	a.PreprocessRawLog = ""
	p.prepLive[job.assetID] = PreprocessProgress{Total: job.source.Duration, Percent: a.PreprocessPercent}
	p.prepEventCond.Broadcast()
	p.mu.Unlock()
	p.notifyChange()

	var bins Binaries
	if p.opts.GetBinaries != nil {
		bins = p.opts.GetBinaries()
	}

	var encoders []string
	if job.mode == PreprocessTranscode {
		encoders = p.resolveEncoders(job.ctx, bins.FFmpeg)
		if len(encoders) > 0 {
			p.mu.Lock()
			if curEntry, stillActive := p.prepCancels[job.assetID]; stillActive && curEntry.jobID == job.jobID {
				if asset, exists := p.byID[job.assetID]; exists && asset.PreprocessState == PreprocessRunning {
					asset.PreprocessEncoder = encoders[0]
					p.prepEventCond.Broadcast()
				}
			}
			p.mu.Unlock()
		}
	}

	req := PreprocessRequest{
		InputPath:  job.inputPath,
		CacheDir:   p.opts.CacheDir,
		Mode:       job.mode,
		Source:     job.source,
		Target:     job.target,
		FFmpegPath: bins.FFmpeg,
		Encoders:   encoders,
	}

	onProgress := func(prog PreprocessProgress) {
		if job.ctx.Err() != nil {
			return
		}
		p.mu.Lock()
		changed := false
		curEntry, stillActive := p.prepCancels[job.assetID]
		if asset, exists := p.byID[job.assetID]; exists && stillActive && curEntry.jobID == job.jobID && asset.PreprocessState == PreprocessRunning {
			prevLive := p.prepLive[job.assetID]
			p.prepLive[job.assetID] = prog
			if asset.PreprocessPercent != prog.Percent || prevLive.Processed != prog.Processed || prevLive.Speed != prog.Speed {
				asset.PreprocessPercent = prog.Percent
				changed = true
				p.prepEventCond.Broadcast()
			}
		}
		p.mu.Unlock()
		if changed {
			p.notifyChange()
		}
	}

	res, err := p.opts.PreprocessFunc(job.ctx, req, onProgress)
	if job.ctx.Err() != nil {
		return
	}

	var probed ProbeResult
	if err == nil {
		var probeErr error
		res, probed, probeErr = p.probePreprocessedOutput(job.ctx, bins.FFprobe, req, res, onProgress)
		if probeErr != nil {
			err = probeErr
		} else if req.Mode == PreprocessRemux && probed.Health == HealthTranscode {
			upgradeSource := mergeProbeFallback(probed, job.source)
			removeFileWithRetry(res.OutputPath)

			var upgradeTarget TargetSpec
			var active bool
			p.mu.Lock()
			curEntry, stillActive := p.prepCancels[job.assetID]
			if asset, exists := p.byID[job.assetID]; exists && stillActive && curEntry.jobID == job.jobID && asset.PreprocessState == PreprocessRunning {
				active = true
				baseline := p.baselineProbeLocked()
				if asset.SpecMismatch && baseline != nil {
					upgradeTarget = p.targetForAssetLocked(asset, baseline, p.targetSpecFromProbeLocked(baseline))
				} else {
					upgradeTarget = p.targetSpecFromProbeLocked(&upgradeSource)
				}
				asset.PreprocessMode = PreprocessTranscode
				if upgradeSource.Duration <= 0 {
					asset.PreprocessPercent = -1
				} else {
					asset.PreprocessPercent = 0
				}
			}
			p.mu.Unlock()
			if !active {
				return
			}
			p.notifyChange()

			encoders = p.resolveEncoders(job.ctx, bins.FFmpeg)
			req = PreprocessRequest{
				InputPath:  job.inputPath,
				CacheDir:   p.opts.CacheDir,
				Mode:       PreprocessTranscode,
				Source:     upgradeSource,
				Target:     upgradeTarget,
				FFmpegPath: bins.FFmpeg,
				Encoders:   encoders,
			}
			res, err = p.opts.PreprocessFunc(job.ctx, req, onProgress)
			if job.ctx.Err() != nil {
				return
			}
			if err == nil {
				res, probed, probeErr = p.probePreprocessedOutput(job.ctx, bins.FFprobe, req, res, onProgress)
				if probeErr != nil {
					err = probeErr
				}
			}
		}
		if err == nil {
			switch probed.Health {
			case HealthError:
				err = errors.New("preprocessed output failed video validation")
			case HealthTranscode:
				err = errors.New("preprocessed output still requires transcoding")
			}
		}
	}

	if job.ctx.Err() != nil {
		return
	}

	if err != nil {
		rawLog := err.Error()
		usedEnc := ""
		if pErr, ok := errors.AsType[*PreprocessError](err); ok {
			usedEnc = pErr.Encoder
			if pErr.RawLog != "" {
				rawLog = pErr.RawLog
			}
		} else if prErr, ok := errors.AsType[*ProbeError](err); ok && prErr.RawLog != "" {
			rawLog = prErr.RawLog
		}
		applog.Error("media preprocess failed",
			"path", job.inputPath,
			"mode", string(job.mode),
			"encoder", usedEnc,
			"err", err,
			"raw_log", applog.TruncateTail(rawLog, 1024),
		)

		p.mu.Lock()
		curEntry, stillActive := p.prepCancels[job.assetID]
		if asset, exists := p.byID[job.assetID]; exists && stillActive && curEntry.jobID == job.jobID && asset.PreprocessState == PreprocessRunning {
			asset.PreprocessState = PreprocessFailed
			asset.PreprocessPercent = 0
			asset.PreprocessErr = err.Error()
			asset.PreprocessRawLog = rawLog
			delete(p.prepLive, job.assetID)
			p.prepBatchDone++
			p.prepEventCond.Broadcast()
		}
		p.mu.Unlock()
		p.notifyChange()
		return
	}

	if probed.Health == "" || probed.Health == HealthPending {
		probed.Health = HealthNative
	}

	var replacedPath string
	var onReplaced func(string, string)
	var obsReplaced func(string, string)

	p.mu.Lock()
	curEntry, stillActive := p.prepCancels[job.assetID]
	if asset, exists := p.byID[job.assetID]; exists && stillActive && curEntry.jobID == job.jobID && asset.PreprocessState == PreprocessRunning {
		asset.PreprocessedPath = res.OutputPath
		asset.PreprocessMode = res.Mode
		asset.PreprocessState = PreprocessDone
		asset.PreprocessPercent = 100
		asset.PreprocessEncoder = res.Encoder
		asset.PreprocessErr = ""
		asset.PreprocessRawLog = ""
		asset.Probe = probed
		asset.Status = probed.Health
		delete(p.prepLive, job.assetID)
		p.prepBatchDone++
		p.recomputeSpecMismatchLocked()
		replacedPath = res.OutputPath
		onReplaced = p.opts.OnSourceReplaced
		obsReplaced = p.obsSourceReplaced
		p.prepEventCond.Broadcast()
	}
	p.mu.Unlock()

	if replacedPath != "" {
		if onReplaced != nil {
			onReplaced(job.assetID, replacedPath)
		}
		if obsReplaced != nil {
			obsReplaced(job.assetID, replacedPath)
		}
	}
	p.notifyChange()
}

func (p *Pool) probePreprocessedOutput(
	ctx context.Context,
	ffprobePath string,
	req PreprocessRequest,
	res PreprocessResult,
	onProgress func(PreprocessProgress),
) (PreprocessResult, ProbeResult, error) {
	probed, probeErr := p.opts.ProbeFunc(ctx, ffprobePath, res.OutputPath)
	if probeErr != nil && res.ReusedCache && ctx.Err() == nil {
		removeFileWithRetry(res.OutputPath)
		var retryErr error
		res, retryErr = p.opts.PreprocessFunc(ctx, req, onProgress)
		if retryErr != nil {
			return res, ProbeResult{}, retryErr
		}
		if ctx.Err() != nil {
			return res, ProbeResult{}, ctx.Err()
		}
		probed, probeErr = p.opts.ProbeFunc(ctx, ffprobePath, res.OutputPath)
	}
	return res, probed, probeErr
}

func mergeProbeFallback(primary, fallback ProbeResult) ProbeResult {
	out := primary
	if out.Width <= 0 {
		out.Width = fallback.Width
	}
	if out.Height <= 0 {
		out.Height = fallback.Height
	}
	if out.Duration <= 0 {
		out.Duration = fallback.Duration
	}
	if out.AvgFrameRate <= 0 {
		out.AvgFrameRate = fallback.AvgFrameRate
	}
	if out.RealFrameRate <= 0 {
		out.RealFrameRate = fallback.RealFrameRate
	}
	if !out.HasAudio && fallback.HasAudio {
		out.HasAudio = fallback.HasAudio
		out.AudioCodec = fallback.AudioCodec
		out.AudioSampleRate = fallback.AudioSampleRate
		out.AudioChannels = fallback.AudioChannels
	}
	return out
}

func (p *Pool) resolveEncoders(ctx context.Context, ffmpegPath string) []string {
	if p.opts.DetectEncoders == nil || ffmpegPath == "" {
		return nil
	}
	p.mu.Lock()
	if p.cachedEncFFmpeg == ffmpegPath && len(p.cachedEncoders) > 0 {
		cached := append([]string(nil), p.cachedEncoders...)
		p.mu.Unlock()
		return cached
	}
	p.mu.Unlock()

	detected := p.opts.DetectEncoders(ctx, ffmpegPath)
	if len(detected) == 0 {
		return nil
	}

	p.mu.Lock()
	p.cachedEncFFmpeg = ffmpegPath
	p.cachedEncoders = append([]string(nil), detected...)
	p.mu.Unlock()
	return detected
}

func (p *Pool) enqueuePreprocessLocked(a *Asset, mode PreprocessMode, target TargetSpec) {
	jobID := p.nextSeq.Add(1)
	jobCtx, cancel := context.WithCancel(p.rootCtx)
	p.prepCancels[a.ID] = prepCancelEntry{jobID: jobID, cancel: cancel}
	a.PreprocessMode = mode
	a.PreprocessState = PreprocessQueued
	a.PreprocessPercent = 0
	a.PreprocessErr = ""
	a.PreprocessRawLog = ""
	p.prepBatchTotal++

	p.prepQueue = append(p.prepQueue, preprocessJob{
		jobID:     jobID,
		assetID:   a.ID,
		inputPath: a.Path,
		mode:      mode,
		source:    a.Probe,
		target:    target,
		ctx:       jobCtx,
	})
	p.prepCond.Broadcast()
	p.prepEventCond.Broadcast()
}

func (p *Pool) singleAssetPreprocessPlanLocked(a *Asset, baseline *ProbeResult) (PreprocessMode, TargetSpec, bool) {
	baselineTarget := p.targetSpecFromProbeLocked(baseline)
	switch a.Status {
	case HealthRemux:
		if p.fpsDiffersFromTargetLocked(a.Probe) {
			return PreprocessTranscode, p.targetForAssetLocked(a, baseline, baselineTarget), true
		}
		return PreprocessRemux, TargetSpec{}, true
	case HealthTranscode:
		if a.SpecMismatch && baseline != nil {
			return PreprocessTranscode, baselineTarget, true
		}
		return PreprocessTranscode, p.targetSpecFromProbeLocked(&a.Probe), true
	case HealthNative:
		if a.NeedsUnify {
			return PreprocessTranscode, p.targetForAssetLocked(a, baseline, baselineTarget), true
		}
	}
	return PreprocessNone, TargetSpec{}, false
}

func (p *Pool) targetForAssetLocked(a *Asset, baseline *ProbeResult, baselineTarget TargetSpec) TargetSpec {
	if baseline != nil && SpecsDiffer(*baseline, a.Probe) {
		return baselineTarget
	}
	return p.targetSpecFromProbeLocked(&a.Probe)
}

func (p *Pool) targetSpecFromProbeLocked(r *ProbeResult) TargetSpec {
	return targetSpecWithTargetFPS(r, p.targetFPS)
}

func (p *Pool) fpsDiffersFromTargetLocked(r ProbeResult) bool {
	return fpsDiffersFromTarget(r, p.targetFPS)
}

func fpsDiffersFromTarget(r ProbeResult, targetFPS int) bool {
	if targetFPS <= 0 {
		return false
	}
	fps := EffectiveFPS(r)
	if fps <= 0 {
		return true
	}
	return math.Abs(fps-float64(targetFPS)) > 0.5
}

func targetSpecWithTargetFPS(r *ProbeResult, targetFPS int) TargetSpec {
	norm := NormalizeTargetFPS(targetFPS)
	if r == nil {
		if norm > 0 {
			return TargetSpec{FPS: float64(norm)}
		}
		return TargetSpec{FPS: 30}
	}
	fps := NormalizeCFRFrameRate(*r)
	if norm > 0 {
		fps = float64(norm)
	}
	return TargetSpec{
		Width:  evenDimension(r.Width),
		Height: evenDimension(r.Height),
		FPS:    fps,
	}
}

func resetAssetPreprocessIdleLocked(a *Asset) {
	a.PreprocessState = PreprocessIdle
	a.PreprocessPercent = 0
	a.PreprocessMode = PreprocessNone
	a.PreprocessErr = ""
	a.PreprocessRawLog = ""
}

func (p *Pool) baselineProbeLocked() *ProbeResult {
	for _, a := range p.assets {
		if a.Status == HealthPending || a.Status == HealthError {
			continue
		}
		cp := a.Probe
		return &cp
	}
	return nil
}

func (p *Pool) recomputeSpecMismatchLocked() {
	baseline := p.baselineProbeLocked()
	mismatch := false

	if baseline != nil {
		for _, a := range p.assets {
			if a.Status == HealthPending || a.Status == HealthError {
				continue
			}
			if SpecsDiffer(*baseline, a.Probe) || p.fpsDiffersFromTargetLocked(a.Probe) {
				mismatch = true
				break
			}
		}
	}

	for _, a := range p.assets {
		if a.Status == HealthPending || a.Status == HealthError {
			a.SpecMismatch = false
			a.NeedsUnify = false
			continue
		}
		a.SpecMismatch = mismatch
		a.NeedsUnify = (mismatch && baseline != nil && SpecsDiffer(*baseline, a.Probe)) || p.fpsDiffersFromTargetLocked(a.Probe)
	}
}

func (p *Pool) notifyChange() {
	if p.opts.OnChange != nil && p.rootCtx.Err() == nil {
		p.opts.OnChange()
	}
}

func (p *Pool) notifyAssetProbed(asset Asset) {
	if p.rootCtx.Err() != nil {
		return
	}
	if p.opts.OnAssetProbed != nil {
		p.opts.OnAssetProbed(asset)
	}
	p.mu.Lock()
	obs := p.obsAssetProbed
	p.mu.Unlock()
	if obs != nil {
		obs(asset)
	}
}

func copyAssetSnapshot(a Asset) Asset {
	if len(a.Probe.Reasons) > 0 {
		a.Probe.Reasons = append([]HealthReason(nil), a.Probe.Reasons...)
	}
	return a
}

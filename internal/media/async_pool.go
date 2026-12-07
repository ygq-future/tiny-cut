package media

import (
	"context"
	"os"
	"strings"
	"sync"
)

type cacheEntryState uint8

const (
	cacheEntryPending cacheEntryState = iota
	cacheEntryReady
	cacheEntryFailed
)

type cacheEntry[T any] struct {
	state cacheEntryState
	val   T
	epoch uint64
}

type asyncMediaJob[J any] struct {
	key       string
	videoPath string
	epoch     uint64
	spec      J
}

// asyncMediaPool is a bounded background extraction pool shared by FilmstripManager and WaveformManager.
type asyncMediaPool[T any, J any] struct {
	cacheDir    string
	getBinaries func() Binaries
	onReady     func(videoPath string, val T)
	extract     func(ctx context.Context, ffmpegPath, videoPath string, info os.FileInfo, spec J) (T, bool)
	pathOf      func(val T) string

	rootCtx    context.Context
	rootCancel context.CancelFunc

	mu      sync.Mutex
	cond    *sync.Cond
	closed  bool
	epoch   uint64
	entries map[string]cacheEntry[T]
	queue   []asyncMediaJob[J]
	wg      sync.WaitGroup
}

func newAsyncMediaPool[T any, J any](
	cacheDir string,
	workers int,
	getBinaries func() Binaries,
	onReady func(videoPath string, val T),
	extract func(ctx context.Context, ffmpegPath, videoPath string, info os.FileInfo, spec J) (T, bool),
	pathOf func(val T) string,
) *asyncMediaPool[T, J] {
	if workers <= 0 {
		workers = 2
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &asyncMediaPool[T, J]{
		cacheDir:    cacheDir,
		getBinaries: getBinaries,
		onReady:     onReady,
		extract:     extract,
		pathOf:      pathOf,
		rootCtx:     ctx,
		rootCancel:  cancel,
		entries:     make(map[string]cacheEntry[T]),
	}
	p.cond = sync.NewCond(&p.mu)
	for range workers {
		p.wg.Add(1)
		go p.workerLoop()
	}
	return p
}

func (p *asyncMediaPool[T, J]) request(videoPath string, spec J, rejectMissingFFmpeg bool) (T, cacheEntryState) {
	var zero T
	if strings.TrimSpace(videoPath) == "" || p.cacheDir == "" {
		return zero, cacheEntryFailed
	}
	key := NormalizePathKey(videoPath)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return zero, cacheEntryFailed
	}
	if e, exists := p.entries[key]; exists {
		p.mu.Unlock()
		return e.val, e.state
	}
	if rejectMissingFFmpeg && p.getBinaries != nil && strings.TrimSpace(p.getBinaries().FFmpeg) == "" {
		p.mu.Unlock()
		return zero, cacheEntryFailed
	}
	epoch := p.epoch
	p.entries[key] = cacheEntry[T]{state: cacheEntryPending, epoch: epoch}
	p.queue = append(p.queue, asyncMediaJob[J]{key: key, videoPath: videoPath, epoch: epoch, spec: spec})
	p.cond.Signal()
	p.mu.Unlock()
	return zero, cacheEntryPending
}

func (p *asyncMediaPool[T, J]) activeCachePaths() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	paths := make([]string, 0, len(p.entries))
	for _, e := range p.entries {
		if e.state == cacheEntryReady {
			if cp := p.pathOf(e.val); cp != "" {
				paths = append(paths, cp)
			}
		}
	}
	return paths
}

func (p *asyncMediaPool[T, J]) invalidatePath(videoPath string) string {
	if strings.TrimSpace(videoPath) == "" {
		return ""
	}
	key := NormalizePathKey(videoPath)
	p.mu.Lock()
	var prev string
	if e, ok := p.entries[key]; ok {
		prev = p.pathOf(e.val)
	}
	delete(p.entries, key)
	p.mu.Unlock()
	return prev
}

func (p *asyncMediaPool[T, J]) reset() {
	p.mu.Lock()
	p.epoch++
	clear(p.entries)
	p.queue = nil
	p.mu.Unlock()
}

func (p *asyncMediaPool[T, J]) close() {
	p.rootCancel()
	p.mu.Lock()
	p.closed = true
	p.queue = nil
	p.cond.Broadcast()
	p.mu.Unlock()
	p.wg.Wait()
}

func (p *asyncMediaPool[T, J]) workerLoop() {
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
		p.mu.Unlock()
		p.processJob(job)
	}
}

func (p *asyncMediaPool[T, J]) processJob(job asyncMediaJob[J]) {
	if p.rootCtx.Err() != nil {
		return
	}
	var bins Binaries
	if p.getBinaries != nil {
		bins = p.getBinaries()
	}
	if strings.TrimSpace(bins.FFmpeg) == "" {
		p.mu.Lock()
		if !p.closed && p.epoch == job.epoch {
			if cur, ok := p.entries[job.key]; ok && cur.epoch == job.epoch && cur.state == cacheEntryPending {
				delete(p.entries, job.key)
			}
		}
		p.mu.Unlock()
		return
	}
	info, err := os.Stat(job.videoPath)
	if err != nil || info.IsDir() {
		p.markFailed(job)
		return
	}
	val, ok := p.extract(p.rootCtx, bins.FFmpeg, job.videoPath, info, job.spec)
	if p.rootCtx.Err() != nil {
		return
	}
	if !ok {
		p.markFailed(job)
		return
	}
	p.mu.Lock()
	if p.closed || p.epoch != job.epoch {
		p.mu.Unlock()
		return
	}
	if cur, exists := p.entries[job.key]; !exists || cur.epoch != job.epoch {
		p.mu.Unlock()
		return
	}
	p.entries[job.key] = cacheEntry[T]{state: cacheEntryReady, val: val, epoch: job.epoch}
	onReady := p.onReady
	p.mu.Unlock()
	if onReady != nil {
		onReady(job.videoPath, val)
	}
}

func (p *asyncMediaPool[T, J]) markFailed(job asyncMediaJob[J]) {
	p.mu.Lock()
	if !p.closed && p.epoch == job.epoch {
		if cur, ok := p.entries[job.key]; ok && cur.epoch == job.epoch {
			p.entries[job.key] = cacheEntry[T]{state: cacheEntryFailed, epoch: job.epoch}
		}
	}
	p.mu.Unlock()
}

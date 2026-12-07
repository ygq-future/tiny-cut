package ui

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/media"
)

const (
	scrubWorkerMaxRecycledBufs = 3
	scrubWorkerDedupTolerance  = 4 * time.Millisecond
	audioScrubMinInterval      = 45 * time.Millisecond
)

type scrubJob struct {
	seq, gen   uint64
	path       string
	target     time.Duration
	mode       media.ScrubMode
	maxW, maxH int
}

type scrubWorker struct {
	factory                  func() media.ScrubDecoder
	onFrame                  func(media.ScrubFrame, uint64)
	onError                  func(string, uint64, error)
	mu                       sync.Mutex
	cond                     *sync.Cond
	started, closed, pending bool
	job                      scrubJob
	evicts                   []string
	freeBufs                 [][]byte
	latestSeq, generation    atomic.Uint64
	closedFlag               atomic.Bool
	wg                       sync.WaitGroup
}

func newScrubWorker(factory func() media.ScrubDecoder, onFrame func(media.ScrubFrame, uint64), onError func(string, uint64, error)) *scrubWorker {
	w := &scrubWorker{factory: factory, onFrame: onFrame, onError: onError}
	w.cond = sync.NewCond(&w.mu)
	return w
}

func (w *scrubWorker) Request(path string, target time.Duration, mode media.ScrubMode) uint64 {
	if path == "" || w.closedFlag.Load() {
		return 0
	}
	seq, gen := w.latestSeq.Add(1), w.generation.Load()
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return 0
	}
	if !w.started {
		w.started = true
		w.wg.Add(1)
		go w.run()
	}
	w.job = scrubJob{seq: seq, gen: gen, path: path, target: max(target, 0), mode: mode, maxW: media.DefaultScrubMaxWidth, maxH: media.DefaultScrubMaxHeight}
	w.pending = true
	w.cond.Signal()
	w.mu.Unlock()
	return gen
}

func (w *scrubWorker) Cancel() uint64 {
	w.latestSeq.Add(1)
	gen := w.generation.Add(1)
	w.mu.Lock()
	w.pending = false
	w.mu.Unlock()
	return gen
}

func (w *scrubWorker) Generation() uint64 { return w.generation.Load() }

func (w *scrubWorker) Evict(path string) {
	if path == "" || w.closedFlag.Load() {
		return
	}
	w.mu.Lock()
	if !w.closed && w.started {
		w.evicts = append(w.evicts, path)
		w.cond.Signal()
	}
	w.mu.Unlock()
}

func (w *scrubWorker) Recycle(buf []byte) {
	if cap(buf) == 0 || w.closedFlag.Load() {
		return
	}
	w.mu.Lock()
	if !w.closed && len(w.freeBufs) < scrubWorkerMaxRecycledBufs {
		w.freeBufs = append(w.freeBufs, buf[:0])
	}
	w.mu.Unlock()
}

func (w *scrubWorker) Close() {
	w.closedFlag.Store(true)
	w.latestSeq.Add(1)
	w.generation.Add(1)
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed, w.pending, w.freeBufs = true, false, nil
	w.cond.Broadcast()
	w.mu.Unlock()
	w.wg.Wait()
}

func (w *scrubWorker) run() {
	defer w.wg.Done()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dec := w.factory()
	if dec == nil {
		return
	}
	defer dec.Close()

	var (
		lastPath   string
		lastTarget time.Duration
		lastExact  bool
		lastGen    uint64
	)
	for {
		w.mu.Lock()
		for !w.closed && !w.pending && len(w.evicts) == 0 {
			w.cond.Wait()
		}
		if w.closed {
			w.mu.Unlock()
			return
		}
		evicts := w.evicts
		w.evicts = nil
		hasJob, job := w.pending, w.job
		w.pending = false
		var buf []byte
		if hasJob && len(w.freeBufs) > 0 {
			n := len(w.freeBufs) - 1
			buf, w.freeBufs[n] = w.freeBufs[n], nil
			w.freeBufs = w.freeBufs[:n]
		}
		w.mu.Unlock()

		for _, p := range evicts {
			dec.Evict(p)
			if media.NormalizePathKey(p) == media.NormalizePathKey(lastPath) {
				lastPath, lastExact = "", false
			}
		}
		if !hasJob {
			continue
		}
		if w.generation.Load() != job.gen || w.closedFlag.Load() ||
			(job.gen == lastGen && job.path == lastPath && absDuration(job.target-lastTarget) <= scrubWorkerDedupTolerance && (lastExact || job.mode == media.ScrubFast)) {
			w.Recycle(buf)
			continue
		}
		frame, err := dec.DecodeFrame(media.ScrubDecodeRequest{
			Path: job.path, Target: job.target, Mode: job.mode, MaxWidth: job.maxW, MaxHeight: job.maxH, Buf: buf,
			ShouldCancel: func() bool {
				return w.latestSeq.Load() != job.seq || w.generation.Load() != job.gen || w.closedFlag.Load()
			},
		})
		if err != nil {
			w.Recycle(buf)
			if !errors.Is(err, media.ErrScrubCanceled) && w.generation.Load() == job.gen && !w.closedFlag.Load() && w.onError != nil {
				w.onError(job.path, job.gen, err)
			}
			continue
		}
		if w.generation.Load() != job.gen || w.closedFlag.Load() {
			w.Recycle(frame.Backing())
			continue
		}
		lastPath, lastTarget, lastExact, lastGen = job.path, job.target, frame.Exact, job.gen
		if w.onFrame != nil {
			w.onFrame(frame, job.gen)
		} else {
			w.Recycle(frame.Backing())
		}
	}
}

func scrubColorMatrixToMyGo(m media.ScrubColorMatrix) mygoui.YUVMatrix {
	switch m {
	case media.ScrubMatrixBT601:
		return mygoui.BT601
	case media.ScrubMatrixBT2020:
		return mygoui.BT2020
	default:
		return mygoui.BT709
	}
}

type audioScrubJob struct {
	path   string
	target time.Duration
	volume float64
	gen    uint64
}

type audioScrubWorker struct {
	factory                                             func() media.AudioScrubber
	mu                                                  sync.Mutex
	cond                                                *sync.Cond
	started, closed, hasPending, stopPending, resetLast bool
	pending                                             audioScrubJob
	evicts                                              []string
	generation                                          atomic.Uint64
	done                                                chan struct{}
}

func newAudioScrubWorker(factory func() media.AudioScrubber) *audioScrubWorker {
	w := &audioScrubWorker{factory: factory}
	w.cond = sync.NewCond(&w.mu)
	return w
}

func (w *audioScrubWorker) Request(path string, target time.Duration, volume float64) {
	if w == nil || w.factory == nil || path == "" {
		return
	}
	if volume <= 0 {
		w.Stop()
		return
	}
	gen := w.generation.Add(1)
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if !w.started {
		w.started = true
		w.done = make(chan struct{})
		go w.run()
	}
	w.stopPending, w.hasPending = false, true
	w.pending = audioScrubJob{path: path, target: max(target, 0), volume: volume, gen: gen}
	w.cond.Signal()
	w.mu.Unlock()
}

func (w *audioScrubWorker) Stop() {
	if w == nil {
		return
	}
	w.generation.Add(1)
	w.mu.Lock()
	w.hasPending = false
	if !w.closed && w.started {
		w.stopPending, w.resetLast = true, true
		w.cond.Signal()
	}
	w.mu.Unlock()
}

func (w *audioScrubWorker) Evict(path string) {
	if w == nil || path == "" {
		return
	}
	w.mu.Lock()
	if !w.closed && w.started {
		w.evicts = append(w.evicts, path)
		w.cond.Signal()
	}
	w.mu.Unlock()
}

func (w *audioScrubWorker) Close() {
	if w == nil {
		return
	}
	w.generation.Add(1)
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed, w.hasPending, w.stopPending = true, false, false
	started, done := w.started, w.done
	w.cond.Broadcast()
	w.mu.Unlock()
	if started && done != nil {
		<-done
	}
}

func (w *audioScrubWorker) run() {
	defer close(w.done)
	scrubber := w.factory()
	if scrubber != nil {
		defer scrubber.Close()
	}
	var (
		lastPath   string
		lastTarget time.Duration
		hasLast    bool
		lastPlayAt time.Time
	)
	for {
		w.mu.Lock()
		for !w.closed && !w.hasPending && !w.stopPending && len(w.evicts) == 0 {
			w.cond.Wait()
		}
		if w.closed {
			w.mu.Unlock()
			return
		}
		evicts := w.evicts
		w.evicts = nil
		doStop, doReset, hasJob, job := w.stopPending, w.resetLast, w.hasPending, w.pending
		w.stopPending, w.resetLast, w.hasPending = false, false, false
		w.mu.Unlock()

		if scrubber == nil {
			continue
		}
		for _, p := range evicts {
			scrubber.Evict(p)
			if p == lastPath {
				hasLast = false
			}
		}
		if doStop {
			scrubber.Stop()
		}
		if doStop || doReset {
			hasLast = false
		}
		if !hasJob || job.gen != w.generation.Load() || (hasLast && job.path == lastPath && absDuration(job.target-lastTarget) < time.Millisecond) {
			continue
		}
		if !lastPlayAt.IsZero() {
			if wait := audioScrubMinInterval - time.Since(lastPlayAt); wait > 0 {
				time.Sleep(wait)
				if job.gen != w.generation.Load() {
					continue
				}
			}
		}
		err := scrubber.ScrubAudio(media.AudioScrubRequest{
			Path: job.path, Target: job.target, Volume: job.volume,
			ShouldCancel: func() bool { return w.generation.Load() != job.gen },
		})
		if err != nil && !errors.Is(err, media.ErrAudioScrubCanceled) && !errors.Is(err, media.ErrAudioScrubNoStream) {
			continue
		}
		lastPath, lastTarget, hasLast, lastPlayAt = job.path, job.target, true, time.Now()
	}
}

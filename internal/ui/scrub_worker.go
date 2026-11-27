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
)

type scrubJob struct {
	seq    uint64
	gen    uint64
	path   string
	target time.Duration
	mode   media.ScrubMode
	maxW   int
	maxH   int
}

type scrubWorker struct {
	factory func() media.ScrubDecoder
	onFrame func(frame media.ScrubFrame, gen uint64)
	onError func(path string, gen uint64, err error)

	mu         sync.Mutex
	cond       *sync.Cond
	started    bool
	closed     bool
	hasPending bool
	pending    scrubJob
	evicts     []string
	freeBufs   [][]byte

	latestSeq  atomic.Uint64
	generation atomic.Uint64
	closedFlag atomic.Bool

	wg sync.WaitGroup
}

func newScrubWorker(
	factory func() media.ScrubDecoder,
	onFrame func(frame media.ScrubFrame, gen uint64),
	onError func(path string, gen uint64, err error),
) *scrubWorker {
	w := &scrubWorker{
		factory: factory,
		onFrame: onFrame,
		onError: onError,
	}
	w.cond = sync.NewCond(&w.mu)
	return w
}

// Request enqueues a latest-wins scrub decode request without blocking the UI thread.
func (w *scrubWorker) Request(path string, target time.Duration, mode media.ScrubMode) uint64 {
	if path == "" || w.closedFlag.Load() {
		return 0
	}
	target = max(target, 0)
	seq := w.latestSeq.Add(1)
	gen := w.generation.Load()

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return 0
	}
	w.ensureStartedLocked()
	w.pending = scrubJob{
		seq:    seq,
		gen:    gen,
		path:   path,
		target: target,
		mode:   mode,
		maxW:   media.DefaultScrubMaxWidth,
		maxH:   media.DefaultScrubMaxHeight,
	}
	w.hasPending = true
	w.cond.Signal()
	w.mu.Unlock()
	return gen
}

// Cancel advances the scrub session generation so any in-flight decode is preempted and ignored.
func (w *scrubWorker) Cancel() uint64 {
	w.latestSeq.Add(1)
	gen := w.generation.Add(1)
	w.mu.Lock()
	w.hasPending = false
	w.mu.Unlock()
	return gen
}

// Generation returns the current active scrub session generation.
func (w *scrubWorker) Generation() uint64 {
	return w.generation.Load()
}

// Evict schedules release of any cached reader holding path open (safe to call from any goroutine).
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

// Recycle returns a backing buffer no longer referenced by the UI bitmap for zero-alloc reuse.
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

// Close stops the worker goroutine and waits for it to release all decoder/COM resources.
// Callers must NOT hold PreviewState.mu while calling Close.
func (w *scrubWorker) Close() {
	w.closedFlag.Store(true)
	w.latestSeq.Add(1)
	w.generation.Add(1)

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	w.hasPending = false
	w.freeBufs = nil
	w.cond.Broadcast()
	w.mu.Unlock()

	w.wg.Wait()
}

func (w *scrubWorker) ensureStartedLocked() {
	if w.started || w.closed {
		return
	}
	w.started = true
	w.wg.Add(1)
	go w.run()
}

func (w *scrubWorker) popFreeBufLocked() []byte {
	n := len(w.freeBufs)
	if n == 0 {
		return nil
	}
	buf := w.freeBufs[n-1]
	w.freeBufs[n-1] = nil
	w.freeBufs = w.freeBufs[:n-1]
	return buf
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
		for !w.closed && !w.hasPending && len(w.evicts) == 0 {
			w.cond.Wait()
		}
		if w.closed {
			w.mu.Unlock()
			return
		}

		var evicts []string
		if len(w.evicts) > 0 {
			evicts = w.evicts
			w.evicts = nil
		}

		var job scrubJob
		hasJob := w.hasPending
		var buf []byte
		if hasJob {
			job = w.pending
			w.hasPending = false
			buf = w.popFreeBufLocked()
		}
		w.mu.Unlock()

		for _, p := range evicts {
			dec.Evict(p)
			if media.NormalizePathKey(p) == media.NormalizePathKey(lastPath) {
				lastPath = ""
				lastExact = false
			}
		}

		if !hasJob {
			continue
		}

		// Drop stale jobs from a canceled generation immediately.
		if w.generation.Load() != job.gen || w.closedFlag.Load() {
			w.Recycle(buf)
			continue
		}

		// Skip redundant decode when target is virtually identical within the same scrub session.
		if job.gen == lastGen &&
			job.path == lastPath &&
			absDuration(job.target-lastTarget) <= scrubWorkerDedupTolerance &&
			(lastExact || job.mode == media.ScrubFast) {
			w.Recycle(buf)
			continue
		}

		frame, err := dec.DecodeFrame(media.ScrubDecodeRequest{
			Path:      job.path,
			Target:    job.target,
			Mode:      job.mode,
			MaxWidth:  job.maxW,
			MaxHeight: job.maxH,
			Buf:       buf,
			ShouldCancel: func() bool {
				return w.latestSeq.Load() != job.seq || w.generation.Load() != job.gen || w.closedFlag.Load()
			},
		})
		if err != nil {
			w.Recycle(buf)
			if errors.Is(err, media.ErrScrubCanceled) || w.generation.Load() != job.gen || w.closedFlag.Load() {
				continue
			}
			if w.onError != nil {
				w.onError(job.path, job.gen, err)
			}
			continue
		}

		if w.generation.Load() != job.gen || w.closedFlag.Load() {
			w.Recycle(frame.Backing())
			continue
		}

		lastPath = job.path
		lastTarget = job.target
		lastExact = frame.Exact
		lastGen = job.gen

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

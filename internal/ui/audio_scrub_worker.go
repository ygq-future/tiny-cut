package ui

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"tiny-cut/internal/media"
)

const audioScrubMinInterval = 45 * time.Millisecond

type audioScrubJob struct {
	path   string
	target time.Duration
	volume float64
	gen    uint64
}

type audioScrubWorker struct {
	factory func() media.AudioScrubber

	mu          sync.Mutex
	cond        *sync.Cond
	started     bool
	closed      bool
	hasPending  bool
	pending     audioScrubJob
	stopPending bool
	resetLast   bool
	evicts      []string

	generation atomic.Uint64
	done       chan struct{}
}

func newAudioScrubWorker(factory func() media.AudioScrubber) *audioScrubWorker {
	w := &audioScrubWorker{
		factory: factory,
	}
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
	target = max(target, 0)
	gen := w.generation.Add(1)

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.ensureStartedLocked()
	w.stopPending = false
	w.pending = audioScrubJob{
		path:   path,
		target: target,
		volume: volume,
		gen:    gen,
	}
	w.hasPending = true
	w.cond.Signal()
	w.mu.Unlock()
}

func (w *audioScrubWorker) Stop() {
	if w == nil {
		return
	}
	w.generation.Add(1)
	w.mu.Lock()
	if w.closed || !w.started {
		w.hasPending = false
		w.mu.Unlock()
		return
	}
	w.hasPending = false
	w.stopPending = true
	w.resetLast = true
	w.cond.Signal()
	w.mu.Unlock()
}

func (w *audioScrubWorker) Evict(path string) {
	if w == nil || path == "" {
		return
	}
	w.mu.Lock()
	if w.closed || !w.started {
		w.mu.Unlock()
		return
	}
	w.evicts = append(w.evicts, path)
	w.cond.Signal()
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
	w.closed = true
	w.hasPending = false
	w.stopPending = false
	started := w.started
	done := w.done
	w.cond.Broadcast()
	w.mu.Unlock()

	if started && done != nil {
		<-done
	}
}

func (w *audioScrubWorker) ensureStartedLocked() {
	if w.started || w.closed {
		return
	}
	w.started = true
	w.done = make(chan struct{})
	go w.run()
}

func (w *audioScrubWorker) run() {
	defer close(w.done)

	scrubber := w.factory()
	if scrubber != nil {
		defer scrubber.Close()
	}

	var lastPath string
	var lastTarget time.Duration
	var hasLast bool
	var lastPlayAt time.Time

	for {
		w.mu.Lock()
		for !w.closed && !w.hasPending && !w.stopPending && len(w.evicts) == 0 {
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
		doStop := w.stopPending
		w.stopPending = false
		doResetLast := w.resetLast
		w.resetLast = false
		hasJob := w.hasPending
		job := w.pending
		w.hasPending = false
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
		if doStop || doResetLast {
			hasLast = false
		}
		if !hasJob {
			continue
		}
		if job.gen != w.generation.Load() {
			continue
		}
		if hasLast && job.path == lastPath && absDuration(job.target-lastTarget) < time.Millisecond {
			continue
		}

		now := time.Now()
		if !lastPlayAt.IsZero() {
			if wait := audioScrubMinInterval - now.Sub(lastPlayAt); wait > 0 {
				time.Sleep(wait)
				if job.gen != w.generation.Load() {
					continue
				}
			}
		}

		err := scrubber.ScrubAudio(media.AudioScrubRequest{
			Path:   job.path,
			Target: job.target,
			Volume: job.volume,
			ShouldCancel: func() bool {
				return w.generation.Load() != job.gen
			},
		})
		if err != nil && !errors.Is(err, media.ErrAudioScrubCanceled) && !errors.Is(err, media.ErrAudioScrubNoStream) {
			continue
		}
		lastPath = job.path
		lastTarget = job.target
		hasLast = true
		lastPlayAt = time.Now()
	}
}

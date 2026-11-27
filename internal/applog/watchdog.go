package applog

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultWatchdogInterval  = 3 * time.Second
	defaultWatchdogThreshold = 5 * time.Second
	defaultWatchdogCooldown  = 60 * time.Second
	defaultStackDumpBytes    = 64 * 1024
)

// WatchdogOptions configures the UI main-thread freeze detector.
type WatchdogOptions struct {
	Dispatch    func(fn func())
	Interval    time.Duration
	Threshold   time.Duration
	Cooldown    time.Duration
	StackDumper func() string
}

// Watchdog periodically pings the UI thread via Dispatch and logs an error with all
// goroutine stack traces if the UI thread stalls past Threshold.
type Watchdog struct {
	dispatch    func(fn func())
	interval    time.Duration
	threshold   time.Duration
	cooldown    time.Duration
	stackDumper func() string

	pauseCount atomic.Int32
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	stopOnce   sync.Once
}

// StartWatchdog launches a background UI freeze watchdog.
func StartWatchdog(opts WatchdogOptions) *Watchdog {
	interval := opts.Interval
	if interval <= 0 {
		interval = defaultWatchdogInterval
	}
	threshold := opts.Threshold
	if threshold <= 0 {
		threshold = defaultWatchdogThreshold
	}
	cooldown := opts.Cooldown
	if cooldown <= 0 {
		cooldown = defaultWatchdogCooldown
	}
	dumper := opts.StackDumper
	if dumper == nil {
		dumper = func() string {
			return allGoroutineStacks(defaultStackDumpBytes)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	w := &Watchdog{
		dispatch:    opts.Dispatch,
		interval:    interval,
		threshold:   threshold,
		cooldown:    cooldown,
		stackDumper: dumper,
		ctx:         ctx,
		cancel:      cancel,
	}

	if w.dispatch != nil {
		w.wg.Add(1)
		go w.loop()
	}
	return w
}

// Pause temporarily suppresses UI freeze detection (for example around blocking OS file dialogs).
func (w *Watchdog) Pause() {
	if w == nil {
		return
	}
	w.pauseCount.Add(1)
}

// Resume decrements the pause counter started by Pause.
func (w *Watchdog) Resume() {
	if w == nil {
		return
	}
	for {
		cur := w.pauseCount.Load()
		if cur <= 0 {
			return
		}
		if w.pauseCount.CompareAndSwap(cur, cur-1) {
			return
		}
	}
}

// Stop terminates the watchdog goroutine and waits for it to exit.
func (w *Watchdog) Stop() {
	if w == nil {
		return
	}
	w.stopOnce.Do(func() {
		w.cancel()
		w.wg.Wait()
	})
}

func (w *Watchdog) loop() {
	defer w.wg.Done()
	defer Recover("applog.watchdog")

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	var lastAlert time.Time

	for {
		select {
		case <-w.ctx.Done():
			return
		case <-ticker.C:
		}

		if w.pauseCount.Load() > 0 {
			continue
		}

		ack := make(chan struct{})
		sentAt := time.Now()
		w.dispatch(func() {
			close(ack)
		})

		timer := time.NewTimer(w.threshold)
		select {
		case <-ack:
			timer.Stop()
			continue
		case <-w.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		if w.pauseCount.Load() > 0 {
			// Wait for the in-flight ping to clear before continuing.
			select {
			case <-ack:
			case <-w.ctx.Done():
				return
			}
			continue
		}

		now := time.Now()
		if lastAlert.IsZero() || now.Sub(lastAlert) >= w.cooldown {
			lastAlert = now
			stalledFor := now.Sub(sentAt).Round(time.Millisecond)
			Error("ui thread freeze detected",
				"stalled_for", stalledFor.String(),
				"goroutines", runtime.NumGoroutine(),
				"stack_dump", w.stackDumper(),
			)
			Sync()
		}

		// Wait until the stalled UI thread responds or shuts down before issuing the next ping.
		select {
		case <-ack:
			Warn("ui thread recovered", "stalled_for", time.Since(sentAt).Round(time.Millisecond).String())
			Sync()
		case <-w.ctx.Done():
			return
		}
	}
}

func allGoroutineStacks(maxBytes int) string {
	buf := make([]byte, maxBytes)
	n := runtime.Stack(buf, true)
	if n >= len(buf) {
		return string(buf[:n]) + "\n...(stack dump truncated)"
	}
	return string(buf[:n])
}

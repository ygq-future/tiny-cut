package ui

import (
	"os"
	"sync"
	"time"

	mygoui "github.com/egoist/mygo/ui"
)

type asyncBitmapCacheOptions struct {
	MaxConcurrent int
	Decode        func(data []byte) (*mygoui.Bitmap, error)
	OnReady       func()
}

// asyncBitmapCache manages bounded background file reading and GPU bitmap decoding
// with deduplicated in-flight requests, failure caching, epoch-guarded invalidation,
// optional fade-in timestamps, and clean shutdown waiting.
type asyncBitmapCache struct {
	decode  func(data []byte) (*mygoui.Bitmap, error)
	onReady func()
	sem     chan struct{}

	mu         sync.Mutex
	closed     bool
	wg         sync.WaitGroup
	generation uint64
	keyGen     map[string]uint64
	bitmaps    map[string]*mygoui.Bitmap
	loading    map[string]bool
	failed     map[string]bool
	fadeStart  map[string]time.Time
}

func newAsyncBitmapCache(opts asyncBitmapCacheOptions) *asyncBitmapCache {
	decode := opts.Decode
	if decode == nil {
		decode = mygoui.DecodeBitmap
	}
	var sem chan struct{}
	if opts.MaxConcurrent > 0 {
		sem = make(chan struct{}, opts.MaxConcurrent)
	}
	return &asyncBitmapCache{
		decode:    decode,
		onReady:   opts.OnReady,
		sem:       sem,
		keyGen:    make(map[string]uint64),
		bitmaps:   make(map[string]*mygoui.Bitmap),
		loading:   make(map[string]bool),
		failed:    make(map[string]bool),
		fadeStart: make(map[string]time.Time),
	}
}

func (c *asyncBitmapCache) GetOrDecode(path string, services mygoui.Services) (bmp *mygoui.Bitmap, failed bool) {
	if c == nil || path == "" {
		return nil, false
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, false
	}
	if bmp, ok := c.bitmaps[path]; ok {
		c.mu.Unlock()
		return bmp, false
	}
	if c.failed[path] {
		c.mu.Unlock()
		return nil, true
	}
	if c.loading[path] {
		c.mu.Unlock()
		return nil, false
	}
	c.startDecodeLocked(path, services)
	c.mu.Unlock()
	return nil, false
}

// Prefetch starts decoding path in the background if not already cached, failed, or in-flight.
// When the bitmap is already cached or finishes decoding, OnReady is invoked once.
func (c *asyncBitmapCache) Prefetch(path string) {
	if c == nil || path == "" {
		return
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if _, ok := c.bitmaps[path]; ok {
		onReady := c.onReady
		c.mu.Unlock()
		if onReady != nil {
			onReady()
		}
		return
	}
	if c.failed[path] || c.loading[path] {
		c.mu.Unlock()
		return
	}
	c.startDecodeLocked(path, mygoui.Services{})
	c.mu.Unlock()
}

func (c *asyncBitmapCache) startDecodeLocked(path string, services mygoui.Services) {
	c.loading[path] = true
	startGen := c.generation
	startKeyGen := c.keyGen[path]
	c.wg.Add(1)
	sem := c.sem
	decodeFn := c.decode
	onReady := c.onReady

	go func() {
		defer c.wg.Done()
		if sem != nil {
			sem <- struct{}{}
			defer func() { <-sem }()
		}

		c.mu.Lock()
		sameEpoch := c.generation == startGen && c.keyGen[path] == startKeyGen
		stale := c.closed || !sameEpoch
		if stale {
			if sameEpoch {
				delete(c.loading, path)
			}
			c.mu.Unlock()
			return
		}
		c.mu.Unlock()

		data, err := os.ReadFile(path)
		var decoded *mygoui.Bitmap
		if err == nil && len(data) > 0 {
			decoded, _ = decodeFn(data)
		}

		c.mu.Lock()
		sameEpoch = c.generation == startGen && c.keyGen[path] == startKeyGen
		stillValid := !c.closed && sameEpoch
		if sameEpoch {
			delete(c.loading, path)
		}
		if stillValid {
			if decoded != nil {
				c.bitmaps[path] = decoded
			} else {
				c.failed[path] = true
			}
		}
		c.mu.Unlock()

		if stillValid {
			if onReady != nil {
				onReady()
			} else if decoded != nil {
				services.Invalidate()
			}
		}
	}()
}

func (c *asyncBitmapCache) State(path string) (hasBmp, failed bool, fadeStart time.Time, hasFade bool) {
	if c == nil || path == "" {
		return false, false, time.Time{}, false
	}
	c.mu.Lock()
	_, hasBmp = c.bitmaps[path]
	failed = c.failed[path]
	fadeStart, hasFade = c.fadeStart[path]
	c.mu.Unlock()
	return hasBmp, failed, fadeStart, hasFade
}

func (c *asyncBitmapCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	n := len(c.bitmaps)
	c.mu.Unlock()
	return n
}

func (c *asyncBitmapCache) FadeAlpha(path string, now time.Time, instant bool, dur time.Duration) float32 {
	if c == nil || path == "" || instant || now.IsZero() {
		return 1
	}
	c.mu.Lock()
	start, ok := c.fadeStart[path]
	if !ok {
		c.fadeStart[path] = now
		c.mu.Unlock()
		return 0.02
	}
	c.mu.Unlock()

	if dur <= 0 {
		return 1
	}
	u := float64(now.Sub(start)) / float64(dur)
	if u >= 1 {
		return 1
	}
	if u <= 0 {
		return 0.02
	}
	return float32(easeOutCubic(u))
}

func (c *asyncBitmapCache) MarkFadeStart(path string, now time.Time, instant bool) {
	if c == nil || path == "" || instant || now.IsZero() {
		return
	}
	c.mu.Lock()
	if _, ok := c.fadeStart[path]; !ok {
		c.fadeStart[path] = now
	}
	c.mu.Unlock()
}

func (c *asyncBitmapCache) Invalidate(path string) {
	if c == nil || path == "" {
		return
	}
	c.mu.Lock()
	c.keyGen[path]++
	delete(c.bitmaps, path)
	delete(c.loading, path)
	delete(c.failed, path)
	delete(c.fadeStart, path)
	c.mu.Unlock()
}

func (c *asyncBitmapCache) Prune(keep func(path string) bool) {
	if c == nil || keep == nil {
		return
	}
	c.mu.Lock()
	for path := range c.bitmaps {
		if !keep(path) {
			delete(c.bitmaps, path)
			delete(c.fadeStart, path)
			delete(c.keyGen, path)
		}
	}
	for path := range c.failed {
		if !keep(path) {
			delete(c.failed, path)
			delete(c.keyGen, path)
		}
	}
	for path := range c.loading {
		if !keep(path) {
			delete(c.loading, path)
			c.keyGen[path]++
		}
	}
	c.mu.Unlock()
}

func (c *asyncBitmapCache) Reset() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.generation++
	clear(c.keyGen)
	clear(c.bitmaps)
	clear(c.loading)
	clear(c.failed)
	clear(c.fadeStart)
	c.mu.Unlock()
}

func (c *asyncBitmapCache) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.wg.Wait()
}

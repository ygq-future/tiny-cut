package ui

import (
	"math"
	"os"
	"sync"
	"sync/atomic"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

type wavePathCacheKey struct {
	path       string
	sourceIn   time.Duration
	sourceDur  time.Duration
	rawX0Bits  uint32
	drawX0Bits uint32
	drawX1Bits uint32
	waveTop    uint32
	waveH      uint32
	ppsBits    uint64
}

type headerFitCacheKey struct {
	name    string
	maxWInt int32
}

type timelineMediaCacheOptions struct {
	CacheDir         string
	GetBinaries      func() media.Binaries
	FilmstripExtract media.FilmstripExtractFunc
	WaveformExtract  media.WaveformExtractFunc
	OnInvalidate     func()
}

// timelineMediaCache owns timeline filmstrip/waveform extraction managers,
// async GPU strip bitmap decoding and fade state, and main-thread geometry caches.
type timelineMediaCache struct {
	filmstrips *media.FilmstripManager
	waveforms  *media.WaveformManager

	mu             sync.Mutex
	closed         bool
	decodeWg       sync.WaitGroup
	stripBitmaps   map[string]*mygoui.Bitmap
	stripLoading   map[string]bool
	stripFailed    map[string]bool
	stripFadeStart map[string]time.Time
	stripDecodeSem chan struct{}

	mediaAssetEpoch atomic.Uint64

	// Main-thread-only geometry caches paired with timeline-static-layer.Cache().
	wavePathCache    map[wavePathCacheKey][]*mygoui.Path
	waveCacheEpoch   uint64
	wavePathRebuilds atomic.Uint64
	headerFitCache   map[headerFitCacheKey]string
}

func newTimelineMediaCache(opts timelineMediaCacheOptions) *timelineMediaCache {
	c := &timelineMediaCache{
		stripBitmaps:   make(map[string]*mygoui.Bitmap),
		stripLoading:   make(map[string]bool),
		stripFailed:    make(map[string]bool),
		stripFadeStart: make(map[string]time.Time),
		stripDecodeSem: make(chan struct{}, 2),
	}
	invalidate := func() {
		if opts.OnInvalidate != nil {
			opts.OnInvalidate()
		}
	}
	c.filmstrips = media.NewFilmstripManager(media.FilmstripManagerOptions{
		CacheDir:    opts.CacheDir,
		Workers:     2,
		GetBinaries: opts.GetBinaries,
		ExtractFunc: opts.FilmstripExtract,
		OnReady: func(_ string, _ media.Filmstrip) {
			// Filmstrip completion must NOT bump mediaAssetEpoch so waveform paths stay cached.
			invalidate()
		},
	})
	c.waveforms = media.NewWaveformManager(media.WaveformManagerOptions{
		CacheDir:    opts.CacheDir,
		Workers:     2,
		GetBinaries: opts.GetBinaries,
		ExtractFunc: opts.WaveformExtract,
		OnReady: func(_ string, _ media.Waveform) {
			c.mediaAssetEpoch.Add(1)
			invalidate()
		},
	})
	return c
}

func (c *timelineMediaCache) HasFilmstrips() bool {
	return c != nil && c.filmstrips != nil
}

func (c *timelineMediaCache) HasWaveforms() bool {
	return c != nil && c.waveforms != nil
}

func (c *timelineMediaCache) ActiveFilmstripPaths() []string {
	if c == nil || c.filmstrips == nil {
		return nil
	}
	return c.filmstrips.ActiveCachePaths()
}

func (c *timelineMediaCache) InvalidateFilmstrip(videoPath string) {
	if c == nil {
		return
	}
	if c.filmstrips != nil {
		if prevStripPath := c.filmstrips.InvalidatePath(videoPath); prevStripPath != "" {
			c.mu.Lock()
			delete(c.stripBitmaps, prevStripPath)
			delete(c.stripLoading, prevStripPath)
			delete(c.stripFailed, prevStripPath)
			delete(c.stripFadeStart, prevStripPath)
			c.mu.Unlock()
		}
	}
	c.mediaAssetEpoch.Add(1)
}

func (c *timelineMediaCache) ResetFilmstripCache() {
	if c == nil {
		return
	}
	c.mu.Lock()
	clear(c.stripBitmaps)
	clear(c.stripLoading)
	clear(c.stripFailed)
	clear(c.stripFadeStart)
	c.mu.Unlock()
	if c.filmstrips != nil {
		c.filmstrips.Reset()
	}
	c.mediaAssetEpoch.Add(1)
}

func (c *timelineMediaCache) ActiveWaveformPaths() []string {
	if c == nil || c.waveforms == nil {
		return nil
	}
	return c.waveforms.ActiveCachePaths()
}

func (c *timelineMediaCache) InvalidateWaveform(videoPath string) {
	if c == nil {
		return
	}
	if c.waveforms != nil {
		c.waveforms.InvalidatePath(videoPath)
	}
	c.mediaAssetEpoch.Add(1)
}

func (c *timelineMediaCache) ResetWaveformCache() {
	if c == nil {
		return
	}
	if c.waveforms != nil {
		c.waveforms.Reset()
	}
	c.mediaAssetEpoch.Add(1)
}

func (c *timelineMediaCache) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()

	if c.filmstrips != nil {
		c.filmstrips.Close()
	}
	if c.waveforms != nil {
		c.waveforms.Close()
	}
	c.decodeWg.Wait()
}

func (c *timelineMediaCache) RequestFilmstrip(videoPath string, dur time.Duration) (media.Filmstrip, media.FilmstripStatus) {
	if c == nil || c.filmstrips == nil {
		return media.Filmstrip{}, media.FilmstripFailed
	}
	return c.filmstrips.RequestStatus(videoPath, dur)
}

func (c *timelineMediaCache) GetOrDecodeStrip(stripPath string, services mygoui.Services) (bmp *mygoui.Bitmap, failed bool) {
	if c == nil || stripPath == "" {
		return nil, false
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, false
	}
	if bmp, ok := c.stripBitmaps[stripPath]; ok {
		c.mu.Unlock()
		return bmp, false
	}
	if c.stripFailed[stripPath] {
		c.mu.Unlock()
		return nil, true
	}
	if c.stripLoading[stripPath] {
		c.mu.Unlock()
		return nil, false
	}
	c.stripLoading[stripPath] = true
	c.decodeWg.Add(1)
	sem := c.stripDecodeSem
	c.mu.Unlock()

	go func() {
		defer c.decodeWg.Done()
		if sem != nil {
			sem <- struct{}{}
			defer func() { <-sem }()
		}
		c.mu.Lock()
		alreadyClosed := c.closed
		c.mu.Unlock()
		if alreadyClosed {
			c.mu.Lock()
			delete(c.stripLoading, stripPath)
			c.mu.Unlock()
			return
		}

		data, err := os.ReadFile(stripPath)
		var decoded *mygoui.Bitmap
		if err == nil && len(data) > 0 {
			decoded, _ = mygoui.DecodeBitmap(data)
		}

		c.mu.Lock()
		delete(c.stripLoading, stripPath)
		closed := c.closed
		if !closed {
			if decoded != nil {
				c.stripBitmaps[stripPath] = decoded
			} else {
				c.stripFailed[stripPath] = true
			}
		}
		c.mu.Unlock()

		if !closed && decoded != nil {
			services.Invalidate()
		}
	}()
	return nil, false
}

func (c *timelineMediaCache) StripDecodeState(stripPath string) (hasBmp, failed bool) {
	if c == nil || stripPath == "" {
		return false, false
	}
	c.mu.Lock()
	_, hasBmp = c.stripBitmaps[stripPath]
	failed = c.stripFailed[stripPath]
	c.mu.Unlock()
	return hasBmp, failed
}

func (c *timelineMediaCache) HasDecodedFilmstrip(stripPath string) bool {
	if c == nil || stripPath == "" {
		return false
	}
	c.mu.Lock()
	_, ok := c.stripBitmaps[stripPath]
	c.mu.Unlock()
	return ok
}

func (c *timelineMediaCache) DecodedFilmstripCount() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	n := len(c.stripBitmaps)
	c.mu.Unlock()
	return n
}

func (c *timelineMediaCache) FilmstripFadeAlpha(stripPath string, now time.Time, instant bool) float32 {
	if c == nil || instant || now.IsZero() {
		return 1
	}
	c.mu.Lock()
	start, ok := c.stripFadeStart[stripPath]
	if !ok {
		c.stripFadeStart[stripPath] = now
		c.mu.Unlock()
		return 0.02
	}
	c.mu.Unlock()

	dur := theme.Motion.Standard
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

func (c *timelineMediaCache) MarkFilmstripFadeStart(stripPath string, now time.Time, instant bool) {
	if c == nil || instant || now.IsZero() {
		return
	}
	c.mu.Lock()
	if _, ok := c.stripFadeStart[stripPath]; !ok {
		c.stripFadeStart[stripPath] = now
	}
	c.mu.Unlock()
}

func (c *timelineMediaCache) HasAnimatingFilmstrips(
	clips []timeline.Clip,
	vp timeline.Viewport,
	assetMeta map[string]timelineAssetMeta,
	now time.Time,
	instant bool,
) bool {
	if c == nil || instant || c.filmstrips == nil || len(clips) == 0 {
		return false
	}
	checked := make(map[string]bool, len(assetMeta))
	for _, clip := range clips {
		if vp.Width > 0 {
			x0 := vp.TimeToX(clip.TimelineStart)
			x1 := vp.TimeToX(clip.TimelineEnd)
			if x1 < -4 || x0 > vp.Width+4 {
				continue
			}
		}
		meta := assetMeta[clip.AssetID]
		if meta.missing || meta.effectivePath == "" || meta.duration <= 0 || clip.SourceDuration <= 0 {
			continue
		}
		if checked[meta.effectivePath] {
			continue
		}
		checked[meta.effectivePath] = true

		strip, status := c.filmstrips.RequestStatus(meta.effectivePath, meta.duration)
		switch status {
		case media.FilmstripPending:
			return true
		case media.FilmstripReady:
			c.mu.Lock()
			_, hasBmp := c.stripBitmaps[strip.Path]
			failed := c.stripFailed[strip.Path]
			fadeStart, hasFade := c.stripFadeStart[strip.Path]
			c.mu.Unlock()
			if !hasBmp && !failed {
				return true
			}
			if hasBmp && !now.IsZero() {
				if !hasFade {
					return true
				}
				if now.Sub(fadeStart) < theme.Motion.Standard {
					return true
				}
			}
		}
	}
	return false
}

func (c *timelineMediaCache) WaveformPathRebuilds() uint64 {
	if c == nil {
		return 0
	}
	return c.wavePathRebuilds.Load()
}

func (c *timelineMediaCache) WaveformPaths(
	videoPath string,
	assetDur time.Duration,
	clip timeline.Clip,
	rawX0, drawX0, drawX1, waveTop, waveH float32,
	pps float64,
) []*mygoui.Path {
	if c == nil || c.waveforms == nil {
		return nil
	}
	wf, ready := c.waveforms.Request(videoPath, assetDur)
	if !ready || !wf.HasAudio || len(wf.Peaks) == 0 {
		return nil
	}

	nPeaks := len(wf.Peaks)
	srcDurSec := clip.SourceDuration.Seconds()
	span := drawX1 - drawX0
	if srcDurSec <= 0 || span <= 0.5 {
		return nil
	}

	epoch := c.mediaAssetEpoch.Load()
	if c.wavePathCache == nil || c.waveCacheEpoch != epoch || len(c.wavePathCache) > 256 {
		c.wavePathCache = make(map[wavePathCacheKey][]*mygoui.Path)
		c.waveCacheEpoch = epoch
	}
	cacheKey := wavePathCacheKey{
		path:       videoPath,
		sourceIn:   clip.SourceIn,
		sourceDur:  clip.SourceDuration,
		rawX0Bits:  math.Float32bits(rawX0),
		drawX0Bits: math.Float32bits(drawX0),
		drawX1Bits: math.Float32bits(drawX1),
		waveTop:    math.Float32bits(waveTop),
		waveH:      math.Float32bits(waveH),
		ppsBits:    math.Float64bits(pps),
	}
	if paths, hit := c.wavePathCache[cacheKey]; hit {
		return paths
	}

	maxH := max(waveH-1, 1.0)
	const stepPx = float32(2.0)
	type wavePt struct {
		x   float32
		amp float32
	}
	pts := make([]wavePt, 0, int(span/stepPx)+2)

	sampleAt := func(x0, x1 float32) float32 {
		t0 := clip.SourceIn.Seconds() + float64(x0-rawX0)/pps
		t1 := clip.SourceIn.Seconds() + float64(x1-rawX0)/pps
		f0 := min(max((t0/srcDurSec)*float64(nPeaks), 0), float64(nPeaks-1))
		f1 := min(max((t1/srcDurSec)*float64(nPeaks), f0), float64(nPeaks-1))
		b0 := int(f0)
		b1 := int(f1)
		var norm float64
		if b1 > b0 {
			var maxPeak uint8
			for b := b0; b <= b1; b++ {
				if wf.Peaks[b] > maxPeak {
					maxPeak = wf.Peaks[b]
				}
			}
			norm = float64(maxPeak) / 255.0
		} else {
			frac := f0 - float64(b0)
			v0 := float64(wf.Peaks[b0])
			v1 := float64(wf.Peaks[min(b0+1, nPeaks-1)])
			norm = (v0 + (v1-v0)*frac) / 255.0
		}
		return float32(norm) * maxH
	}

	for x := drawX0; x < drawX1-0.5; x += stepPx {
		nx := min(x+stepPx, drawX1)
		pts = append(pts, wavePt{x: x, amp: sampleAt(x, nx)})
	}
	lastAmp := sampleAt(max(drawX1-stepPx, drawX0), drawX1)
	if len(pts) == 0 {
		pts = append(pts, wavePt{x: drawX0, amp: lastAmp}, wavePt{x: drawX1, amp: lastAmp})
	} else {
		pts = append(pts, wavePt{x: drawX1, amp: lastAmp})
	}

	var paths []*mygoui.Path
	const minDrawAmp = float32(0.4)
	for i := 0; i < len(pts); {
		if pts[i].amp < minDrawAmp {
			i++
			continue
		}
		start := i
		end := i
		for end+1 < len(pts) && pts[end+1].amp >= minDrawAmp {
			end++
		}

		path := &mygoui.Path{}
		if start > 0 {
			path.MoveTo(pts[start-1].x, waveTop)
		} else {
			path.MoveTo(pts[start].x, waveTop)
		}
		for k := start; k <= end; k++ {
			path.LineTo(pts[k].x, waveTop+max(pts[k].amp, 0.8))
		}
		if end+1 < len(pts) {
			path.LineTo(pts[end+1].x, waveTop)
		} else {
			path.LineTo(pts[end].x, waveTop)
		}
		path.Close()
		paths = append(paths, path)

		i = end + 1
	}

	c.wavePathCache[cacheKey] = paths
	c.wavePathRebuilds.Add(1)
	return paths
}

func (c *timelineMediaCache) FitHeaderText(p *mygoui.Painter, name string, maxW float32) string {
	if name == "" || maxW <= 0 {
		return ""
	}
	if c == nil {
		return fitTextToWidth(p, name, maxW, theme.Typography.SizeXS, theme.Typography.WeightMedium)
	}
	if c.headerFitCache == nil || len(c.headerFitCache) > 256 {
		c.headerFitCache = make(map[headerFitCacheKey]string)
	}
	fitKey := headerFitCacheKey{name: name, maxWInt: int32(math.Round(float64(maxW)))}
	if fitted, ok := c.headerFitCache[fitKey]; ok {
		return fitted
	}
	fitted := fitTextToWidth(p, name, maxW, theme.Typography.SizeXS, theme.Typography.WeightMedium)
	c.headerFitCache[fitKey] = fitted
	return fitted
}

func fitTextToWidth(p *mygoui.Painter, text string, maxW, size float32, weight int) string {
	span := mygoui.Span{Text: text, Size: size, Weight: weight}
	if w, _ := p.MeasureText(0, span); w <= maxW {
		return text
	}
	runes := []rune(text)
	lo, hi := 0, len(runes)
	best := ""
	for lo <= hi {
		mid := (lo + hi) / 2
		if mid == 0 {
			lo = mid + 1
			continue
		}
		cand := string(runes[:mid]) + "…"
		if w, _ := p.MeasureText(0, mygoui.Span{Text: cand, Size: size, Weight: weight}); w <= maxW {
			best = cand
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

package ui

import (
	"math"
	"sync/atomic"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/media"
	"tiny-cut/internal/timeline"
	"tiny-cut/internal/ui/theme"
)

type wavePathCacheKey struct {
	path                                              string
	sourceIn, sourceDur                               time.Duration
	rawX0Bits, drawX0Bits, drawX1Bits, waveTop, waveH uint32
	ppsBits                                           uint64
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

type timelineMediaCache struct {
	filmstrips       *media.FilmstripManager
	waveforms        *media.WaveformManager
	stripCache       *asyncBitmapCache
	mediaAssetEpoch  atomic.Uint64
	wavePathCache    map[wavePathCacheKey][]*mygoui.Path
	waveCacheEpoch   uint64
	wavePathRebuilds atomic.Uint64
	headerFitCache   map[headerFitCacheKey]string
}

func newTimelineMediaCache(opts timelineMediaCacheOptions) *timelineMediaCache {
	invalidate := func() {
		if opts.OnInvalidate != nil {
			opts.OnInvalidate()
		}
	}
	c := &timelineMediaCache{
		stripCache: newAsyncBitmapCache(asyncBitmapCacheOptions{MaxConcurrent: 1, Decode: mygoui.DecodeBitmap, OnReady: invalidate}),
	}
	c.filmstrips = media.NewFilmstripManager(media.FilmstripManagerOptions{
		CacheDir: opts.CacheDir, Workers: 2, GetBinaries: opts.GetBinaries, ExtractFunc: opts.FilmstripExtract,
		OnReady: func(_ string, strip media.Filmstrip) { c.stripCache.Prefetch(strip.Path) },
	})
	c.waveforms = media.NewWaveformManager(media.WaveformManagerOptions{
		CacheDir: opts.CacheDir, Workers: 2, GetBinaries: opts.GetBinaries, ExtractFunc: opts.WaveformExtract,
		OnReady: func(_ string, _ media.Waveform) { invalidate() },
	})
	return c
}

func (c *timelineMediaCache) HasFilmstrips() bool { return c != nil && c.filmstrips != nil }
func (c *timelineMediaCache) HasWaveforms() bool  { return c != nil && c.waveforms != nil }
func (c *timelineMediaCache) ActiveFilmstripPaths() []string {
	if c == nil || c.filmstrips == nil {
		return nil
	}
	return c.filmstrips.ActiveCachePaths()
}
func (c *timelineMediaCache) ActiveWaveformPaths() []string {
	if c == nil || c.waveforms == nil {
		return nil
	}
	return c.waveforms.ActiveCachePaths()
}

func (c *timelineMediaCache) InvalidateFilmstrip(videoPath string) {
	if c == nil {
		return
	}
	if c.filmstrips != nil {
		if prev := c.filmstrips.InvalidatePath(videoPath); prev != "" {
			c.stripCache.Invalidate(prev)
		}
	}
	c.mediaAssetEpoch.Add(1)
}

func (c *timelineMediaCache) ResetFilmstripCache() {
	if c == nil {
		return
	}
	c.stripCache.Reset()
	if c.filmstrips != nil {
		c.filmstrips.Reset()
	}
	c.mediaAssetEpoch.Add(1)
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
	c.stripCache.Close()
	if c.filmstrips != nil {
		c.filmstrips.Close()
	}
	if c.waveforms != nil {
		c.waveforms.Close()
	}
}

func (c *timelineMediaCache) RequestFilmstrip(videoPath string, dur time.Duration) (media.Filmstrip, media.FilmstripStatus) {
	if c == nil || c.filmstrips == nil {
		return media.Filmstrip{}, media.FilmstripFailed
	}
	return c.filmstrips.RequestStatus(videoPath, dur)
}

func (c *timelineMediaCache) GetOrDecodeStrip(stripPath string, services mygoui.Services) (*mygoui.Bitmap, bool) {
	if c == nil {
		return nil, false
	}
	return c.stripCache.GetOrDecode(stripPath, services)
}

func (c *timelineMediaCache) StripFadeState(stripPath string) (hasBmp, failed, hasFade bool) {
	if c == nil {
		return false, false, false
	}
	hasBmp, failed, _, hasFade = c.stripCache.State(stripPath)
	return hasBmp, failed, hasFade
}

func (c *timelineMediaCache) HasDecodedFilmstrip(stripPath string) bool {
	hasBmp, _, _ := c.StripFadeState(stripPath)
	return hasBmp
}

func (c *timelineMediaCache) DecodedFilmstripCount() int {
	if c == nil {
		return 0
	}
	return c.stripCache.Len()
}

func (c *timelineMediaCache) FilmstripFadeAlpha(stripPath string, now time.Time, instant bool) float32 {
	if c == nil {
		return 1
	}
	return c.stripCache.FadeAlpha(stripPath, now, instant, theme.Motion.Standard)
}

func (c *timelineMediaCache) MarkFilmstripFadeStart(stripPath string, now time.Time, instant bool) {
	if c != nil {
		c.stripCache.MarkFadeStart(stripPath, now, instant)
	}
}

func (c *timelineMediaCache) WaveformPathRebuilds() uint64 {
	if c == nil {
		return 0
	}
	return c.wavePathRebuilds.Load()
}

func (c *timelineMediaCache) WaveformPaths(videoPath string, assetDur time.Duration, clip timeline.Clip, rawX0, drawX0, drawX1, waveTop, waveH float32, pps float64) []*mygoui.Path {
	if c == nil || c.waveforms == nil {
		return nil
	}
	wf, ready := c.waveforms.Request(videoPath, assetDur)
	if !ready || !wf.HasAudio || len(wf.Peaks) == 0 {
		return nil
	}
	srcDurSec, span := clip.SourceDuration.Seconds(), drawX1-drawX0
	if srcDurSec <= 0 || span <= 0.5 {
		return nil
	}
	epoch := c.mediaAssetEpoch.Load()
	if c.wavePathCache == nil || c.waveCacheEpoch != epoch || len(c.wavePathCache) > 256 {
		c.wavePathCache, c.waveCacheEpoch = make(map[wavePathCacheKey][]*mygoui.Path), epoch
	}
	key := wavePathCacheKey{
		videoPath, clip.SourceIn, clip.SourceDuration,
		math.Float32bits(rawX0), math.Float32bits(drawX0), math.Float32bits(drawX1),
		math.Float32bits(waveTop), math.Float32bits(waveH), math.Float64bits(pps),
	}
	if paths, hit := c.wavePathCache[key]; hit {
		return paths
	}

	nPeaks := len(wf.Peaks)
	maxH := max(waveH-1, 1.0)
	const stepPx = float32(2.0)
	type wavePt struct{ x, amp float32 }
	pts := make([]wavePt, 0, int(span/stepPx)+2)
	scale := float64(nPeaks) / (srcDurSec * pps)
	basePeak := (clip.SourceIn.Seconds() / srcDurSec) * float64(nPeaks)
	maxIdx := float64(nPeaks - 1)
	sampleAt := func(x0, x1 float32) float32 {
		f0 := min(max(basePeak+float64(x0-rawX0)*scale, 0), maxIdx)
		f1 := min(max(basePeak+float64(x1-rawX0)*scale, f0), maxIdx)
		b0, b1 := int(f0), int(f1)
		var norm float64
		if b1 > b0 {
			var mp uint8
			for b := b0; b <= b1; b++ {
				mp = max(mp, wf.Peaks[b])
			}
			norm = float64(mp) / 255.0
		} else {
			v0 := float64(wf.Peaks[b0])
			norm = (v0 + (float64(wf.Peaks[min(b0+1, nPeaks-1)])-v0)*(f0-float64(b0))) / 255.0
		}
		return float32(norm) * maxH
	}
	for x := drawX0; x < drawX1-0.5; x += stepPx {
		pts = append(pts, wavePt{x, sampleAt(x, min(x+stepPx, drawX1))})
	}
	lastAmp := sampleAt(max(drawX1-stepPx, drawX0), drawX1)
	if len(pts) == 0 {
		pts = append(pts, wavePt{drawX0, lastAmp}, wavePt{drawX1, lastAmp})
	} else {
		pts = append(pts, wavePt{drawX1, lastAmp})
	}

	var paths []*mygoui.Path
	for i := 0; i < len(pts); {
		if pts[i].amp < 0.4 {
			i++
			continue
		}
		start, end := i, i
		for end+1 < len(pts) && pts[end+1].amp >= 0.4 {
			end++
		}
		path := &mygoui.Path{}
		path.MoveTo(pts[max(start-1, 0)].x, waveTop)
		for k := start; k <= end; k++ {
			path.LineTo(pts[k].x, waveTop+max(pts[k].amp, 0.8))
		}
		path.LineTo(pts[min(end+1, len(pts)-1)].x, waveTop)
		path.Close()
		paths = append(paths, path)
		i = end + 1
	}
	c.wavePathCache[key] = paths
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
	key := headerFitCacheKey{name, int32(math.Round(float64(maxW)))}
	if fitted, ok := c.headerFitCache[key]; ok {
		return fitted
	}
	fitted := fitTextToWidth(p, name, maxW, theme.Typography.SizeXS, theme.Typography.WeightMedium)
	c.headerFitCache[key] = fitted
	return fitted
}

func fitTextToWidth(p *mygoui.Painter, text string, maxW, size float32, weight int) string {
	if w, _ := p.MeasureText(0, mygoui.Span{Text: text, Size: size, Weight: weight}); w <= maxW {
		return text
	}
	runes := []rune(text)
	lo, hi, best := 1, len(runes), ""
	for lo <= hi {
		mid := (lo + hi) / 2
		cand := string(runes[:mid]) + "…"
		if w, _ := p.MeasureText(0, mygoui.Span{Text: cand, Size: size, Weight: weight}); w <= maxW {
			best, lo = cand, mid+1
		} else {
			hi = mid - 1
		}
	}
	return best
}

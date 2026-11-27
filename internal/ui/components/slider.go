package components

import (
	"math"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/ui/theme"
)

const (
	sliderTrackHeight   float32 = 4
	sliderThumbRadius   float32 = 6
	sliderThumbHoverRad float32 = 6.5
)

// SliderOptions configures a reusable shadcn-style monochrome slider.
type SliderOptions struct {
	Width        float32
	Height       float32
	Step         float64
	Label        string
	Tooltip      string
	Shortcut     string
	Disabled     bool
	FillWidth    bool
	Vertical     bool
	NonFocusable bool
	CutoutBg     mygoui.Color
	OnDragChange func(dragging bool)
	OnChange     func(value float64, final bool)
}

type nonFocusableSliderState struct {
	dragging bool
}

func quantizeSliderFrac(frac, lo, hi, step float64) float64 {
	frac = min(max(frac, 0), 1)
	next := lo + frac*(hi-lo)
	if step > 0 {
		steps := math.Round((next - lo) / step)
		next = lo + steps*step
	}
	return min(max(next, lo), hi)
}

// Slider renders a monochrome slider built on SliderBase (or a non-focus-stealing
// Box+RoleSlider when NonFocusable or Vertical is true) with a crisp track, active
// fill bar, and circular thumb that stays inside the control bounds.
func Slider(c *mygoui.Context, pal theme.Palette, value *float64, lo, hi float64, opts SliderOptions) mygoui.Element {
	nonFocusable := opts.NonFocusable || opts.Vertical
	width := opts.Width
	height := opts.Height
	if opts.Vertical {
		if width <= 0 {
			width = theme.Spacing.SliderHeight
		}
		if height <= 0 {
			height = theme.Spacing.VolumeSliderHeight
		}
	} else if height <= 0 {
		height = theme.Spacing.SliderHeight
	}
	pad := sliderThumbRadius
	curVal := lo
	if value != nil {
		curVal = *value
	}

	var el mygoui.Element
	buildSlider := func() mygoui.Element {
		var s mygoui.Element
		if nonFocusable {
			s = mygoui.Box(c).
				Role(mygoui.RoleSlider).
				Range(lo, hi, curVal).
				Disabled(opts.Disabled)
		} else {
			s = mygoui.SliderBase(c, value, lo, hi).
				Disabled(opts.Disabled)
			if opts.Step > 0 {
				s = s.Step(opts.Step)
			}
			if s.Changed() && opts.OnChange != nil && value != nil {
				opts.OnChange(*value, !s.Pressed())
			}
		}

		if opts.Vertical {
			s = s.Width(width).Height(height).Padding(pad, 0)
		} else {
			s = s.Height(height).Padding(0, pad)
			if opts.FillWidth {
				s = s.FillWidth()
			} else if width > 0 {
				s = s.Width(width)
			}
		}
		if opts.Label != "" {
			s = s.Label(opts.Label)
		}
		if !opts.Disabled {
			s = s.Cursor(mygoui.CursorPointer)
		}
		return s
	}

	hasTooltip := opts.Tooltip != "" || opts.Shortcut != ""
	var wrap mygoui.Element
	if hasTooltip {
		wrap = mygoui.Box(c).Shrink(0)
		switch {
		case opts.Vertical:
			wrap = wrap.Width(width).Height(height)
		case opts.FillWidth:
			wrap = wrap.FillWidth()
		case width > 0:
			wrap = wrap.Width(width)
		}
		wrap.Children(func() {
			el = buildSlider()
		})
	} else {
		el = buildSlider()
	}

	if nonFocusable && !opts.Disabled && value != nil && hi > lo {
		st := mygoui.Local(el, "slider-drag", func() nonFocusableSliderState {
			return nonFocusableSliderState{}
		})
		bounds := el.Bounds()
		services := c.Services()
		applyAtPointer := func(localX, localY float32, final bool) {
			var frac float64
			if opts.Vertical {
				trackH := bounds.H - 2*pad
				if trackH <= 0 {
					return
				}
				frac = 1 - float64((localY-pad)/trackH)
			} else {
				trackW := bounds.W - 2*pad
				if trackW <= 0 {
					return
				}
				frac = float64((localX - pad) / trackW)
			}
			next := quantizeSliderFrac(frac, lo, hi, opts.Step)
			changed := *value != next
			if changed {
				*value = next
			}
			if (changed || final) && opts.OnChange != nil {
				opts.OnChange(next, final)
			}
			if changed || final {
				services.Invalidate()
			}
		}
		el.HandleInput(func(ev mygoui.InputEvent) bool {
			switch ev.Kind {
			case mygoui.InputPointerDown:
				if ev.Button != 0 {
					return false
				}
				st.dragging = true
				if opts.OnDragChange != nil {
					opts.OnDragChange(true)
				}
				applyAtPointer(ev.X, ev.Y, false)
				return true
			case mygoui.InputPointerMove:
				if !st.dragging {
					return false
				}
				applyAtPointer(ev.X, ev.Y, false)
				return true
			case mygoui.InputPointerUp:
				if !st.dragging {
					return false
				}
				st.dragging = false
				if opts.OnDragChange != nil {
					opts.OnDragChange(false)
				}
				if !ev.Canceled {
					applyAtPointer(ev.X, ev.Y, true)
				}
				return true
			}
			return false
		})
	}

	hovered := !opts.Disabled && el.Hovered()
	pressed := !opts.Disabled && el.Pressed()
	hoverTarget := float32(0)
	if hovered || pressed {
		hoverTarget = 1
	}
	hoverAnim := el.Animate("slider-thumb-hover", hoverTarget, theme.Motion.Hover)

	if hasTooltip {
		if opts.Disabled {
			Tooltip(c, pal, wrap, opts.Tooltip, opts.Shortcut)
		} else {
			Tooltip(c, pal, el, opts.Tooltip, opts.Shortcut)
		}
	}

	cutoutBg := pal.Surface
	if opts.CutoutBg.A > 0 {
		cutoutBg = opts.CutoutBg
	}

	el.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
		frac := float32(0)
		if hi > lo && value != nil {
			frac = float32((*value - lo) / (hi - lo))
			if frac < 0 {
				frac = 0
			} else if frac > 1 {
				frac = 1
			}
		}

		thumbRad := sliderThumbRadius + (sliderThumbHoverRad-sliderThumbRadius)*hoverAnim
		cutoutRad := thumbRad + 1.5
		fillColor := pal.SliderFill
		thumbColor := pal.SliderThumb
		if opts.Disabled {
			fillColor = pal.TextMuted
			thumbColor = pal.TextMuted
		}

		var thumbCX, thumbCY float32
		if opts.Vertical {
			trackH := r.H - 2*pad
			if trackH <= 0 || r.W <= 0 {
				return
			}
			trackX := r.X + (r.W-sliderTrackHeight)*0.5
			trackY := r.Y + pad
			p.Fill(mygoui.Rect{
				X: trackX,
				Y: trackY,
				W: sliderTrackHeight,
				H: trackH,
			}, pal.SliderTrack, sliderTrackHeight*0.5)

			fillH := trackH * frac
			fillTop := trackY + trackH - fillH
			if fillH > 0 {
				p.Fill(mygoui.Rect{
					X: trackX,
					Y: fillTop,
					W: sliderTrackHeight,
					H: fillH,
				}, fillColor, sliderTrackHeight*0.5)
			}
			thumbCX = float32(math.Round(float64(r.X + r.W*0.5)))
			thumbCY = float32(math.Round(float64(fillTop)))
		} else {
			trackW := r.W - 2*pad
			if trackW <= 0 || r.H <= 0 {
				return
			}
			trackX := r.X + pad
			trackY := r.Y + (r.H-sliderTrackHeight)*0.5
			p.Fill(mygoui.Rect{
				X: trackX,
				Y: trackY,
				W: trackW,
				H: sliderTrackHeight,
			}, pal.SliderTrack, sliderTrackHeight*0.5)

			fillW := trackW * frac
			if fillW > 0 {
				p.Fill(mygoui.Rect{
					X: trackX,
					Y: trackY,
					W: fillW,
					H: sliderTrackHeight,
				}, fillColor, sliderTrackHeight*0.5)
			}
			thumbCX = float32(math.Round(float64(trackX + fillW)))
			thumbCY = float32(math.Round(float64(r.Y + r.H*0.5)))
		}

		p.Fill(mygoui.Rect{
			X: thumbCX - cutoutRad,
			Y: thumbCY - cutoutRad,
			W: cutoutRad * 2,
			H: cutoutRad * 2,
		}, cutoutBg, cutoutRad)

		thumbRect := mygoui.Rect{
			X: thumbCX - thumbRad,
			Y: thumbCY - thumbRad,
			W: thumbRad * 2,
			H: thumbRad * 2,
		}
		p.Fill(thumbRect, thumbColor, thumbRad)
	})

	return el
}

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
	NonFocusable bool
	OnChange     func(value float64, final bool)
}

type nonFocusableSliderState struct {
	dragging bool
}

// Slider renders a monochrome slider built on SliderBase (or a non-focus-stealing
// Box+RoleSlider when NonFocusable is true) with a crisp track, active fill bar,
// and circular thumb that stays inside the control bounds.
func Slider(c *mygoui.Context, pal theme.Palette, value *float64, lo, hi float64, opts SliderOptions) mygoui.Element {
	height := opts.Height
	if height <= 0 {
		height = theme.Spacing.SliderHeight
	}
	padX := sliderThumbRadius
	curVal := lo
	if value != nil {
		curVal = *value
	}

	var el mygoui.Element
	buildSlider := func() mygoui.Element {
		var s mygoui.Element
		if opts.NonFocusable {
			s = mygoui.Box(c).
				Height(height).
				Padding(0, padX).
				Role(mygoui.RoleSlider).
				Range(lo, hi, curVal).
				Disabled(opts.Disabled)
		} else {
			s = mygoui.SliderBase(c, value, lo, hi).
				Height(height).
				Padding(0, padX).
				Disabled(opts.Disabled)
			if opts.Step > 0 {
				s = s.Step(opts.Step)
			}
			if s.Changed() && opts.OnChange != nil && value != nil {
				opts.OnChange(*value, !s.Pressed())
			}
		}

		if opts.FillWidth {
			s = s.FillWidth()
		} else if opts.Width > 0 {
			s = s.Width(opts.Width)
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
		if opts.FillWidth {
			wrap = wrap.FillWidth()
		} else if opts.Width > 0 {
			wrap = wrap.Width(opts.Width)
		}
		wrap.Children(func() {
			el = buildSlider()
		})
	} else {
		el = buildSlider()
	}

	if opts.NonFocusable && !opts.Disabled && value != nil && hi > lo {
		st := mygoui.Local(el, "slider-drag", func() nonFocusableSliderState {
			return nonFocusableSliderState{}
		})
		bounds := el.Bounds()
		services := c.Services()
		applyAtX := func(localX float32, final bool) {
			trackW := bounds.W - 2*padX
			if trackW <= 0 {
				return
			}
			frac := float64((localX - padX) / trackW)
			if frac < 0 {
				frac = 0
			} else if frac > 1 {
				frac = 1
			}
			next := lo + frac*(hi-lo)
			if opts.Step > 0 {
				steps := math.Round((next - lo) / opts.Step)
				next = lo + steps*opts.Step
			}
			if next < lo {
				next = lo
			} else if next > hi {
				next = hi
			}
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
				applyAtX(ev.X, false)
				return true
			case mygoui.InputPointerMove:
				if !st.dragging {
					return false
				}
				applyAtX(ev.X, false)
				return true
			case mygoui.InputPointerUp:
				if !st.dragging {
					return false
				}
				st.dragging = false
				if !ev.Canceled {
					applyAtX(ev.X, true)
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

	el.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
		trackW := r.W - 2*padX
		if trackW <= 0 || r.H <= 0 {
			return
		}
		frac := float32(0)
		if hi > lo && value != nil {
			frac = float32((*value - lo) / (hi - lo))
			if frac < 0 {
				frac = 0
			} else if frac > 1 {
				frac = 1
			}
		}

		trackX := r.X + padX
		trackY := r.Y + (r.H-sliderTrackHeight)*0.5
		p.Fill(mygoui.Rect{
			X: trackX,
			Y: trackY,
			W: trackW,
			H: sliderTrackHeight,
		}, pal.SliderTrack, sliderTrackHeight*0.5)

		fillW := trackW * frac
		if fillW > 0 {
			fillColor := pal.SliderFill
			if opts.Disabled {
				fillColor = pal.TextMuted
			}
			p.Fill(mygoui.Rect{
				X: trackX,
				Y: trackY,
				W: fillW,
				H: sliderTrackHeight,
			}, fillColor, sliderTrackHeight*0.5)
		}

		thumbRad := sliderThumbRadius + (sliderThumbHoverRad-sliderThumbRadius)*hoverAnim
		thumbCX := float32(math.Round(float64(trackX + fillW)))
		thumbCY := float32(math.Round(float64(r.Y + r.H*0.5)))
		cutoutRad := thumbRad + 1.5
		p.Fill(mygoui.Rect{
			X: thumbCX - cutoutRad,
			Y: thumbCY - cutoutRad,
			W: cutoutRad * 2,
			H: cutoutRad * 2,
		}, pal.Surface, cutoutRad)

		thumbRect := mygoui.Rect{
			X: thumbCX - thumbRad,
			Y: thumbCY - thumbRad,
			W: thumbRad * 2,
			H: thumbRad * 2,
		}
		thumbColor := pal.SliderThumb
		if opts.Disabled {
			thumbColor = pal.TextMuted
		}
		p.Fill(thumbRect, thumbColor, thumbRad)
	})

	return el
}

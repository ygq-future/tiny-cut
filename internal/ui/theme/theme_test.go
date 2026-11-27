package theme

import (
	"testing"
	"time"
)

func TestResolveThemeModes(t *testing.T) {
	if !Resolve(ModeDark, false).Dark {
		t.Fatal("ModeDark should always resolve to dark palette")
	}
	if Resolve(ModeLight, true).Dark {
		t.Fatal("ModeLight should always resolve to light palette")
	}
	if !Resolve(ModeSystem, true).Dark {
		t.Fatal("ModeSystem with systemDark=true should resolve to dark palette")
	}
	if Resolve(ModeSystem, false).Dark {
		t.Fatal("ModeSystem with systemDark=false should resolve to light palette")
	}
	if !Resolve(Mode("unknown"), false).Dark {
		t.Fatal("unknown mode should fall back to dark palette")
	}
}

func TestToggleDarkLight(t *testing.T) {
	if got := ToggleDarkLight(ModeDark, false); got != ModeLight {
		t.Fatalf("expected ModeLight, got %q", got)
	}
	if got := ToggleDarkLight(ModeLight, true); got != ModeDark {
		t.Fatalf("expected ModeDark, got %q", got)
	}
	if got := ToggleDarkLight(ModeSystem, true); got != ModeLight {
		t.Fatalf("expected ModeLight when system is dark, got %q", got)
	}
	if got := ToggleDarkLight(ModeSystem, false); got != ModeDark {
		t.Fatalf("expected ModeDark when system is light, got %q", got)
	}
}

func TestToMyGoThemeAndTokens(t *testing.T) {
	dark := ToMyGoTheme(Resolve(ModeDark, false))
	if !dark.Dark {
		t.Fatal("expected MyGo theme Dark=true")
	}
	light := ToMyGoTheme(Resolve(ModeLight, true))
	if light.Dark {
		t.Fatal("expected MyGo theme Dark=false")
	}
	if dark.Background == light.Background {
		t.Fatal("dark and light background colors must differ")
	}
	if Motion.Fast < 120*time.Millisecond || Motion.Smooth > 180*time.Millisecond {
		t.Fatalf("motion tokens out of 120-180ms range: %+v", Motion)
	}
	if Spacing.TitleBarHeight != 36 {
		t.Fatalf("expected 36px titlebar height, got %v", Spacing.TitleBarHeight)
	}
	if Spacing.TimelineMinHeight != Spacing.TimelineDefaultHeight {
		t.Fatalf("expected TimelineMinHeight (%v) == TimelineDefaultHeight (%v)", Spacing.TimelineMinHeight, Spacing.TimelineDefaultHeight)
	}
	if Spacing.TimelineClipBorderWidth <= 0 || Spacing.TimelineClipBorderWidth >= Spacing.TimelineClipSelectedBorderWidth {
		t.Fatalf("expected 0 < TimelineClipBorderWidth (%v) < TimelineClipSelectedBorderWidth (%v)",
			Spacing.TimelineClipBorderWidth, Spacing.TimelineClipSelectedBorderWidth)
	}
	if Spacing.TimelineTrimHandleWidth <= Spacing.TimelineClipSelectedBorderWidth || Spacing.TimelineTrimHandleWidth > 2.5 {
		t.Fatalf("expected TimelineTrimHandleWidth (%v) in (%v, 2.5]",
			Spacing.TimelineTrimHandleWidth, Spacing.TimelineClipSelectedBorderWidth)
	}
	if Spacing.TimelineWaveformHeight <= 0 {
		t.Fatalf("expected TimelineWaveformHeight > 0, got %v", Spacing.TimelineWaveformHeight)
	}
	if Spacing.InspectorMinWidth <= 0 || Spacing.InspectorDefaultWidth < Spacing.InspectorMinWidth {
		t.Fatalf("expected 0 < InspectorMinWidth (%v) <= InspectorDefaultWidth (%v)",
			Spacing.InspectorMinWidth, Spacing.InspectorDefaultWidth)
	}
	if Spacing.PreviewMinWidth <= 0 {
		t.Fatalf("expected PreviewMinWidth > 0, got %v", Spacing.PreviewMinWidth)
	}
	if Spacing.TransportBtnSize <= 0 || Spacing.TransportBtnSize > 24 {
		t.Fatalf("expected 0 < TransportBtnSize <= 24, got %v", Spacing.TransportBtnSize)
	}
	if Spacing.VolumePopoverWidth <= 0 || Spacing.VolumeSliderHeight <= 0 {
		t.Fatalf("expected VolumePopoverWidth (%v) and VolumeSliderHeight (%v) > 0",
			Spacing.VolumePopoverWidth, Spacing.VolumeSliderHeight)
	}
	if Motion.ProgressSpringDuration <= 0 {
		t.Fatalf("expected ProgressSpringDuration > 0, got %v", Motion.ProgressSpringDuration)
	}
	if Motion.Hover <= 0 || Motion.Press <= 0 || Motion.TooltipDelay <= 0 {
		t.Fatalf("expected Hover/Press/TooltipDelay > 0, got %+v", Motion)
	}
	if dark.TooltipDelay != Motion.TooltipDelay || light.TooltipDelay != Motion.TooltipDelay {
		t.Fatalf("expected MyGo theme TooltipDelay=%v, got dark=%v light=%v", Motion.TooltipDelay, dark.TooltipDelay, light.TooltipDelay)
	}
}

func TestMonochromeAccentConstraint(t *testing.T) {
	for _, pal := range []Palette{Resolve(ModeDark, true), Resolve(ModeLight, false)} {
		for name, c := range map[string]struct{ r, g, b uint8 }{
			"Accent":                      {pal.Accent.R, pal.Accent.G, pal.Accent.B},
			"AccentHover":                 {pal.AccentHover.R, pal.AccentHover.G, pal.AccentHover.B},
			"AccentPressed":               {pal.AccentPressed.R, pal.AccentPressed.G, pal.AccentPressed.B},
			"AccentText":                  {pal.AccentText.R, pal.AccentText.G, pal.AccentText.B},
			"Focus":                       {pal.Focus.R, pal.Focus.G, pal.Focus.B},
			"Selection":                   {pal.Selection.R, pal.Selection.G, pal.Selection.B},
			"TitleBarButtonText":          {pal.TitleBarButtonText.R, pal.TitleBarButtonText.G, pal.TitleBarButtonText.B},
			"TimelineBg":                  {pal.TimelineBg.R, pal.TimelineBg.G, pal.TimelineBg.B},
			"TimelineRulerBg":             {pal.TimelineRulerBg.R, pal.TimelineRulerBg.G, pal.TimelineRulerBg.B},
			"TimelineTickMajor":           {pal.TimelineTickMajor.R, pal.TimelineTickMajor.G, pal.TimelineTickMajor.B},
			"TimelineTickMinor":           {pal.TimelineTickMinor.R, pal.TimelineTickMinor.G, pal.TimelineTickMinor.B},
			"TimelineClipA":               {pal.TimelineClipA.R, pal.TimelineClipA.G, pal.TimelineClipA.B},
			"TimelineClipB":               {pal.TimelineClipB.R, pal.TimelineClipB.G, pal.TimelineClipB.B},
			"TimelineClipBorder":          {pal.TimelineClipBorder.R, pal.TimelineClipBorder.G, pal.TimelineClipBorder.B},
			"TimelineClipSelected":        {pal.TimelineClipSelected.R, pal.TimelineClipSelected.G, pal.TimelineClipSelected.B},
			"TimelineClipScrim":           {pal.TimelineClipScrim.R, pal.TimelineClipScrim.G, pal.TimelineClipScrim.B},
			"TimelineWaveformFill":        {pal.TimelineWaveformFill.R, pal.TimelineWaveformFill.G, pal.TimelineWaveformFill.B},
			"TimelineWaveformSelected":    {pal.TimelineWaveformSelected.R, pal.TimelineWaveformSelected.G, pal.TimelineWaveformSelected.B},
			"TimelinePlayhead":            {pal.TimelinePlayhead.R, pal.TimelinePlayhead.G, pal.TimelinePlayhead.B},
			"TimelineInsertLine":          {pal.TimelineInsertLine.R, pal.TimelineInsertLine.G, pal.TimelineInsertLine.B},
			"TimelineScrollbarTrack":      {pal.TimelineScrollbarTrack.R, pal.TimelineScrollbarTrack.G, pal.TimelineScrollbarTrack.B},
			"TimelineScrollbarThumb":      {pal.TimelineScrollbarThumb.R, pal.TimelineScrollbarThumb.G, pal.TimelineScrollbarThumb.B},
			"TimelineScrollbarThumbHover": {pal.TimelineScrollbarThumbHover.R, pal.TimelineScrollbarThumbHover.G, pal.TimelineScrollbarThumbHover.B},
			"PreviewStageBg":              {pal.PreviewStageBg.R, pal.PreviewStageBg.G, pal.PreviewStageBg.B},
			"PreviewOverlayBg":            {pal.PreviewOverlayBg.R, pal.PreviewOverlayBg.G, pal.PreviewOverlayBg.B},
			"PreviewOverlayText":          {pal.PreviewOverlayText.R, pal.PreviewOverlayText.G, pal.PreviewOverlayText.B},
			"SliderTrack":                 {pal.SliderTrack.R, pal.SliderTrack.G, pal.SliderTrack.B},
			"SliderFill":                  {pal.SliderFill.R, pal.SliderFill.G, pal.SliderFill.B},
			"SliderThumb":                 {pal.SliderThumb.R, pal.SliderThumb.G, pal.SliderThumb.B},
			"TooltipBg":                   {pal.TooltipBg.R, pal.TooltipBg.G, pal.TooltipBg.B},
			"TooltipBorder":               {pal.TooltipBorder.R, pal.TooltipBorder.G, pal.TooltipBorder.B},
			"TooltipText":                 {pal.TooltipText.R, pal.TooltipText.G, pal.TooltipText.B},
			"TooltipKbdBg":                {pal.TooltipKbdBg.R, pal.TooltipKbdBg.G, pal.TooltipKbdBg.B},
			"TooltipKbdText":              {pal.TooltipKbdText.R, pal.TooltipKbdText.G, pal.TooltipKbdText.B},
		} {
			hi := max(c.r, max(c.g, c.b))
			lo := min(c.r, min(c.g, c.b))
			if hi-lo > 12 {
				t.Errorf("dark=%v %s must be monochrome neutral (got RGB %d, %d, %d)", pal.Dark, name, c.r, c.g, c.b)
			}
		}
		if pal.TimelineWaveformFill.A == 0 || pal.TimelineWaveformFill.A >= 200 {
			t.Errorf("dark=%v TimelineWaveformFill alpha (%d) must be semi-transparent in (0, 200)", pal.Dark, pal.TimelineWaveformFill.A)
		}
		if pal.TimelineWaveformSelected.A <= pal.TimelineWaveformFill.A || pal.TimelineWaveformSelected.A >= 220 {
			t.Errorf("dark=%v TimelineWaveformSelected alpha (%d) must sit in (%d, 220)", pal.Dark, pal.TimelineWaveformSelected.A, pal.TimelineWaveformFill.A)
		}
	}
}

func TestButtonHoverDistinctFromCardHover(t *testing.T) {
	for _, pal := range []Palette{Resolve(ModeDark, true), Resolve(ModeLight, false)} {
		if pal.ControlHover == pal.SurfaceHover || pal.ControlHover == pal.Selection {
			t.Fatalf("dark=%v ControlHover must differ from card SurfaceHover/Selection", pal.Dark)
		}
		if pal.BorderHover == pal.SurfaceHover || pal.BorderHover == pal.ControlHover || pal.BorderHover == pal.Selection {
			t.Fatalf("dark=%v BorderHover must remain visible against hover/selection surfaces", pal.Dark)
		}
		if pal.BadgeBg == pal.SurfaceHover || pal.BadgeBg == pal.SurfaceElevated {
			t.Fatalf("dark=%v BadgeBg must remain distinct from card resting/hover backgrounds", pal.Dark)
		}
		for name, c := range map[string]struct{ r, g, b uint8 }{
			"ControlHover":   {pal.ControlHover.R, pal.ControlHover.G, pal.ControlHover.B},
			"ControlPressed": {pal.ControlPressed.R, pal.ControlPressed.G, pal.ControlPressed.B},
			"BorderHover":    {pal.BorderHover.R, pal.BorderHover.G, pal.BorderHover.B},
		} {
			hi := max(c.r, max(c.g, c.b))
			lo := min(c.r, min(c.g, c.b))
			if hi-lo > 12 {
				t.Errorf("dark=%v %s must stay monochrome neutral (got RGB %d, %d, %d)", pal.Dark, name, c.r, c.g, c.b)
			}
		}
	}
}

func TestTitleBarButtonTextScale(t *testing.T) {
	dark := Resolve(ModeDark, true)
	if dark.TitleBarButtonText.R <= dark.TextMuted.R || dark.TitleBarButtonText.R >= dark.Text.R {
		t.Fatalf("dark TitleBarButtonText (%d) must sit strictly between TextMuted (%d) and Text (%d)",
			dark.TitleBarButtonText.R, dark.TextMuted.R, dark.Text.R)
	}
	if dark.TitleBarButtonText.R >= 250 {
		t.Fatalf("dark TitleBarButtonText (%d) must not be pure white", dark.TitleBarButtonText.R)
	}

	light := Resolve(ModeLight, false)
	if light.TitleBarButtonText.R >= light.TextMuted.R || light.TitleBarButtonText.R <= light.Text.R {
		t.Fatalf("light TitleBarButtonText (%d) must sit strictly between Text (%d) and TextMuted (%d)",
			light.TitleBarButtonText.R, light.Text.R, light.TextMuted.R)
	}
	if light.TitleBarButtonText.R <= 15 {
		t.Fatalf("light TitleBarButtonText (%d) must not be pure black", light.TitleBarButtonText.R)
	}
}

func TestPreviewStageThemeAdaptation(t *testing.T) {
	dark := Resolve(ModeDark, true)
	if dark.PreviewStageBg.R > 30 || dark.PreviewStageBg.G > 30 || dark.PreviewStageBg.B > 30 {
		t.Fatalf("dark PreviewStageBg must be dark, got %+v", dark.PreviewStageBg)
	}

	light := Resolve(ModeLight, false)
	if light.PreviewStageBg.R < 220 || light.PreviewStageBg.G < 220 || light.PreviewStageBg.B < 220 {
		t.Fatalf("light PreviewStageBg must be light, got %+v", light.PreviewStageBg)
	}

	for _, pal := range []Palette{dark, light} {
		diff := int(pal.PreviewOverlayText.R) - int(pal.PreviewOverlayBg.R)
		if diff < 0 {
			diff = -diff
		}
		if diff < 180 {
			t.Fatalf("dark=%v PreviewOverlayText (%+v) must strongly contrast PreviewOverlayBg (%+v)",
				pal.Dark, pal.PreviewOverlayText, pal.PreviewOverlayBg)
		}
	}

	if Spacing.RecentPopoverWidth <= 0 || Spacing.RecentPopoverMaxHeight <= 0 {
		t.Fatalf("expected positive recent popover spacing tokens, got width=%v maxHeight=%v",
			Spacing.RecentPopoverWidth, Spacing.RecentPopoverMaxHeight)
	}
}

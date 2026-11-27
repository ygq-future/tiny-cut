package components

import (
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/ui/theme"
)

func TestSwitchKnobContrastInDarkAndLight(t *testing.T) {
	dark := theme.Resolve(theme.ModeDark, true)
	darkOnKnob := SwitchKnobColor(dark, 1)
	if darkOnKnob != dark.AccentText {
		t.Fatalf("dark enabled switch knob = %+v, want AccentText %+v", darkOnKnob, dark.AccentText)
	}
	if darkOnKnob == dark.Accent {
		t.Fatal("dark enabled switch knob must contrast with white track")
	}

	light := theme.Resolve(theme.ModeLight, false)
	lightOnKnob := SwitchKnobColor(light, 1)
	if lightOnKnob != light.AccentText {
		t.Fatalf("light enabled switch knob = %+v, want AccentText %+v", lightOnKnob, light.AccentText)
	}
	if lightOnKnob == light.Accent {
		t.Fatal("light enabled switch knob must contrast with dark track")
	}
}

func TestComponentsInteractions(t *testing.T) {
	pal := theme.Resolve(theme.ModeDark, true)
	open := true
	enabled := false
	checked := false
	choice := "a"
	clicked := false

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		if Button(c, pal, "Action", ButtonOptions{Variant: ButtonPrimary, Size: ButtonSizeXS}).Clicked() {
			clicked = true
		}
		Modal(c, pal, &open, ModalOptions{Title: "Prefs", CloseLabel: "Close"}, func() {
			Switch(c, pal, &enabled, "AutoClean")
			Checkbox(c, pal, &checked, "KeepInTray")
			RadioGroup(c, pal, "Mode", &choice, []RadioOption[string]{
				{Value: "a", Label: "Alpha"},
				{Value: "b", Label: "Beta"},
			})
		})
	}, 800, 600)

	if !tester.HasText("Prefs") {
		t.Fatal("expected modal title to render")
	}
	if err := tester.Click("AutoClean"); err != nil {
		t.Fatalf("click switch failed: %v", err)
	}
	if !enabled {
		t.Fatal("expected switch to toggle on")
	}
	if err := tester.Click("KeepInTray"); err != nil {
		t.Fatalf("click checkbox failed: %v", err)
	}
	if !checked {
		t.Fatal("expected checkbox to toggle on")
	}
	if err := tester.Click("Beta"); err != nil {
		t.Fatalf("click radio option failed: %v", err)
	}
	if choice != "b" {
		t.Fatalf("expected radio choice 'b', got %q", choice)
	}
	if err := tester.Click("Close"); err != nil {
		t.Fatalf("click modal close failed: %v", err)
	}
	if open {
		t.Fatal("expected modal to close")
	}
	// Exit transition keeps modal animating briefly, then unmounts after Motion.Standard.
	tester.Advance(theme.Motion.Standard + 20*time.Millisecond)
	if tester.HasText("Prefs") {
		t.Fatal("expected modal to unmount after exit animation completes")
	}
	if err := tester.Click("Action"); err != nil {
		t.Fatalf("click button failed: %v", err)
	}
	if !clicked {
		t.Fatal("expected button click to register")
	}
}

func TestWindowControlsCallbacks(t *testing.T) {
	pal := theme.Resolve(theme.ModeDark, true)
	var minCount, maxCount, closeCount int

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		WindowControls(c, pal, WindowControlsConfig{
			MinimizeLabel: "Min",
			MaximizeLabel: "Max",
			CloseLabel:    "CloseWin",
			OnMinimize:    func() { minCount++ },
			OnMaximize:    func() { maxCount++ },
			OnClose:       func() { closeCount++ },
		})
	}, 400, 100)

	if err := tester.Click("Min"); err != nil {
		t.Fatalf("click minimize failed: %v", err)
	}
	if err := tester.Click("Max"); err != nil {
		t.Fatalf("click maximize failed: %v", err)
	}
	if err := tester.Click("CloseWin"); err != nil {
		t.Fatalf("click close failed: %v", err)
	}
	if minCount != 1 || maxCount != 1 || closeCount != 1 {
		t.Fatalf("unexpected counts: min=%d max=%d close=%d", minCount, maxCount, closeCount)
	}
}

func TestLoadingOverlayScopedBlocking(t *testing.T) {
	pal := theme.Resolve(theme.ModeDark, true)
	active := true
	insideClicks := 0
	outsideClicks := 0

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		mygoui.Row(c).Fill().Children(func() {
			// Left container covered by LoadingOverlay
			mygoui.Column(c).Size(300, 300).Clip().Children(func() {
				if Button(c, pal, "InsideBtn", ButtonOptions{}).Clicked() {
					insideClicks++
				}
				LoadingOverlay(c, pal, active, "Loading...")
			})
			// Right sibling container outside LoadingOverlay
			mygoui.Column(c).Size(300, 300).Children(func() {
				if Button(c, pal, "OutsideBtn", ButtonOptions{}).Clicked() {
					outsideClicks++
				}
			})
		})
	}, 600, 300)

	tester.Advance(theme.Motion.Fast)
	tester.Frame()
	if !tester.HasText("Loading...") {
		t.Fatal("expected loading label while overlay is active")
	}

	// Clicking inside covered container must be absorbed by the veil.
	_ = tester.Click("InsideBtn")
	if insideClicks != 0 {
		t.Fatalf("expected scoped LoadingOverlay to block clicks on InsideBtn, got %d", insideClicks)
	}

	// Clicking outside covered container must succeed normally.
	if err := tester.Click("OutsideBtn"); err != nil {
		t.Fatalf("click OutsideBtn failed: %v", err)
	}
	if outsideClicks != 1 {
		t.Fatalf("expected OutsideBtn to remain clickable while sibling overlay active, got %d", outsideClicks)
	}

	// Deactivate and allow exit animation to unmount overlay.
	active = false
	tester.Frame()
	tester.Advance(theme.Motion.Fast + 20*time.Millisecond)
	tester.Frame()
	if tester.HasText("Loading...") {
		t.Fatal("expected LoadingOverlay to unmount after exit fade")
	}
	if err := tester.Click("InsideBtn"); err != nil {
		t.Fatalf("click InsideBtn after overlay cleared failed: %v", err)
	}
	if insideClicks != 1 {
		t.Fatalf("expected InsideBtn to be clickable again, got %d", insideClicks)
	}
}

func TestButtonSize2XSCompactHeight(t *testing.T) {
	pal := theme.Resolve(theme.ModeDark, true)
	clicked := false

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		mygoui.Row(c).Padding(theme.Spacing.SM).Children(func() {
			if Button(c, pal, "InlineBtn", ButtonOptions{
				Variant: ButtonPrimary,
				Size:    ButtonSize2XS,
			}).Clicked() {
				clicked = true
			}
		})
	}, 400, 100)
	tester.Frame()

	rect, ok := tester.Find("InlineBtn")
	if !ok {
		t.Fatal("expected InlineBtn to render")
	}
	if rect.H > 18 {
		t.Fatalf("expected ButtonSize2XS height <= 18px to align with SizeXS text, got %v", rect.H)
	}
	if err := tester.Click("InlineBtn"); err != nil {
		t.Fatalf("click InlineBtn failed: %v", err)
	}
	if !clicked {
		t.Fatal("expected InlineBtn click to register")
	}
}

func TestSliderDragClampAndDisabled(t *testing.T) {
	pal := theme.Resolve(theme.ModeDark, true)
	val := 0.5
	disabledVal := 0.4
	changes := 0

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		mygoui.Column(c).Padding(theme.Spacing.SM).Gap(theme.Spacing.SM).Children(func() {
			if Slider(c, pal, &val, 0, 1, SliderOptions{
				Width: 112,
				Step:  0.05,
				Label: "VolSlider",
			}).Changed() {
				changes++
			}
			Slider(c, pal, &disabledVal, 0, 1, SliderOptions{
				Width:    112,
				Label:    "DisabledSlider",
				Disabled: true,
			})
		})
	}, 300, 140)
	tester.Frame()

	rect, ok := tester.Find("VolSlider")
	if !ok {
		t.Fatal("expected VolSlider to render")
	}
	cy := rect.Y + rect.H*0.5
	tester.Press(rect.X+6, cy)
	tester.Move(rect.X+rect.W-6, cy)
	tester.Release(rect.X+rect.W-6, cy)
	tester.Frame()

	if val != 1.0 {
		t.Fatalf("expected slider dragged to right end to equal 1.0, got %v", val)
	}
	if changes == 0 {
		t.Fatal("expected slider Changed() to fire during drag")
	}

	// Drag past left edge clamps cleanly to 0.
	tester.Press(rect.X+rect.W*0.5, cy)
	tester.Move(rect.X-20, cy)
	tester.Release(rect.X-20, cy)
	tester.Frame()
	if val != 0 {
		t.Fatalf("expected slider clamped to 0, got %v", val)
	}

	// Disabled slider ignores pointer interaction.
	disRect, ok := tester.Find("DisabledSlider")
	if !ok {
		t.Fatal("expected DisabledSlider to render")
	}
	tester.Press(disRect.X+6, disRect.Y+disRect.H*0.5)
	tester.Move(disRect.X+disRect.W-6, disRect.Y+disRect.H*0.5)
	tester.Release(disRect.X+disRect.W-6, disRect.Y+disRect.H*0.5)
	tester.Frame()
	if disabledVal != 0.4 {
		t.Fatalf("expected disabled slider value to stay 0.4, got %v", disabledVal)
	}

	// NonFocusable slider fires OnChange with final=false on drag and final=true on release without taking focus.
	nfVal := 0.2
	var events []struct {
		v     float64
		final bool
	}
	nfTester := mygoui.NewTester(func(c *mygoui.Context) {
		mygoui.Row(c).Padding(theme.Spacing.SM).Children(func() {
			Slider(c, pal, &nfVal, 0, 1, SliderOptions{
				Width:        112,
				Step:         0.1,
				Label:        "NFSlider",
				NonFocusable: true,
				OnChange: func(v float64, final bool) {
					events = append(events, struct {
						v     float64
						final bool
					}{v: v, final: final})
				},
			})
		})
	}, 200, 80)
	nfTester.Frame()

	nfRect, ok := nfTester.Find("NFSlider")
	if !ok {
		t.Fatal("expected NFSlider to render")
	}
	nfY := nfRect.Y + nfRect.H*0.5
	nfTester.Press(nfRect.X+6, nfY)
	nfTester.Move(nfRect.X+6+(nfRect.W-12)*0.8, nfY)
	nfTester.Release(nfRect.X+6+(nfRect.W-12)*0.8, nfY)
	nfTester.Frame()
	if nfVal < 0.75 || nfVal > 0.85 {
		t.Fatalf("expected NonFocusable slider value ~0.8, got %v", nfVal)
	}
	if len(events) == 0 || !events[len(events)-1].final {
		t.Fatalf("expected final=true OnChange event on release, got %+v", events)
	}
}

func TestProgressBarSmoothSpringInterpolation(t *testing.T) {
	pal := theme.Resolve(theme.ModeDark, true)
	fraction := 0.0

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		mygoui.Column(c).Padding(theme.Spacing.SM).Children(func() {
			ProgressBar(c, pal, "test-progress", fraction, theme.Spacing.ProgressBarHeight)
		})
	}, 240, 40)
	tester.Frame()

	// Step fraction forward: spring keeps frames pending instead of jumping immediately.
	fraction = 0.6
	tester.Frame()
	if !tester.FramePending() {
		t.Fatal("expected ProgressBar spring animation to keep frames pending after target step")
	}

	// Still animating mid-spring.
	tester.Advance(theme.Motion.ProgressSpringDuration / 3)
	tester.Frame()
	if !tester.FramePending() {
		t.Fatal("expected ProgressBar spring animation to still be interpolating mid-duration")
	}

	// Settles once past ProgressSpringDuration.
	tester.Advance(theme.Motion.ProgressSpringDuration * 2)
	tester.Frame()
	if tester.FramePending() {
		t.Fatal("expected ProgressBar spring animation to settle after duration")
	}

	// Indeterminate negative fraction requests continuous animation frames.
	fraction = -1
	tester.Frame()
	if !tester.FramePending() {
		t.Fatal("expected indeterminate ProgressBar to request animation frames")
	}
}

func TestButtonHoverAnimationSmoothAndSettles(t *testing.T) {
	pal := theme.Resolve(theme.ModeDark, true)
	tester := mygoui.NewTester(func(c *mygoui.Context) {
		mygoui.Row(c).Fill().Padding(theme.Spacing.LG).Children(func() {
			Button(c, pal, "HoverMe", ButtonOptions{
				Key:     "hover-btn",
				Variant: ButtonGhost,
				Size:    ButtonSizeSM,
			})
		})
	}, 400, 120)
	tester.Frame()

	rect, ok := tester.Find("HoverMe")
	if !ok {
		t.Fatal("expected HoverMe button to render")
	}

	// Moving pointer onto the button initiates a smooth hover color transition.
	tester.Move(rect.X+rect.W*0.5, rect.Y+rect.H*0.5)
	tester.Frame()
	if !tester.FramePending() {
		t.Fatal("expected hover-in color transition to keep frames pending")
	}

	tester.Advance(theme.Motion.Hover / 2)
	if !tester.FramePending() {
		t.Fatal("expected hover-in color transition to still be animating mid-duration")
	}

	tester.Advance(theme.Motion.Hover + 30*time.Millisecond)
	tester.Frame()
	if tester.FramePending() {
		t.Fatal("expected hover-in color transition to settle after Hover duration")
	}

	// Moving pointer off the button initiates a smooth hover-out transition that also settles.
	tester.Move(390, 110)
	tester.Frame()
	if !tester.FramePending() {
		t.Fatal("expected hover-out color transition to keep frames pending")
	}

	tester.Advance(theme.Motion.Hover + 30*time.Millisecond)
	tester.Frame()
	if tester.FramePending() {
		t.Fatal("expected hover-out color transition to settle after Hover duration")
	}
}

func TestTooltipDelayShortcutAndDisabledHover(t *testing.T) {
	pal := theme.Resolve(theme.ModeDark, true)
	tester := mygoui.NewTester(func(c *mygoui.Context) {
		c.SetTheme(theme.ToMyGoTheme(pal))
		mygoui.Row(c).Fill().Padding(40, 20).Gap(theme.Spacing.SM).Children(func() {
			Button(c, pal, "Open", ButtonOptions{
				Key:      "tip-open",
				Variant:  ButtonGhost,
				Size:     ButtonSizeXS,
				Tooltip:  "Open project",
				Shortcut: "Ctrl+O",
			})
			Button(c, pal, "Save", ButtonOptions{
				Key:      "tip-save",
				Variant:  ButtonGhost,
				Size:     ButtonSizeXS,
				Tooltip:  "Save project",
				Shortcut: "Ctrl+S",
			})
			Button(c, pal, "Split", ButtonOptions{
				Key:      "tip-split",
				Variant:  ButtonGhost,
				Size:     ButtonSizeXS,
				Disabled: true,
				Tooltip:  "Split clip",
				Shortcut: "S",
			})
		})
	}, 600, 200)
	tester.Frame()

	openRect, ok := tester.Find("Open")
	if !ok {
		t.Fatal("expected Open button")
	}
	saveRect, ok := tester.Find("Save")
	if !ok {
		t.Fatal("expected Save button")
	}
	splitRect, ok := tester.Find("Split")
	if !ok {
		t.Fatal("expected Split button")
	}

	// Tooltip stays hidden before TooltipDelay elapses.
	tester.Move(openRect.X+openRect.W*0.5, openRect.Y+openRect.H*0.5)
	tester.Advance(theme.Motion.TooltipDelay / 2)
	if tester.HasText("Open project") {
		t.Fatal("expected tooltip to stay hidden before TooltipDelay")
	}

	// Shows label and shortcut keycap once TooltipDelay elapses.
	tester.Advance(theme.Motion.TooltipDelay/2 + 40*time.Millisecond)
	if !tester.HasText("Open project") || !tester.HasText("Ctrl+O") {
		t.Fatalf("expected Open tooltip and Ctrl+O shortcut after delay, got texts %q", tester.Texts())
	}

	// Warm-switching to adjacent Save button shows its tooltip without full delay.
	tester.Move(saveRect.X+saveRect.W*0.5, saveRect.Y+saveRect.H*0.5)
	tester.Advance(30 * time.Millisecond)
	if !tester.HasText("Save project") || !tester.HasText("Ctrl+S") || tester.HasText("Open project") {
		t.Fatalf("expected warm-switch to Save tooltip, got texts %q", tester.Texts())
	}

	// Escape dismisses active tooltip.
	tester.Key(0, mygoui.KeyEscape)
	tester.Frame()
	if tester.HasText("Save project") {
		t.Fatal("expected Escape to dismiss active tooltip")
	}

	// Moving away and hovering a disabled button still displays its tooltip and shortcut.
	tester.Move(590, 190)
	tester.Advance(theme.Motion.TooltipDelay + 40*time.Millisecond)
	tester.Move(splitRect.X+splitRect.W*0.5, splitRect.Y+splitRect.H*0.5)
	tester.Advance(theme.Motion.TooltipDelay + 40*time.Millisecond)
	if !tester.HasText("Split clip") || !tester.HasText("S") {
		t.Fatalf("expected disabled Split button to show tooltip and shortcut, got texts %q", tester.Texts())
	}
}

func TestSlider_LightAndDarkThemeRender(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := theme.ModeLight
		if dark {
			mode = theme.ModeDark
		}
		pal := theme.Resolve(mode, dark)
		v := 0.5
		tester := mygoui.NewTester(func(c *mygoui.Context) {
			mygoui.Row(c).Background(pal.Surface).Padding(theme.Spacing.SM).Children(func() {
				Slider(c, pal, &v, 0, 1, SliderOptions{
					Width:        100,
					Height:       theme.Spacing.SliderHeight,
					Label:        "ThemeSlider",
					NonFocusable: true,
				})
			})
		}, 160, 48)
		tester.Frame()
		if _, ok := tester.Find("ThemeSlider"); !ok {
			t.Fatalf("expected ThemeSlider rendered for dark=%v", dark)
		}
	}
}

func TestVerticalSliderDragAndDragChangeCallback(t *testing.T) {
	pal := theme.Resolve(theme.ModeDark, true)
	val := 0.5
	var dragEvents []bool
	var changes []struct {
		v     float64
		final bool
	}

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		mygoui.Column(c).Background(pal.Surface).Padding(theme.Spacing.SM).Children(func() {
			Slider(c, pal, &val, 0, 1, SliderOptions{
				Vertical:     true,
				Width:        theme.Spacing.SliderHeight,
				Height:       theme.Spacing.VolumeSliderHeight,
				Step:         0.02,
				Label:        "VerticalSlider",
				CutoutBg:     pal.SurfaceElevated,
				OnDragChange: func(dragging bool) { dragEvents = append(dragEvents, dragging) },
				OnChange: func(v float64, final bool) {
					changes = append(changes, struct {
						v     float64
						final bool
					}{v: v, final: final})
				},
			})
		})
	}, 80, 140)
	tester.Frame()

	rect, ok := tester.Find("VerticalSlider")
	if !ok {
		t.Fatal("expected VerticalSlider rendered")
	}
	if rect.H <= rect.W {
		t.Fatalf("expected vertical dimensions (H > W), got %+v", rect)
	}

	cx := rect.X + rect.W*0.5
	topY := rect.Y + 6
	midY := rect.Y + rect.H*0.5
	botY := rect.Y + rect.H - 6

	tester.Press(cx, topY)
	if val != 1.0 {
		t.Fatalf("expected pressing top of vertical slider -> 1.0, got %v", val)
	}
	tester.Move(cx, midY)
	if val < 0.45 || val > 0.55 {
		t.Fatalf("expected dragging to middle -> ~0.5, got %v", val)
	}
	tester.Move(cx, botY)
	tester.Release(cx, botY)
	tester.Frame()

	if val != 0.0 {
		t.Fatalf("expected releasing at bottom -> 0.0, got %v", val)
	}
	if len(dragEvents) < 2 || !dragEvents[0] || dragEvents[len(dragEvents)-1] {
		t.Fatalf("expected OnDragChange [true, ..., false], got %+v", dragEvents)
	}
	if len(changes) == 0 || !changes[len(changes)-1].final || changes[len(changes)-1].v != 0.0 {
		t.Fatalf("expected final OnChange(0.0, true), got %+v", changes)
	}
}

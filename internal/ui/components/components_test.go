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
	choice := "a"
	clicked := false

	tester := mygoui.NewTester(func(c *mygoui.Context) {
		if Button(c, pal, "Action", ButtonOptions{Variant: ButtonPrimary, Size: ButtonSizeXS}).Clicked() {
			clicked = true
		}
		Modal(c, pal, &open, ModalOptions{Title: "Prefs", CloseLabel: "Close"}, func() {
			Switch(c, pal, &enabled, "AutoClean")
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

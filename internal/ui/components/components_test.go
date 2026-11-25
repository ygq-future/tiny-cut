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

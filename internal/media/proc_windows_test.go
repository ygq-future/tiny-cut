//go:build windows

package media

import (
	"os/exec"
	"testing"
)

func TestConfigureBackgroundCmd_SetsHiddenBelowNormalPriority(t *testing.T) {
	configureBackgroundCmd(nil)

	cmd := exec.Command("ffmpeg.exe", "-version")
	configureBackgroundCmd(cmd)
	if cmd.SysProcAttr == nil {
		t.Fatal("expected SysProcAttr to be initialized")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("expected HideWindow == true")
	}
	if cmd.SysProcAttr.CreationFlags != belowNormalPriorityClass {
		t.Fatalf("expected CreationFlags = %#x, got %#x", belowNormalPriorityClass, cmd.SysProcAttr.CreationFlags)
	}
}

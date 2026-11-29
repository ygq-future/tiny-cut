//go:build windows

package media

import (
	"os/exec"
	"syscall"
)

const belowNormalPriorityClass uint32 = 0x00004000

func hideCmdWindow(cmd *exec.Cmd) {
	if cmd != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	}
}

func configureBackgroundCmd(cmd *exec.Cmd) {
	if cmd != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: belowNormalPriorityClass,
		}
	}
}

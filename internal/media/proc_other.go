//go:build !windows

package media

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}

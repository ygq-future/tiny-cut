//go:build !windows

package app

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
)

func revealItemWithShellAPI(targetPath string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", "-R", targetPath).Run()
	case "linux":
		return exec.Command("xdg-open", filepath.Dir(targetPath)).Run()
	default:
		return fmt.Errorf("native shell reveal not implemented on %s", runtime.GOOS)
	}
}

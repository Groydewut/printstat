//go:build !windows

package app

import (
	"fmt"
	"os/exec"
	"runtime"
)

// openPath открывает каталог системным файловым менеджером.
func openPath(path string) error {
	cmdName := "xdg-open"
	if runtime.GOOS == "darwin" {
		cmdName = "open"
	}
	cmd := exec.Command(cmdName, path)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s: %w", cmdName, err)
	}
	return nil
}

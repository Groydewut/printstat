//go:build windows

package app

import (
	"fmt"
	"os/exec"
)

// openPath открывает каталог в Проводнике Windows.
func openPath(path string) error {
	cmd := exec.Command("explorer.exe", path)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("explorer.exe: %w", err)
	}
	return nil
}

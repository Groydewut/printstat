//go:build windows

package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	autostartKeyPath   = `Software\Microsoft\Windows\CurrentVersion\Run`
	autostartValueName = "PrintStat"
)

// setAutostart включает или выключает автозапуск PrintStat при входе в Windows
// через HKCU\Software\Microsoft\Windows\CurrentVersion\Run.
func setAutostart(enabled bool, configPath string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, autostartKeyPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("открыть ключ реестра: %w", err)
	}
	defer key.Close()

	if !enabled {
		err := key.DeleteValue(autostartValueName)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("удалить значение автозапуска: %w", err)
		}
		return nil
	}

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("путь к исполняемому файлу: %w", err)
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return fmt.Errorf("абсолютный путь к исполняемому файлу: %w", err)
	}
	cfg := strings.TrimSpace(configPath)
	if cfg != "" {
		cfg, err = filepath.Abs(cfg)
		if err != nil {
			return fmt.Errorf("абсолютный путь к конфигурации: %w", err)
		}
	}
	if err := key.SetStringValue(autostartValueName, autostartCommand(exe, cfg)); err != nil {
		return fmt.Errorf("записать значение автозапуска: %w", err)
	}
	return nil
}

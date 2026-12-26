package app

import "strings"

// trayCallbacks — действия пунктов меню трея.
type trayCallbacks struct {
	onOpen   func()
	onToggle func()
	onQuit   func()
}

func trayToggleTitle(running bool) string {
	if running {
		return "Поставить на паузу"
	}
	return "Возобновить мониторинг"
}

func trayStatusTitle(running bool) string {
	if running {
		return "Мониторинг: активен"
	}
	return "Мониторинг: пауза"
}

func trayTooltip(base string, running bool) string {
	base = strings.TrimSpace(base)
	if base == "" {
		base = "PrintStat"
	}
	if running {
		return base + " — мониторинг активен"
	}
	return base + " — мониторинг на паузе"
}

// autostartCommand формирует командную строку для HKCU\...\Run.
func autostartCommand(exe, configPath string) string {
	cmd := `"` + exe + `"`
	if cfg := strings.TrimSpace(configPath); cfg != "" {
		cmd += ` -config "` + cfg + `"`
	}
	return cmd
}

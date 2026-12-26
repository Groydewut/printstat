//go:build !windows

package app

// setAutostart на не-Windows ничего не делает: автозапуск реализован через
// реестр Windows (HKCU\...\Run).
func setAutostart(bool, string) error { return nil }

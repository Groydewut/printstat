//go:build !windows

package app

import "testing"

// На не-Windows трей и автозапуск — заглушки: проверяем, что они безопасны
// и не меняют состояние системы.
func TestNonWindowsTrayStubAndAutostart(t *testing.T) {
	called := 0
	c := newTrayController(trayCallbacks{
		onOpen:   func() { called++ },
		onToggle: func() { called++ },
		onQuit:   func() { called++ },
	}, "tooltip")
	c.Update(true)
	c.Update(true)
	c.Update(false)
	c.Quit()
	c.Quit()
	if called != 0 {
		t.Fatalf("заглушка трея не должна вызывать колбэки: %d", called)
	}

	if err := setAutostart(true, "/tmp/config.yaml"); err != nil {
		t.Fatalf("setAutostart(true) на не-Windows: %v", err)
	}
	if err := setAutostart(false, ""); err != nil {
		t.Fatalf("setAutostart(false) на не-Windows: %v", err)
	}
}

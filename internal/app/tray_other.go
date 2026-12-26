//go:build !windows

package app

// trayController на не-Windows — заглушка: сбор данных Windows недоступен,
// трей нужен только в целевой сборке. Интерфейс совпадает с Windows-версией.
type trayController struct {
	cb          trayCallbacks
	baseTooltip string
}

func newTrayController(cb trayCallbacks, tooltip string) *trayController {
	return &trayController{cb: cb, baseTooltip: tooltip}
}

func (t *trayController) Start()      {}
func (t *trayController) Update(bool) {}
func (t *trayController) Quit()       {}

//go:build windows

package app

import (
	_ "embed"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/getlantern/systray"
)

// trayIcon — иконка трея в формате ICO (16..256 px).
//
//go:embed assets/tray.ico
var trayIcon []byte

// trayController управляет значком и меню системного трея Windows.
// systray.Run выполняется в отдельной горутине с LockOSThread: цикл сообщений
// Windows должен оставаться на одном потоке ОС.
type trayController struct {
	cb          trayCallbacks
	baseTooltip string

	// running — последнее известное состояние мониторинга; notifyCh лишь
	// будит обработчик, чтобы он перечитал актуальное значение (без очереди
	// устаревших состояний).
	running  atomic.Bool
	notifyCh chan struct{}
	done     chan struct{}

	// mu защищает ready/quitRequested: Quit, вызванный до готовности меню,
	// запоминается и применяется в onReady (systray.Quit до создания окна
	// systray был бы потерян).
	mu            sync.Mutex
	ready         bool
	quitRequested bool

	startOnce sync.Once
	quitOnce  sync.Once
}

func newTrayController(cb trayCallbacks, tooltip string) *trayController {
	return &trayController{
		cb:          cb,
		baseTooltip: tooltip,
		notifyCh:    make(chan struct{}, 1),
		done:        make(chan struct{}),
	}
}

// Start запускает цикл трея; не блокирует вызывающую горутину.
func (t *trayController) Start() {
	t.startOnce.Do(func() {
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			systray.Run(t.onReady, t.onExit)
		}()
	})
}

// Update обновляет подписи меню и подсказку при смене состояния мониторинга.
func (t *trayController) Update(running bool) {
	if t.running.Swap(running) == running {
		return
	}
	select {
	case t.notifyCh <- struct{}{}:
	default:
	}
}

// Quit завершает цикл трея (безопасно вызывать повторно).
func (t *trayController) Quit() {
	t.quitOnce.Do(func() {
		t.mu.Lock()
		t.quitRequested = true
		ready := t.ready
		t.mu.Unlock()
		if ready {
			systray.Quit()
		}
	})
}

func (t *trayController) onExit() {
	close(t.done)
}

func (t *trayController) applyState(running bool, status, toggle *systray.MenuItem) {
	status.SetTitle(trayStatusTitle(running))
	toggle.SetTitle(trayToggleTitle(running))
	systray.SetTooltip(trayTooltip(t.baseTooltip, running))
}

func (t *trayController) onReady() {
	t.mu.Lock()
	t.ready = true
	if t.quitRequested {
		t.mu.Unlock()
		systray.Quit()
		return
	}
	systray.SetIcon(trayIcon)
	systray.SetTitle("PrintStat")
	running := t.running.Load()
	systray.SetTooltip(trayTooltip(t.baseTooltip, running))

	open := systray.AddMenuItem("Открыть дашборд", "Показать главное окно PrintStat")
	status := systray.AddMenuItem(trayStatusTitle(running), "")
	status.Disable()
	toggle := systray.AddMenuItem(trayToggleTitle(running), "Пауза или возобновление сбора статистики")
	systray.AddSeparator()
	quit := systray.AddMenuItem("Выход", "Завершить PrintStat")
	t.mu.Unlock()

	go func() {
		for {
			select {
			case <-open.ClickedCh:
				if t.cb.onOpen != nil {
					go t.cb.onOpen()
				}
			case <-toggle.ClickedCh:
				if t.cb.onToggle != nil {
					go t.cb.onToggle()
				}
			case <-quit.ClickedCh:
				if t.cb.onQuit != nil {
					go t.cb.onQuit()
				}
			case <-t.notifyCh:
				// Перечитываем актуальное состояние: несколько Update могли
				// схлопнуться в одно уведомление.
				t.applyState(t.running.Load(), status, toggle)
			case <-t.done:
				return
			}
		}
	}()
}

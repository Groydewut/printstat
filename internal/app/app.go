// Package app — прикладной слой PrintStat: жизненный цикл приложения,
// Wails-биндинги для UI, push-события, системный трей и автозапуск.
//
// Поток данных: collector → service → repository → app (UI/трей).
// App реализует service.Emitter и получает факты от сервиса; UI вызывает
// методы Bindings, которые делегируют запросы в сервис.
package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"printstat/internal/collector"
	"printstat/internal/config"
	"printstat/internal/domain"
	"printstat/internal/service"
)

// Backend — методы сервисного слоя, необходимые приложению.
// Реализуется *service.Service; в тестах подменяется фейком.
type Backend interface {
	GetPrinters(ctx context.Context) ([]domain.Printer, error)
	GetOverview(ctx context.Context) (domain.Overview, error)
	GetDailyStats(ctx context.Context, fromDate, toDate time.Time, printerID int) ([]domain.DailyStat, error)
	GetHourlyStats(ctx context.Context, hours int, printerID int) ([]domain.HourlyStat, error)
	GetTopUsers(ctx context.Context, from, to time.Time, limit int) ([]domain.UserStat, error)
	GetTopPrinters(ctx context.Context, from, to time.Time, limit int) ([]domain.PrinterStat, error)
	GetJobs(ctx context.Context, filter domain.JobFilter) (domain.JobsPage, error)
	ListJobsForExport(ctx context.Context, filter domain.JobFilter) ([]domain.PrintJob, error)

	Start(ctx context.Context) error
	Stop()
	Running() bool
	PendingStats() service.PendingStats
	DBReady() bool
	SetNotificationsEnabled(enabled bool)
}

// Collector — управление сборщиком данных (реализуется *collector.Collector).
type Collector interface {
	Start(ctx context.Context) error
	Stop()
	Running() bool
}

// Option настраивает App (используется для тестов и точек расширения).
type Option func(*App)

// WithConfigPath задаёт абсолютный путь к config.yaml (для автозапуска).
func WithConfigPath(path string) Option { return func(a *App) { a.configPath = path } }

// WithEventEmitter подменяет транспорт push-событий (по умолчанию Wails EventsEmit).
func WithEventEmitter(fn func(ctx context.Context, event string, data any)) Option {
	return func(a *App) {
		if fn != nil {
			a.emitFn = fn
		}
	}
}

// WithSaveFileDialog подменяет диалог сохранения файла (по умолчанию Wails).
func WithSaveFileDialog(fn func(ctx context.Context, opts runtime.SaveDialogOptions) (string, error)) Option {
	return func(a *App) {
		if fn != nil {
			a.saveDialogFn = fn
		}
	}
}

// WithWindowShow подменяет показ окна (по умолчанию Wails WindowShow).
func WithWindowShow(fn func(ctx context.Context)) Option {
	return func(a *App) {
		if fn != nil {
			a.showFn = fn
		}
	}
}

// WithQuitFunc подменяет завершение приложения (по умолчанию Wails Quit).
func WithQuitFunc(fn func(ctx context.Context)) Option {
	return func(a *App) {
		if fn != nil {
			a.quitFn = fn
		}
	}
}

// WithClock подменяет источник времени (для тестов имён CSV и т.п.).
func WithClock(now func() time.Time) Option {
	return func(a *App) {
		if now != nil {
			a.now = now
		}
	}
}

// WithAutostartFunc подменяет управление автозапуском (по умолчанию реестр Windows).
func WithAutostartFunc(fn func(enabled bool, configPath string) error) Option {
	return func(a *App) {
		if fn != nil {
			a.autostartFn = fn
		}
	}
}

// WithPathOpener подменяет открытие папок в проводнике (для тестов).
func WithPathOpener(fn func(path string) error) Option {
	return func(a *App) {
		if fn != nil {
			a.openPathFn = fn
		}
	}
}

// App — ядро прикладного слоя. Не связывается с Wails напрямую до OnStartup,
// поэтому создаётся до wails.Run и передаётся сервису как Emitter.
type App struct {
	cfg        *config.Config
	cfgMu      sync.RWMutex // защищает cfg при обновлении настроек из UI
	loc        *time.Location
	log        zerolog.Logger
	version    string
	configPath string
	now        func() time.Time

	svcMu sync.RWMutex
	svc   Backend
	col   Collector

	// Транспортные функции (по умолчанию Wails runtime, в тестах подменяются).
	emitFn       func(ctx context.Context, event string, data any)
	saveDialogFn func(ctx context.Context, opts runtime.SaveDialogOptions) (string, error)
	showFn       func(ctx context.Context)
	quitFn       func(ctx context.Context)
	autostartFn  func(enabled bool, configPath string) error
	openPathFn   func(path string) error

	ctxMu sync.RWMutex
	ctx   context.Context

	monOp     sync.Mutex // сериализует запуск/остановку сбора
	monMu     sync.Mutex
	monRun    bool
	monCancel context.CancelFunc

	trayOnce sync.Once
	trayMu   sync.Mutex
	tray     *trayController

	shutdownOnce sync.Once
	quitOnce     sync.Once
}

// New создаёт ядро приложения. Сервис и сборщик подключаются через Attach.
func New(cfg *config.Config, logger zerolog.Logger, version string, opts ...Option) (*App, error) {
	if cfg == nil {
		return nil, errors.New("app: config is nil")
	}
	loc, err := cfg.Location()
	if err != nil {
		return nil, fmt.Errorf("app: app.timezone: %w", err)
	}
	if version == "" {
		version = "dev"
	}
	a := &App{
		cfg:     cfg,
		loc:     loc,
		log:     logger.With().Str("component", "app").Logger(),
		version: version,
		now:     time.Now,
		emitFn: func(ctx context.Context, event string, data any) {
			runtime.EventsEmit(ctx, event, data)
		},
		saveDialogFn: runtime.SaveFileDialog,
		showFn: func(ctx context.Context) {
			runtime.WindowShow(ctx)
			runtime.WindowUnminimise(ctx)
		},
		quitFn:      runtime.Quit,
		autostartFn: setAutostart,
		openPathFn:  openPath,
	}
	for _, o := range opts {
		if o != nil {
			o(a)
		}
	}
	return a, nil
}

// Attach подключает сервис и (опционально) сборщик. Вызывается до OnStartup.
func (a *App) Attach(svc Backend, col Collector) error {
	if svc == nil {
		return errors.New("app: backend is nil")
	}
	a.svcMu.Lock()
	a.svc = svc
	a.col = col
	a.svcMu.Unlock()
	return nil
}

func (a *App) backend() Backend {
	a.svcMu.RLock()
	defer a.svcMu.RUnlock()
	return a.svc
}

func (a *App) collector() Collector {
	a.svcMu.RLock()
	defer a.svcMu.RUnlock()
	return a.col
}

func (a *App) currentContext() context.Context {
	a.ctxMu.RLock()
	defer a.ctxMu.RUnlock()
	return a.ctx
}

func (a *App) baseContext() context.Context {
	if ctx := a.currentContext(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// queryContext возвращает контекст с таймаутом для запросов к БД из биндингов.
func (a *App) queryContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(a.baseContext(), 15*time.Second)
}

// OnStartup вызывается Wails после создания окна и webview.
func (a *App) OnStartup(ctx context.Context) {
	a.ctxMu.Lock()
	a.ctx = ctx
	a.ctxMu.Unlock()

	a.log.Info().Str("version", a.version).Msg("app: запуск")
	if svc := a.backend(); svc == nil {
		a.log.Error().Msg("app: сервис не подключён")
	} else if err := svc.Start(ctx); err != nil {
		a.log.Error().Err(err).Msg("app: не удалось запустить сервис")
	}

	a.syncAutostart()

	// Системный трей и автозапуск через реестр реализованы только для Windows;
	// на других ОС настройки tray игнорируются, чтобы окно можно было закрыть.
	a.cfgMu.RLock()
	trayEnabled := a.cfg.Tray.Enabled
	collectorAutoStart := a.cfg.Collector.AutoStart
	a.cfgMu.RUnlock()
	if trayEnabled && goruntime.GOOS == "windows" {
		a.startTray()
	}
	if collectorAutoStart {
		if err := a.StartMonitoring(); err != nil {
			a.log.Error().Err(err).Msg("app: не удалось запустить мониторинг")
		}
	}
	a.emitStatus()
}

// syncAutostart приводит запись HKCU\...\Run в соответствие с конфигурацией.
// Ошибки не прерывают запуск (на не-Windows — no-op).
func (a *App) syncAutostart() {
	a.cfgMu.RLock()
	desired := a.cfg.Tray.Autostart
	a.cfgMu.RUnlock()
	if err := a.autostartFn(desired, a.configPath); err != nil {
		a.log.Warn().Err(err).Bool("enabled", desired).Msg("app: не удалось обновить автозапуск")
	}
}

// ---------------------------------------------------------------------------
// Настройки из UI
// ---------------------------------------------------------------------------

// GetSettings возвращает текущие пользовательские настройки и сведения о файлах.
func (a *App) GetSettings() SettingsDTO {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	st := SettingsDTO{
		Autostart:            a.cfg.Tray.Autostart,
		AutostartSupported:   goruntime.GOOS == "windows",
		TrayEnabled:          a.cfg.Tray.Enabled,
		StartMinimized:       a.cfg.Tray.StartMinimized,
		CloseToTray:          a.cfg.Tray.CloseToTray,
		NotificationsEnabled: a.cfg.Notifications.Enabled,
		CollectorAutoStart:   a.cfg.Collector.AutoStart,
		DataDir:              a.cfg.App.DataDir,
		ConfigPath:           a.configPath,
		LogFile:              a.cfg.Logging.File,
		DBDriver:             a.cfg.Database.DriverName(),
	}
	if st.DBDriver == config.DatabaseDriverPostgres {
		st.DBTarget = fmt.Sprintf("%s:%d/%s", a.cfg.Database.Host, a.cfg.Database.Port, a.cfg.Database.DBName)
	} else {
		st.DBTarget = a.cfg.Database.Path
	}
	return st
}

// SaveSettings сохраняет изменяемые настройки в config.yaml и применяет их:
// автозапуск и уведомления — сразу, параметры трея и автостарта сбора —
// после перезапуска (RestartRequired=true).
func (a *App) SaveSettings(update SettingsUpdateDTO) (SettingsDTO, error) {
	if strings.TrimSpace(a.configPath) == "" {
		return a.GetSettings(), errors.New("app: путь к config.yaml не задан")
	}
	old := a.settingsSnapshot()
	next := config.UserSettings{
		Autostart:            update.Autostart,
		TrayEnabled:          update.TrayEnabled,
		StartMinimized:       update.StartMinimized,
		CloseToTray:          update.CloseToTray,
		NotificationsEnabled: update.NotificationsEnabled,
		CollectorAutoStart:   update.CollectorAutoStart,
	}
	if err := config.UpdateFileSettings(a.configPath, next); err != nil {
		return a.GetSettings(), fmt.Errorf("app: сохранить настройки: %w", err)
	}

	a.cfgMu.Lock()
	a.cfg.Tray.Autostart = next.Autostart
	a.cfg.Tray.Enabled = next.TrayEnabled
	a.cfg.Tray.StartMinimized = next.StartMinimized
	a.cfg.Tray.CloseToTray = next.CloseToTray
	a.cfg.Notifications.Enabled = next.NotificationsEnabled
	a.cfg.Collector.AutoStart = next.CollectorAutoStart
	a.cfgMu.Unlock()

	restartRequired := old.TrayEnabled != next.TrayEnabled ||
		old.StartMinimized != next.StartMinimized ||
		old.CloseToTray != next.CloseToTray ||
		old.CollectorAutoStart != next.CollectorAutoStart

	if old.NotificationsEnabled != next.NotificationsEnabled {
		if svc := a.backend(); svc != nil {
			svc.SetNotificationsEnabled(next.NotificationsEnabled)
		}
	}

	var applyErr error
	if old.Autostart != next.Autostart {
		if err := a.autostartFn(next.Autostart, a.configPath); err != nil {
			a.log.Warn().Err(err).Bool("enabled", next.Autostart).Msg("app: не удалось обновить автозапуск")
			applyErr = fmt.Errorf("настройки сохранены, но не удалось изменить автозапуск: %w", err)
		}
	}

	st := a.GetSettings()
	st.RestartRequired = restartRequired
	a.log.Info().
		Bool("autostart", next.Autostart).
		Bool("notifications", next.NotificationsEnabled).
		Bool("restart_required", restartRequired).
		Msg("app: настройки сохранены")
	return st, applyErr
}

func (a *App) settingsSnapshot() config.UserSettings {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return config.UserSettingsFromConfig(a.cfg)
}

// OpenDataDir открывает папку данных приложения в проводнике.
func (a *App) OpenDataDir() error {
	a.cfgMu.RLock()
	dir := a.cfg.App.DataDir
	a.cfgMu.RUnlock()
	return a.openDir(dir, "папка данных")
}

// OpenConfigDir открывает папку с config.yaml в проводнике.
func (a *App) OpenConfigDir() error {
	dir := ""
	if strings.TrimSpace(a.configPath) != "" {
		dir = filepath.Dir(a.configPath)
	}
	if dir == "" || dir == "." {
		a.cfgMu.RLock()
		dir = a.cfg.App.DataDir
		a.cfgMu.RUnlock()
	}
	return a.openDir(dir, "папка конфигурации")
}

// OpenLogDir открывает папку с файлами журнала в проводнике.
func (a *App) OpenLogDir() error {
	a.cfgMu.RLock()
	logFile := a.cfg.Logging.File
	a.cfgMu.RUnlock()
	if strings.TrimSpace(logFile) == "" {
		return errors.New("app: запись журнала в файл отключена в config.yaml")
	}
	return a.openDir(filepath.Dir(logFile), "папка журналов")
}

func (a *App) openDir(dir, label string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return fmt.Errorf("app: %s не задана", label)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("app: создать %s: %w", label, err)
	}
	if err := a.openPathFn(dir); err != nil {
		return fmt.Errorf("app: открыть %s: %w", label, err)
	}
	return nil
}

// ShowWindow показывает окно (из трея или по запуску второго экземпляра).
func (a *App) ShowWindow() {
	ctx := a.currentContext()
	if ctx == nil {
		return
	}
	a.showFn(ctx)
}

// Quit завершает приложение (пункт «Выход» в трее, второй вызов безопасен).
func (a *App) Quit() {
	a.quitOnce.Do(func() {
		a.log.Info().Msg("app: выход по запросу")
		if t := a.getTray(); t != nil {
			t.Quit()
		}
		if ctx := a.currentContext(); ctx != nil {
			a.quitFn(ctx)
		}
	})
}

// OnShutdown вызывается Wails при завершении работы.
func (a *App) OnShutdown(_ context.Context) {
	a.Shutdown()
}

// Shutdown идемпотентно останавливает трей, сбор и сервис (финальная дозапись
// и сохранение остатка буфера в spill-файл выполняются внутри service.Stop).
func (a *App) Shutdown() {
	a.shutdownOnce.Do(func() {
		a.log.Info().Msg("app: завершение работы")
		if t := a.getTray(); t != nil {
			t.Quit()
		}

		a.monOp.Lock()
		col := a.collector()
		a.monMu.Lock()
		wasRunning := a.monRun
		a.monRun = false
		cancel := a.monCancel
		a.monCancel = nil
		a.monMu.Unlock()
		if col != nil && wasRunning {
			if cancel != nil {
				cancel()
			}
			col.Stop()
		}
		a.monOp.Unlock()

		if svc := a.backend(); svc != nil {
			svc.Stop()
		}
		a.log.Info().Msg("app: остановлено")
	})
}

// ---------------------------------------------------------------------------
// Управление мониторингом
// ---------------------------------------------------------------------------

func (a *App) monitoring() bool {
	a.monMu.Lock()
	defer a.monMu.Unlock()
	return a.monRun
}

// StartMonitoring запускает (возобновляет) сбор данных коллектором.
func (a *App) StartMonitoring() error {
	a.monOp.Lock()
	defer a.monOp.Unlock()

	col := a.collector()
	if col == nil {
		return errors.New("app: сборщик данных недоступен")
	}
	if a.monitoring() {
		return nil
	}
	ctx, cancel := context.WithCancel(a.baseContext())
	if err := col.Start(ctx); err != nil {
		cancel()
		return fmt.Errorf("app: запуск мониторинга: %w", err)
	}
	a.monMu.Lock()
	a.monRun = true
	a.monCancel = cancel
	a.monMu.Unlock()

	a.log.Info().Msg("app: мониторинг запущен")
	a.afterMonitoringChange()
	return nil
}

// PauseMonitoring приостанавливает сбор данных (сервис продолжает работать).
func (a *App) PauseMonitoring() error {
	a.monOp.Lock()
	defer a.monOp.Unlock()

	col := a.collector()
	if col == nil {
		return errors.New("app: сборщик данных недоступен")
	}
	a.monMu.Lock()
	if !a.monRun {
		a.monMu.Unlock()
		return nil
	}
	a.monRun = false
	cancel := a.monCancel
	a.monCancel = nil
	a.monMu.Unlock()

	if cancel != nil {
		cancel()
	}
	col.Stop()
	a.log.Info().Msg("app: мониторинг приостановлен")
	a.afterMonitoringChange()
	return nil
}

// ToggleMonitoring переключает паузу/возобновление и возвращает статус.
func (a *App) ToggleMonitoring() (StatusDTO, error) {
	var err error
	if a.monitoring() {
		err = a.PauseMonitoring()
	} else {
		err = a.StartMonitoring()
	}
	return a.GetStatus(), err
}

func (a *App) afterMonitoringChange() {
	if t := a.getTray(); t != nil {
		t.Update(a.monitoring())
	}
	a.emitStatus()
}

// GetStatus собирает диагностическое состояние для UI.
func (a *App) GetStatus() StatusDTO {
	st := StatusDTO{
		Monitoring:          a.monitoring(),
		MonitoringAvailable: a.collector() != nil,
	}
	if col := a.collector(); col != nil {
		if p, ok := col.(interface {
			EventLogStatus() collector.EventLogStatus
		}); ok {
			es := p.EventLogStatus()
			st.EventLogChannel = es.Channel
			st.EventLogEnabled = es.Enabled
			st.EventLogKnown = es.Known
			st.EventLogAutoEnable = es.AutoEnable
			st.EventLogSubscribed = es.Subscribed
			st.EventLogError = es.Error
		}
	}
	if svc := a.backend(); svc != nil {
		st.ServiceRunning = svc.Running()
		st.DBReady = svc.DBReady()
		ps := svc.PendingStats()
		st.PendingQueued = ps.Queued
		st.PendingPrinters = ps.Printers
		st.Spilled = ps.Spilled
		st.Dropped = ps.Dropped
		st.SpillPendingBytes = ps.SpillPendingBytes
	}
	return st
}

// EnableEventLog запрашивает повышение прав (UAC) и включает журнал печати
// Windows. По завершении отправляет обновлённый статус в UI.
func (a *App) EnableEventLog() error {
	col := a.collector()
	en, ok := col.(interface {
		EnableEventLog(ctx context.Context) error
	})
	if !ok {
		return errors.New("app: управление журналом событий недоступно")
	}
	ctx, cancel := context.WithTimeout(a.baseContext(), 2*time.Minute)
	defer cancel()
	err := en.EnableEventLog(ctx)
	a.emitStatus()
	return err
}

// ---------------------------------------------------------------------------
// Push-события для UI (реализация service.Emitter)
// ---------------------------------------------------------------------------

// JobAdded — сервис принял новое задание печати (дубликаты не эмитятся).
func (a *App) JobAdded(job domain.PrintJob) {
	if a.currentContext() == nil {
		return
	}
	a.emit(EventJobCompleted, toJobDTO(job))
}

// PrinterChanged — у принтера изменилось видимое состояние.
func (a *App) PrinterChanged(printer domain.Printer) {
	if a.currentContext() == nil {
		return
	}
	a.emit(EventPrinterStatusChanged, toPrinterDTO(printer))
}

func (a *App) emit(event string, data any) {
	ctx := a.currentContext()
	if ctx == nil {
		return
	}
	a.emitFn(ctx, event, data)
}

func (a *App) emitStatus() {
	a.emit(EventStatusChanged, a.GetStatus())
}

// ---------------------------------------------------------------------------
// Системный трей
// ---------------------------------------------------------------------------

func (a *App) startTray() {
	a.cfgMu.RLock()
	tooltip := a.cfg.Tray.Tooltip
	a.cfgMu.RUnlock()
	a.trayOnce.Do(func() {
		t := newTrayController(trayCallbacks{
			onOpen: a.ShowWindow,
			onToggle: func() {
				if _, err := a.ToggleMonitoring(); err != nil {
					a.log.Warn().Err(err).Msg("app: переключение мониторинга из трея не удалось")
				}
			},
			onQuit: a.Quit,
		}, tooltip)
		t.Update(a.monitoring())
		a.trayMu.Lock()
		a.tray = t
		a.trayMu.Unlock()
		t.Start()
	})
}

func (a *App) getTray() *trayController {
	a.trayMu.Lock()
	defer a.trayMu.Unlock()
	return a.tray
}

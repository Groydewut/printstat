package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"printstat/internal/domain"
)

// Bindings — методы, экспортируемые в JavaScript (Wails Bind).
// Содержит только операции UI; жизненный цикл и внутренние детали
// остаются в App.
type Bindings struct {
	app *App
}

// NewBindings создаёт фасад для Wails-биндингов поверх ядра приложения.
func NewBindings(a *App) *Bindings {
	return &Bindings{app: a}
}

func (b *Bindings) backend() (Backend, error) {
	if b == nil || b.app == nil {
		return nil, errors.New("app: не инициализировано")
	}
	svc := b.app.backend()
	if svc == nil {
		return nil, errors.New("app: сервис недоступен")
	}
	return svc, nil
}

// GetAppInfo возвращает сведения о приложении и настройках отображения.
func (b *Bindings) GetAppInfo() AppInfoDTO {
	a := b.app
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	c := a.cfg
	return AppInfoDTO{
		Name:                 c.App.Name,
		Version:              a.version,
		Title:                c.UI.Title,
		Timezone:             c.App.Timezone,
		DataDir:              c.App.DataDir,
		ConfigPath:           a.configPath,
		DashboardDays:        c.UI.DashboardDays,
		TopLimit:             c.UI.TopLimit,
		JobsPageSize:         c.UI.JobsPageSize,
		TrayEnabled:          c.Tray.Enabled,
		CloseToTray:          c.Tray.CloseToTray,
		Autostart:            c.Tray.Autostart,
		CollectorAutoStart:   c.Collector.AutoStart,
		NotificationsEnabled: c.Notifications.Enabled,
	}
}

// GetStatus возвращает состояние мониторинга, БД и буфера записи.
func (b *Bindings) GetStatus() StatusDTO {
	return b.app.GetStatus()
}

// GetSettings возвращает пользовательские настройки и сведения о файлах.
func (b *Bindings) GetSettings() SettingsDTO {
	if b == nil || b.app == nil {
		return SettingsDTO{}
	}
	return b.app.GetSettings()
}

// SaveSettings сохраняет настройки в config.yaml и применяет их.
func (b *Bindings) SaveSettings(update SettingsUpdateDTO) (SettingsDTO, error) {
	if b == nil || b.app == nil {
		return SettingsDTO{}, errors.New("app: не инициализировано")
	}
	return b.app.SaveSettings(update)
}

// OpenDataDir открывает папку данных в проводнике.
func (b *Bindings) OpenDataDir() error {
	if b == nil || b.app == nil {
		return errors.New("app: не инициализировано")
	}
	return b.app.OpenDataDir()
}

// OpenConfigDir открывает папку с config.yaml в проводнике.
func (b *Bindings) OpenConfigDir() error {
	if b == nil || b.app == nil {
		return errors.New("app: не инициализировано")
	}
	return b.app.OpenConfigDir()
}

// OpenLogDir открывает папку с журналами в проводнике.
func (b *Bindings) OpenLogDir() error {
	if b == nil || b.app == nil {
		return errors.New("app: не инициализировано")
	}
	return b.app.OpenLogDir()
}

// PauseMonitoring ставит сбор данных на паузу.
func (b *Bindings) PauseMonitoring() error {
	if b == nil || b.app == nil {
		return errors.New("app: не инициализировано")
	}
	return b.app.PauseMonitoring()
}

// ResumeMonitoring возобновляет сбор данных.
func (b *Bindings) ResumeMonitoring() error {
	if b == nil || b.app == nil {
		return errors.New("app: не инициализировано")
	}
	return b.app.StartMonitoring()
}

// ToggleMonitoring переключает паузу/возобновление и возвращает статус.
func (b *Bindings) ToggleMonitoring() (StatusDTO, error) {
	if b == nil || b.app == nil {
		return StatusDTO{}, errors.New("app: не инициализировано")
	}
	return b.app.ToggleMonitoring()
}

// EnableEventLog запрашивает права администратора и включает журнал печати Windows.
func (b *Bindings) EnableEventLog() error {
	if b == nil || b.app == nil {
		return errors.New("app: не инициализировано")
	}
	return b.app.EnableEventLog()
}

// GetPrinters возвращает принтеры и их актуальное состояние.
func (b *Bindings) GetPrinters() ([]PrinterDTO, error) {
	svc, err := b.backend()
	if err != nil {
		return nil, err
	}
	ctx, cancel := b.app.queryContext()
	defer cancel()
	rows, err := svc.GetPrinters(ctx)
	if err != nil {
		return nil, fmt.Errorf("не удалось получить принтеры: %w", err)
	}
	return toPrinterDTOs(rows), nil
}

// GetOverviewKPI возвращает KPI верхних карточек дашборда.
func (b *Bindings) GetOverviewKPI() (OverviewDTO, error) {
	svc, err := b.backend()
	if err != nil {
		return OverviewDTO{}, err
	}
	ctx, cancel := b.app.queryContext()
	defer cancel()
	ov, err := svc.GetOverview(ctx)
	if err != nil {
		return OverviewDTO{}, fmt.Errorf("не удалось получить сводку: %w", err)
	}
	return toOverviewDTO(ov), nil
}

// GetDailyStats возвращает дневную статистику за [from, to] включительно.
// Даты: YYYY-MM-DD (календарные в поясе приложения) или RFC3339.
func (b *Bindings) GetDailyStats(from, to string, printerID int) ([]DailyStatDTO, error) {
	svc, err := b.backend()
	if err != nil {
		return nil, err
	}
	fromDate, err := b.app.parseDateParam("from", from)
	if err != nil {
		return nil, err
	}
	toDate, err := b.app.parseDateParam("to", to)
	if err != nil {
		return nil, err
	}
	ctx, cancel := b.app.queryContext()
	defer cancel()
	rows, err := svc.GetDailyStats(ctx, fromDate, toDate, printerID)
	if err != nil {
		return nil, fmt.Errorf("не удалось получить статистику по дням: %w", err)
	}
	return toDailyStatDTOs(rows), nil
}

// GetHourlyStats возвращает активность по часам (0..23) за последние hours часов.
func (b *Bindings) GetHourlyStats(hours int, printerID int) ([]HourlyStatDTO, error) {
	svc, err := b.backend()
	if err != nil {
		return nil, err
	}
	ctx, cancel := b.app.queryContext()
	defer cancel()
	rows, err := svc.GetHourlyStats(ctx, hours, printerID)
	if err != nil {
		return nil, fmt.Errorf("не удалось получить статистику по часам: %w", err)
	}
	return toHourlyStatDTOs(rows), nil
}

// GetTopUsers возвращает топ пользователей за [from, to).
func (b *Bindings) GetTopUsers(limit int, from, to string) ([]UserStatDTO, error) {
	svc, err := b.backend()
	if err != nil {
		return nil, err
	}
	fromT, err := b.app.parseDateParam("from", from)
	if err != nil {
		return nil, err
	}
	toT, err := b.app.parseDateParam("to", to)
	if err != nil {
		return nil, err
	}
	ctx, cancel := b.app.queryContext()
	defer cancel()
	rows, err := svc.GetTopUsers(ctx, fromT, toT, limit)
	if err != nil {
		return nil, fmt.Errorf("не удалось получить топ пользователей: %w", err)
	}
	return toUserStatDTOs(rows), nil
}

// GetTopPrinters возвращает топ принтеров за [from, to).
func (b *Bindings) GetTopPrinters(limit int, from, to string) ([]PrinterStatDTO, error) {
	svc, err := b.backend()
	if err != nil {
		return nil, err
	}
	fromT, err := b.app.parseDateParam("from", from)
	if err != nil {
		return nil, err
	}
	toT, err := b.app.parseDateParam("to", to)
	if err != nil {
		return nil, err
	}
	ctx, cancel := b.app.queryContext()
	defer cancel()
	rows, err := svc.GetTopPrinters(ctx, fromT, toT, limit)
	if err != nil {
		return nil, fmt.Errorf("не удалось получить топ принтеров: %w", err)
	}
	return toPrinterStatDTOs(rows), nil
}

// GetJobs возвращает страницу журнала заданий по фильтру.
func (b *Bindings) GetJobs(filter JobFilterDTO) (JobsPageDTO, error) {
	svc, err := b.backend()
	if err != nil {
		return JobsPageDTO{}, err
	}
	f, err := b.app.jobFilter(filter)
	if err != nil {
		return JobsPageDTO{}, err
	}
	ctx, cancel := b.app.queryContext()
	defer cancel()
	page, err := svc.GetJobs(ctx, f)
	if err != nil {
		return JobsPageDTO{}, fmt.Errorf("не удалось получить журнал заданий: %w", err)
	}
	return toJobsPageDTO(page), nil
}

// parseDateParam разбирает YYYY-MM-DD (локальная полночь приложения) или RFC3339.
func (a *App) parseDateParam(name, value string) (time.Time, error) {
	s := strings.TrimSpace(value)
	if s == "" {
		return time.Time{}, fmt.Errorf("app: параметр %s обязателен (YYYY-MM-DD или RFC3339)", name)
	}
	if t, err := time.ParseInLocation("2006-01-02", s, a.loc); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.In(a.loc), nil
	}
	return time.Time{}, fmt.Errorf("app: некорректная дата %s=%q (ожидается YYYY-MM-DD или RFC3339)", name, value)
}

func (a *App) jobFilter(dto JobFilterDTO) (domain.JobFilter, error) {
	f := domain.JobFilter{
		PrinterID: dto.PrinterID,
		UserName:  strings.TrimSpace(dto.UserName),
		Search:    strings.TrimSpace(dto.Search),
		Status:    strings.TrimSpace(dto.Status),
		Limit:     dto.Limit,
		Offset:    dto.Offset,
	}
	if strings.TrimSpace(dto.From) != "" {
		t, err := a.parseDateParam("from", dto.From)
		if err != nil {
			return f, err
		}
		f.From = &t
	}
	if strings.TrimSpace(dto.To) != "" {
		t, err := a.parseDateParam("to", dto.To)
		if err != nil {
			return f, err
		}
		f.To = &t
	}
	return f, nil
}

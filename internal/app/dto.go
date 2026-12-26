package app

import (
	"time"

	"printstat/internal/domain"
)

// Имена push-событий Wails (Go → JS).
const (
	EventJobCompleted         = "job:completed"
	EventPrinterStatusChanged = "printer:status_changed"
	EventStatusChanged        = "status:changed"
)

// PrinterDTO — принтер и его актуальное состояние для UI.
type PrinterDTO struct {
	ID              int        `json:"id"`
	Name            string     `json:"name"`
	PortName        string     `json:"port_name"`
	DriverName      string     `json:"driver_name"`
	IsNetwork       bool       `json:"is_network"`
	IPAddress       string     `json:"ip_address"`
	IsDefault       bool       `json:"is_default"`
	CurrentStatus   string     `json:"current_status"`
	StatusErrorCode int        `json:"status_error_code"`
	TonerLevel      *int16     `json:"toner_level"`
	LastSeenAt      *time.Time `json:"last_seen_at"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// OverviewDTO — KPI верхних карточек дашборда.
type OverviewDTO struct {
	TodayPages     int64   `json:"today_pages"`
	MonthPages     int64   `json:"month_pages"`
	TotalPages     int64   `json:"total_pages"`
	PrintersTotal  int     `json:"printers_total"`
	ActivePrinters int     `json:"active_printers"`
	Errors24h      int64   `json:"errors_24h"`
	AvgDurationMs  float64 `json:"avg_duration_ms"`
}

// DailyStatDTO — агрегат по одному дню (Date — YYYY-MM-DD).
type DailyStatDTO struct {
	Date        string `json:"date"`
	PrinterID   int    `json:"printer_id"`
	TotalPages  int64  `json:"total_pages"`
	ColorPages  int64  `json:"color_pages"`
	BWPages     int64  `json:"bw_pages"`
	JobsCount   int64  `json:"jobs_count"`
	ErrorsCount int64  `json:"errors_count"`
}

// HourlyStatDTO — агрегат по часу локального времени (0..23).
type HourlyStatDTO struct {
	Hour       int   `json:"hour"`
	TotalPages int64 `json:"total_pages"`
	ColorPages int64 `json:"color_pages"`
	BWPages    int64 `json:"bw_pages"`
	JobsCount  int64 `json:"jobs_count"`
}

// UserStatDTO — строка топа пользователей.
type UserStatDTO struct {
	UserName   string `json:"user_name"`
	Pages      int64  `json:"pages"`
	ColorPages int64  `json:"color_pages"`
	JobsCount  int64  `json:"jobs_count"`
}

// PrinterStatDTO — строка топа принтеров.
type PrinterStatDTO struct {
	PrinterID   int    `json:"printer_id"`
	PrinterName string `json:"printer_name"`
	Pages       int64  `json:"pages"`
	ColorPages  int64  `json:"color_pages"`
	JobsCount   int64  `json:"jobs_count"`
}

// JobDTO — задание печати для журнала.
type JobDTO struct {
	ID           int64     `json:"id"`
	JobUID       string    `json:"job_uid"`
	PrinterID    int       `json:"printer_id"`
	PrinterName  string    `json:"printer_name"`
	SpoolJobID   *int64    `json:"spool_job_id"`
	UserName     string    `json:"user_name"`
	DocumentName string    `json:"document_name"`
	Pages        int       `json:"pages"`
	Copies       int       `json:"copies"`
	TotalPages   int64     `json:"total_pages"`
	SizeBytes    int64     `json:"size_bytes"`
	IsColor      bool      `json:"is_color"`
	Status       string    `json:"status"`
	DurationMs   *int64    `json:"duration_ms"`
	MachineName  string    `json:"machine_name"`
	PrintedAt    time.Time `json:"printed_at"`
	CreatedAt    time.Time `json:"created_at"`
}

// JobsPageDTO — страница журнала заданий.
type JobsPageDTO struct {
	Items  []JobDTO `json:"items"`
	Total  int64    `json:"total"`
	Limit  int      `json:"limit"`
	Offset int      `json:"offset"`
}

// JobFilterDTO — фильтр журнала заданий.
//
// From/To — RFC3339 либо YYYY-MM-DD (локальная полночь приложения).
// Диапазон полуоткрытый: From включительно, To исключительно.
type JobFilterDTO struct {
	PrinterID int    `json:"printer_id"`
	UserName  string `json:"user_name"`
	Search    string `json:"search"`
	Status    string `json:"status"`
	From      string `json:"from"`
	To        string `json:"to"`
	Limit     int    `json:"limit"`
	Offset    int    `json:"offset"`
}

// StatusDTO — состояние мониторинга, БД, буфера отложенной записи и
// журнала печати Windows (Event Log).
type StatusDTO struct {
	Monitoring          bool   `json:"monitoring"`
	MonitoringAvailable bool   `json:"monitoring_available"`
	ServiceRunning      bool   `json:"service_running"`
	DBReady             bool   `json:"db_ready"`
	PendingQueued       int    `json:"pending_queued"`
	PendingPrinters     int    `json:"pending_printers"`
	Spilled             int64  `json:"spilled"`
	Dropped             int64  `json:"dropped"`
	SpillPendingBytes   int64  `json:"spill_pending_bytes"`
	EventLogChannel     string `json:"event_log_channel"`
	EventLogEnabled     bool   `json:"event_log_enabled"`
	EventLogKnown       bool   `json:"event_log_known"`
	EventLogAutoEnable  bool   `json:"event_log_auto_enable"`
	EventLogSubscribed  bool   `json:"event_log_subscribed"`
	EventLogError       string `json:"event_log_error"`
}

// SettingsDTO — пользовательские настройки и сведения о файлах/хранилище.
type SettingsDTO struct {
	Autostart            bool   `json:"autostart"`
	AutostartSupported   bool   `json:"autostart_supported"`
	TrayEnabled          bool   `json:"tray_enabled"`
	StartMinimized       bool   `json:"start_minimized"`
	CloseToTray          bool   `json:"close_to_tray"`
	NotificationsEnabled bool   `json:"notifications_enabled"`
	CollectorAutoStart   bool   `json:"collector_auto_start"`
	DataDir              string `json:"data_dir"`
	ConfigPath           string `json:"config_path"`
	LogFile              string `json:"log_file"`
	DBDriver             string `json:"db_driver"`
	DBTarget             string `json:"db_target"`
	RestartRequired      bool   `json:"restart_required"`
}

// SettingsUpdateDTO — изменяемые из UI поля настроек (SaveSettings).
type SettingsUpdateDTO struct {
	Autostart            bool `json:"autostart"`
	TrayEnabled          bool `json:"tray_enabled"`
	StartMinimized       bool `json:"start_minimized"`
	CloseToTray          bool `json:"close_to_tray"`
	NotificationsEnabled bool `json:"notifications_enabled"`
	CollectorAutoStart   bool `json:"collector_auto_start"`
}

// AppInfoDTO — неизменяемые сведения о приложении и настройках отображения.
type AppInfoDTO struct {
	Name                 string `json:"name"`
	Version              string `json:"version"`
	Title                string `json:"title"`
	Timezone             string `json:"timezone"`
	DataDir              string `json:"data_dir"`
	ConfigPath           string `json:"config_path"`
	DashboardDays        int    `json:"dashboard_days"`
	TopLimit             int    `json:"top_limit"`
	JobsPageSize         int    `json:"jobs_page_size"`
	TrayEnabled          bool   `json:"tray_enabled"`
	CloseToTray          bool   `json:"close_to_tray"`
	Autostart            bool   `json:"autostart"`
	CollectorAutoStart   bool   `json:"collector_auto_start"`
	NotificationsEnabled bool   `json:"notifications_enabled"`
}

func toPrinterDTO(p domain.Printer) PrinterDTO {
	return PrinterDTO{
		ID:              p.ID,
		Name:            p.Name,
		PortName:        p.PortName,
		DriverName:      p.DriverName,
		IsNetwork:       p.IsNetwork,
		IPAddress:       p.IPAddress,
		IsDefault:       p.IsDefault,
		CurrentStatus:   p.CurrentStatus,
		StatusErrorCode: p.StatusErrorCode,
		TonerLevel:      p.TonerLevel,
		LastSeenAt:      p.LastSeenAt,
		CreatedAt:       p.CreatedAt,
		UpdatedAt:       p.UpdatedAt,
	}
}

func toPrinterDTOs(rows []domain.Printer) []PrinterDTO {
	out := make([]PrinterDTO, len(rows))
	for i, p := range rows {
		out[i] = toPrinterDTO(p)
	}
	return out
}

func toOverviewDTO(o domain.Overview) OverviewDTO {
	return OverviewDTO{
		TodayPages:     o.TodayPages,
		MonthPages:     o.MonthPages,
		TotalPages:     o.TotalPages,
		PrintersTotal:  o.PrintersTotal,
		ActivePrinters: o.ActivePrinters,
		Errors24h:      o.Errors24h,
		AvgDurationMs:  o.AvgDurationMs,
	}
}

func toDailyStatDTOs(rows []domain.DailyStat) []DailyStatDTO {
	out := make([]DailyStatDTO, len(rows))
	for i, s := range rows {
		out[i] = DailyStatDTO{
			Date:        s.Date.Format("2006-01-02"),
			PrinterID:   s.PrinterID,
			TotalPages:  s.TotalPages,
			ColorPages:  s.ColorPages,
			BWPages:     s.BWPages,
			JobsCount:   s.JobsCount,
			ErrorsCount: s.ErrorsCount,
		}
	}
	return out
}

func toHourlyStatDTOs(rows []domain.HourlyStat) []HourlyStatDTO {
	out := make([]HourlyStatDTO, len(rows))
	for i, s := range rows {
		out[i] = HourlyStatDTO{
			Hour:       s.Hour,
			TotalPages: s.TotalPages,
			ColorPages: s.ColorPages,
			BWPages:    s.BWPages,
			JobsCount:  s.JobsCount,
		}
	}
	return out
}

func toUserStatDTOs(rows []domain.UserStat) []UserStatDTO {
	out := make([]UserStatDTO, len(rows))
	for i, s := range rows {
		out[i] = UserStatDTO{
			UserName:   s.UserName,
			Pages:      s.Pages,
			ColorPages: s.ColorPages,
			JobsCount:  s.JobsCount,
		}
	}
	return out
}

func toPrinterStatDTOs(rows []domain.PrinterStat) []PrinterStatDTO {
	out := make([]PrinterStatDTO, len(rows))
	for i, s := range rows {
		out[i] = PrinterStatDTO{
			PrinterID:   s.PrinterID,
			PrinterName: s.PrinterName,
			Pages:       s.Pages,
			ColorPages:  s.ColorPages,
			JobsCount:   s.JobsCount,
		}
	}
	return out
}

func toJobDTO(j domain.PrintJob) JobDTO {
	return JobDTO{
		ID:           j.ID,
		JobUID:       j.JobUID,
		PrinterID:    j.PrinterID,
		PrinterName:  j.PrinterName,
		SpoolJobID:   j.SpoolJobID,
		UserName:     j.UserName,
		DocumentName: j.DocumentName,
		Pages:        j.Pages,
		Copies:       j.Copies,
		TotalPages:   j.TotalPages,
		SizeBytes:    j.SizeBytes,
		IsColor:      j.IsColor,
		Status:       j.Status,
		DurationMs:   j.DurationMs,
		MachineName:  j.MachineName,
		PrintedAt:    j.PrintedAt,
		CreatedAt:    j.CreatedAt,
	}
}

func toJobDTOs(rows []domain.PrintJob) []JobDTO {
	out := make([]JobDTO, len(rows))
	for i, j := range rows {
		out[i] = toJobDTO(j)
	}
	return out
}

func toJobsPageDTO(p domain.JobsPage) JobsPageDTO {
	return JobsPageDTO{
		Items:  toJobDTOs(p.Items),
		Total:  p.Total,
		Limit:  p.Limit,
		Offset: p.Offset,
	}
}

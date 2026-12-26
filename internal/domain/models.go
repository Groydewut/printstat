// Package domain содержит доменные модели и константы PrintStat.
// Пакет не зависит от БД, Wails и Windows API.
package domain

import "time"

// Printer — справочник принтеров и его последнее известное состояние.
type Printer struct {
	ID              int
	Name            string
	PortName        string
	DriverName      string
	IsNetwork       bool
	IPAddress       string
	IsDefault       bool
	CurrentStatus   string
	StatusErrorCode int
	TonerLevel      *int16 // 0..100; nil — неизвестно
	LastSeenAt      *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// PrintJob — запись о задании печати.
//
// Pages — количество страниц в задании без учёта копий (Event 307, Param8),
// TotalPages — физических страниц = Pages * Copies.
type PrintJob struct {
	ID           int64
	JobUID       string
	PrinterID    int
	PrinterName  string // заполняется JOIN-ом при чтении
	SpoolJobID   *int64
	UserName     string
	DocumentName string
	Pages        int
	Copies       int
	TotalPages   int64
	SizeBytes    int64
	IsColor      bool
	Status       string
	DurationMs   *int64
	MachineName  string
	PrintedAt    time.Time
	CreatedAt    time.Time
}

// PrinterEvent — событие/ошибка принтера.
type PrinterEvent struct {
	ID          int64
	EventUID    string // пусто => NULL в БД (уникальность не проверяется)
	PrinterID   int
	PrinterName string
	EventType   string
	ErrorCode   int
	Message     string
	CreatedAt   time.Time
}

// DailyStat — агрегат по принтеру за локальную дату.
type DailyStat struct {
	Date        time.Time
	PrinterID   int
	TotalPages  int64
	ColorPages  int64
	BWPages     int64
	JobsCount   int64
	ErrorsCount int64
}

// Overview — KPI для верхних карточек дашборда.
type Overview struct {
	TodayPages     int64
	MonthPages     int64
	TotalPages     int64
	PrintersTotal  int
	ActivePrinters int
	Errors24h      int64
	AvgDurationMs  float64 // среднее время печати завершённых заданий за окно AvgFrom..Now
}

// HourlyStat — агрегат по часу локального времени (Hour 0..23).
type HourlyStat struct {
	Hour       int
	TotalPages int64
	ColorPages int64
	BWPages    int64
	JobsCount  int64
}

// UserStat — агрегат по пользователю для Топ-пользователей.
type UserStat struct {
	UserName   string
	Pages      int64
	ColorPages int64
	JobsCount  int64
}

// PrinterStat — агрегат по принтеру для Топ-принтеров.
type PrinterStat struct {
	PrinterID   int
	PrinterName string
	Pages       int64
	ColorPages  int64
	JobsCount   int64
}

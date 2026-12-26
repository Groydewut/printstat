// Package repository реализует доступ к хранилищу данных PrintStat:
// SQLite (по умолчанию) и PostgreSQL (опционально) через интерфейс Store.
package repository

import (
	"context"
	"time"

	"printstat/internal/domain"
)

// Store — контракт хранилища для сервисного слоя.
type Store interface {
	// Ping проверяет доступность хранилища.
	Ping(ctx context.Context) error
	// EnsureReady проверяет соединение и (при auto_migrate) применяет миграции.
	// Идемпотентна; вызывается при старте и перед дозаписью буфера после обрыва.
	EnsureReady(ctx context.Context) error
	// Close закрывает пул соединений.
	Close()

	// --- Принтеры ---

	// EnsurePrinter возвращает принтер по имени, создавая минимальную запись при отсутствии.
	EnsurePrinter(ctx context.Context, name string) (domain.Printer, error)
	// SavePrinter вставляет или полностью обновляет состояние принтера (по name).
	SavePrinter(ctx context.Context, printer domain.Printer) (domain.Printer, error)
	// ListPrinters возвращает все принтеры, отсортированные по имени.
	ListPrinters(ctx context.Context) ([]domain.Printer, error)

	// --- Запись заданий и событий (идемпотентно) ---

	// RecordJob записывает задание и в той же транзакции обновляет daily_stats.
	// Возвращает true, если задание было вставлено; false — дубликат job_uid.
	RecordJob(ctx context.Context, rec JobRecord) (inserted bool, err error)
	// RecordJobs записывает пачку заданий в одной транзакции.
	// Возвращает количество реально вставленных заданий.
	RecordJobs(ctx context.Context, recs []JobRecord) (inserted int, err error)
	// RecordEvent записывает событие принтера; event_uid защищает от повторов.
	RecordEvent(ctx context.Context, event domain.PrinterEvent) (inserted bool, err error)
	// RecordEvents записывает пачку событий в одной транзакции.
	RecordEvents(ctx context.Context, events []domain.PrinterEvent) (inserted int, err error)

	// --- Аналитика дашборда и журнал ---

	GetOverview(ctx context.Context, params OverviewParams) (domain.Overview, error)
	// GetDailyStats возвращает строки daily_stats за [fromDate, toDate] включительно.
	// Дни без записей не возвращаются (заполнение нулями — на стороне сервиса).
	GetDailyStats(ctx context.Context, fromDate, toDate time.Time, printerID int) ([]domain.DailyStat, error)
	// GetHourlyStats агрегирует завершённые задания за [from, to) по часу локального
	// времени (0..23) в часовом поясе loc. Возвращает только непустые часы.
	GetHourlyStats(ctx context.Context, from, to time.Time, printerID int, loc *time.Location) ([]domain.HourlyStat, error)
	GetTopUsers(ctx context.Context, from, to time.Time, limit int) ([]domain.UserStat, error)
	GetTopPrinters(ctx context.Context, from, to time.Time, limit int) ([]domain.PrinterStat, error)
	// GetJobs возвращает страницу журнала и общее число подходящих записей.
	GetJobs(ctx context.Context, filter domain.JobFilter) (domain.JobsPage, error)
	// ListJobsForExport возвращает все задания по фильтру без пагинации.
	ListJobsForExport(ctx context.Context, filter domain.JobFilter) ([]domain.PrintJob, error)
}

// JobRecord — задание вместе с локальной датой, к которой относится его статистика.
type JobRecord struct {
	Job      domain.PrintJob
	StatDate time.Time
}

// OverviewParams — параметры расчёта KPI.
//
// Today — гражданская дата «сегодня» в часовом поясе приложения (важны Y/M/D).
// Now — текущий момент для окна последних 24 часов.
// AvgFrom — начало окна усреднения времени печати (обычно Now-30d).
type OverviewParams struct {
	Today   time.Time
	Now     time.Time
	AvgFrom time.Time
}

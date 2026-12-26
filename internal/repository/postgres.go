package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"printstat/internal/config"
	"printstat/internal/domain"
)

// Postgres — реализация Store поверх pgxpool. Безопасна для конкурентного использования.
type Postgres struct {
	pool        *pgxpool.Pool
	autoMigrate bool
}

var _ Store = (*Postgres)(nil)

// Open создаёт пул соединений без проверки доступности БД.
// Это позволяет приложению стартовать и буферизовать события, даже если
// PostgreSQL временно недоступен; готовность проверяется через EnsureReady.
func Open(ctx context.Context, cfg config.DatabaseConfig) (*Postgres, error) {
	if cfg.MaxConns < 1 {
		return nil, errors.New("repository: database.max_conns must be >= 1")
	}
	if cfg.MinConns < 0 || cfg.MinConns > cfg.MaxConns {
		return nil, errors.New("repository: database.min_conns must be in 0..max_conns")
	}

	poolCfg, err := pgxpool.ParseConfig(cfg.DSN())
	if err != nil {
		return nil, fmt.Errorf("repository: parse database config: %w", err)
	}
	poolCfg.MinConns = int32(cfg.MinConns)
	poolCfg.MaxConns = int32(cfg.MaxConns)
	poolCfg.MaxConnLifetime = cfg.MaxConnLifetime
	poolCfg.MaxConnIdleTime = cfg.MaxConnIdleTime
	poolCfg.HealthCheckPeriod = cfg.HealthCheckPeriod
	poolCfg.ConnConfig.ConnectTimeout = cfg.ConnectTimeout

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("repository: create pool: %w", err)
	}
	return &Postgres{pool: pool, autoMigrate: cfg.AutoMigrate}, nil
}

// New открывает пул и сразу проверяет готовность БД (ping + миграции).
// При ошибке пул закрывается.
func New(ctx context.Context, cfg config.DatabaseConfig) (*Postgres, error) {
	p, err := Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := p.EnsureReady(ctx); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

// Ping проверяет доступность PostgreSQL.
func (p *Postgres) Ping(ctx context.Context) error {
	if err := p.pool.Ping(ctx); err != nil {
		return fmt.Errorf("repository: ping: %w", err)
	}
	return nil
}

// EnsureReady проверяет соединение и применяет миграции (если auto_migrate).
// Идемпотентна: безопасно вызывать перед дозаписью буфера после обрыва связи.
func (p *Postgres) EnsureReady(ctx context.Context) error {
	if err := p.Ping(ctx); err != nil {
		return err
	}
	if !p.autoMigrate {
		return nil
	}
	if _, err := Migrate(ctx, p.pool); err != nil {
		return fmt.Errorf("repository: migrate: %w", err)
	}
	return nil
}

// Close закрывает пул соединений.
func (p *Postgres) Close() {
	if p != nil && p.pool != nil {
		p.pool.Close()
	}
}

// ---------------------------------------------------------------------------
// Принтеры
// ---------------------------------------------------------------------------

const printerColumns = `id, name, port_name, driver_name, is_network,
	COALESCE(ip_address, ''), is_default, current_status, status_error_code,
	toner_level, last_seen_at, created_at, updated_at`

const ensurePrinterSQL = `
INSERT INTO printers (name) VALUES ($1)
ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name
RETURNING ` + printerColumns

const savePrinterSQL = `
INSERT INTO printers (
	name, port_name, driver_name, is_network, ip_address, is_default,
	current_status, status_error_code, toner_level, last_seen_at, updated_at
) VALUES (
	$1, $2, $3, $4, NULLIF($5, ''), $6, $7, $8, $9, $10, now()
)
ON CONFLICT (name) DO UPDATE SET
	port_name         = EXCLUDED.port_name,
	driver_name       = EXCLUDED.driver_name,
	is_network        = EXCLUDED.is_network,
	ip_address        = EXCLUDED.ip_address,
	is_default        = EXCLUDED.is_default,
	current_status    = EXCLUDED.current_status,
	status_error_code = EXCLUDED.status_error_code,
	toner_level       = EXCLUDED.toner_level,
	last_seen_at      = EXCLUDED.last_seen_at,
	updated_at        = now()
RETURNING ` + printerColumns

const listPrintersSQL = `
SELECT ` + printerColumns + `
FROM printers
ORDER BY lower(name), name`

func scanPrinter(row pgx.Row) (domain.Printer, error) {
	var p domain.Printer
	err := row.Scan(
		&p.ID, &p.Name, &p.PortName, &p.DriverName, &p.IsNetwork,
		&p.IPAddress, &p.IsDefault, &p.CurrentStatus, &p.StatusErrorCode,
		&p.TonerLevel, &p.LastSeenAt, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return domain.Printer{}, err
	}
	return p, nil
}

// EnsurePrinter возвращает принтер по имени или создаёт его.
func (p *Postgres) EnsurePrinter(ctx context.Context, name string) (domain.Printer, error) {
	if strings.TrimSpace(name) == "" {
		return domain.Printer{}, errors.New("repository: ensure printer: empty name")
	}
	printer, err := scanPrinter(p.pool.QueryRow(ctx, ensurePrinterSQL, name))
	if err != nil {
		return domain.Printer{}, fmt.Errorf("repository: ensure printer %q: %w", name, err)
	}
	return printer, nil
}

func normalizePrinter(pr domain.Printer) (domain.Printer, error) {
	if strings.TrimSpace(pr.Name) == "" {
		return domain.Printer{}, errors.New("printer name is empty")
	}
	pr.PortName = strings.TrimSpace(pr.PortName)
	pr.DriverName = strings.TrimSpace(pr.DriverName)
	pr.IPAddress = strings.TrimSpace(pr.IPAddress)
	if pr.CurrentStatus == "" {
		pr.CurrentStatus = domain.StatusUnknown
	}
	if !domain.ValidPrinterStatus(pr.CurrentStatus) {
		return domain.Printer{}, fmt.Errorf("invalid printer status %q", pr.CurrentStatus)
	}
	if pr.StatusErrorCode < 0 {
		return domain.Printer{}, errors.New("printer status_error_code must be >= 0")
	}
	if pr.TonerLevel != nil && (*pr.TonerLevel < 0 || *pr.TonerLevel > 100) {
		return domain.Printer{}, errors.New("printer toner_level must be in 0..100")
	}
	return pr, nil
}

// SavePrinter вставляет или полностью обновляет состояние принтера (ключ — name).
func (p *Postgres) SavePrinter(ctx context.Context, printer domain.Printer) (domain.Printer, error) {
	pr, err := normalizePrinter(printer)
	if err != nil {
		return domain.Printer{}, fmt.Errorf("repository: save printer: %w", err)
	}
	saved, err := scanPrinter(p.pool.QueryRow(ctx, savePrinterSQL,
		pr.Name, pr.PortName, pr.DriverName, pr.IsNetwork, pr.IPAddress, pr.IsDefault,
		pr.CurrentStatus, pr.StatusErrorCode, pr.TonerLevel, pr.LastSeenAt,
	))
	if err != nil {
		return domain.Printer{}, fmt.Errorf("repository: save printer %q: %w", pr.Name, err)
	}
	return saved, nil
}

// ListPrinters возвращает все принтеры.
func (p *Postgres) ListPrinters(ctx context.Context) ([]domain.Printer, error) {
	rows, err := p.pool.Query(ctx, listPrintersSQL)
	if err != nil {
		return nil, fmt.Errorf("repository: list printers: %w", err)
	}
	defer rows.Close()

	printers := make([]domain.Printer, 0)
	for rows.Next() {
		pr, err := scanPrinter(rows)
		if err != nil {
			return nil, fmt.Errorf("repository: scan printer: %w", err)
		}
		printers = append(printers, pr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repository: iterate printers: %w", err)
	}
	return printers, nil
}

// ---------------------------------------------------------------------------
// Запись заданий печати
// ---------------------------------------------------------------------------

const insertJobSQL = `
INSERT INTO print_jobs (
	job_uid, printer_id, spool_job_id, user_name, document_name,
	pages, copies, size_bytes, is_color, status, duration_ms, machine_name, printed_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (job_uid) DO NOTHING
RETURNING id, total_pages`

const upsertDailyStatsForJobSQL = `
INSERT INTO daily_stats (
	date, printer_id, total_pages, color_pages, bw_pages, jobs_count, errors_count, updated_at
) VALUES ($1, $2, $3, $4, $5, 1, $6, now())
ON CONFLICT (date, printer_id) DO UPDATE SET
	total_pages  = daily_stats.total_pages  + EXCLUDED.total_pages,
	color_pages  = daily_stats.color_pages  + EXCLUDED.color_pages,
	bw_pages     = daily_stats.bw_pages     + EXCLUDED.bw_pages,
	jobs_count   = daily_stats.jobs_count   + 1,
	errors_count = daily_stats.errors_count + EXCLUDED.errors_count,
	updated_at   = now()`

// civilDate нормализует календарную дату к полуночи UTC, чтобы pgx передал
// в PostgreSQL ровно те год/месяц/день, которые имел в виду вызывающий код.
func civilDate(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func normalizeJobRecord(rec JobRecord) (domain.PrintJob, time.Time, error) {
	job := rec.Job
	if strings.TrimSpace(job.JobUID) == "" {
		return domain.PrintJob{}, time.Time{}, errors.New("job_uid is empty")
	}
	if job.PrinterID <= 0 {
		return domain.PrintJob{}, time.Time{}, errors.New("printer_id must be > 0")
	}
	if job.Pages < 0 {
		return domain.PrintJob{}, time.Time{}, errors.New("pages must be >= 0")
	}
	if job.Copies == 0 {
		job.Copies = 1
	}
	if job.Copies < 0 {
		return domain.PrintJob{}, time.Time{}, errors.New("copies must be > 0")
	}
	if job.SizeBytes < 0 {
		return domain.PrintJob{}, time.Time{}, errors.New("size_bytes must be >= 0")
	}
	if job.Status == "" {
		job.Status = domain.JobStatusCompleted
	}
	if !domain.ValidJobStatus(job.Status) {
		return domain.PrintJob{}, time.Time{}, fmt.Errorf("invalid job status %q", job.Status)
	}
	if job.DurationMs != nil && *job.DurationMs < 0 {
		return domain.PrintJob{}, time.Time{}, errors.New("duration_ms must be >= 0")
	}
	if job.PrintedAt.IsZero() {
		return domain.PrintJob{}, time.Time{}, errors.New("printed_at is zero")
	}
	if rec.StatDate.IsZero() {
		return domain.PrintJob{}, time.Time{}, errors.New("stat date is zero")
	}
	return job, civilDate(rec.StatDate), nil
}

// recordJobTx вставляет задание и, только если вставка реально произошла,
// инкрементирует daily_stats в той же транзакции.
//
// Правила агрегации:
//   - jobs_count += 1 для любого нового задания;
//   - total_pages/color_pages/bw_pages — только для Completed (по total_pages);
//   - errors_count += 1 для Failed.
func recordJobTx(ctx context.Context, tx pgx.Tx, rec JobRecord) (bool, error) {
	job, statDate, err := normalizeJobRecord(rec)
	if err != nil {
		return false, fmt.Errorf("repository: record job: %w", err)
	}

	var (
		id         int64
		totalPages int64
	)
	err = tx.QueryRow(ctx, insertJobSQL,
		job.JobUID, job.PrinterID, job.SpoolJobID, job.UserName, job.DocumentName,
		job.Pages, job.Copies, job.SizeBytes, job.IsColor, job.Status,
		job.DurationMs, job.MachineName, job.PrintedAt,
	).Scan(&id, &totalPages)
	if errors.Is(err, pgx.ErrNoRows) {
		// Конфликт по job_uid: задание уже учтено ранее.
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("repository: insert job %q: %w", job.JobUID, err)
	}

	var pagesDelta, colorDelta, bwDelta, errorsDelta int64
	if job.Status == domain.JobStatusCompleted {
		pagesDelta = totalPages
		if job.IsColor {
			colorDelta = totalPages
		} else {
			bwDelta = totalPages
		}
	}
	if job.Status == domain.JobStatusFailed {
		errorsDelta = 1
	}

	if _, err := tx.Exec(ctx, upsertDailyStatsForJobSQL,
		statDate, job.PrinterID, pagesDelta, colorDelta, bwDelta, errorsDelta,
	); err != nil {
		return false, fmt.Errorf("repository: update daily_stats for job %q: %w", job.JobUID, err)
	}
	return true, nil
}

// RecordJob записывает задание и обновляет daily_stats в одной транзакции.
func (p *Postgres) RecordJob(ctx context.Context, rec JobRecord) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("repository: begin job tx: %w", err)
	}
	defer rollbackTx(tx)

	inserted, err := recordJobTx(ctx, tx, rec)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("repository: commit job tx: %w", err)
	}
	return inserted, nil
}

// RecordJobs записывает пачку заданий в одной транзакции.
func (p *Postgres) RecordJobs(ctx context.Context, recs []JobRecord) (int, error) {
	if len(recs) == 0 {
		return 0, nil
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("repository: begin jobs tx: %w", err)
	}
	defer rollbackTx(tx)

	inserted := 0
	for _, rec := range recs {
		ok, err := recordJobTx(ctx, tx, rec)
		if err != nil {
			return 0, err
		}
		if ok {
			inserted++
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("repository: commit jobs tx: %w", err)
	}
	return inserted, nil
}

// ---------------------------------------------------------------------------
// Запись событий принтеров
// ---------------------------------------------------------------------------

const insertEventSQL = `
INSERT INTO printer_events (event_uid, printer_id, event_type, error_code, message, created_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (event_uid) DO NOTHING`

func normalizeEvent(ev domain.PrinterEvent) (domain.PrinterEvent, error) {
	if ev.PrinterID <= 0 {
		return domain.PrinterEvent{}, errors.New("printer_id must be > 0")
	}
	ev.EventType = strings.TrimSpace(ev.EventType)
	if ev.EventType == "" {
		return domain.PrinterEvent{}, errors.New("event_type is empty")
	}
	if ev.ErrorCode < 0 {
		return domain.PrinterEvent{}, errors.New("error_code must be >= 0")
	}
	ev.EventUID = strings.TrimSpace(ev.EventUID)
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	return ev, nil
}

func recordEventTx(ctx context.Context, tx pgx.Tx, ev domain.PrinterEvent) (bool, error) {
	ev, err := normalizeEvent(ev)
	if err != nil {
		return false, fmt.Errorf("repository: record event: %w", err)
	}
	var uid any // nil => NULL, не участвует в UNIQUE-конфликте
	if ev.EventUID != "" {
		uid = ev.EventUID
	}
	tag, err := tx.Exec(ctx, insertEventSQL,
		uid, ev.PrinterID, ev.EventType, ev.ErrorCode, ev.Message, ev.CreatedAt,
	)
	if err != nil {
		return false, fmt.Errorf("repository: insert event %q: %w", ev.EventType, err)
	}
	return tag.RowsAffected() > 0, nil
}

// RecordEvent записывает событие принтера (идемпотентно по event_uid).
func (p *Postgres) RecordEvent(ctx context.Context, event domain.PrinterEvent) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("repository: begin event tx: %w", err)
	}
	defer rollbackTx(tx)

	inserted, err := recordEventTx(ctx, tx, event)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("repository: commit event tx: %w", err)
	}
	return inserted, nil
}

// RecordEvents записывает пачку событий в одной транзакции.
func (p *Postgres) RecordEvents(ctx context.Context, events []domain.PrinterEvent) (int, error) {
	if len(events) == 0 {
		return 0, nil
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("repository: begin events tx: %w", err)
	}
	defer rollbackTx(tx)

	inserted := 0
	for _, ev := range events {
		ok, err := recordEventTx(ctx, tx, ev)
		if err != nil {
			return 0, err
		}
		if ok {
			inserted++
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("repository: commit events tx: %w", err)
	}
	return inserted, nil
}

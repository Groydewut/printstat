package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	sqlite "modernc.org/sqlite"

	"printstat/internal/config"
	"printstat/internal/domain"
)

// SQLite — реализация Store поверх встроенной SQLite (modernc.org/sqlite,
// чистый Go без CGO). Безопасна для конкурентного использования.
//
// Моменты времени хранятся как INTEGER — микросекунды Unix UTC,
// календарные даты daily_stats — TEXT 'YYYY-MM-DD'.
type SQLite struct {
	db          *sql.DB
	autoMigrate bool
	path        string

	readyMu sync.Mutex // сериализует EnsureReady (ping + миграции) внутри процесса
}

var _ Store = (*SQLite)(nil)

func init() {
	// Регистрируем Unicode-регистронезависимый поиск подстроки для журнала:
	// встроенные lower()/LIKE в SQLite без ICU работают только с ASCII,
	// а имена документов и пользователей могут быть на русском.
	if err := sqlite.RegisterDeterministicScalarFunction("printstat_contains", 2, sqliteContains); err != nil {
		panic(fmt.Sprintf("repository: register sqlite function printstat_contains: %v", err))
	}
}

func sqliteContains(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	if len(args) != 2 {
		return int64(0), nil
	}
	haystack := sqliteArgString(args[0])
	needle := sqliteArgString(args[1])
	if strings.Contains(strings.ToLower(haystack), strings.ToLower(needle)) {
		return int64(1), nil
	}
	return int64(0), nil
}

func sqliteArgString(v driver.Value) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return fmt.Sprint(x)
	}
}

// sqliteDSN собирает file:-URI с прагмами на каждое соединение:
// WAL для параллельного чтения во время записи, busy_timeout для ожидания
// чужой транзакции, foreign_keys и BEGIN IMMEDIATE для транзакций записи.
func sqliteDSN(path string) string {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && !strings.HasPrefix(p, "/") {
		// Windows: C:/... -> /C:/..., чтобы получить корректный file:///C:/...
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	q := u.Query()
	q.Set("_busy_timeout", "10000")
	q.Set("_foreign_keys", "on")
	q.Set("_journal_mode", "WAL")
	q.Set("_synchronous", "NORMAL")
	q.Set("_txlock", "immediate")
	u.RawQuery = q.Encode()
	return u.String()
}

// OpenSQLite создаёт пул подключений к файлу SQLite без проверки готовности
// (по аналогии с Open для PostgreSQL). Готовность проверяется через EnsureReady.
func OpenSQLite(ctx context.Context, cfg config.DatabaseConfig) (*SQLite, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := strings.TrimSpace(cfg.Path)
	if path == "" {
		return nil, errors.New("repository: sqlite path is empty")
	}
	if cfg.MaxConns < 1 {
		return nil, errors.New("repository: database.max_conns must be >= 1")
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("repository: sqlite absolute path %q: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return nil, fmt.Errorf("repository: create sqlite directory: %w", err)
	}

	db, err := sql.Open("sqlite", sqliteDSN(absPath))
	if err != nil {
		return nil, fmt.Errorf("repository: open sqlite %q: %w", absPath, err)
	}
	// SQLite допускает только одного писателя; одно соединение в пуле
	// сериализует операции приложения и исключает SQLITE_BUSY между его
	// собственными горутинами. busy_timeout в DSN защищает от внешних процессов.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return &SQLite{db: db, autoMigrate: cfg.AutoMigrate, path: absPath}, nil
}

// Path возвращает абсолютный путь к файлу БД (для диагностики).
func (s *SQLite) Path() string { return s.path }

// NewSQLite открывает файл и сразу проверяет готовность (ping + миграции).
// При ошибке пул закрывается.
func NewSQLite(ctx context.Context, cfg config.DatabaseConfig) (*SQLite, error) {
	s, err := OpenSQLite(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := s.EnsureReady(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Ping проверяет доступность файла SQLite.
func (s *SQLite) Ping(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("repository: sqlite is not initialized")
	}
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("repository: ping sqlite: %w", err)
	}
	return nil
}

// EnsureReady проверяет соединение и (при auto_migrate) применяет миграции.
// Идемпотентна; безопасна при конкурентных вызовах.
func (s *SQLite) EnsureReady(ctx context.Context) error {
	if err := s.Ping(ctx); err != nil {
		return err
	}
	if !s.autoMigrate {
		return nil
	}
	s.readyMu.Lock()
	defer s.readyMu.Unlock()
	if err := s.Ping(ctx); err != nil {
		return err
	}
	if _, err := MigrateSQLite(ctx, s.db); err != nil {
		return fmt.Errorf("repository: migrate sqlite: %w", err)
	}
	return nil
}

// Close закрывает пул соединений SQLite.
func (s *SQLite) Close() {
	if s != nil && s.db != nil {
		_ = s.db.Close()
	}
}

// ---------------------------------------------------------------------------
// Преобразования типов
// ---------------------------------------------------------------------------

func nowMicro() int64 { return time.Now().UTC().UnixMicro() }

func timeToDB(t time.Time) int64 { return t.UTC().UnixMicro() }

func timeFromDB(us int64) time.Time { return time.UnixMicro(us).UTC() }

func timePtrToDB(t *time.Time) any {
	if t == nil {
		return nil
	}
	return timeToDB(*t)
}

func dbToTimePtr(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := timeFromDB(v.Int64)
	return &t
}

func boolToDB(b bool) int {
	if b {
		return 1
	}
	return 0
}

func int64PtrToDB(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func int16PtrToDB(p *int16) any {
	if p == nil {
		return nil
	}
	return int64(*p)
}

// ---------------------------------------------------------------------------
// Принтеры
// ---------------------------------------------------------------------------

const sqlitePrinterColumns = `id, name, port_name, driver_name, is_network,
	COALESCE(ip_address, ''), is_default, current_status, status_error_code,
	toner_level, last_seen_at, created_at, updated_at`

const sqliteEnsurePrinterSQL = `
INSERT INTO printers (name, created_at, updated_at) VALUES (?, ?, ?)
ON CONFLICT (name) DO UPDATE SET name = excluded.name
RETURNING ` + sqlitePrinterColumns

const sqliteSavePrinterSQL = `
INSERT INTO printers (
	name, port_name, driver_name, is_network, ip_address, is_default,
	current_status, status_error_code, toner_level, last_seen_at, created_at, updated_at
) VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (name) DO UPDATE SET
	port_name         = excluded.port_name,
	driver_name       = excluded.driver_name,
	is_network        = excluded.is_network,
	ip_address        = excluded.ip_address,
	is_default        = excluded.is_default,
	current_status    = excluded.current_status,
	status_error_code = excluded.status_error_code,
	toner_level       = excluded.toner_level,
	last_seen_at      = excluded.last_seen_at,
	updated_at        = excluded.updated_at
RETURNING ` + sqlitePrinterColumns

const sqliteListPrintersSQL = `SELECT ` + sqlitePrinterColumns + ` FROM printers`

type sqliteScanner interface {
	Scan(dest ...any) error
}

func scanSQLitePrinter(row sqliteScanner) (domain.Printer, error) {
	var (
		p                    domain.Printer
		isNetwork, isDefault int
		toner                sql.NullInt64
		lastSeen             sql.NullInt64
		createdAt, updatedAt int64
	)
	err := row.Scan(
		&p.ID, &p.Name, &p.PortName, &p.DriverName, &isNetwork,
		&p.IPAddress, &isDefault, &p.CurrentStatus, &p.StatusErrorCode,
		&toner, &lastSeen, &createdAt, &updatedAt,
	)
	if err != nil {
		return domain.Printer{}, err
	}
	p.IsNetwork = isNetwork != 0
	p.IsDefault = isDefault != 0
	if toner.Valid {
		v := int16(toner.Int64)
		p.TonerLevel = &v
	}
	p.LastSeenAt = dbToTimePtr(lastSeen)
	p.CreatedAt = timeFromDB(createdAt)
	p.UpdatedAt = timeFromDB(updatedAt)
	return p, nil
}

// EnsurePrinter возвращает принтер по имени или создаёт его.
func (s *SQLite) EnsurePrinter(ctx context.Context, name string) (domain.Printer, error) {
	if strings.TrimSpace(name) == "" {
		return domain.Printer{}, errors.New("repository: ensure printer: empty name")
	}
	now := nowMicro()
	printer, err := scanSQLitePrinter(s.db.QueryRowContext(ctx,
		sqliteEnsurePrinterSQL, name, now, now))
	if err != nil {
		return domain.Printer{}, fmt.Errorf("repository: ensure printer %q: %w", name, err)
	}
	return printer, nil
}

// SavePrinter вставляет или полностью обновляет состояние принтера (ключ — name).
func (s *SQLite) SavePrinter(ctx context.Context, printer domain.Printer) (domain.Printer, error) {
	pr, err := normalizePrinter(printer)
	if err != nil {
		return domain.Printer{}, fmt.Errorf("repository: save printer: %w", err)
	}
	now := nowMicro()
	saved, err := scanSQLitePrinter(s.db.QueryRowContext(ctx, sqliteSavePrinterSQL,
		pr.Name, pr.PortName, pr.DriverName, boolToDB(pr.IsNetwork), pr.IPAddress,
		boolToDB(pr.IsDefault), pr.CurrentStatus, pr.StatusErrorCode,
		int16PtrToDB(pr.TonerLevel), timePtrToDB(pr.LastSeenAt), now, now,
	))
	if err != nil {
		return domain.Printer{}, fmt.Errorf("repository: save printer %q: %w", pr.Name, err)
	}
	return saved, nil
}

// ListPrinters возвращает все принтеры, отсортированные по имени без учёта
// регистра (включая кириллицу — сортировка выполняется в Go).
func (s *SQLite) ListPrinters(ctx context.Context) ([]domain.Printer, error) {
	rows, err := s.db.QueryContext(ctx, sqliteListPrintersSQL)
	if err != nil {
		return nil, fmt.Errorf("repository: list printers: %w", err)
	}
	defer rows.Close()

	printers := make([]domain.Printer, 0)
	for rows.Next() {
		pr, err := scanSQLitePrinter(rows)
		if err != nil {
			return nil, fmt.Errorf("repository: scan printer: %w", err)
		}
		printers = append(printers, pr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repository: iterate printers: %w", err)
	}
	sort.Slice(printers, func(i, j int) bool {
		li, lj := strings.ToLower(printers[i].Name), strings.ToLower(printers[j].Name)
		if li != lj {
			return li < lj
		}
		return printers[i].Name < printers[j].Name
	})
	return printers, nil
}

// ---------------------------------------------------------------------------
// Запись заданий печати
// ---------------------------------------------------------------------------

const sqliteInsertJobSQL = `
INSERT INTO print_jobs (
	job_uid, printer_id, spool_job_id, user_name, document_name,
	pages, copies, size_bytes, is_color, status, duration_ms, machine_name,
	printed_at, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (job_uid) DO NOTHING
RETURNING id, total_pages`

const sqliteUpsertDailyStatsForJobSQL = `
INSERT INTO daily_stats (
	date, printer_id, total_pages, color_pages, bw_pages,
	jobs_count, errors_count, updated_at
) VALUES (?, ?, ?, ?, ?, 1, ?, ?)
ON CONFLICT (date, printer_id) DO UPDATE SET
	total_pages  = total_pages  + excluded.total_pages,
	color_pages  = color_pages  + excluded.color_pages,
	bw_pages     = bw_pages     + excluded.bw_pages,
	jobs_count   = jobs_count   + 1,
	errors_count = errors_count + excluded.errors_count,
	updated_at   = excluded.updated_at`

// recordJobSQLiteTx вставляет задание и, только если вставка реально
// произошла, инкрементирует daily_stats в той же транзакции.
func recordJobSQLiteTx(ctx context.Context, tx *sql.Tx, rec JobRecord) (bool, error) {
	job, statDate, err := normalizeJobRecord(rec)
	if err != nil {
		return false, fmt.Errorf("repository: record job: %w", err)
	}
	now := nowMicro()
	var (
		id         int64
		totalPages int64
	)
	err = tx.QueryRowContext(ctx, sqliteInsertJobSQL,
		job.JobUID, job.PrinterID, int64PtrToDB(job.SpoolJobID), job.UserName, job.DocumentName,
		job.Pages, job.Copies, job.SizeBytes, boolToDB(job.IsColor), job.Status,
		int64PtrToDB(job.DurationMs), job.MachineName, timeToDB(job.PrintedAt), now,
	).Scan(&id, &totalPages)
	if errors.Is(err, sql.ErrNoRows) {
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

	if _, err := tx.ExecContext(ctx, sqliteUpsertDailyStatsForJobSQL,
		statDate.Format("2006-01-02"), job.PrinterID,
		pagesDelta, colorDelta, bwDelta, errorsDelta, now,
	); err != nil {
		return false, fmt.Errorf("repository: update daily_stats for job %q: %w", job.JobUID, err)
	}
	return true, nil
}

// RecordJob записывает задание и обновляет daily_stats в одной транзакции.
func (s *SQLite) RecordJob(ctx context.Context, rec JobRecord) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("repository: begin job tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	inserted, err := recordJobSQLiteTx(ctx, tx, rec)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("repository: commit job tx: %w", err)
	}
	return inserted, nil
}

// RecordJobs записывает пачку заданий в одной транзакции.
func (s *SQLite) RecordJobs(ctx context.Context, recs []JobRecord) (int, error) {
	if len(recs) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("repository: begin jobs tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	inserted := 0
	for _, rec := range recs {
		ok, err := recordJobSQLiteTx(ctx, tx, rec)
		if err != nil {
			return 0, err
		}
		if ok {
			inserted++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("repository: commit jobs tx: %w", err)
	}
	return inserted, nil
}

// ---------------------------------------------------------------------------
// Запись событий принтеров
// ---------------------------------------------------------------------------

const sqliteInsertEventSQL = `
INSERT INTO printer_events (event_uid, printer_id, event_type, error_code, message, created_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (event_uid) DO NOTHING`

func recordEventSQLiteTx(ctx context.Context, tx *sql.Tx, ev domain.PrinterEvent) (bool, error) {
	ev, err := normalizeEvent(ev)
	if err != nil {
		return false, fmt.Errorf("repository: record event: %w", err)
	}
	var uid any // nil => NULL, не участвует в UNIQUE-конфликте
	if ev.EventUID != "" {
		uid = ev.EventUID
	}
	res, err := tx.ExecContext(ctx, sqliteInsertEventSQL,
		uid, ev.PrinterID, ev.EventType, ev.ErrorCode, ev.Message, timeToDB(ev.CreatedAt),
	)
	if err != nil {
		return false, fmt.Errorf("repository: insert event %q: %w", ev.EventType, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("repository: insert event %q: rows affected: %w", ev.EventType, err)
	}
	return n > 0, nil
}

// RecordEvent записывает событие принтера (идемпотентно по event_uid).
func (s *SQLite) RecordEvent(ctx context.Context, event domain.PrinterEvent) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("repository: begin event tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	inserted, err := recordEventSQLiteTx(ctx, tx, event)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("repository: commit event tx: %w", err)
	}
	return inserted, nil
}

// RecordEvents записывает пачку событий в одной транзакции.
func (s *SQLite) RecordEvents(ctx context.Context, events []domain.PrinterEvent) (int, error) {
	if len(events) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("repository: begin events tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	inserted := 0
	for _, ev := range events {
		ok, err := recordEventSQLiteTx(ctx, tx, ev)
		if err != nil {
			return 0, err
		}
		if ok {
			inserted++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("repository: commit events tx: %w", err)
	}
	return inserted, nil
}

// ---------------------------------------------------------------------------
// KPI
// ---------------------------------------------------------------------------

const sqliteOverviewSQL = `
SELECT
	COALESCE((SELECT SUM(total_pages) FROM daily_stats WHERE date = ?), 0),
	COALESCE((SELECT SUM(total_pages) FROM daily_stats WHERE date >= ? AND date <= ?), 0),
	COALESCE((SELECT SUM(total_pages) FROM daily_stats WHERE date <= ?), 0),
	(SELECT COUNT(*) FROM printers),
	(SELECT COUNT(*) FROM printers
	  WHERE current_status IN ('Online', 'Busy', 'LowToner')),
	(SELECT COUNT(*) FROM print_jobs
	  WHERE status = 'Failed'
	    AND printed_at >= ? AND printed_at <= ?),
	COALESCE((SELECT AVG(duration_ms) FROM print_jobs
	          WHERE status = 'Completed'
	            AND printed_at >= ? AND printed_at <= ?
	            AND duration_ms IS NOT NULL), 0.0)`

// GetOverview считает KPI дашборда.
func (s *SQLite) GetOverview(ctx context.Context, params OverviewParams) (domain.Overview, error) {
	if params.Today.IsZero() || params.Now.IsZero() || params.AvgFrom.IsZero() {
		return domain.Overview{}, errors.New("repository: overview: Today, Now and AvgFrom are required")
	}
	today := civilDate(params.Today)
	monthStart := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	now := params.Now.UTC()
	errFrom := now.Add(-24 * time.Hour)

	var (
		o                                      domain.Overview
		printersTotal, activePrinters, errorsN int64
	)
	err := s.db.QueryRowContext(ctx, sqliteOverviewSQL,
		today.Format("2006-01-02"),
		monthStart.Format("2006-01-02"), today.Format("2006-01-02"),
		today.Format("2006-01-02"),
		timeToDB(errFrom), timeToDB(now),
		timeToDB(params.AvgFrom), timeToDB(now),
	).Scan(
		&o.TodayPages, &o.MonthPages, &o.TotalPages,
		&printersTotal, &activePrinters, &errorsN, &o.AvgDurationMs,
	)
	if err != nil {
		return domain.Overview{}, fmt.Errorf("repository: overview: %w", err)
	}
	o.PrintersTotal = int(printersTotal)
	o.ActivePrinters = int(activePrinters)
	o.Errors24h = errorsN
	return o, nil
}

// ---------------------------------------------------------------------------
// Дневная и почасовая активность
// ---------------------------------------------------------------------------

const sqliteDailyStatsSQL = `
SELECT date,
       COALESCE(SUM(total_pages), 0),
       COALESCE(SUM(color_pages), 0),
       COALESCE(SUM(bw_pages), 0),
       COALESCE(SUM(jobs_count), 0),
       COALESCE(SUM(errors_count), 0)
FROM daily_stats
WHERE date >= ? AND date <= ?
  AND (? = 0 OR printer_id = ?)
GROUP BY date
ORDER BY date`

// GetDailyStats возвращает агрегаты по дням за [fromDate, toDate] включительно.
func (s *SQLite) GetDailyStats(ctx context.Context, fromDate, toDate time.Time, printerID int) ([]domain.DailyStat, error) {
	if fromDate.IsZero() || toDate.IsZero() {
		return nil, errors.New("repository: daily stats: date range is required")
	}
	if printerID < 0 {
		return nil, errors.New("repository: daily stats: printer_id must be >= 0")
	}
	from, to := civilDate(fromDate), civilDate(toDate)
	if from.After(to) {
		return nil, errors.New("repository: daily stats: from date is after to date")
	}

	rows, err := s.db.QueryContext(ctx, sqliteDailyStatsSQL,
		from.Format("2006-01-02"), to.Format("2006-01-02"), printerID, printerID)
	if err != nil {
		return nil, fmt.Errorf("repository: daily stats: %w", err)
	}
	defer rows.Close()

	stats := make([]domain.DailyStat, 0)
	for rows.Next() {
		var (
			d    domain.DailyStat
			date string
		)
		if err := rows.Scan(&date, &d.TotalPages, &d.ColorPages, &d.BWPages, &d.JobsCount, &d.ErrorsCount); err != nil {
			return nil, fmt.Errorf("repository: scan daily stats: %w", err)
		}
		parsed, err := time.Parse("2006-01-02", date)
		if err != nil {
			return nil, fmt.Errorf("repository: parse daily stats date %q: %w", date, err)
		}
		d.Date = parsed
		d.PrinterID = printerID
		stats = append(stats, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repository: iterate daily stats: %w", err)
	}
	return stats, nil
}

const sqliteHourlyJobsSQL = `
SELECT j.printed_at, j.total_pages, j.is_color
FROM print_jobs j
WHERE j.printed_at >= ? AND j.printed_at < ?
  AND j.status = 'Completed'
  AND (? = 0 OR j.printer_id = ?)
ORDER BY j.printed_at`

// GetHourlyStats агрегирует Completed-задания за [from, to) по часу локального
// времени (0..23) в часовом поясе loc. В SQLite нет IANA-часовых поясов,
// поэтому локальный час вычисляется в Go — точно, с учётом переходов DST.
func (s *SQLite) GetHourlyStats(ctx context.Context, from, to time.Time, printerID int, loc *time.Location) ([]domain.HourlyStat, error) {
	if loc == nil {
		return nil, errors.New("repository: hourly stats: location is nil")
	}
	if err := validateTimeRange(from, to); err != nil {
		return nil, fmt.Errorf("repository: hourly stats: %w", err)
	}
	if printerID < 0 {
		return nil, errors.New("repository: hourly stats: printer_id must be >= 0")
	}

	rows, err := s.db.QueryContext(ctx, sqliteHourlyJobsSQL,
		timeToDB(from), timeToDB(to), printerID, printerID)
	if err != nil {
		return nil, fmt.Errorf("repository: hourly stats: %w", err)
	}
	defer rows.Close()

	byHour := make(map[int]domain.HourlyStat, 24)
	for rows.Next() {
		var (
			printedAt int64
			pages     int64
			isColor   int
		)
		if err := rows.Scan(&printedAt, &pages, &isColor); err != nil {
			return nil, fmt.Errorf("repository: scan hourly stats: %w", err)
		}
		hour := timeFromDB(printedAt).In(loc).Hour()
		h := byHour[hour]
		h.Hour = hour
		h.TotalPages += pages
		if isColor != 0 {
			h.ColorPages += pages
		} else {
			h.BWPages += pages
		}
		h.JobsCount++
		byHour[hour] = h
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repository: iterate hourly stats: %w", err)
	}

	hours := make([]int, 0, len(byHour))
	for h := range byHour {
		hours = append(hours, h)
	}
	sort.Ints(hours)
	stats := make([]domain.HourlyStat, 0, len(hours))
	for _, h := range hours {
		stats = append(stats, byHour[h])
	}
	return stats, nil
}

// ---------------------------------------------------------------------------
// Топы
// ---------------------------------------------------------------------------

const sqliteTopUsersSQL = `
SELECT user_name,
       COALESCE(SUM(total_pages), 0) AS pages,
       COALESCE(SUM(CASE WHEN is_color = 1 THEN total_pages ELSE 0 END), 0) AS color_pages,
       COUNT(*) AS jobs_count
FROM print_jobs
WHERE printed_at >= ? AND printed_at < ?
  AND status = 'Completed'
  AND user_name <> ''
GROUP BY user_name
ORDER BY pages DESC, user_name ASC
LIMIT ?`

// GetTopUsers возвращает топ пользователей по объёму Completed-печати за [from, to).
func (s *SQLite) GetTopUsers(ctx context.Context, from, to time.Time, limit int) ([]domain.UserStat, error) {
	if err := validateTimeRange(from, to); err != nil {
		return nil, fmt.Errorf("repository: top users: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, sqliteTopUsersSQL,
		timeToDB(from), timeToDB(to), normalizeLimit(limit, defaultTopLimit, maxTopLimit))
	if err != nil {
		return nil, fmt.Errorf("repository: top users: %w", err)
	}
	defer rows.Close()

	stats := make([]domain.UserStat, 0)
	for rows.Next() {
		var st domain.UserStat
		if err := rows.Scan(&st.UserName, &st.Pages, &st.ColorPages, &st.JobsCount); err != nil {
			return nil, fmt.Errorf("repository: scan top users: %w", err)
		}
		stats = append(stats, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repository: iterate top users: %w", err)
	}
	return stats, nil
}

const sqliteTopPrintersSQL = `
SELECT p.id, p.name,
       COALESCE(SUM(j.total_pages), 0) AS pages,
       COALESCE(SUM(CASE WHEN j.is_color = 1 THEN j.total_pages ELSE 0 END), 0) AS color_pages,
       COUNT(*) AS jobs_count
FROM print_jobs j
JOIN printers p ON p.id = j.printer_id
WHERE j.printed_at >= ? AND j.printed_at < ?
  AND j.status = 'Completed'
GROUP BY p.id, p.name
ORDER BY pages DESC, p.name ASC
LIMIT ?`

// GetTopPrinters возвращает топ принтеров по объёму Completed-печати за [from, to).
func (s *SQLite) GetTopPrinters(ctx context.Context, from, to time.Time, limit int) ([]domain.PrinterStat, error) {
	if err := validateTimeRange(from, to); err != nil {
		return nil, fmt.Errorf("repository: top printers: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, sqliteTopPrintersSQL,
		timeToDB(from), timeToDB(to), normalizeLimit(limit, defaultTopLimit, maxTopLimit))
	if err != nil {
		return nil, fmt.Errorf("repository: top printers: %w", err)
	}
	defer rows.Close()

	stats := make([]domain.PrinterStat, 0)
	for rows.Next() {
		var st domain.PrinterStat
		if err := rows.Scan(&st.PrinterID, &st.PrinterName, &st.Pages, &st.ColorPages, &st.JobsCount); err != nil {
			return nil, fmt.Errorf("repository: scan top printers: %w", err)
		}
		stats = append(stats, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repository: iterate top printers: %w", err)
	}
	return stats, nil
}

// ---------------------------------------------------------------------------
// Журнал заданий
// ---------------------------------------------------------------------------

const sqliteSelectJobsSQL = `
SELECT j.id, j.job_uid, j.printer_id, p.name, j.spool_job_id,
       j.user_name, j.document_name, j.pages, j.copies, j.total_pages,
       j.size_bytes, j.is_color, j.status, j.duration_ms, j.machine_name,
       j.printed_at, j.created_at
FROM print_jobs j
JOIN printers p ON p.id = j.printer_id`

type sqliteJobsQuery struct {
	where []string
	args  []any
}

func (q *sqliteJobsQuery) arg(v any) string {
	q.args = append(q.args, v)
	return "?"
}

func (q *sqliteJobsQuery) clause() string {
	if len(q.where) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(q.where, " AND ")
}

func buildSQLiteJobsQuery(filter domain.JobFilter) (*sqliteJobsQuery, error) {
	if filter.PrinterID < 0 {
		return nil, errors.New("printer_id must be >= 0")
	}
	if filter.Status != "" && !domain.ValidJobStatus(filter.Status) {
		return nil, fmt.Errorf("invalid status %q", filter.Status)
	}
	if filter.From != nil && filter.To != nil && filter.From.After(*filter.To) {
		return nil, errors.New("from is after to")
	}

	q := &sqliteJobsQuery{}
	if filter.PrinterID > 0 {
		q.where = append(q.where, "j.printer_id = "+q.arg(filter.PrinterID))
	}
	if user := strings.TrimSpace(filter.UserName); user != "" {
		q.where = append(q.where, "j.user_name = "+q.arg(user))
	}
	if filter.Status != "" {
		q.where = append(q.where, "j.status = "+q.arg(filter.Status))
	}
	if filter.From != nil {
		q.where = append(q.where, "j.printed_at >= "+q.arg(timeToDB(*filter.From)))
	}
	if filter.To != nil {
		q.where = append(q.where, "j.printed_at < "+q.arg(timeToDB(*filter.To)))
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		// printstat_contains — Unicode-регистронезависимый поиск подстроки.
		q.where = append(q.where,
			"(printstat_contains(j.document_name, ?) = 1 OR printstat_contains(j.user_name, ?) = 1)")
		q.args = append(q.args, search, search)
	}
	return q, nil
}

func scanSQLitePrintJob(row sqliteScanner) (domain.PrintJob, error) {
	var (
		j                    domain.PrintJob
		spoolID, duration    sql.NullInt64
		isColor              int
		printedAt, createdAt int64
	)
	err := row.Scan(
		&j.ID, &j.JobUID, &j.PrinterID, &j.PrinterName, &spoolID,
		&j.UserName, &j.DocumentName, &j.Pages, &j.Copies, &j.TotalPages,
		&j.SizeBytes, &isColor, &j.Status, &duration, &j.MachineName,
		&printedAt, &createdAt,
	)
	if err != nil {
		return domain.PrintJob{}, err
	}
	if spoolID.Valid {
		v := spoolID.Int64
		j.SpoolJobID = &v
	}
	if duration.Valid {
		v := duration.Int64
		j.DurationMs = &v
	}
	j.IsColor = isColor != 0
	j.PrintedAt = timeFromDB(printedAt)
	j.CreatedAt = timeFromDB(createdAt)
	return j, nil
}

// GetJobs возвращает страницу журнала заданий и общее количество по фильтру.
func (s *SQLite) GetJobs(ctx context.Context, filter domain.JobFilter) (domain.JobsPage, error) {
	q, err := buildSQLiteJobsQuery(filter)
	if err != nil {
		return domain.JobsPage{}, fmt.Errorf("repository: jobs: %w", err)
	}
	limit := normalizeLimit(filter.Limit, defaultJobsLimit, maxJobsLimit)
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	var total int64
	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM print_jobs j "+q.clause(), q.args...,
	).Scan(&total); err != nil {
		return domain.JobsPage{}, fmt.Errorf("repository: count jobs: %w", err)
	}

	page := domain.JobsPage{
		Items:  make([]domain.PrintJob, 0),
		Total:  total,
		Limit:  limit,
		Offset: offset,
	}
	if total == 0 || int64(offset) >= total {
		return page, nil
	}

	limitParam := q.arg(limit)
	offsetParam := q.arg(offset)
	query := sqliteSelectJobsSQL + "\n" + q.clause() +
		"\nORDER BY j.printed_at DESC, j.id DESC\nLIMIT " + limitParam + " OFFSET " + offsetParam

	rows, err := s.db.QueryContext(ctx, query, q.args...)
	if err != nil {
		return domain.JobsPage{}, fmt.Errorf("repository: query jobs: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		j, err := scanSQLitePrintJob(rows)
		if err != nil {
			return domain.JobsPage{}, fmt.Errorf("repository: scan job: %w", err)
		}
		page.Items = append(page.Items, j)
	}
	if err := rows.Err(); err != nil {
		return domain.JobsPage{}, fmt.Errorf("repository: iterate jobs: %w", err)
	}
	return page, nil
}

// ListJobsForExport возвращает все задания по фильтру без пагинации.
func (s *SQLite) ListJobsForExport(ctx context.Context, filter domain.JobFilter) ([]domain.PrintJob, error) {
	q, err := buildSQLiteJobsQuery(filter)
	if err != nil {
		return nil, fmt.Errorf("repository: export jobs: %w", err)
	}
	query := sqliteSelectJobsSQL + "\n" + q.clause() + "\nORDER BY j.printed_at DESC, j.id DESC"
	rows, err := s.db.QueryContext(ctx, query, q.args...)
	if err != nil {
		return nil, fmt.Errorf("repository: export jobs: %w", err)
	}
	defer rows.Close()

	jobs := make([]domain.PrintJob, 0)
	for rows.Next() {
		j, err := scanSQLitePrintJob(rows)
		if err != nil {
			return nil, fmt.Errorf("repository: scan export job: %w", err)
		}
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repository: iterate export jobs: %w", err)
	}
	return jobs, nil
}

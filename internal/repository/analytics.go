package repository

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"printstat/internal/domain"
)

const (
	defaultTopLimit  = 10
	maxTopLimit      = 100
	defaultJobsLimit = 50
	maxJobsLimit     = 1000
)

func normalizeLimit(limit, def, max int) int {
	if limit <= 0 {
		return def
	}
	if limit > max {
		return max
	}
	return limit
}

// ---------------------------------------------------------------------------
// KPI
// ---------------------------------------------------------------------------

const overviewSQL = `
SELECT
	COALESCE((SELECT SUM(total_pages) FROM daily_stats WHERE date = $1), 0)::bigint,
	COALESCE((SELECT SUM(total_pages) FROM daily_stats
	          WHERE date >= date_trunc('month', $1::date)::date AND date <= $1), 0)::bigint,
	COALESCE((SELECT SUM(total_pages) FROM daily_stats WHERE date <= $1), 0)::bigint,
	(SELECT COUNT(*) FROM printers)::int,
	(SELECT COUNT(*) FROM printers
	  WHERE current_status IN ('Online', 'Busy', 'LowToner'))::int,
	(SELECT COUNT(*) FROM print_jobs
	  WHERE status = 'Failed'
	    AND printed_at >= $2::timestamptz - interval '24 hours'
	    AND printed_at <= $2)::bigint,
	COALESCE((SELECT AVG(duration_ms)::float8 FROM print_jobs
	          WHERE status = 'Completed'
	            AND printed_at >= $3 AND printed_at <= $2
	            AND duration_ms IS NOT NULL), 0)::float8`

// GetOverview считает KPI дашборда.
// TodayPages/MonthPages/TotalPages берутся из daily_stats (только Completed-страницы);
// Errors24h — Failed-задания за последние 24 часа; AvgDurationMs — среднее время
// завершённых заданий за окно [AvgFrom, Now].
func (p *Postgres) GetOverview(ctx context.Context, params OverviewParams) (domain.Overview, error) {
	if params.Today.IsZero() || params.Now.IsZero() || params.AvgFrom.IsZero() {
		return domain.Overview{}, errors.New("repository: overview: Today, Now and AvgFrom are required")
	}
	var o domain.Overview
	err := p.pool.QueryRow(ctx, overviewSQL,
		civilDate(params.Today), params.Now, params.AvgFrom,
	).Scan(
		&o.TodayPages, &o.MonthPages, &o.TotalPages,
		&o.PrintersTotal, &o.ActivePrinters, &o.Errors24h, &o.AvgDurationMs,
	)
	if err != nil {
		return domain.Overview{}, fmt.Errorf("repository: overview: %w", err)
	}
	return o, nil
}

// ---------------------------------------------------------------------------
// Дневная и почасовая активность
// ---------------------------------------------------------------------------

const dailyStatsSQL = `
SELECT date,
       COALESCE(SUM(total_pages), 0)::bigint,
       COALESCE(SUM(color_pages), 0)::bigint,
       COALESCE(SUM(bw_pages), 0)::bigint,
       COALESCE(SUM(jobs_count), 0)::bigint,
       COALESCE(SUM(errors_count), 0)::bigint
FROM daily_stats
WHERE date >= $1 AND date <= $2
  AND ($3 = 0 OR printer_id = $3)
GROUP BY date
ORDER BY date`

// GetDailyStats возвращает агрегаты по дням за [fromDate, toDate] включительно.
func (p *Postgres) GetDailyStats(ctx context.Context, fromDate, toDate time.Time, printerID int) ([]domain.DailyStat, error) {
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

	rows, err := p.pool.Query(ctx, dailyStatsSQL, from, to, printerID)
	if err != nil {
		return nil, fmt.Errorf("repository: daily stats: %w", err)
	}
	defer rows.Close()

	stats := make([]domain.DailyStat, 0)
	for rows.Next() {
		var d domain.DailyStat
		if err := rows.Scan(&d.Date, &d.TotalPages, &d.ColorPages, &d.BWPages, &d.JobsCount, &d.ErrorsCount); err != nil {
			return nil, fmt.Errorf("repository: scan daily stats: %w", err)
		}
		d.PrinterID = printerID
		stats = append(stats, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repository: iterate daily stats: %w", err)
	}
	return stats, nil
}

const hourlyStatsIANASQL = `
SELECT EXTRACT(HOUR FROM (j.printed_at AT TIME ZONE $1))::int AS hour,
       COALESCE(SUM(j.total_pages), 0)::bigint,
       COALESCE(SUM(j.total_pages) FILTER (WHERE j.is_color), 0)::bigint,
       COALESCE(SUM(j.total_pages) FILTER (WHERE NOT j.is_color), 0)::bigint,
       COUNT(*)::bigint
FROM print_jobs j
WHERE j.printed_at >= $2 AND j.printed_at < $3
  AND j.status = 'Completed'
  AND ($4 = 0 OR j.printer_id = $4)
GROUP BY 1
ORDER BY 1`

// hourlyStatsOffsetSQL используется, когда у *time.Location нет IANA-имени
// (например, time.Local на Windows). Сдвигаем timestamptz на фиксированный
// offset и извлекаем час из «локального» времени. Для 24-часового окна
// погрешность возможна только в часы перехода на летнее/зимнее время.
const hourlyStatsOffsetSQL = `
SELECT EXTRACT(HOUR FROM ((j.printed_at + make_interval(secs => $1::double precision)) AT TIME ZONE 'UTC'))::int AS hour,
       COALESCE(SUM(j.total_pages), 0)::bigint,
       COALESCE(SUM(j.total_pages) FILTER (WHERE j.is_color), 0)::bigint,
       COALESCE(SUM(j.total_pages) FILTER (WHERE NOT j.is_color), 0)::bigint,
       COUNT(*)::bigint
FROM print_jobs j
WHERE j.printed_at >= $2 AND j.printed_at < $3
  AND j.status = 'Completed'
  AND ($4 = 0 OR j.printer_id = $4)
GROUP BY 1
ORDER BY 1`

// GetHourlyStats агрегирует Completed-задания за [from, to) по часу локального
// времени (0..23) в часовом поясе loc.
func (p *Postgres) GetHourlyStats(ctx context.Context, from, to time.Time, printerID int, loc *time.Location) ([]domain.HourlyStat, error) {
	if loc == nil {
		return nil, errors.New("repository: hourly stats: location is nil")
	}
	if err := validateTimeRange(from, to); err != nil {
		return nil, fmt.Errorf("repository: hourly stats: %w", err)
	}
	if printerID < 0 {
		return nil, errors.New("repository: hourly stats: printer_id must be >= 0")
	}

	var (
		rows pgx.Rows
		err  error
	)
	zone := loc.String()
	if zone != "" && zone != "Local" {
		rows, err = p.pool.Query(ctx, hourlyStatsIANASQL, zone, from, to, printerID)
	} else {
		mid := from.Add(to.Sub(from) / 2)
		_, offset := mid.In(loc).Zone()
		rows, err = p.pool.Query(ctx, hourlyStatsOffsetSQL, float64(offset), from, to, printerID)
	}
	if err != nil {
		return nil, fmt.Errorf("repository: hourly stats: %w", err)
	}
	defer rows.Close()

	stats := make([]domain.HourlyStat, 0, 24)
	for rows.Next() {
		var h domain.HourlyStat
		if err := rows.Scan(&h.Hour, &h.TotalPages, &h.ColorPages, &h.BWPages, &h.JobsCount); err != nil {
			return nil, fmt.Errorf("repository: scan hourly stats: %w", err)
		}
		stats = append(stats, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repository: iterate hourly stats: %w", err)
	}
	return stats, nil
}

// ---------------------------------------------------------------------------
// Топы
// ---------------------------------------------------------------------------

const topUsersSQL = `
SELECT user_name,
       COALESCE(SUM(total_pages), 0)::bigint AS pages,
       COALESCE(SUM(total_pages) FILTER (WHERE is_color), 0)::bigint AS color_pages,
       COUNT(*)::bigint AS jobs_count
FROM print_jobs
WHERE printed_at >= $1 AND printed_at < $2
  AND status = 'Completed'
  AND user_name <> ''
GROUP BY user_name
ORDER BY pages DESC, user_name ASC
LIMIT $3`

// GetTopUsers возвращает топ пользователей по объёму Completed-печати за [from, to).
func (p *Postgres) GetTopUsers(ctx context.Context, from, to time.Time, limit int) ([]domain.UserStat, error) {
	if err := validateTimeRange(from, to); err != nil {
		return nil, fmt.Errorf("repository: top users: %w", err)
	}
	rows, err := p.pool.Query(ctx, topUsersSQL, from, to, normalizeLimit(limit, defaultTopLimit, maxTopLimit))
	if err != nil {
		return nil, fmt.Errorf("repository: top users: %w", err)
	}
	defer rows.Close()

	stats := make([]domain.UserStat, 0)
	for rows.Next() {
		var s domain.UserStat
		if err := rows.Scan(&s.UserName, &s.Pages, &s.ColorPages, &s.JobsCount); err != nil {
			return nil, fmt.Errorf("repository: scan top users: %w", err)
		}
		stats = append(stats, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repository: iterate top users: %w", err)
	}
	return stats, nil
}

const topPrintersSQL = `
SELECT p.id, p.name,
       COALESCE(SUM(j.total_pages), 0)::bigint AS pages,
       COALESCE(SUM(j.total_pages) FILTER (WHERE j.is_color), 0)::bigint AS color_pages,
       COUNT(*)::bigint AS jobs_count
FROM print_jobs j
JOIN printers p ON p.id = j.printer_id
WHERE j.printed_at >= $1 AND j.printed_at < $2
  AND j.status = 'Completed'
GROUP BY p.id, p.name
ORDER BY pages DESC, p.name ASC
LIMIT $3`

// GetTopPrinters возвращает топ принтеров по объёму Completed-печати за [from, to).
func (p *Postgres) GetTopPrinters(ctx context.Context, from, to time.Time, limit int) ([]domain.PrinterStat, error) {
	if err := validateTimeRange(from, to); err != nil {
		return nil, fmt.Errorf("repository: top printers: %w", err)
	}
	rows, err := p.pool.Query(ctx, topPrintersSQL, from, to, normalizeLimit(limit, defaultTopLimit, maxTopLimit))
	if err != nil {
		return nil, fmt.Errorf("repository: top printers: %w", err)
	}
	defer rows.Close()

	stats := make([]domain.PrinterStat, 0)
	for rows.Next() {
		var s domain.PrinterStat
		if err := rows.Scan(&s.PrinterID, &s.PrinterName, &s.Pages, &s.ColorPages, &s.JobsCount); err != nil {
			return nil, fmt.Errorf("repository: scan top printers: %w", err)
		}
		stats = append(stats, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repository: iterate top printers: %w", err)
	}
	return stats, nil
}

// ---------------------------------------------------------------------------
// Журнал заданий
// ---------------------------------------------------------------------------

const selectJobsSQL = `
SELECT j.id, j.job_uid, j.printer_id, p.name, j.spool_job_id,
       j.user_name, j.document_name, j.pages, j.copies, j.total_pages,
       j.size_bytes, j.is_color, j.status, j.duration_ms, j.machine_name,
       j.printed_at, j.created_at
FROM print_jobs j
JOIN printers p ON p.id = j.printer_id`

type jobsQuery struct {
	where []string
	args  []any
}

func (q *jobsQuery) arg(v any) string {
	q.args = append(q.args, v)
	return "$" + strconv.Itoa(len(q.args))
}

func (q *jobsQuery) clause() string {
	if len(q.where) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(q.where, " AND ")
}

func buildJobsQuery(filter domain.JobFilter) (*jobsQuery, error) {
	if filter.PrinterID < 0 {
		return nil, errors.New("printer_id must be >= 0")
	}
	if filter.Status != "" && !domain.ValidJobStatus(filter.Status) {
		return nil, fmt.Errorf("invalid status %q", filter.Status)
	}
	if filter.From != nil && filter.To != nil && filter.From.After(*filter.To) {
		return nil, errors.New("from is after to")
	}

	q := &jobsQuery{}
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
		q.where = append(q.where, "j.printed_at >= "+q.arg(*filter.From))
	}
	if filter.To != nil {
		q.where = append(q.where, "j.printed_at < "+q.arg(*filter.To))
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		// strpos вместо LIKE: пользовательский ввод не требует экранирования % и _.
		p := q.arg(search)
		q.where = append(q.where, "(strpos(lower(j.document_name), lower("+p+")) > 0 OR strpos(lower(j.user_name), lower("+p+")) > 0)")
	}
	return q, nil
}

func scanPrintJob(row pgx.Row) (domain.PrintJob, error) {
	var j domain.PrintJob
	err := row.Scan(
		&j.ID, &j.JobUID, &j.PrinterID, &j.PrinterName, &j.SpoolJobID,
		&j.UserName, &j.DocumentName, &j.Pages, &j.Copies, &j.TotalPages,
		&j.SizeBytes, &j.IsColor, &j.Status, &j.DurationMs, &j.MachineName,
		&j.PrintedAt, &j.CreatedAt,
	)
	if err != nil {
		return domain.PrintJob{}, err
	}
	return j, nil
}

// GetJobs возвращает страницу журнала заданий и общее количество по фильтру.
func (p *Postgres) GetJobs(ctx context.Context, filter domain.JobFilter) (domain.JobsPage, error) {
	q, err := buildJobsQuery(filter)
	if err != nil {
		return domain.JobsPage{}, fmt.Errorf("repository: jobs: %w", err)
	}
	limit := normalizeLimit(filter.Limit, defaultJobsLimit, maxJobsLimit)
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	var total int64
	if err := p.pool.QueryRow(ctx,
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
	sql := selectJobsSQL + "\n" + q.clause() +
		"\nORDER BY j.printed_at DESC, j.id DESC\nLIMIT " + limitParam + " OFFSET " + offsetParam

	rows, err := p.pool.Query(ctx, sql, q.args...)
	if err != nil {
		return domain.JobsPage{}, fmt.Errorf("repository: query jobs: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		j, err := scanPrintJob(rows)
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
func (p *Postgres) ListJobsForExport(ctx context.Context, filter domain.JobFilter) ([]domain.PrintJob, error) {
	q, err := buildJobsQuery(filter)
	if err != nil {
		return nil, fmt.Errorf("repository: export jobs: %w", err)
	}
	sql := selectJobsSQL + "\n" + q.clause() + "\nORDER BY j.printed_at DESC, j.id DESC"
	rows, err := p.pool.Query(ctx, sql, q.args...)
	if err != nil {
		return nil, fmt.Errorf("repository: export jobs: %w", err)
	}
	defer rows.Close()

	jobs := make([]domain.PrintJob, 0)
	for rows.Next() {
		j, err := scanPrintJob(rows)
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

func validateTimeRange(from, to time.Time) error {
	if from.IsZero() || to.IsZero() {
		return errors.New("time range is required")
	}
	if to.Before(from) {
		return errors.New("to is before from")
	}
	return nil
}

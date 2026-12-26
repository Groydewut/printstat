package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"printstat/internal/domain"
	"printstat/internal/repository"
)

const (
	maxTopLimit        = 100
	maxJobsLimit       = 1000
	defaultHourlyRange = 24
	maxHourlyRange     = 24 * 31
	maxDailyRangeDays  = 366 * 10
)

// dateKey — ключ гражданской даты (Y-M-D в UTC-полуночи).
func dateKey(t time.Time) string { return t.Format("2006-01-02") }

// civilDateInLocation возвращает локальную для loc календарную дату момента t
// в виде полуночи UTC (именно такие даты ожидает repository).
func civilDateInLocation(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func (s *Service) topLimit(limit int) int {
	if limit <= 0 {
		limit = s.cfg.UI.TopLimit
	}
	if limit <= 0 {
		limit = 10
	}
	return min(limit, maxTopLimit)
}

func (s *Service) jobsLimit(limit int) int {
	if limit <= 0 {
		limit = s.cfg.UI.JobsPageSize
	}
	if limit <= 0 {
		limit = 50
	}
	return min(limit, maxJobsLimit)
}

// GetOverview рассчитывает KPI дашборда на текущий момент в часовом поясе
// приложения. Окно AvgFrom — последние ui.dashboard_days дней.
func (s *Service) GetOverview(ctx context.Context) (domain.Overview, error) {
	now := s.now()
	days := s.cfg.UI.DashboardDays
	if days < 1 {
		days = 30
	}
	params := repository.OverviewParams{
		Today:   civilDateInLocation(now, s.loc),
		Now:     now,
		AvgFrom: now.AddDate(0, 0, -days),
	}
	return s.store.GetOverview(ctx, params)
}

// GetDailyStats возвращает дневную статистику за [fromDate, toDate]
// включительно с заполнением пропущенных дней нулями. Даты трактуются как
// календарные в часовом поясе приложения. printerID == 0 — все принтеры.
func (s *Service) GetDailyStats(ctx context.Context, fromDate, toDate time.Time, printerID int) ([]domain.DailyStat, error) {
	if fromDate.IsZero() || toDate.IsZero() {
		return nil, errors.New("service: daily stats: date range is required")
	}
	if printerID < 0 {
		return nil, errors.New("service: daily stats: printer_id must be >= 0")
	}
	from := civilDateInLocation(fromDate, s.loc)
	to := civilDateInLocation(toDate, s.loc)
	if from.After(to) {
		return nil, errors.New("service: daily stats: from date is after to date")
	}
	if days := int(to.Sub(from).Hours()/24) + 1; days > maxDailyRangeDays {
		return nil, fmt.Errorf("service: daily stats: range too large (%d days, max %d)", days, maxDailyRangeDays)
	}

	rows, err := s.store.GetDailyStats(ctx, from, to, printerID)
	if err != nil {
		return nil, err
	}
	byDate := make(map[string]domain.DailyStat, len(rows))
	for _, row := range rows {
		byDate[dateKey(row.Date)] = row
	}
	out := make([]domain.DailyStat, 0, int(to.Sub(from).Hours()/24)+1)
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		st := byDate[dateKey(d)]
		st.Date = d
		if st.PrinterID == 0 {
			st.PrinterID = printerID
		}
		out = append(out, st)
	}
	return out, nil
}

// GetHourlyStats возвращает почасовую активность (0..23) за последние hours
// часов (по умолчанию 24) с заполнением пустых часов нулями.
func (s *Service) GetHourlyStats(ctx context.Context, hours int, printerID int) ([]domain.HourlyStat, error) {
	if printerID < 0 {
		return nil, errors.New("service: hourly stats: printer_id must be >= 0")
	}
	if hours <= 0 {
		hours = defaultHourlyRange
	}
	if hours > maxHourlyRange {
		return nil, fmt.Errorf("service: hourly stats: hours must be <= %d", maxHourlyRange)
	}
	to := s.now()
	from := to.Add(-time.Duration(hours) * time.Hour)
	rows, err := s.store.GetHourlyStats(ctx, from, to, printerID, s.loc)
	if err != nil {
		return nil, err
	}
	out := make([]domain.HourlyStat, 24)
	for h := range out {
		out[h].Hour = h
	}
	for _, row := range rows {
		if row.Hour >= 0 && row.Hour < 24 {
			out[row.Hour] = row
		}
	}
	return out, nil
}

// GetTopUsers возвращает топ пользователей за [from, to).
// limit <= 0 заменяется на ui.top_limit (не более 100).
func (s *Service) GetTopUsers(ctx context.Context, from, to time.Time, limit int) ([]domain.UserStat, error) {
	if from.IsZero() || to.IsZero() {
		return nil, errors.New("service: top users: time range is required")
	}
	return s.store.GetTopUsers(ctx, from, to, s.topLimit(limit))
}

// GetTopPrinters возвращает топ принтеров за [from, to).
// limit <= 0 заменяется на ui.top_limit (не более 100).
func (s *Service) GetTopPrinters(ctx context.Context, from, to time.Time, limit int) ([]domain.PrinterStat, error) {
	if from.IsZero() || to.IsZero() {
		return nil, errors.New("service: top printers: time range is required")
	}
	return s.store.GetTopPrinters(ctx, from, to, s.topLimit(limit))
}

// GetJobs возвращает страницу журнала заданий. Нулевой Limit заменяется на
// ui.jobs_page_size (не более 1000); отрицательный Offset считается нулевым.
func (s *Service) GetJobs(ctx context.Context, filter domain.JobFilter) (domain.JobsPage, error) {
	if filter.PrinterID < 0 {
		return domain.JobsPage{}, errors.New("service: jobs: printer_id must be >= 0")
	}
	if filter.Status != "" && !domain.ValidJobStatus(filter.Status) {
		return domain.JobsPage{}, fmt.Errorf("service: jobs: invalid status %q", filter.Status)
	}
	if filter.From != nil && filter.To != nil && filter.From.After(*filter.To) {
		return domain.JobsPage{}, errors.New("service: jobs: from is after to")
	}
	filter.Limit = s.jobsLimit(filter.Limit)
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	filter.UserName = strings.TrimSpace(filter.UserName)
	filter.Search = strings.TrimSpace(filter.Search)
	return s.store.GetJobs(ctx, filter)
}

// ListJobsForExport возвращает все задания по фильтру (без пагинации).
func (s *Service) ListJobsForExport(ctx context.Context, filter domain.JobFilter) ([]domain.PrintJob, error) {
	if filter.PrinterID < 0 {
		return nil, errors.New("service: export jobs: printer_id must be >= 0")
	}
	if filter.Status != "" && !domain.ValidJobStatus(filter.Status) {
		return nil, fmt.Errorf("service: export jobs: invalid status %q", filter.Status)
	}
	if filter.From != nil && filter.To != nil && filter.From.After(*filter.To) {
		return nil, errors.New("service: export jobs: from is after to")
	}
	filter.Limit = 0
	filter.Offset = 0
	filter.UserName = strings.TrimSpace(filter.UserName)
	filter.Search = strings.TrimSpace(filter.Search)
	return s.store.ListJobsForExport(ctx, filter)
}

package app

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"printstat/internal/config"
	"printstat/internal/domain"
	"printstat/internal/service"
)

// ---------------------------------------------------------------------------
// Фейки Backend / Collector
// ---------------------------------------------------------------------------

type fakeBackend struct {
	mu sync.Mutex

	printers    []domain.Printer
	printersErr error

	overview    domain.Overview
	overviewErr error

	daily        []domain.DailyStat
	dailyErr     error
	dailyFrom    time.Time
	dailyTo      time.Time
	dailyPrinter int

	hourly        []domain.HourlyStat
	hourlyHours   int
	hourlyPrinter int

	users      []domain.UserStat
	usersFrom  time.Time
	usersTo    time.Time
	usersLimit int

	printerStats     []domain.PrinterStat
	printerStatsFrom time.Time
	printerStatsTo   time.Time
	printerStatsLim  int

	jobsPage    domain.JobsPage
	jobsErr     error
	lastFilter  domain.JobFilter
	exportJobs  []domain.PrintJob
	exportErr   error
	lastExport  domain.JobFilter
	exportCalls int

	startErr   error
	startCalls int
	stopCalls  int
	running    bool
	pending    service.PendingStats
	dbReady    bool

	notifEnabled  bool
	notifSetCalls int
}

func (f *fakeBackend) GetPrinters(context.Context) ([]domain.Printer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.printersErr != nil {
		return nil, f.printersErr
	}
	return append([]domain.Printer(nil), f.printers...), nil
}

func (f *fakeBackend) GetOverview(context.Context) (domain.Overview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.overview, f.overviewErr
}

func (f *fakeBackend) GetDailyStats(_ context.Context, fromDate, toDate time.Time, printerID int) ([]domain.DailyStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dailyFrom, f.dailyTo, f.dailyPrinter = fromDate, toDate, printerID
	if f.dailyErr != nil {
		return nil, f.dailyErr
	}
	return append([]domain.DailyStat(nil), f.daily...), nil
}

func (f *fakeBackend) GetHourlyStats(_ context.Context, hours, printerID int) ([]domain.HourlyStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hourlyHours, f.hourlyPrinter = hours, printerID
	return append([]domain.HourlyStat(nil), f.hourly...), nil
}

func (f *fakeBackend) GetTopUsers(_ context.Context, from, to time.Time, limit int) ([]domain.UserStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.usersFrom, f.usersTo, f.usersLimit = from, to, limit
	return append([]domain.UserStat(nil), f.users...), nil
}

func (f *fakeBackend) GetTopPrinters(_ context.Context, from, to time.Time, limit int) ([]domain.PrinterStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.printerStatsFrom, f.printerStatsTo, f.printerStatsLim = from, to, limit
	return append([]domain.PrinterStat(nil), f.printerStats...), nil
}

func (f *fakeBackend) GetJobs(_ context.Context, filter domain.JobFilter) (domain.JobsPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastFilter = filter
	if f.jobsErr != nil {
		return domain.JobsPage{}, f.jobsErr
	}
	return f.jobsPage, nil
}

func (f *fakeBackend) ListJobsForExport(_ context.Context, filter domain.JobFilter) ([]domain.PrintJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exportCalls++
	f.lastExport = filter
	if f.exportErr != nil {
		return nil, f.exportErr
	}
	return append([]domain.PrintJob(nil), f.exportJobs...), nil
}

func (f *fakeBackend) Start(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startCalls++
	if f.startErr != nil {
		return f.startErr
	}
	f.running = true
	return nil
}

func (f *fakeBackend) Stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopCalls++
	f.running = false
}

func (f *fakeBackend) Running() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running
}

func (f *fakeBackend) PendingStats() service.PendingStats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pending
}

func (f *fakeBackend) DBReady() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dbReady
}

func (f *fakeBackend) SetNotificationsEnabled(enabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notifEnabled = enabled
	f.notifSetCalls++
}

type fakeCollector struct {
	mu         sync.Mutex
	startErr   error
	startCalls int
	stopCalls  int
	running    bool
	lastCtx    context.Context
}

func (c *fakeCollector) Start(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.startCalls++
	if c.startErr != nil {
		return c.startErr
	}
	c.running = true
	c.lastCtx = ctx
	return nil
}

func (c *fakeCollector) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopCalls++
	c.running = false
}

func (c *fakeCollector) Running() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.running
}

func (c *fakeCollector) snapshot() (starts, stops int, running bool, lastCtx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.startCalls, c.stopCalls, c.running, c.lastCtx
}

func testConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.App.Timezone = "UTC"
	cfg.App.DataDir = t.TempDir()
	cfg.Tray.Enabled = false
	cfg.Tray.Autostart = false
	cfg.Tray.StartMinimized = false
	cfg.Collector.AutoStart = false
	cfg.Resilience.SpillFile = ""
	return cfg
}

func newTestApp(t *testing.T, cfg *config.Config, opts ...Option) (*App, *fakeBackend, *fakeCollector) {
	t.Helper()
	opts = append([]Option{WithEventEmitter(func(context.Context, string, any) {})}, opts...)
	a, err := New(cfg, zerolog.Nop(), "test-1.0", opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc := &fakeBackend{}
	col := &fakeCollector{}
	if err := a.Attach(svc, col); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	return a, svc, col
}

func ptrInt16(v int16) *int16 { return &v }
func ptrInt64(v int64) *int64 { return &v }

// ---------------------------------------------------------------------------
// New / Attach / AppInfo
// ---------------------------------------------------------------------------

func TestNewValidationAndAttach(t *testing.T) {
	if _, err := New(nil, zerolog.Nop(), "1"); err == nil {
		t.Fatal("New(nil) должен вернуть ошибку")
	}
	bad := config.Default()
	bad.App.Timezone = "Not/AZone"
	if _, err := New(bad, zerolog.Nop(), "1"); err == nil || !strings.Contains(err.Error(), "app.timezone") {
		t.Fatalf("ожидалась ошибка часового пояса, получено: %v", err)
	}

	cfg := testConfig(t)
	cfg.Tray.Enabled = true
	cfg.Tray.Autostart = true
	cfg.Tray.CloseToTray = true
	cfg.Collector.AutoStart = true
	cfg.UI.Title = "Заголовок"
	cfg.UI.DashboardDays = 14
	cfg.UI.TopLimit = 7
	cfg.UI.JobsPageSize = 25

	a, err := New(cfg, zerolog.Nop(), "", WithConfigPath("/etc/printstat/config.yaml"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := a.Attach(nil, nil); err == nil {
		t.Fatal("Attach(nil) должен вернуть ошибку")
	}

	b := NewBindings(a)
	// Сервис не подключён — запросы возвращают ошибку, статус — нулевой.
	if _, err := b.GetPrinters(); err == nil {
		t.Fatal("GetPrinters без сервиса должен вернуть ошибку")
	}
	if _, err := b.GetOverviewKPI(); err == nil {
		t.Fatal("GetOverviewKPI без сервиса должен вернуть ошибку")
	}
	if _, err := b.ExportJobsCSV(JobFilterDTO{}); err == nil {
		t.Fatal("ExportJobsCSV без сервиса должен вернуть ошибку")
	}
	st := b.GetStatus()
	if st.Monitoring || st.MonitoringAvailable || st.ServiceRunning {
		t.Fatalf("неожиданный статус без сервиса: %+v", st)
	}
	if err := b.PauseMonitoring(); err == nil {
		t.Fatal("PauseMonitoring без сборщика должен вернуть ошибку")
	}
	if err := b.ResumeMonitoring(); err == nil {
		t.Fatal("ResumeMonitoring без сборщика должен вернуть ошибку")
	}
	if _, err := b.ToggleMonitoring(); err == nil {
		t.Fatal("ToggleMonitoring без сборщика должен вернуть ошибку")
	}

	info := b.GetAppInfo()
	want := AppInfoDTO{
		Name:                 cfg.App.Name,
		Version:              "dev",
		Title:                "Заголовок",
		Timezone:             "UTC",
		DataDir:              cfg.App.DataDir,
		ConfigPath:           "/etc/printstat/config.yaml",
		DashboardDays:        14,
		TopLimit:             7,
		JobsPageSize:         25,
		TrayEnabled:          true,
		CloseToTray:          true,
		Autostart:            true,
		CollectorAutoStart:   true,
		NotificationsEnabled: cfg.Notifications.Enabled,
	}
	if info != want {
		t.Fatalf("GetAppInfo = %+v, want %+v", info, want)
	}

	// nil-Bindings не паникует.
	var nb *Bindings
	if err := nb.PauseMonitoring(); err == nil {
		t.Fatal("nil Bindings.PauseMonitoring: ожидалась ошибка")
	}
	if err := nb.ResumeMonitoring(); err == nil {
		t.Fatal("nil Bindings.ResumeMonitoring: ожидалась ошибка")
	}
	if _, err := nb.GetJobs(JobFilterDTO{}); err == nil {
		t.Fatal("nil Bindings.GetJobs: ожидалась ошибка")
	}
}

// ---------------------------------------------------------------------------
// Биндинги и DTO
// ---------------------------------------------------------------------------

func TestBindingsQueriesAndDTO(t *testing.T) {
	cfg := testConfig(t)
	a, svc, _ := newTestApp(t, cfg)
	ctx := context.Background()
	a.OnStartup(ctx)
	defer a.Shutdown()
	b := NewBindings(a)

	toner := ptrInt16(42)
	lastSeen := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	svc.printers = []domain.Printer{{
		ID: 1, Name: "HP LaserJet", PortName: "IP_10.0.0.5", DriverName: "HP Universal",
		IsNetwork: true, IPAddress: "10.0.0.5", IsDefault: true, CurrentStatus: "LowToner",
		StatusErrorCode: 7, TonerLevel: toner, LastSeenAt: &lastSeen,
		CreatedAt: lastSeen.Add(-time.Hour), UpdatedAt: lastSeen,
	}}
	printers, err := b.GetPrinters()
	if err != nil {
		t.Fatalf("GetPrinters: %v", err)
	}
	if len(printers) != 1 {
		t.Fatalf("len(printers) = %d", len(printers))
	}
	p := printers[0]
	if p.ID != 1 || p.Name != "HP LaserJet" || p.PortName != "IP_10.0.0.5" || p.DriverName != "HP Universal" ||
		!p.IsNetwork || p.IPAddress != "10.0.0.5" || !p.IsDefault || p.CurrentStatus != "LowToner" ||
		p.StatusErrorCode != 7 || p.TonerLevel == nil || *p.TonerLevel != 42 ||
		p.LastSeenAt == nil || !p.LastSeenAt.Equal(lastSeen) {
		t.Fatalf("неожиданный PrinterDTO: %+v", p)
	}

	svc.overview = domain.Overview{
		TodayPages: 11, MonthPages: 222, TotalPages: 3333, PrintersTotal: 4, ActivePrinters: 3,
		Errors24h: 2, AvgDurationMs: 1234.5,
	}
	ov, err := b.GetOverviewKPI()
	if err != nil {
		t.Fatalf("GetOverviewKPI: %v", err)
	}
	wantOv := OverviewDTO{TodayPages: 11, MonthPages: 222, TotalPages: 3333, PrintersTotal: 4, ActivePrinters: 3, Errors24h: 2, AvgDurationMs: 1234.5}
	if ov != wantOv {
		t.Fatalf("OverviewDTO = %+v, want %+v", ov, wantOv)
	}

	svc.daily = []domain.DailyStat{{
		Date: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC), PrinterID: 3,
		TotalPages: 10, ColorPages: 4, BWPages: 6, JobsCount: 2, ErrorsCount: 1,
	}}
	daily, err := b.GetDailyStats("2026-12-20", "2026-12-26", 3)
	if err != nil {
		t.Fatalf("GetDailyStats: %v", err)
	}
	if len(daily) != 1 || daily[0].Date != "2026-12-20" || daily[0].PrinterID != 3 ||
		daily[0].TotalPages != 10 || daily[0].ColorPages != 4 || daily[0].BWPages != 6 ||
		daily[0].JobsCount != 2 || daily[0].ErrorsCount != 1 {
		t.Fatalf("неожиданный DailyStatDTO: %+v", daily)
	}
	if !svc.dailyFrom.Equal(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)) ||
		!svc.dailyTo.Equal(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)) || svc.dailyPrinter != 3 {
		t.Fatalf("в сервис переданы %v..%v printer=%d", svc.dailyFrom, svc.dailyTo, svc.dailyPrinter)
	}

	svc.hourly = []domain.HourlyStat{{Hour: 9, TotalPages: 8, ColorPages: 3, BWPages: 5, JobsCount: 2}}
	hourly, err := b.GetHourlyStats(24, 2)
	if err != nil {
		t.Fatalf("GetHourlyStats: %v", err)
	}
	if len(hourly) != 1 || hourly[0].Hour != 9 || hourly[0].TotalPages != 8 || hourly[0].ColorPages != 3 ||
		hourly[0].BWPages != 5 || hourly[0].JobsCount != 2 {
		t.Fatalf("неожиданный HourlyStatDTO: %+v", hourly)
	}
	if svc.hourlyHours != 24 || svc.hourlyPrinter != 2 {
		t.Fatalf("GetHourlyStats: hours=%d printer=%d", svc.hourlyHours, svc.hourlyPrinter)
	}

	svc.users = []domain.UserStat{{UserName: "alice", Pages: 50, ColorPages: 10, JobsCount: 4}}
	users, err := b.GetTopUsers(5, "2026-12-20", "2026-12-26")
	if err != nil {
		t.Fatalf("GetTopUsers: %v", err)
	}
	if len(users) != 1 || users[0] != (UserStatDTO{UserName: "alice", Pages: 50, ColorPages: 10, JobsCount: 4}) {
		t.Fatalf("неожиданный UserStatDTO: %+v", users)
	}
	if svc.usersLimit != 5 || !svc.usersFrom.Equal(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)) ||
		!svc.usersTo.Equal(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("GetTopUsers: from=%v to=%v limit=%d", svc.usersFrom, svc.usersTo, svc.usersLimit)
	}

	svc.printerStats = []domain.PrinterStat{{PrinterID: 1, PrinterName: "HP LaserJet", Pages: 70, ColorPages: 12, JobsCount: 6}}
	topPrinters, err := b.GetTopPrinters(5, "2026-12-20T00:00:00+03:00", "2026-12-26T00:00:00+03:00")
	if err != nil {
		t.Fatalf("GetTopPrinters: %v", err)
	}
	if len(topPrinters) != 1 || topPrinters[0] != (PrinterStatDTO{PrinterID: 1, PrinterName: "HP LaserJet", Pages: 70, ColorPages: 12, JobsCount: 6}) {
		t.Fatalf("неожиданный PrinterStatDTO: %+v", topPrinters)
	}
	// RFC3339 с offset приводится к часовому поясу приложения (UTC).
	if svc.printerStatsLim != 5 ||
		!svc.printerStatsFrom.Equal(time.Date(2026, 12, 19, 21, 0, 0, 0, time.UTC)) ||
		!svc.printerStatsTo.Equal(time.Date(2026, 12, 25, 21, 0, 0, 0, time.UTC)) {
		t.Fatalf("GetTopPrinters: from=%v to=%v limit=%d", svc.printerStatsFrom, svc.printerStatsTo, svc.printerStatsLim)
	}

	spool := ptrInt64(77)
	svc.jobsPage = domain.JobsPage{
		Items: []domain.PrintJob{{
			ID: 9, JobUID: "j-9", PrinterID: 1, PrinterName: "HP LaserJet", SpoolJobID: spool,
			UserName: "alice", DocumentName: "Отчёт", Pages: 3, Copies: 2, TotalPages: 6,
			SizeBytes: 2048, IsColor: true, Status: "Completed", DurationMs: ptrInt64(1500),
			MachineName: "PC-1", PrintedAt: lastSeen, CreatedAt: lastSeen.Add(time.Minute),
		}},
		Total: 101, Limit: 50, Offset: 100,
	}
	page, err := b.GetJobs(JobFilterDTO{
		PrinterID: 2, UserName: "  alice ", Search: "  отчёт ", Status: " Completed ",
		From: "2026-12-01", To: "2026-12-26T10:00:00+03:00", Limit: 50, Offset: 100,
	})
	if err != nil {
		t.Fatalf("GetJobs: %v", err)
	}
	if page.Total != 101 || page.Limit != 50 || page.Offset != 100 || len(page.Items) != 1 {
		t.Fatalf("неожиданная страница: %+v", page)
	}
	j := page.Items[0]
	if j.ID != 9 || j.JobUID != "j-9" || j.PrinterName != "HP LaserJet" || j.SpoolJobID == nil || *j.SpoolJobID != 77 ||
		j.UserName != "alice" || j.DocumentName != "Отчёт" || j.Pages != 3 || j.Copies != 2 || j.TotalPages != 6 ||
		j.SizeBytes != 2048 || !j.IsColor || j.Status != "Completed" || j.DurationMs == nil || *j.DurationMs != 1500 ||
		j.MachineName != "PC-1" || !j.PrintedAt.Equal(lastSeen) || !j.CreatedAt.Equal(lastSeen.Add(time.Minute)) {
		t.Fatalf("неожиданный JobDTO: %+v", j)
	}
	f := svc.lastFilter
	if f.PrinterID != 2 || f.UserName != "alice" || f.Search != "отчёт" || f.Status != "Completed" ||
		f.Limit != 50 || f.Offset != 100 || f.From == nil || f.To == nil {
		t.Fatalf("неожиданный JobFilter: %+v", f)
	}
	if !f.From.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("From = %v", f.From)
	}
	if !f.To.Equal(time.Date(2026, 12, 26, 7, 0, 0, 0, time.UTC)) {
		t.Fatalf("To = %v", f.To)
	}

	// Пустые даты → nil-указатели.
	svc.lastFilter = domain.JobFilter{From: nil, To: nil}
	if _, err := b.GetJobs(JobFilterDTO{Search: "x"}); err != nil {
		t.Fatalf("GetJobs без дат: %v", err)
	}
	if svc.lastFilter.From != nil || svc.lastFilter.To != nil {
		t.Fatalf("пустые даты должны давать nil: %+v", svc.lastFilter)
	}

	// Ошибка парсинга даты не доходит до сервиса.
	before := svc.lastFilter
	if _, err := b.GetJobs(JobFilterDTO{From: "01.12.2026"}); err == nil || !strings.Contains(err.Error(), "from") {
		t.Fatalf("ожидалась ошибка даты from, получено: %v", err)
	}
	if svc.lastFilter != before {
		t.Fatal("при ошибке валидации сервис не должен вызываться")
	}
	if _, err := b.GetDailyStats("", "2026-12-26", 0); err == nil {
		t.Fatal("пустая дата from должна быть ошибкой")
	}
	if _, err := b.GetDailyStats("2026-12-20", "26.12.2026", 0); err == nil {
		t.Fatal("некорректная дата to должна быть ошибкой")
	}
	if _, err := b.GetTopUsers(5, "bad", "2026-12-26"); err == nil {
		t.Fatal("некорректная дата from в GetTopUsers должна быть ошибкой")
	}
	if _, err := b.GetTopPrinters(5, "2026-12-20", "bad"); err == nil {
		t.Fatal("некорректная дата to в GetTopPrinters должна быть ошибкой")
	}

	// Ошибки сервиса оборачиваются по-русски.
	svc.printersErr = errors.New("db down")
	if _, err := b.GetPrinters(); err == nil || !strings.Contains(err.Error(), "не удалось получить принтеры") || !strings.Contains(err.Error(), "db down") {
		t.Fatalf("GetPrinters error = %v", err)
	}
	svc.overviewErr = errors.New("boom")
	if _, err := b.GetOverviewKPI(); err == nil || !strings.Contains(err.Error(), "не удалось получить сводку") {
		t.Fatalf("GetOverviewKPI error = %v", err)
	}
	svc.dailyErr = errors.New("boom")
	if _, err := b.GetDailyStats("2026-12-20", "2026-12-26", 0); err == nil || !strings.Contains(err.Error(), "не удалось получить статистику по дням") {
		t.Fatalf("GetDailyStats error = %v", err)
	}
	svc.jobsErr = errors.New("boom")
	if _, err := b.GetJobs(JobFilterDTO{}); err == nil || !strings.Contains(err.Error(), "не удалось получить журнал заданий") {
		t.Fatalf("GetJobs error = %v", err)
	}

	// JSON-теги DTO (snake_case) — контракт для фронтенда.
	raw, err := json.Marshal(struct {
		Job     JobDTO       `json:"job"`
		Daily   DailyStatDTO `json:"daily"`
		Printer PrinterDTO   `json:"printer"`
		Status  StatusDTO    `json:"status"`
		Info    AppInfoDTO   `json:"info"`
		Filter  JobFilterDTO `json:"filter"`
	}{j, daily[0], p, StatusDTO{Monitoring: true}, infoForTest(), JobFilterDTO{PrinterID: 2}})
	if err != nil {
		t.Fatalf("marshal DTO: %v", err)
	}
	for _, key := range []string{
		`"job":{"id":9,"job_uid":"j-9","printer_id":1,"printer_name":"HP LaserJet"`,
		`"total_pages":6`, `"is_color":true`, `"duration_ms":1500`,
		`"daily":{"date":"2026-12-20","printer_id":3`, `"errors_count":1`,
		`"printer":{"id":1,"name":"HP LaserJet","port_name":"IP_10.0.0.5"`, `"toner_level":42`, `"status_error_code":7`,
		`"status":{"monitoring":true,"monitoring_available":false`,
		`"info":{"name":"PrintStat"`, `"jobs_page_size":50`,
		`"filter":{"printer_id":2`,
	} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("JSON DTO не содержит %s:\n%s", key, raw)
		}
	}
}

func infoForTest() AppInfoDTO { return AppInfoDTO{Name: "PrintStat", JobsPageSize: 50} }

// ---------------------------------------------------------------------------
// CSV-экспорт
// ---------------------------------------------------------------------------

func csvTestJobs() ([]domain.PrintJob, *time.Time) {
	printed1 := time.Date(2026, 12, 26, 2, 30, 0, 0, time.FixedZone("MSK", 3*3600)) // 25.12.2026 23:30 UTC
	printed2 := time.Date(2026, 12, 26, 9, 5, 7, 0, time.UTC)
	return []domain.PrintJob{
		{
			ID: 1, PrinterName: "HP LaserJet", UserName: "alice", DocumentName: `Отчёт; "Q4"`,
			Pages: 3, Copies: 2, TotalPages: 6, SizeBytes: 2048, IsColor: true,
			Status: "Completed", DurationMs: ptrInt64(1500), MachineName: "PC-1", PrintedAt: printed1,
		},
		{
			ID: 2, PrinterName: "Canon", UserName: "bob", DocumentName: "Письмо",
			Pages: 1, Copies: 1, TotalPages: 1, SizeBytes: 512, IsColor: false,
			Status: "Failed", DurationMs: nil, MachineName: "", PrintedAt: printed2,
		},
	}, &printed1
}

func TestWriteJobsCSV(t *testing.T) {
	jobs, _ := csvTestJobs()
	var buf bytes.Buffer
	if err := writeJobsCSV(&buf, jobs, time.UTC); err != nil {
		t.Fatalf("writeJobsCSV: %v", err)
	}
	raw := buf.String()
	if !strings.HasPrefix(raw, "\xEF\xBB\xBF") {
		t.Fatalf("CSV должен начинаться с UTF-8 BOM: %q", raw[:min(8, len(raw))])
	}
	if !strings.Contains(raw, "\r\n") {
		t.Fatal("CSV должен использовать CRLF")
	}

	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(raw, "\xEF\xBB\xBF")))
	reader.Comma = ';'
	records, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("csv.ReadAll: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("len(records) = %d, want 3", len(records))
	}
	wantHeader := []string{
		"Дата и время", "Документ", "Пользователь", "Принтер", "Статус",
		"Страниц", "Копий", "Всего страниц", "Цвет", "Размер (байт)",
		"Длительность (мс)", "Компьютер",
	}
	assertRow(t, "header", records[0], wantHeader)
	assertRow(t, "row1", records[1], []string{
		"2026-12-25 23:30:00", `Отчёт; "Q4"`, "alice", "HP LaserJet", "Completed",
		"3", "2", "6", "Да", "2048", "1500", "PC-1",
	})
	assertRow(t, "row2", records[2], []string{
		"2026-12-26 09:05:07", "Письмо", "bob", "Canon", "Failed",
		"1", "1", "1", "Нет", "512", "", "",
	})

	// Пустой список: только заголовок.
	buf.Reset()
	if err := writeJobsCSV(&buf, nil, nil); err != nil {
		t.Fatalf("writeJobsCSV(nil): %v", err)
	}
	if strings.Count(buf.String(), "\r\n") != 1 {
		t.Fatalf("для пустого списка ожидалась одна строка заголовка: %q", buf.String())
	}
}

func assertRow(t *testing.T, name string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: len=%d, want %d (%v)", name, len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s[%d] = %q, want %q", name, i, got[i], want[i])
		}
	}
}

func TestExportJobsCSV(t *testing.T) {
	cfg := testConfig(t)
	jobs, _ := csvTestJobs()
	fixedNow := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	newExportApp := func(t *testing.T, dialogFn func(context.Context, runtime.SaveDialogOptions) (string, error)) (*Bindings, *fakeBackend) {
		t.Helper()
		a, svc, _ := newTestApp(t, cfg,
			WithSaveFileDialog(dialogFn),
			WithClock(func() time.Time { return fixedNow }),
		)
		a.OnStartup(context.Background())
		t.Cleanup(a.Shutdown)
		return NewBindings(a), svc
	}

	t.Run("успешное сохранение и добавление .csv", func(t *testing.T) {
		svc := &fakeBackend{exportJobs: jobs}
		dir := t.TempDir()
		target := filepath.Join(dir, "report")
		var gotOpts runtime.SaveDialogOptions
		a, err := New(cfg, zerolog.Nop(), "t",
			WithEventEmitter(func(context.Context, string, any) {}),
			WithSaveFileDialog(func(_ context.Context, opts runtime.SaveDialogOptions) (string, error) {
				gotOpts = opts
				return target, nil
			}),
			WithClock(func() time.Time { return fixedNow }),
		)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := a.Attach(svc, &fakeCollector{}); err != nil {
			t.Fatalf("Attach: %v", err)
		}
		a.OnStartup(context.Background())
		defer a.Shutdown()

		path, err := NewBindings(a).ExportJobsCSV(JobFilterDTO{
			PrinterID: 4, Search: " отчёт ", Status: "Completed",
			From: "2026-12-01", To: "2026-12-26", Limit: 50, Offset: 100,
		})
		if err != nil {
			t.Fatalf("ExportJobsCSV: %v", err)
		}
		wantPath := target + ".csv"
		if path != wantPath {
			t.Fatalf("path = %q, want %q", path, wantPath)
		}
		if gotOpts.DefaultFilename != "printstat-jobs-20261226-120000.csv" {
			t.Fatalf("DefaultFilename = %q", gotOpts.DefaultFilename)
		}
		if gotOpts.Title == "" || len(gotOpts.Filters) != 1 || gotOpts.Filters[0].Pattern != "*.csv" {
			t.Fatalf("неожиданные опции диалога: %+v", gotOpts)
		}
		// Фильтр экспорта: без пагинации, остальные поля сохранены.
		f := svc.lastExport
		if svc.exportCalls != 1 || f.Limit != 0 || f.Offset != 0 || f.PrinterID != 4 || f.Search != "отчёт" || f.Status != "Completed" || f.From == nil || f.To == nil {
			t.Fatalf("фильтр экспорта: calls=%d filter=%+v", svc.exportCalls, f)
		}
		if !f.From.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) || !f.To.Equal(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("даты экспорта: from=%v to=%v", f.From, f.To)
		}

		data, err := os.ReadFile(wantPath)
		if err != nil {
			t.Fatalf("чтение CSV: %v", err)
		}
		var want bytes.Buffer
		if err := writeJobsCSV(&want, jobs, time.UTC); err != nil {
			t.Fatalf("эталонный CSV: %v", err)
		}
		if !bytes.Equal(data, want.Bytes()) {
			t.Fatalf("содержимое CSV не совпадает с эталоном:\n%s", data)
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 1 || entries[0].Name() != "report.csv" {
			t.Fatalf("в каталоге остались временные файлы: %v", entries)
		}
	})

	t.Run("отмена диалога", func(t *testing.T) {
		b, svc := newExportApp(t, func(context.Context, runtime.SaveDialogOptions) (string, error) {
			return "  ", nil
		})
		svc.exportJobs = jobs
		path, err := b.ExportJobsCSV(JobFilterDTO{})
		if err != nil || path != "" {
			t.Fatalf("отмена диалога: path=%q err=%v", path, err)
		}
	})

	t.Run("нет заданий для экспорта", func(t *testing.T) {
		dialogCalled := false
		a, err := New(cfg, zerolog.Nop(), "t",
			WithEventEmitter(func(context.Context, string, any) {}),
			WithSaveFileDialog(func(context.Context, runtime.SaveDialogOptions) (string, error) {
				dialogCalled = true
				return "", nil
			}),
		)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		svc := &fakeBackend{exportJobs: nil}
		if err := a.Attach(svc, &fakeCollector{}); err != nil {
			t.Fatalf("Attach: %v", err)
		}
		a.OnStartup(context.Background())
		defer a.Shutdown()
		if _, err := NewBindings(a).ExportJobsCSV(JobFilterDTO{}); err == nil || !strings.Contains(err.Error(), "нет заданий для экспорта") {
			t.Fatalf("ожидалась ошибка отсутствия заданий, получено: %v", err)
		}
		if dialogCalled {
			t.Fatal("диалог не должен открываться при отсутствии заданий")
		}
	})

	t.Run("ошибки выборки, диалога и записи", func(t *testing.T) {
		b, svc := newExportApp(t, func(context.Context, runtime.SaveDialogOptions) (string, error) {
			return filepath.Join(t.TempDir(), "out.csv"), nil
		})
		svc.exportErr = errors.New("db down")
		if _, err := b.ExportJobsCSV(JobFilterDTO{}); err == nil || !strings.Contains(err.Error(), "не удалось получить задания для экспорта") {
			t.Fatalf("ошибка выборки: %v", err)
		}

		b, svc = newExportApp(t, func(context.Context, runtime.SaveDialogOptions) (string, error) {
			return "", errors.New("диалог сломан")
		})
		svc.exportJobs = jobs
		if _, err := b.ExportJobsCSV(JobFilterDTO{}); err == nil || !strings.Contains(err.Error(), "не удалось выбрать файл для экспорта") {
			t.Fatalf("ошибка диалога: %v", err)
		}

		badTarget := filepath.Join(t.TempDir(), "нет-каталога", "out.csv")
		b, svc = newExportApp(t, func(context.Context, runtime.SaveDialogOptions) (string, error) {
			return badTarget, nil
		})
		svc.exportJobs = jobs
		if _, err := b.ExportJobsCSV(JobFilterDTO{}); err == nil || !strings.Contains(err.Error(), "не удалось сохранить CSV") {
			t.Fatalf("ошибка записи: %v", err)
		}

		// Некорректная дата отсекается до обращения к сервису.
		callsBefore := svc.exportCalls
		if _, err := b.ExportJobsCSV(JobFilterDTO{From: "bad"}); err == nil || !strings.Contains(err.Error(), "from") {
			t.Fatalf("ошибка даты: %v", err)
		}
		if svc.exportCalls != callsBefore {
			t.Fatal("сервис не должен вызываться при ошибке фильтра")
		}
	})
}

// ---------------------------------------------------------------------------
// Мониторинг, OnStartup, события
// ---------------------------------------------------------------------------

type recordedEvent struct {
	name string
	data any
}

type eventRecorder struct {
	mu     sync.Mutex
	events []recordedEvent
}

func (r *eventRecorder) emit(_ context.Context, event string, data any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, recordedEvent{name: event, data: data})
}

func (r *eventRecorder) all() []recordedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedEvent(nil), r.events...)
}

func (r *eventRecorder) last() (recordedEvent, bool) {
	events := r.all()
	if len(events) == 0 {
		return recordedEvent{}, false
	}
	return events[len(events)-1], true
}

func (r *eventRecorder) count(event string) int {
	n := 0
	for _, e := range r.all() {
		if e.name == event {
			n++
		}
	}
	return n
}

func TestMonitoringAndEvents(t *testing.T) {
	cfg := testConfig(t)
	rec := &eventRecorder{}
	a, svc, col := newTestApp(t, cfg,
		WithConfigPath("/etc/printstat/config.yaml"),
		WithEventEmitter(rec.emit),
	)

	// До OnStartup события не отправляются (нет ctx Wails).
	a.JobAdded(domain.PrintJob{ID: 1})
	a.PrinterChanged(domain.Printer{ID: 2})
	if n := len(rec.all()); n != 0 {
		t.Fatalf("до старта отправлено событий: %d", n)
	}

	a.OnStartup(context.Background())
	if svc.startCalls != 1 || !svc.running {
		t.Fatalf("сервис не запущен: calls=%d running=%v", svc.startCalls, svc.running)
	}
	if starts, _, _, _ := col.snapshot(); starts != 0 {
		t.Fatalf("сборщик не должен стартовать при auto_start=false: starts=%d", starts)
	}
	// OnStartup сообщает UI начальный статус.
	if e, ok := rec.last(); !ok || e.name != EventStatusChanged {
		t.Fatalf("ожидалось событие %s, получено: %+v", EventStatusChanged, e)
	}

	// Push-события JobAdded / PrinterChanged.
	a.JobAdded(domain.PrintJob{ID: 7, JobUID: "uid-7", UserName: "alice", Pages: 2, Copies: 1, TotalPages: 2, Status: "Completed"})
	e, _ := rec.last()
	if e.name != EventJobCompleted {
		t.Fatalf("событие задания: %+v", e)
	}
	if jd, ok := e.data.(JobDTO); !ok || jd.ID != 7 || jd.JobUID != "uid-7" || jd.UserName != "alice" || jd.TotalPages != 2 {
		t.Fatalf("payload job:completed: %#v", e.data)
	}
	a.PrinterChanged(domain.Printer{ID: 3, Name: "HP", CurrentStatus: "Online", StatusErrorCode: 0})
	e, _ = rec.last()
	if e.name != EventPrinterStatusChanged {
		t.Fatalf("событие принтера: %+v", e)
	}
	if pd, ok := e.data.(PrinterDTO); !ok || pd.ID != 3 || pd.Name != "HP" || pd.CurrentStatus != "Online" {
		t.Fatalf("payload printer:status_changed: %#v", e.data)
	}

	// GetStatus отражает сервис и буфер.
	svc.running = true
	svc.dbReady = true
	svc.pending = service.PendingStats{Queued: 3, Printers: 1, Spilled: 4, Dropped: 2, SpillPendingBytes: 128}
	st := a.GetStatus()
	want := StatusDTO{
		Monitoring: false, MonitoringAvailable: true, ServiceRunning: true, DBReady: true,
		PendingQueued: 3, PendingPrinters: 1, Spilled: 4, Dropped: 2, SpillPendingBytes: 128,
	}
	if st != want {
		t.Fatalf("GetStatus = %+v, want %+v", st, want)
	}

	// Запуск мониторинга.
	if err := a.StartMonitoring(); err != nil {
		t.Fatalf("StartMonitoring: %v", err)
	}
	starts, stops, running, monCtx := col.snapshot()
	if starts != 1 || stops != 0 || !running || monCtx == nil {
		t.Fatalf("после StartMonitoring: starts=%d stops=%d running=%v", starts, stops, running)
	}
	e, _ = rec.last()
	if e.name != EventStatusChanged {
		t.Fatalf("после StartMonitoring ожидалось status:changed, получено %+v", e)
	}
	if sd, ok := e.data.(StatusDTO); !ok || !sd.Monitoring || !sd.MonitoringAvailable {
		t.Fatalf("payload status:changed: %#v", e.data)
	}
	// Повторный старт идемпотентен.
	if err := a.StartMonitoring(); err != nil {
		t.Fatalf("повторный StartMonitoring: %v", err)
	}
	if starts2, stops2, _, _ := col.snapshot(); starts2 != 1 || stops2 != 0 {
		t.Fatalf("повторный старт не должен вызывать сборщик: starts=%d stops=%d", starts2, stops2)
	}

	// ToggleMonitoring: активен → пауза.
	st, err := a.ToggleMonitoring()
	if err != nil {
		t.Fatalf("ToggleMonitoring (пауза): %v", err)
	}
	if st.Monitoring {
		t.Fatalf("после паузы monitoring=true: %+v", st)
	}
	starts, stops, running, _ = col.snapshot()
	if starts != 1 || stops != 1 || running {
		t.Fatalf("после паузы: starts=%d stops=%d running=%v", starts, stops, running)
	}
	select {
	case <-monCtx.Done():
	default:
		t.Fatal("контекст мониторинга должен быть отменён при паузе")
	}
	if err := a.PauseMonitoring(); err != nil {
		t.Fatalf("PauseMonitoring на паузе: %v", err)
	}
	if _, stops2, _, _ := col.snapshot(); stops2 != 1 {
		t.Fatalf("повторная пауза не должна вызывать Stop: stops=%d", stops2)
	}

	// ToggleMonitoring: пауза → активен.
	st, err = a.ToggleMonitoring()
	if err != nil {
		t.Fatalf("ToggleMonitoring (возобновление): %v", err)
	}
	if !st.Monitoring {
		t.Fatalf("после возобновления monitoring=false: %+v", st)
	}
	starts, stops, running, monCtx2 := col.snapshot()
	if starts != 2 || stops != 1 || !running || monCtx2 == monCtx {
		t.Fatalf("после возобновления: starts=%d stops=%d running=%v", starts, stops, running)
	}
}

func TestSettingsGetSaveAndApply(t *testing.T) {
	cfg := testConfig(t)
	cfg.Tray.Enabled = true
	cfg.Tray.Autostart = false
	cfg.Tray.StartMinimized = false
	cfg.Tray.CloseToTray = true
	cfg.Notifications.Enabled = true
	cfg.Collector.AutoStart = false
	cfg.Logging.File = filepath.Join(cfg.App.DataDir, "logs", "printstat.log")

	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	initial := "# пользовательский комментарий\napp:\n  name: Custom\n"
	if err := os.WriteFile(configPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	type autostartCall struct {
		enabled bool
		path    string
	}
	var (
		asMu    sync.Mutex
		asCalls []autostartCall
		asErr   error
	)
	recorder := func(enabled bool, path string) error {
		asMu.Lock()
		defer asMu.Unlock()
		asCalls = append(asCalls, autostartCall{enabled, path})
		return asErr
	}

	a, svc, _ := newTestApp(t, cfg,
		WithConfigPath(configPath),
		WithAutostartFunc(recorder),
	)
	b := NewBindings(a)

	st := b.GetSettings()
	if !st.TrayEnabled || st.Autostart || st.StartMinimized || !st.CloseToTray ||
		!st.NotificationsEnabled || st.CollectorAutoStart {
		t.Fatalf("GetSettings flags = %+v", st)
	}
	if st.AutostartSupported != (goruntime.GOOS == "windows") {
		t.Errorf("AutostartSupported = %v, want %v", st.AutostartSupported, goruntime.GOOS == "windows")
	}
	if st.DataDir != cfg.App.DataDir || st.ConfigPath != configPath || st.LogFile != cfg.Logging.File {
		t.Errorf("GetSettings paths = %+v", st)
	}
	if st.DBDriver != "sqlite" || st.DBTarget != cfg.Database.Path {
		t.Errorf("GetSettings db = (%q, %q), want (sqlite, %q)", st.DBDriver, st.DBTarget, cfg.Database.Path)
	}
	if st.RestartRequired {
		t.Error("GetSettings.RestartRequired = true, want false")
	}

	// Сохраняем полный набор: автозапуск и уведомления применяются сразу,
	// параметры трея/автостарта сбора требуют перезапуска.
	saved, err := b.SaveSettings(SettingsUpdateDTO{
		Autostart:            true,
		TrayEnabled:          false,
		StartMinimized:       true,
		CloseToTray:          false,
		NotificationsEnabled: false,
		CollectorAutoStart:   true,
	})
	if err != nil {
		t.Fatalf("SaveSettings(): %v", err)
	}
	if !saved.RestartRequired {
		t.Error("RestartRequired = false, want true")
	}
	if !saved.Autostart || saved.TrayEnabled || !saved.StartMinimized || saved.CloseToTray ||
		saved.NotificationsEnabled || !saved.CollectorAutoStart {
		t.Errorf("сохранённые настройки = %+v", saved)
	}
	asMu.Lock()
	if len(asCalls) != 1 || asCalls[0] != (autostartCall{true, configPath}) {
		t.Errorf("autostart вызовы = %+v", asCalls)
	}
	asMu.Unlock()
	svc.mu.Lock()
	if svc.notifSetCalls != 1 || svc.notifEnabled {
		t.Errorf("SetNotificationsEnabled вызовы = %d, enabled=%v", svc.notifSetCalls, svc.notifEnabled)
	}
	svc.mu.Unlock()

	// Файл обновлён, комментарий и чужие поля сохранены.
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "# пользовательский комментарий") || !strings.Contains(string(data), "name: Custom") {
		t.Errorf("config.yaml потерял пользовательские данные:\n%s", data)
	}
	disk, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("Load(после сохранения): %v", err)
	}
	if got := config.UserSettingsFromConfig(disk); got != (config.UserSettings{
		Autostart: true, TrayEnabled: false, StartMinimized: true,
		CloseToTray: false, NotificationsEnabled: false, CollectorAutoStart: true,
	}) {
		t.Errorf("настройки в файле = %+v", got)
	}

	// GetAppInfo отражает новые значения.
	info := b.GetAppInfo()
	if info.Autostart != saved.Autostart || info.TrayEnabled != saved.TrayEnabled ||
		info.CloseToTray != saved.CloseToTray || info.NotificationsEnabled != saved.NotificationsEnabled ||
		info.CollectorAutoStart != saved.CollectorAutoStart {
		t.Errorf("GetAppInfo = %+v, saved = %+v", info, saved)
	}

	// Повторное сохранение без изменения restart-полей: RestartRequired=false,
	// автозапуск не трогаем, уведомления переключаем.
	saved2, err := b.SaveSettings(SettingsUpdateDTO{
		Autostart:            true,
		TrayEnabled:          false,
		StartMinimized:       true,
		CloseToTray:          false,
		NotificationsEnabled: true,
		CollectorAutoStart:   true,
	})
	if err != nil {
		t.Fatalf("SaveSettings(second): %v", err)
	}
	if saved2.RestartRequired {
		t.Error("RestartRequired при повторном сохранении = true")
	}
	if !saved2.NotificationsEnabled {
		t.Error("NotificationsEnabled не обновился")
	}
	asMu.Lock()
	if len(asCalls) != 1 {
		t.Errorf("autostart не должен вызываться повторно: %+v", asCalls)
	}
	asMu.Unlock()
	svc.mu.Lock()
	if svc.notifSetCalls != 2 || !svc.notifEnabled {
		t.Errorf("SetNotificationsEnabled вызовы = %d, enabled=%v", svc.notifSetCalls, svc.notifEnabled)
	}
	svc.mu.Unlock()

	// Ошибка реестра: настройки уже сохранены, ошибка возвращается.
	asErr = errors.New("нет доступа к реестру")
	if _, err := b.SaveSettings(SettingsUpdateDTO{
		Autostart: false, TrayEnabled: false, StartMinimized: true,
		CloseToTray: false, NotificationsEnabled: true, CollectorAutoStart: true,
	}); err == nil || !strings.Contains(err.Error(), "автозапуск") {
		t.Errorf("SaveSettings(autostart error) = %v, want ошибка автозапуска", err)
	}
	disk, err = config.Load(configPath)
	if err != nil || disk.Tray.Autostart {
		t.Errorf("настройки должны быть сохранены несмотря на ошибку реестра: autostart=%v err=%v", disk.Tray.Autostart, err)
	}

	// Без пути к конфигурации сохранение возвращает ошибку.
	cfgNoPath := testConfig(t)
	appNoPath, _, _ := newTestApp(t, cfgNoPath)
	if _, err := NewBindings(appNoPath).SaveSettings(SettingsUpdateDTO{}); err == nil || !strings.Contains(err.Error(), "config.yaml") {
		t.Errorf("SaveSettings без configPath = %v", err)
	}

	// nil-Bindings безопасны.
	var nb *Bindings
	if got := nb.GetSettings(); got != (SettingsDTO{}) {
		t.Errorf("nil GetSettings = %+v", got)
	}
	if _, err := nb.SaveSettings(SettingsUpdateDTO{}); err == nil {
		t.Error("nil SaveSettings = nil error")
	}
	if err := nb.OpenDataDir(); err == nil {
		t.Error("nil OpenDataDir = nil error")
	}
	if err := nb.OpenConfigDir(); err == nil {
		t.Error("nil OpenConfigDir = nil error")
	}
	if err := nb.OpenLogDir(); err == nil {
		t.Error("nil OpenLogDir = nil error")
	}
}

func TestOpenFolders(t *testing.T) {
	cfg := testConfig(t)
	cfg.Logging.File = filepath.Join(cfg.App.DataDir, "logs", "printstat.log")
	configDir := filepath.Join(t.TempDir(), "configs")
	configPath := filepath.Join(configDir, "config.yaml")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu    sync.Mutex
		opens []string
		err   error
	)
	recorder := func(path string) error {
		mu.Lock()
		defer mu.Unlock()
		opens = append(opens, path)
		return err
	}
	a, err := New(cfg, zerolog.Nop(), "test", WithConfigPath(configPath), WithPathOpener(recorder))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	b := NewBindings(a)

	if err := b.OpenDataDir(); err != nil {
		t.Fatalf("OpenDataDir(): %v", err)
	}
	if err := b.OpenConfigDir(); err != nil {
		t.Fatalf("OpenConfigDir(): %v", err)
	}
	if err := b.OpenLogDir(); err != nil {
		t.Fatalf("OpenLogDir(): %v", err)
	}
	snapshot := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), opens...)
	}
	gotOpens := snapshot()
	if len(gotOpens) != 3 || gotOpens[0] != cfg.App.DataDir || gotOpens[1] != configDir ||
		gotOpens[2] != filepath.Dir(cfg.Logging.File) {
		t.Fatalf("открытые пути = %v", gotOpens)
	}
	for _, dir := range []string{cfg.App.DataDir, filepath.Dir(cfg.Logging.File)} {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			t.Errorf("каталог %q не создан: %v", dir, err)
		}
	}

	// Ошибка открытия пробрасывается с понятным контекстом.
	mu.Lock()
	err = errors.New("нет проводника")
	mu.Unlock()
	if err := b.OpenDataDir(); err == nil || !strings.Contains(err.Error(), "папка данных") {
		t.Errorf("OpenDataDir(error) = %v", err)
	}

	// Журнал в файл отключён.
	cfg.Logging.File = ""
	if err := b.OpenLogDir(); err == nil || !strings.Contains(err.Error(), "журнала") {
		t.Errorf("OpenLogDir без файла = %v", err)
	}

	// Без configPath папка конфигурации = папка данных.
	a2, err := New(cfg, zerolog.Nop(), "test", WithPathOpener(func(path string) error {
		mu.Lock()
		defer mu.Unlock()
		opens = append(opens, path)
		return nil
	}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	mu.Lock()
	err = nil
	mu.Unlock()
	if err := NewBindings(a2).OpenConfigDir(); err != nil {
		t.Fatalf("OpenConfigDir(no config path): %v", err)
	}
	gotOpens = snapshot()
	if len(gotOpens) == 0 || gotOpens[len(gotOpens)-1] != cfg.App.DataDir {
		t.Errorf("OpenConfigDir(no config path) открыл %v, want %q", gotOpens, cfg.App.DataDir)
	}
}

func TestStartupAutoStartAndShutdown(t *testing.T) {
	cfg := testConfig(t)
	cfg.Collector.AutoStart = true
	rec := &eventRecorder{}
	a, svc, col := newTestApp(t, cfg, WithEventEmitter(rec.emit))

	a.OnStartup(context.Background())
	if svc.startCalls != 1 {
		t.Fatalf("svc.Start calls = %d", svc.startCalls)
	}
	starts, stops, running, _ := col.snapshot()
	if starts != 1 || stops != 0 || !running {
		t.Fatalf("автозапуск мониторинга: starts=%d stops=%d running=%v", starts, stops, running)
	}
	if !a.GetStatus().Monitoring {
		t.Fatal("статус должен показывать активный мониторинг")
	}

	a.Shutdown()
	if svc.stopCalls != 1 {
		t.Fatalf("svc.Stop calls = %d, want 1", svc.stopCalls)
	}
	_, stops, running, _ = col.snapshot()
	if stops != 1 || running {
		t.Fatalf("после Shutdown: stops=%d running=%v", stops, running)
	}
	if a.GetStatus().Monitoring {
		t.Fatal("после Shutdown мониторинг должен быть выключен")
	}

	// Повторные OnShutdown/Shutdown безопасны.
	a.OnShutdown(context.Background())
	a.Shutdown()
	if svc.stopCalls != 1 {
		t.Fatalf("повторный Shutdown вызвал svc.Stop: calls=%d", svc.stopCalls)
	}
	if _, stops2, _, _ := col.snapshot(); stops2 != 1 {
		t.Fatalf("повторный Shutdown вызвал col.Stop: stops=%d", stops2)
	}
}

func TestCollectorStartError(t *testing.T) {
	cfg := testConfig(t)
	cfg.Collector.AutoStart = true
	rec := &eventRecorder{}
	a, svc, col := newTestApp(t, cfg, WithEventEmitter(rec.emit))
	col.startErr = errors.New("нет доступа к журналу")

	a.OnStartup(context.Background())
	defer a.Shutdown()
	st := a.GetStatus()
	if st.Monitoring {
		t.Fatalf("при ошибке запуска мониторинг должен оставаться выключенным: %+v", st)
	}
	if !st.ServiceRunning {
		t.Fatalf("сервис должен быть запущен независимо от сборщика: %+v", st)
	}
	if starts, _, _, _ := col.snapshot(); starts != 1 {
		t.Fatalf("col.Start calls = %d", starts)
	}
	if err := a.StartMonitoring(); err == nil || !strings.Contains(err.Error(), "запуск мониторинга") {
		t.Fatalf("StartMonitoring error = %v", err)
	}
	if a.GetStatus().Monitoring {
		t.Fatal("неудачный старт не должен включать мониторинг")
	}
	// Пауза при выключенном мониторинге — no-op без ошибки.
	if err := a.PauseMonitoring(); err != nil {
		t.Fatalf("PauseMonitoring: %v", err)
	}
	if _, stops, _, _ := col.snapshot(); stops != 0 {
		t.Fatalf("col.Stop calls = %d", stops)
	}
	// Сервис не пострадал.
	if svc.stopCalls != 0 {
		t.Fatalf("svc.Stop calls = %d", svc.stopCalls)
	}
}

func TestShowWindowAndQuit(t *testing.T) {
	cfg := testConfig(t)
	var mu sync.Mutex
	showCalls, quitCalls := 0, 0
	a, _, _ := newTestApp(t, cfg,
		WithEventEmitter(func(context.Context, string, any) {}),
		WithWindowShow(func(context.Context) {
			mu.Lock()
			showCalls++
			mu.Unlock()
		}),
		WithQuitFunc(func(context.Context) {
			mu.Lock()
			quitCalls++
			mu.Unlock()
		}),
	)

	a.ShowWindow() // до старта ctx ещё нет — no-op
	mu.Lock()
	got := showCalls
	mu.Unlock()
	if got != 0 {
		t.Fatalf("ShowWindow до старта вызвал показ: %d", got)
	}

	a.OnStartup(context.Background())
	defer a.Shutdown()
	a.ShowWindow()
	a.Quit()
	a.Quit() // повторный вызов безопасен
	mu.Lock()
	defer mu.Unlock()
	if showCalls != 1 {
		t.Fatalf("showCalls = %d, want 1", showCalls)
	}
	if quitCalls != 1 {
		t.Fatalf("quitCalls = %d, want 1", quitCalls)
	}
}

func TestTrayHelpers(t *testing.T) {
	if got := trayToggleTitle(true); got != "Поставить на паузу" {
		t.Fatalf("trayToggleTitle(true) = %q", got)
	}
	if got := trayToggleTitle(false); got != "Возобновить мониторинг" {
		t.Fatalf("trayToggleTitle(false) = %q", got)
	}
	if got := trayStatusTitle(true); got != "Мониторинг: активен" {
		t.Fatalf("trayStatusTitle(true) = %q", got)
	}
	if got := trayStatusTitle(false); got != "Мониторинг: пауза" {
		t.Fatalf("trayStatusTitle(false) = %q", got)
	}
	if got := trayTooltip("", true); got != "PrintStat — мониторинг активен" {
		t.Fatalf("trayTooltip пустой = %q", got)
	}
	if got := trayTooltip("  Мой PrintStat  ", false); got != "Мой PrintStat — мониторинг на паузе" {
		t.Fatalf("trayTooltip = %q", got)
	}
	if got, want := autostartCommand(`C:\PrintStat\PrintStat.exe`, `C:\cfg\config.yaml`), `"C:\PrintStat\PrintStat.exe" -config "C:\cfg\config.yaml"`; got != want {
		t.Fatalf("autostartCommand = %q, want %q", got, want)
	}
	if got, want := autostartCommand(`C:\PrintStat\PrintStat.exe`, "  "), `"C:\PrintStat\PrintStat.exe"`; got != want {
		t.Fatalf("autostartCommand без конфига = %q, want %q", got, want)
	}
}

// ---------------------------------------------------------------------------
// Адаптер логгера Wails
// ---------------------------------------------------------------------------

func TestWailsLogger(t *testing.T) {
	var buf bytes.Buffer
	wl := NewWailsLogger(zerolog.New(&buf).Level(zerolog.TraceLevel))
	wl.Print("p")
	wl.Trace("t")
	wl.Debug("d")
	wl.Info("i")
	wl.Warning("w")
	wl.Error("e")
	wl.Fatal("f")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	want := []struct{ level, msg string }{
		{"info", "p"}, {"trace", "t"}, {"debug", "d"}, {"info", "i"},
		{"warn", "w"}, {"error", "e"}, {"error", "f"},
	}
	if len(lines) != len(want) {
		t.Fatalf("строк лога = %d, want %d:\n%s", len(lines), len(want), buf.String())
	}
	for i, w := range want {
		var rec map[string]any
		if err := json.Unmarshal([]byte(lines[i]), &rec); err != nil {
			t.Fatalf("строка %d не JSON: %v", i, err)
		}
		if rec["level"] != w.level || rec["message"] != w.msg {
			t.Fatalf("строка %d: level=%v message=%v, want %s/%s", i, rec["level"], rec["message"], w.level, w.msg)
		}
		if rec["component"] != "wails" {
			t.Fatalf("строка %d: component=%v", i, rec["component"])
		}
	}
	var fatal map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &fatal); err != nil {
		t.Fatalf("Fatal не JSON: %v", err)
	}
	if fatal["wails_level"] != "fatal" {
		t.Fatalf("Fatal без пометки wails_level: %v", fatal)
	}
}

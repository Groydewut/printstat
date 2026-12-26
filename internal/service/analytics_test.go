package service

import (
	"context"
	"testing"
	"time"

	"printstat/internal/domain"
)

func TestAnalyticsWrappers(t *testing.T) {
	cfg := testConfig()
	cfg.App.Timezone = "Europe/Moscow"
	cfg.UI.DashboardDays = 7
	cfg.UI.TopLimit = 15
	cfg.UI.JobsPageSize = 25
	store := newFakeStore()
	fixed := time.Date(2026, 12, 26, 23, 30, 0, 0, time.UTC) // локально 27.12 02:30 MSK
	svc, _, _ := newTestService(t, cfg, store, WithClock(func() time.Time { return fixed }))
	ctx := context.Background()

	// --- KPI ---
	store.overview = domain.Overview{TodayPages: 12, MonthPages: 100, TotalPages: 1000, PrintersTotal: 3, ActivePrinters: 2, Errors24h: 1, AvgDurationMs: 2.5}
	ov, err := svc.GetOverview(ctx)
	if err != nil || ov != store.overview {
		t.Fatalf("GetOverview = %+v, %v", ov, err)
	}
	if len(store.overviewParams) != 1 {
		t.Fatalf("overview params calls = %d", len(store.overviewParams))
	}
	params := store.overviewParams[0]
	wantToday := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	if !params.Today.Equal(wantToday) {
		t.Fatalf("Today = %v, want %v", params.Today, wantToday)
	}
	if !params.Now.Equal(fixed) || !params.AvgFrom.Equal(fixed.AddDate(0, 0, -7)) {
		t.Fatalf("Now/AvgFrom = %v / %v", params.Now, params.AvgFrom)
	}

	// --- Дневная статистика: заполнение пропусков, локальные даты ---
	from := time.Date(2026, 12, 20, 12, 0, 0, 0, svc.loc)
	to := time.Date(2026, 12, 23, 1, 0, 0, 0, svc.loc)
	store.dailyRows = []domain.DailyStat{
		{Date: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC), PrinterID: 3, TotalPages: 100, ColorPages: 40, BWPages: 60, JobsCount: 5, ErrorsCount: 1},
		{Date: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC), PrinterID: 3, TotalPages: 50, ColorPages: 10, BWPages: 40, JobsCount: 2},
	}
	daily, err := svc.GetDailyStats(ctx, from, to, 3)
	if err != nil {
		t.Fatalf("GetDailyStats: %v", err)
	}
	if len(daily) != 4 {
		t.Fatalf("daily len = %d, want 4", len(daily))
	}
	wantDays := []int{20, 21, 22, 23}
	for i, d := range wantDays {
		wantDate := time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC)
		if !daily[i].Date.Equal(wantDate) || daily[i].PrinterID != 3 {
			t.Fatalf("daily[%d] = date %v printer %d, want %v/3", i, daily[i].Date, daily[i].PrinterID, wantDate)
		}
	}
	if daily[0].TotalPages != 0 || daily[2].TotalPages != 0 {
		t.Fatalf("missing days not zero-filled: %+v", daily)
	}
	if daily[1].TotalPages != 100 || daily[1].ColorPages != 40 || daily[1].BWPages != 60 || daily[1].JobsCount != 5 || daily[1].ErrorsCount != 1 {
		t.Fatalf("daily[1] = %+v", daily[1])
	}
	if daily[3].TotalPages != 50 || daily[3].JobsCount != 2 {
		t.Fatalf("daily[3] = %+v", daily[3])
	}
	if !store.dailyFrom.Equal(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)) ||
		!store.dailyTo.Equal(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)) || store.dailyPrinterID != 3 {
		t.Fatalf("store daily args = %v..%v printer=%d", store.dailyFrom, store.dailyTo, store.dailyPrinterID)
	}
	if _, err := svc.GetDailyStats(ctx, to, from, 0); err == nil {
		t.Fatal("expected error when from date after to date")
	}
	if _, err := svc.GetDailyStats(ctx, from, to, -1); err == nil {
		t.Fatal("expected error for negative printer_id")
	}
	if _, err := svc.GetDailyStats(ctx, time.Time{}, to, 0); err == nil {
		t.Fatal("expected error for zero date")
	}

	// --- Почасовая статистика ---
	store.hourlyRows = []domain.HourlyStat{
		{Hour: 5, TotalPages: 30, ColorPages: 10, BWPages: 20, JobsCount: 2},
		{Hour: 23, TotalPages: 7, ColorPages: 7, BWPages: 0, JobsCount: 1},
		{Hour: 25, TotalPages: 999}, // некорректный час игнорируется
	}
	hourly, err := svc.GetHourlyStats(ctx, 0, 2)
	if err != nil {
		t.Fatalf("GetHourlyStats: %v", err)
	}
	if len(hourly) != 24 {
		t.Fatalf("hourly len = %d, want 24", len(hourly))
	}
	for h := range hourly {
		if hourly[h].Hour != h {
			t.Fatalf("hourly[%d].Hour = %d", h, hourly[h].Hour)
		}
	}
	if hourly[5].TotalPages != 30 || hourly[5].ColorPages != 10 || hourly[5].JobsCount != 2 {
		t.Fatalf("hourly[5] = %+v", hourly[5])
	}
	if hourly[23].TotalPages != 7 || hourly[0].TotalPages != 0 || hourly[1].TotalPages != 0 {
		t.Fatalf("unexpected hourly values: %+v / %+v / %+v", hourly[23], hourly[0], hourly[1])
	}
	if !store.hourlyCalled || !store.hourlyFrom.Equal(fixed.Add(-24*time.Hour)) || !store.hourlyTo.Equal(fixed) ||
		store.hourlyPrinterID != 2 || store.hourlyLoc != svc.loc {
		t.Fatalf("store hourly args = called:%v %v..%v printer=%d loc=%v",
			store.hourlyCalled, store.hourlyFrom, store.hourlyTo, store.hourlyPrinterID, store.hourlyLoc)
	}
	if _, err := svc.GetHourlyStats(ctx, maxHourlyRange+1, 0); err == nil {
		t.Fatal("expected error for too large hourly range")
	}
	if _, err := svc.GetHourlyStats(ctx, 24, -1); err == nil {
		t.Fatal("expected error for negative printer_id in hourly stats")
	}

	// --- Топы ---
	fromTop := fixed.Add(-48 * time.Hour)
	toTop := fixed
	store.topUsersRows = []domain.UserStat{{UserName: "alice", Pages: 10, ColorPages: 2, JobsCount: 1}}
	store.topPrintersRow = []domain.PrinterStat{{PrinterID: 1, PrinterName: "P1", Pages: 10, ColorPages: 2, JobsCount: 1}}
	users, err := svc.GetTopUsers(ctx, fromTop, toTop, 0)
	if err != nil || len(users) != 1 || users[0].UserName != "alice" {
		t.Fatalf("GetTopUsers = %+v, %v", users, err)
	}
	if store.topUsers.limit != 15 || !store.topUsers.called || !store.topUsers.from.Equal(fromTop) || !store.topUsers.to.Equal(toTop) {
		t.Fatalf("top users args = %+v", store.topUsers)
	}
	if _, err := svc.GetTopUsers(ctx, fromTop, toTop, 500); err != nil {
		t.Fatalf("GetTopUsers cap: %v", err)
	}
	if store.topUsers.limit != 100 {
		t.Fatalf("top users limit cap = %d, want 100", store.topUsers.limit)
	}
	prs, err := svc.GetTopPrinters(ctx, fromTop, toTop, 0)
	if err != nil || len(prs) != 1 || prs[0].PrinterName != "P1" {
		t.Fatalf("GetTopPrinters = %+v, %v", prs, err)
	}
	if store.topPrinters.limit != 15 {
		t.Fatalf("top printers default limit = %d, want 15", store.topPrinters.limit)
	}
	if _, err := svc.GetTopPrinters(ctx, fromTop, toTop, 500); err != nil {
		t.Fatalf("GetTopPrinters cap: %v", err)
	}
	if store.topPrinters.limit != 100 {
		t.Fatalf("top printers limit cap = %d, want 100", store.topPrinters.limit)
	}
	if _, err := svc.GetTopUsers(ctx, time.Time{}, toTop, 0); err == nil {
		t.Fatal("expected error for zero time range (users)")
	}
	if _, err := svc.GetTopPrinters(ctx, time.Time{}, toTop, 0); err == nil {
		t.Fatal("expected error for zero time range (printers)")
	}

	// --- Журнал заданий ---
	store.jobsPage = domain.JobsPage{Items: []domain.PrintJob{{JobUID: "j1"}}, Total: 1, Limit: 25}
	page, err := svc.GetJobs(ctx, domain.JobFilter{UserName: " alice ", Search: " report ", Offset: -5})
	if err != nil || page.Total != 1 || len(page.Items) != 1 {
		t.Fatalf("GetJobs = %+v, %v", page, err)
	}
	if !store.jobsCalled || store.jobsFilter.Limit != 25 || store.jobsFilter.Offset != 0 ||
		store.jobsFilter.UserName != "alice" || store.jobsFilter.Search != "report" {
		t.Fatalf("jobs filter = %+v called=%v", store.jobsFilter, store.jobsCalled)
	}
	if _, err := svc.GetJobs(ctx, domain.JobFilter{Limit: 5000}); err != nil {
		t.Fatalf("GetJobs big limit: %v", err)
	}
	if store.jobsFilter.Limit != 1000 {
		t.Fatalf("jobs limit cap = %d, want 1000", store.jobsFilter.Limit)
	}
	if _, err := svc.GetJobs(ctx, domain.JobFilter{Status: "Bogus"}); err == nil {
		t.Fatal("expected error for invalid job status")
	}
	if _, err := svc.GetJobs(ctx, domain.JobFilter{PrinterID: -1}); err == nil {
		t.Fatal("expected error for negative printer_id in jobs")
	}
	t1, t2 := fixed.Add(time.Hour), fixed
	if _, err := svc.GetJobs(ctx, domain.JobFilter{From: &t1, To: &t2}); err == nil {
		t.Fatal("expected error for from after to in jobs")
	}

	// --- Экспорт ---
	store.exportJobs = []domain.PrintJob{{JobUID: "j1"}, {JobUID: "j2"}}
	exp, err := svc.ListJobsForExport(ctx, domain.JobFilter{
		PrinterID: 2, UserName: " bob ", Search: " doc ", Status: domain.JobStatusFailed, Limit: 9, Offset: 4,
	})
	if err != nil || len(exp) != 2 {
		t.Fatalf("ListJobsForExport = %+v, %v", exp, err)
	}
	ef := store.exportFilter
	if !store.exportCalled || ef.Limit != 0 || ef.Offset != 0 || ef.PrinterID != 2 ||
		ef.UserName != "bob" || ef.Search != "doc" || ef.Status != domain.JobStatusFailed {
		t.Fatalf("export filter = %+v called=%v", ef, store.exportCalled)
	}
	if _, err := svc.ListJobsForExport(ctx, domain.JobFilter{Status: "Bogus"}); err == nil {
		t.Fatal("expected error for invalid status in export")
	}
	if _, err := svc.ListJobsForExport(ctx, domain.JobFilter{PrinterID: -1}); err == nil {
		t.Fatal("expected error for negative printer_id in export")
	}
	t1, t2 = fixed.Add(time.Hour), fixed
	if _, err := svc.ListJobsForExport(ctx, domain.JobFilter{From: &t1, To: &t2}); err == nil {
		t.Fatal("expected error for from after to in export")
	}
}

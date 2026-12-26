package repository

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"printstat/internal/config"
	"printstat/internal/domain"
)

func sqliteTestConfig(t *testing.T, path string) config.DatabaseConfig {
	t.Helper()
	cfg := config.Default().Database
	cfg.Driver = config.DatabaseDriverSQLite
	cfg.Path = path
	cfg.MaxConns = 8
	cfg.MinConns = 0
	cfg.AutoMigrate = true
	return cfg
}

func openSQLiteTestStore(t *testing.T) *SQLite {
	t.Helper()
	cfg := sqliteTestConfig(t, filepath.Join(t.TempDir(), "printstat.db"))
	store, err := OpenSQLite(context.Background(), cfg)
	if err != nil {
		t.Fatalf("OpenSQLite(): %v", err)
	}
	t.Cleanup(store.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := store.EnsureReady(ctx); err != nil {
		t.Fatalf("EnsureReady(): %v", err)
	}
	return store
}

func sqliteCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func mustEnsureSQLitePrinter(t *testing.T, ctx context.Context, store *SQLite, name, status string) domain.Printer {
	t.Helper()
	pr, err := store.EnsurePrinter(ctx, name)
	if err != nil {
		t.Fatalf("EnsurePrinter(%q): %v", name, err)
	}
	if status != "" && status != pr.CurrentStatus {
		pr, err = store.SavePrinter(ctx, domain.Printer{Name: name, CurrentStatus: status})
		if err != nil {
			t.Fatalf("SavePrinter(%q, %q): %v", name, status, err)
		}
	}
	return pr
}

func mustRecordSQLiteJob(t *testing.T, ctx context.Context, store *SQLite, rec JobRecord) bool {
	t.Helper()
	inserted, err := store.RecordJob(ctx, rec)
	if err != nil {
		t.Fatalf("RecordJob(%q): %v", rec.Job.JobUID, err)
	}
	return inserted
}

func TestSQLiteMigrationsPersistenceAndFactory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "папка с пробелом")
	path := filepath.Join(dir, "data #1.db")
	cfg := sqliteTestConfig(t, path)
	ctx := sqliteCtx(t)

	store, err := OpenSQLite(context.Background(), cfg)
	if err != nil {
		t.Fatalf("OpenSQLite(): %v", err)
	}
	if want := filepath.Join(dir, "data #1.db"); store.Path() != want {
		t.Errorf("Path() = %q, want %q", store.Path(), want)
	}
	if err := store.EnsureReady(ctx); err != nil {
		t.Fatalf("EnsureReady(): %v", err)
	}

	// Идемпотентность миграций и корректность pragmas.
	if n, err := MigrateSQLite(ctx, store.db); err != nil || n != 0 {
		t.Errorf("second MigrateSQLite() = (%d, %v), want (0, nil)", n, err)
	}
	migs, err := loadSQLiteMigrations()
	if err != nil {
		t.Fatalf("loadSQLiteMigrations(): %v", err)
	}
	var count int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if count != len(migs) {
		t.Errorf("schema_migrations count = %d, want %d", count, len(migs))
	}
	var fk int
	if err := store.db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Errorf("PRAGMA foreign_keys = (%d, %v), want (1, nil)", fk, err)
	}
	var journal string
	if err := store.db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journal); err != nil || strings.ToLower(journal) != "wal" {
		t.Errorf("PRAGMA journal_mode = (%q, %v), want wal", journal, err)
	}

	pr, err := store.EnsurePrinter(ctx, "Сохраняемый принтер")
	if err != nil {
		t.Fatalf("EnsurePrinter(): %v", err)
	}
	store.Close()

	// Повторное открытие того же файла: данные на месте, миграции не перезапускаются.
	cfg.AutoMigrate = false
	reopened, err := OpenSQLite(context.Background(), cfg)
	if err != nil {
		t.Fatalf("reopen OpenSQLite(): %v", err)
	}
	t.Cleanup(reopened.Close)
	if err := reopened.EnsureReady(ctx); err != nil {
		t.Fatalf("reopen EnsureReady(): %v", err)
	}
	list, err := reopened.ListPrinters(ctx)
	if err != nil || len(list) != 1 || list[0].ID != pr.ID || list[0].Name != "Сохраняемый принтер" {
		t.Errorf("ListPrinters() after reopen = (%+v, %v), want saved printer", list, err)
	}

	// Фабрика выбирает SQLite по умолчанию и нормализует имя драйвера.
	for _, driver := range []string{"", "sqlite", " SQLite "} {
		fcfg := sqliteTestConfig(t, filepath.Join(t.TempDir(), "factory.db"))
		fcfg.Driver = driver
		st, err := OpenStore(ctx, fcfg)
		if err != nil {
			t.Fatalf("OpenStore(driver=%q): %v", driver, err)
		}
		if _, ok := st.(*SQLite); !ok {
			t.Errorf("OpenStore(driver=%q) = %T, want *SQLite", driver, st)
		}
		st.Close()
	}
	if _, err := OpenStore(ctx, config.DatabaseConfig{Driver: "oracle", Path: "x.db"}); err == nil {
		t.Error("OpenStore(oracle) = nil error")
	}
	if _, err := OpenSQLite(ctx, sqliteTestConfig(t, "  ")); err == nil {
		t.Error("OpenSQLite(empty path) = nil error")
	}

	// Ошибка открытия файла (путь указывает на каталог) обнаруживается EnsureReady.
	badPath := filepath.Join(t.TempDir(), "directory.db")
	if err := os.MkdirAll(badPath, 0o755); err != nil {
		t.Fatal(err)
	}
	bad, err := OpenSQLite(ctx, sqliteTestConfig(t, badPath))
	if err != nil {
		t.Fatalf("OpenSQLite(dir path): %v", err)
	}
	defer bad.Close()
	if err := bad.EnsureReady(ctx); err == nil {
		t.Error("EnsureReady(path is directory) = nil error")
	}
	if err := bad.Ping(ctx); err == nil {
		t.Error("Ping(path is directory) = nil error")
	}
}

func TestSQLitePrinters(t *testing.T) {
	store := openSQLiteTestStore(t)
	ctx := sqliteCtx(t)

	created, err := store.EnsurePrinter(ctx, "Office HP")
	if err != nil {
		t.Fatalf("EnsurePrinter(): %v", err)
	}
	if created.ID <= 0 || created.Name != "Office HP" || created.CurrentStatus != domain.StatusUnknown ||
		created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("unexpected created printer: %+v", created)
	}
	again, err := store.EnsurePrinter(ctx, "Office HP")
	if err != nil || again.ID != created.ID || again.CurrentStatus != domain.StatusUnknown {
		t.Fatalf("EnsurePrinter() second call = (%+v, %v), want id %d", again, err, created.ID)
	}

	seen := ts("2026-12-26T10:00:00Z")
	saved, err := store.SavePrinter(ctx, domain.Printer{
		Name:            "Office HP",
		PortName:        "IP_192.168.1.50",
		DriverName:      "HP Universal Printing",
		IsNetwork:       true,
		IPAddress:       "192.168.1.50",
		IsDefault:       true,
		CurrentStatus:   domain.StatusOnline,
		StatusErrorCode: 0,
		TonerLevel:      ptr(int16(37)),
		LastSeenAt:      &seen,
	})
	if err != nil {
		t.Fatalf("SavePrinter(): %v", err)
	}
	if saved.ID != created.ID || saved.CurrentStatus != domain.StatusOnline || !saved.IsNetwork || !saved.IsDefault ||
		saved.IPAddress != "192.168.1.50" || saved.PortName != "IP_192.168.1.50" ||
		saved.DriverName != "HP Universal Printing" ||
		saved.TonerLevel == nil || *saved.TonerLevel != 37 ||
		saved.LastSeenAt == nil || !saved.LastSeenAt.Equal(seen) ||
		!saved.CreatedAt.Equal(created.CreatedAt) || saved.UpdatedAt.Before(created.UpdatedAt) {
		t.Errorf("unexpected saved printer: %+v (created %+v)", saved, created)
	}

	// EnsurePrinter не затирает сохранённое состояние.
	afterEnsure, err := store.EnsurePrinter(ctx, "Office HP")
	if err != nil || afterEnsure.CurrentStatus != domain.StatusOnline || afterEnsure.TonerLevel == nil {
		t.Errorf("EnsurePrinter after save = (%+v, %v)", afterEnsure, err)
	}

	saved2, err := store.SavePrinter(ctx, domain.Printer{
		Name:            "Office HP",
		PortName:        "IP_192.168.1.50",
		DriverName:      "HP Universal Printing",
		IsNetwork:       true,
		IPAddress:       "192.168.1.50",
		IsDefault:       true,
		CurrentStatus:   domain.StatusPaperJam,
		StatusErrorCode: 4,
		LastSeenAt:      &seen,
	})
	if err != nil {
		t.Fatalf("SavePrinter() update: %v", err)
	}
	if saved2.ID != created.ID || saved2.CurrentStatus != domain.StatusPaperJam ||
		saved2.StatusErrorCode != 4 || saved2.TonerLevel != nil ||
		!saved2.CreatedAt.Equal(saved.CreatedAt) {
		t.Errorf("unexpected updated printer: %+v", saved2)
	}

	for _, name := range []string{"alpha printer", "Zebra", "ёлка", "Яблоко"} {
		if _, err := store.EnsurePrinter(ctx, name); err != nil {
			t.Fatalf("EnsurePrinter(%q): %v", name, err)
		}
	}
	list, err := store.ListPrinters(ctx)
	if err != nil {
		t.Fatalf("ListPrinters(): %v", err)
	}
	// Регистронезависимая сортировка (включая кириллицу): lower(name), затем name.
	wantOrder := []string{"alpha printer", "Office HP", "Zebra", "Яблоко", "ёлка"}
	if len(list) != len(wantOrder) {
		t.Fatalf("ListPrinters() len = %d, want %d: %+v", len(list), len(wantOrder), list)
	}
	for i, want := range wantOrder {
		if list[i].Name != want {
			t.Errorf("ListPrinters()[%d].Name = %q, want %q", i, list[i].Name, want)
		}
	}

	// Валидация
	if _, err := store.SavePrinter(ctx, domain.Printer{Name: " "}); err == nil {
		t.Error("SavePrinter(empty name) = nil error")
	}
	if _, err := store.SavePrinter(ctx, domain.Printer{Name: "X", CurrentStatus: "Broken"}); err == nil {
		t.Error("SavePrinter(invalid status) = nil error")
	}
	if _, err := store.SavePrinter(ctx, domain.Printer{Name: "X", CurrentStatus: domain.StatusOnline, TonerLevel: ptr(int16(101))}); err == nil {
		t.Error("SavePrinter(toner 101) = nil error")
	}
	if _, err := store.EnsurePrinter(ctx, "  "); err == nil {
		t.Error("EnsurePrinter(blank) = nil error")
	}
}

func querySQLiteDailyStat(t *testing.T, ctx context.Context, store *SQLite, date string, printerID int) domain.DailyStat {
	t.Helper()
	var (
		d        domain.DailyStat
		dateText string
	)
	err := store.db.QueryRowContext(ctx, `
		SELECT date, printer_id, total_pages, color_pages, bw_pages, jobs_count, errors_count
		FROM daily_stats WHERE date = ? AND printer_id = ?`, date, printerID,
	).Scan(&dateText, &d.PrinterID, &d.TotalPages, &d.ColorPages, &d.BWPages, &d.JobsCount, &d.ErrorsCount)
	if err != nil {
		t.Fatalf("query daily_stats %s/%d: %v", date, printerID, err)
	}
	d.Date, _ = time.Parse("2006-01-02", dateText)
	return d
}

func TestSQLiteRecordJobAndDailyStats(t *testing.T) {
	store := openSQLiteTestStore(t)
	ctx := sqliteCtx(t)
	pr := mustEnsureSQLitePrinter(t, ctx, store, "Office HP", domain.StatusOnline)

	msk := time.FixedZone("MSK", 3*3600)
	statDate := time.Date(2026, 12, 26, 1, 0, 0, 0, msk) // по календарю 26-е, хотя в UTC ещё 25-е
	colorJob := JobRecord{
		Job: domain.PrintJob{
			JobUID:       "307:Office HP:1:2026-12-26T09:00:00Z",
			PrinterID:    pr.ID,
			SpoolJobID:   ptr(int64(1)),
			UserName:     "alice",
			DocumentName: "Report.pdf",
			Pages:        5,
			Copies:       3,
			SizeBytes:    12345,
			IsColor:      true,
			Status:       domain.JobStatusCompleted,
			DurationMs:   ptr(int64(2500)),
			MachineName:  "PC-1",
			PrintedAt:    ts("2026-12-26T09:00:00Z"),
		},
		StatDate: statDate,
	}
	if !mustRecordSQLiteJob(t, ctx, store, colorJob) {
		t.Fatal("first RecordJob() inserted = false, want true")
	}
	dup := colorJob
	dup.Job.Pages = 99
	if mustRecordSQLiteJob(t, ctx, store, dup) {
		t.Fatal("duplicate RecordJob() inserted = true, want false")
	}

	var (
		rowCount, totalPages, sizeBytes        int64
		storedPages, storedCopies, storedColor int
		storedStatus, storedDoc, storedUser    string
		storedMach                             string
		storedDuration, storedSpoolID          *int64
		storedPrintedAt, storedCreatedAt       int64
	)
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM print_jobs WHERE job_uid = ?`, colorJob.Job.JobUID,
	).Scan(&rowCount); err != nil {
		t.Fatalf("count stored job: %v", err)
	}
	if err := store.db.QueryRowContext(ctx, `
		SELECT pages, copies, total_pages, size_bytes, status, document_name,
		       user_name, is_color, duration_ms, spool_job_id, machine_name,
		       printed_at, created_at
		FROM print_jobs WHERE job_uid = ?`, colorJob.Job.JobUID,
	).Scan(&storedPages, &storedCopies, &totalPages, &sizeBytes,
		&storedStatus, &storedDoc, &storedUser, &storedColor,
		&storedDuration, &storedSpoolID, &storedMach,
		&storedPrintedAt, &storedCreatedAt); err != nil {
		t.Fatalf("query stored job: %v", err)
	}
	if rowCount != 1 || storedPages != 5 || storedCopies != 3 || totalPages != 15 ||
		sizeBytes != 12345 || storedStatus != domain.JobStatusCompleted ||
		storedDoc != "Report.pdf" || storedUser != "alice" || storedColor != 1 ||
		storedDuration == nil || *storedDuration != 2500 ||
		storedSpoolID == nil || *storedSpoolID != 1 || storedMach != "PC-1" ||
		storedPrintedAt != timeToDB(ts("2026-12-26T09:00:00Z")) || storedCreatedAt <= 0 {
		t.Errorf("unexpected stored job: count=%d pages=%d copies=%d total=%d size=%d status=%q doc=%q user=%q color=%d dur=%v spool=%v mach=%q printed=%d created=%d",
			rowCount, storedPages, storedCopies, totalPages, sizeBytes, storedStatus,
			storedDoc, storedUser, storedColor, storedDuration, storedSpoolID,
			storedMach, storedPrintedAt, storedCreatedAt)
	}

	d := querySQLiteDailyStat(t, ctx, store, "2026-12-26", pr.ID)
	if d.TotalPages != 15 || d.ColorPages != 15 || d.BWPages != 0 || d.JobsCount != 1 || d.ErrorsCount != 0 {
		t.Errorf("daily_stats after color job = %+v", d)
	}

	bwJob := JobRecord{
		Job: domain.PrintJob{
			JobUID: "307:Office HP:2", PrinterID: pr.ID, UserName: "bob",
			DocumentName: "Text.txt", Pages: 2, Copies: 2, IsColor: false,
			Status: domain.JobStatusCompleted, PrintedAt: ts("2026-12-26T09:30:00Z"),
		},
		StatDate: day("2026-12-26"),
	}
	if !mustRecordSQLiteJob(t, ctx, store, bwJob) {
		t.Fatal("RecordJob(bw) inserted = false")
	}
	d = querySQLiteDailyStat(t, ctx, store, "2026-12-26", pr.ID)
	if d.TotalPages != 19 || d.ColorPages != 15 || d.BWPages != 4 || d.JobsCount != 2 || d.ErrorsCount != 0 {
		t.Errorf("daily_stats after bw job = %+v", d)
	}

	failedJob := JobRecord{
		Job: domain.PrintJob{
			JobUID: "372:Office HP:3", PrinterID: pr.ID, UserName: "alice",
			DocumentName: "Fail.docx", Pages: 8, Copies: 1, Status: domain.JobStatusFailed,
			PrintedAt: ts("2026-12-26T10:00:00Z"),
		},
		StatDate: day("2026-12-26"),
	}
	if !mustRecordSQLiteJob(t, ctx, store, failedJob) {
		t.Fatal("RecordJob(failed) inserted = false")
	}
	d = querySQLiteDailyStat(t, ctx, store, "2026-12-26", pr.ID)
	if d.TotalPages != 19 || d.ColorPages != 15 || d.BWPages != 4 || d.JobsCount != 3 || d.ErrorsCount != 1 {
		t.Errorf("daily_stats after failed job = %+v", d)
	}
	var failedTotal int64
	if err := store.db.QueryRowContext(ctx, `SELECT total_pages FROM print_jobs WHERE job_uid = ?`, failedJob.Job.JobUID).Scan(&failedTotal); err != nil {
		t.Fatalf("query failed job: %v", err)
	}
	if failedTotal != 8 {
		t.Errorf("failed job total_pages = %d, want 8", failedTotal)
	}

	batch := []JobRecord{
		{
			Job:      domain.PrintJob{JobUID: colorJob.Job.JobUID, PrinterID: pr.ID, Pages: 100, Copies: 1, Status: domain.JobStatusCompleted, PrintedAt: colorJob.Job.PrintedAt},
			StatDate: day("2026-12-26"),
		},
		{
			Job: domain.PrintJob{
				JobUID: "307:Office HP:4", PrinterID: pr.ID, UserName: "carol",
				DocumentName: "Batch1", Pages: 1, Copies: 5, IsColor: false,
				Status: domain.JobStatusCompleted, PrintedAt: ts("2026-12-27T08:00:00Z"),
			},
			StatDate: day("2026-12-27"),
		},
		{
			Job: domain.PrintJob{
				JobUID: "372:Office HP:5", PrinterID: pr.ID, UserName: "carol",
				DocumentName: "Batch2", Pages: 0, Copies: 1, Status: domain.JobStatusFailed,
				PrintedAt: ts("2026-12-27T08:05:00Z"),
			},
			StatDate: day("2026-12-27"),
		},
	}
	inserted, err := store.RecordJobs(ctx, batch)
	if err != nil {
		t.Fatalf("RecordJobs(): %v", err)
	}
	if inserted != 2 {
		t.Errorf("RecordJobs() inserted = %d, want 2", inserted)
	}
	if again, err := store.RecordJobs(ctx, nil); err != nil || again != 0 {
		t.Errorf("RecordJobs(nil) = (%d, %v), want (0, nil)", again, err)
	}
	d26 := querySQLiteDailyStat(t, ctx, store, "2026-12-26", pr.ID)
	if d26.TotalPages != 19 || d26.JobsCount != 3 || d26.ErrorsCount != 1 {
		t.Errorf("daily_stats 26 changed after duplicate = %+v", d26)
	}
	d27 := querySQLiteDailyStat(t, ctx, store, "2026-12-27", pr.ID)
	if d27.TotalPages != 5 || d27.ColorPages != 0 || d27.BWPages != 5 || d27.JobsCount != 2 || d27.ErrorsCount != 1 {
		t.Errorf("daily_stats 27 = %+v", d27)
	}

	stats, err := store.GetDailyStats(ctx, day("2026-12-26"), day("2026-12-27"), 0)
	if err != nil {
		t.Fatalf("GetDailyStats(): %v", err)
	}
	if len(stats) != 2 {
		t.Fatalf("GetDailyStats() len = %d, want 2: %+v", len(stats), stats)
	}
	if got := stats[0].Date.Format("2006-01-02"); got != "2026-12-26" || stats[0].TotalPages != 19 ||
		stats[0].ColorPages != 15 || stats[0].BWPages != 4 || stats[0].JobsCount != 3 || stats[0].ErrorsCount != 1 {
		t.Errorf("stats[0] = %+v", stats[0])
	}
	if stats[1].Date.Format("2006-01-02") != "2026-12-27" || stats[1].TotalPages != 5 ||
		stats[1].JobsCount != 2 || stats[1].ErrorsCount != 1 {
		t.Errorf("stats[1] = %+v", stats[1])
	}
	other, err := store.GetDailyStats(ctx, day("2026-12-26"), day("2026-12-27"), 999)
	if err != nil || len(other) != 0 {
		t.Errorf("GetDailyStats(other printer) = (%+v, %v), want empty", other, err)
	}
	if _, err := store.GetDailyStats(ctx, day("2026-12-27"), day("2026-12-26"), 0); err == nil {
		t.Error("GetDailyStats(from > to) = nil error")
	}

	badCases := []JobRecord{
		{Job: domain.PrintJob{JobUID: "", PrinterID: pr.ID, PrintedAt: time.Now()}, StatDate: day("2026-12-26")},
		{Job: domain.PrintJob{JobUID: "bad1", PrinterID: 0, PrintedAt: time.Now()}, StatDate: day("2026-12-26")},
		{Job: domain.PrintJob{JobUID: "bad2", PrinterID: pr.ID, Copies: -1, PrintedAt: time.Now()}, StatDate: day("2026-12-26")},
		{Job: domain.PrintJob{JobUID: "bad3", PrinterID: pr.ID, Status: "Weird", PrintedAt: time.Now()}, StatDate: day("2026-12-26")},
		{Job: domain.PrintJob{JobUID: "bad4", PrinterID: pr.ID, PrintedAt: time.Now()}, StatDate: time.Time{}},
		{Job: domain.PrintJob{JobUID: "bad5", PrinterID: pr.ID}, StatDate: day("2026-12-26")},
	}
	for i, rec := range badCases {
		if _, err := store.RecordJob(ctx, rec); err == nil {
			t.Errorf("RecordJob(badCases[%d]) = nil error", i)
		}
	}
	// Нарушение внешнего ключа (несуществующий принтер) не оставляет мусор в daily_stats.
	if _, err := store.RecordJob(ctx, JobRecord{
		Job:      domain.PrintJob{JobUID: "bad-fk", PrinterID: 999999, Pages: 4, PrintedAt: time.Now()},
		StatDate: day("2026-12-26"),
	}); err == nil {
		t.Error("RecordJob(nonexistent printer) = nil error")
	}
	if got := querySQLiteDailyStat(t, ctx, store, "2026-12-26", pr.ID); got.TotalPages != 19 || got.JobsCount != 3 {
		t.Errorf("daily_stats changed after failed FK insert: %+v", got)
	}

	// Копии по умолчанию = 1, статус по умолчанию = Completed.
	if ok := mustRecordSQLiteJob(t, ctx, store, JobRecord{
		Job:      domain.PrintJob{JobUID: "defaults", PrinterID: pr.ID, Pages: 2, PrintedAt: time.Now()},
		StatDate: day("2026-12-28"),
	}); !ok {
		t.Fatal("RecordJob(defaults) inserted = false")
	}
	var copies int
	var status string
	if err := store.db.QueryRowContext(ctx, `SELECT copies, status FROM print_jobs WHERE job_uid = 'defaults'`).Scan(&copies, &status); err != nil {
		t.Fatalf("query defaults job: %v", err)
	}
	if copies != 1 || status != domain.JobStatusCompleted {
		t.Errorf("defaults: copies=%d status=%q", copies, status)
	}
}

func TestSQLiteRecordEvents(t *testing.T) {
	store := openSQLiteTestStore(t)
	ctx := sqliteCtx(t)
	pr := mustEnsureSQLitePrinter(t, ctx, store, "Office HP", domain.StatusOnline)

	ev := domain.PrinterEvent{
		EventUID:  "wmi:Office HP:Offline:2026-12-26T10:00:00Z",
		PrinterID: pr.ID,
		EventType: domain.EventOffline,
		ErrorCode: 0,
		Message:   "Printer is offline",
		CreatedAt: ts("2026-12-26T10:00:00Z"),
	}
	if ok, err := store.RecordEvent(ctx, ev); err != nil || !ok {
		t.Fatalf("RecordEvent(first) = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := store.RecordEvent(ctx, ev); err != nil || ok {
		t.Fatalf("RecordEvent(dup) = (%v, %v), want (false, nil)", ok, err)
	}

	// Пустой event_uid => NULL, такие события не конфликтуют между собой.
	noUID := domain.PrinterEvent{PrinterID: pr.ID, EventType: domain.EventOnline, CreatedAt: ts("2026-12-26T10:05:00Z")}
	for i := 0; i < 2; i++ {
		if ok, err := store.RecordEvent(ctx, noUID); err != nil || !ok {
			t.Fatalf("RecordEvent(empty uid #%d) = (%v, %v), want (true, nil)", i, ok, err)
		}
	}

	ev2 := domain.PrinterEvent{EventUID: "e2", PrinterID: pr.ID, EventType: domain.EventPaperJam, ErrorCode: 4, Message: "Jam", CreatedAt: ts("2026-12-26T10:10:00Z")}
	ev3 := domain.PrinterEvent{EventUID: "e3", PrinterID: pr.ID, EventType: domain.EventLowToner, Message: "Toner 5%", CreatedAt: ts("2026-12-26T10:15:00Z")}
	inserted, err := store.RecordEvents(ctx, []domain.PrinterEvent{ev, ev2, ev2, ev3})
	if err != nil {
		t.Fatalf("RecordEvents(): %v", err)
	}
	if inserted != 2 {
		t.Errorf("RecordEvents() inserted = %d, want 2", inserted)
	}
	var count int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM printer_events WHERE printer_id = ?`, pr.ID).Scan(&count); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if count != 5 {
		t.Errorf("printer_events count = %d, want 5", count)
	}
	var uid *string
	if err := store.db.QueryRowContext(ctx, `SELECT event_uid FROM printer_events WHERE event_type = 'PaperJam'`).Scan(&uid); err != nil {
		t.Fatalf("query event_uid: %v", err)
	}
	if uid == nil || *uid != "e2" {
		t.Errorf("PaperJam event_uid = %v, want e2", uid)
	}

	if _, err := store.RecordEvent(ctx, domain.PrinterEvent{PrinterID: 0, EventType: "X"}); err == nil {
		t.Error("RecordEvent(printer 0) = nil error")
	}
	if _, err := store.RecordEvent(ctx, domain.PrinterEvent{PrinterID: pr.ID, EventType: " "}); err == nil {
		t.Error("RecordEvent(empty type) = nil error")
	}
	if _, err := store.RecordEvent(ctx, domain.PrinterEvent{PrinterID: pr.ID, EventType: "X", ErrorCode: -1}); err == nil {
		t.Error("RecordEvent(negative code) = nil error")
	}
}

func TestSQLiteOverviewAndAnalytics(t *testing.T) {
	store := openSQLiteTestStore(t)
	ctx := sqliteCtx(t)

	now := ts("2026-12-26T12:00:00Z")
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	p1 := mustEnsureSQLitePrinter(t, ctx, store, "P1", domain.StatusOnline)
	p2 := mustEnsureSQLitePrinter(t, ctx, store, "P2", domain.StatusBusy)
	p3 := mustEnsureSQLitePrinter(t, ctx, store, "P3", domain.StatusOffline)

	type seed struct {
		pr        domain.Printer
		uid       string
		user      string
		doc       string
		pages     int
		copies    int
		color     bool
		status    string
		duration  *int64
		printedAt time.Time
		statDate  string
	}
	seeds := []seed{
		{p1, "j1", "alice", "Doc1", 10, 2, true, domain.JobStatusCompleted, ptr(int64(3000)), ts("2026-12-26T09:00:00Z"), "2026-12-26"},
		{p2, "j2", "bob", "Doc2", 5, 1, false, domain.JobStatusCompleted, ptr(int64(1000)), ts("2026-12-26T10:00:00Z"), "2026-12-26"},
		{p1, "j3", "alice", "Doc3", 4, 1, false, domain.JobStatusFailed, nil, ts("2026-12-26T10:00:00Z"), "2026-12-26"},
		{p1, "j4", "alice", "Doc4", 7, 1, true, domain.JobStatusCompleted, ptr(int64(5000)), ts("2026-12-10T10:00:00Z"), "2026-12-10"},
		{p2, "j5", "bob", "Doc5", 3, 1, false, domain.JobStatusCompleted, nil, ts("2026-11-30T10:00:00Z"), "2026-11-30"},
		{p3, "j6", "dave", "Doc6", 4, 1, false, domain.JobStatusFailed, nil, ts("2026-12-23T10:00:00Z"), "2026-12-23"},
	}
	for i, s := range seeds {
		if !mustRecordSQLiteJob(t, ctx, store, JobRecord{
			Job: domain.PrintJob{
				JobUID: s.uid, PrinterID: s.pr.ID, UserName: s.user, DocumentName: s.doc,
				Pages: s.pages, Copies: s.copies, IsColor: s.color, Status: s.status,
				DurationMs: s.duration, PrintedAt: s.printedAt, MachineName: "PC",
			},
			StatDate: day(s.statDate),
		}) {
			t.Fatalf("seed job %d not inserted", i)
		}
	}

	ov, err := store.GetOverview(ctx, OverviewParams{
		Today:   time.Date(2026, 12, 26, 15, 0, 0, 0, loc),
		Now:     now,
		AvgFrom: now.AddDate(0, 0, -30),
	})
	if err != nil {
		t.Fatalf("GetOverview(): %v", err)
	}
	want := domain.Overview{
		TodayPages:     25,
		MonthPages:     32,
		TotalPages:     35,
		PrintersTotal:  3,
		ActivePrinters: 2,
		Errors24h:      1,
		AvgDurationMs:  3000,
	}
	if ov != want {
		t.Errorf("GetOverview() = %+v, want %+v", ov, want)
	}
	if _, err := store.GetOverview(ctx, OverviewParams{}); err == nil {
		t.Error("GetOverview(empty params) = nil error")
	}

	daily, err := store.GetDailyStats(ctx, day("2026-12-01"), day("2026-12-26"), 0)
	if err != nil {
		t.Fatalf("GetDailyStats(): %v", err)
	}
	if len(daily) != 3 {
		t.Fatalf("GetDailyStats() len = %d, want 3: %+v", len(daily), daily)
	}
	byDate := map[string]domain.DailyStat{}
	for _, d := range daily {
		byDate[d.Date.Format("2006-01-02")] = d
	}
	if d := byDate["2026-12-26"]; d.TotalPages != 25 || d.ColorPages != 20 || d.BWPages != 5 ||
		d.JobsCount != 3 || d.ErrorsCount != 1 {
		t.Errorf("daily 26.12 = %+v", d)
	}
	if d := byDate["2026-12-10"]; d.TotalPages != 7 || d.ColorPages != 7 || d.JobsCount != 1 || d.ErrorsCount != 0 {
		t.Errorf("daily 10.12 = %+v", d)
	}
	if d := byDate["2026-12-23"]; d.TotalPages != 0 || d.JobsCount != 1 || d.ErrorsCount != 1 {
		t.Errorf("daily 23.12 = %+v", d)
	}
	p2Daily, err := store.GetDailyStats(ctx, day("2026-12-01"), day("2026-12-26"), p2.ID)
	if err != nil {
		t.Fatalf("GetDailyStats(P2): %v", err)
	}
	if len(p2Daily) != 1 || p2Daily[0].TotalPages != 5 || p2Daily[0].BWPages != 5 ||
		p2Daily[0].JobsCount != 1 || p2Daily[0].PrinterID != p2.ID {
		t.Errorf("GetDailyStats(P2) = %+v", p2Daily)
	}

	from := ts("2026-12-26T00:00:00Z")
	to := ts("2026-12-27T00:00:00Z")
	hourly, err := store.GetHourlyStats(ctx, from, to, 0, loc)
	if err != nil {
		t.Fatalf("GetHourlyStats(Europe/Moscow): %v", err)
	}
	if len(hourly) != 2 {
		t.Fatalf("hourly len = %d, want 2: %+v", len(hourly), hourly)
	}
	if hourly[0] != (domain.HourlyStat{Hour: 12, TotalPages: 20, ColorPages: 20, BWPages: 0, JobsCount: 1}) {
		t.Errorf("hourly[0] = %+v", hourly[0])
	}
	if hourly[1] != (domain.HourlyStat{Hour: 13, TotalPages: 5, ColorPages: 0, BWPages: 5, JobsCount: 1}) {
		t.Errorf("hourly[1] = %+v", hourly[1])
	}
	hourlyP1, err := store.GetHourlyStats(ctx, from, to, p1.ID, loc)
	if err != nil {
		t.Fatalf("GetHourlyStats(P1): %v", err)
	}
	if len(hourlyP1) != 1 || hourlyP1[0].Hour != 12 || hourlyP1[0].TotalPages != 20 {
		t.Errorf("hourly P1 = %+v", hourlyP1)
	}
	for _, fixed := range []*time.Location{
		time.FixedZone("", 3*3600),
		time.FixedZone("Local", 3*3600),
	} {
		got, err := store.GetHourlyStats(ctx, from, to, 0, fixed)
		if err != nil {
			t.Fatalf("GetHourlyStats(%q): %v", fixed.String(), err)
		}
		if len(got) != 2 || got[0].Hour != 12 || got[0].TotalPages != 20 ||
			got[1].Hour != 13 || got[1].TotalPages != 5 {
			t.Errorf("hourly offset loc=%q = %+v", fixed.String(), got)
		}
	}
	hourlyUTC, err := store.GetHourlyStats(ctx, from, to, 0, time.UTC)
	if err != nil {
		t.Fatalf("GetHourlyStats(UTC): %v", err)
	}
	if len(hourlyUTC) != 2 || hourlyUTC[0].Hour != 9 || hourlyUTC[1].Hour != 10 {
		t.Errorf("hourly UTC = %+v", hourlyUTC)
	}
	if _, err := store.GetHourlyStats(ctx, from, to, 0, nil); err == nil {
		t.Error("GetHourlyStats(nil loc) = nil error")
	}

	// Переход на летнее время в Нью-Йорке (08.03.2026): 06:30Z -> 01:30 EST,
	// 07:30Z -> 03:30 EDT; час 02 не существует и не должен появиться.
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation(New_York): %v", err)
	}
	dstStore := openSQLiteTestStore(t)
	dstCtx := sqliteCtx(t)
	pDst := mustEnsureSQLitePrinter(t, dstCtx, dstStore, "DST", domain.StatusOnline)
	for i, when := range []time.Time{ts("2026-03-08T06:30:00Z"), ts("2026-03-08T07:30:00Z")} {
		if !mustRecordSQLiteJob(t, dstCtx, dstStore, JobRecord{
			Job: domain.PrintJob{JobUID: fmt.Sprintf("dst-%d", i), PrinterID: pDst.ID, Pages: 1, Copies: 1,
				Status: domain.JobStatusCompleted, PrintedAt: when},
			StatDate: day("2026-03-08"),
		}) {
			t.Fatalf("DST job %d not inserted", i)
		}
	}
	dstHourly, err := dstStore.GetHourlyStats(dstCtx, ts("2026-03-08T00:00:00Z"), ts("2026-03-09T00:00:00Z"), 0, ny)
	if err != nil {
		t.Fatalf("GetHourlyStats(DST): %v", err)
	}
	if len(dstHourly) != 2 || dstHourly[0].Hour != 1 || dstHourly[1].Hour != 3 {
		t.Errorf("DST hourly = %+v, want hours 1 and 3", dstHourly)
	}

	topFrom, topTo := ts("2026-12-01T00:00:00Z"), ts("2026-12-27T00:00:00Z")
	users, err := store.GetTopUsers(ctx, topFrom, topTo, 10)
	if err != nil {
		t.Fatalf("GetTopUsers(): %v", err)
	}
	if len(users) != 2 || users[0] != (domain.UserStat{UserName: "alice", Pages: 27, ColorPages: 27, JobsCount: 2}) ||
		users[1] != (domain.UserStat{UserName: "bob", Pages: 5, ColorPages: 0, JobsCount: 1}) {
		t.Errorf("top users = %+v", users)
	}
	usersTop1, err := store.GetTopUsers(ctx, topFrom, topTo, 1)
	if err != nil || len(usersTop1) != 1 || usersTop1[0].UserName != "alice" {
		t.Errorf("GetTopUsers(limit 1) = (%+v, %v)", usersTop1, err)
	}
	printers, err := store.GetTopPrinters(ctx, topFrom, topTo, 10)
	if err != nil {
		t.Fatalf("GetTopPrinters(): %v", err)
	}
	if len(printers) != 2 ||
		printers[0] != (domain.PrinterStat{PrinterID: p1.ID, PrinterName: "P1", Pages: 27, ColorPages: 27, JobsCount: 2}) ||
		printers[1] != (domain.PrinterStat{PrinterID: p2.ID, PrinterName: "P2", Pages: 5, ColorPages: 0, JobsCount: 1}) {
		t.Errorf("top printers = %+v", printers)
	}
	novUsers, err := store.GetTopUsers(ctx, ts("2026-11-01T00:00:00Z"), ts("2026-12-01T00:00:00Z"), 0)
	if err != nil || len(novUsers) != 1 || novUsers[0].UserName != "bob" || novUsers[0].Pages != 3 {
		t.Errorf("GetTopUsers(Nov) = (%+v, %v)", novUsers, err)
	}
	if _, err := store.GetTopUsers(ctx, topTo, topFrom, 10); err == nil {
		t.Error("GetTopUsers(to < from) = nil error")
	}
}

func TestSQLiteJobsJournalAndExport(t *testing.T) {
	store := openSQLiteTestStore(t)
	ctx := sqliteCtx(t)
	p1 := mustEnsureSQLitePrinter(t, ctx, store, "P1", domain.StatusOnline)
	p2 := mustEnsureSQLitePrinter(t, ctx, store, "P2", domain.StatusOnline)

	seedJobs := []JobRecord{
		{
			Job: domain.PrintJob{
				JobUID: "j1", PrinterID: p1.ID, UserName: "alice", DocumentName: "Quarterly Report",
				Pages: 10, Copies: 1, IsColor: true, Status: domain.JobStatusCompleted,
				PrintedAt: ts("2026-12-20T10:00:00Z"),
			},
			StatDate: day("2026-12-20"),
		},
		{
			Job: domain.PrintJob{
				JobUID: "j2", PrinterID: p2.ID, UserName: "bob", DocumentName: "Invoice 100% final",
				Pages: 2, Copies: 1, IsColor: false, Status: domain.JobStatusCompleted,
				PrintedAt: ts("2026-12-21T10:00:00Z"),
			},
			StatDate: day("2026-12-21"),
		},
		{
			Job: domain.PrintJob{
				JobUID: "j3", PrinterID: p1.ID, UserName: "alice", DocumentName: "Draft",
				Pages: 0, Copies: 1, Status: domain.JobStatusFailed,
				PrintedAt: ts("2026-12-22T10:00:00Z"),
			},
			StatDate: day("2026-12-22"),
		},
		{
			Job: domain.PrintJob{
				JobUID: "j4", PrinterID: p1.ID, UserName: "Carol", DocumentName: "quarterly REPORT appendix",
				Pages: 4, Copies: 2, IsColor: true, Status: domain.JobStatusCompleted,
				PrintedAt: ts("2026-12-23T10:00:00Z"),
			},
			StatDate: day("2026-12-23"),
		},
		// Кириллица: поиск должен быть регистронезависимым и для Unicode.
		{
			Job: domain.PrintJob{
				JobUID: "j5", PrinterID: p2.ID, UserName: "Иван", DocumentName: "Отчёт за март",
				Pages: 3, Copies: 1, IsColor: false, Status: domain.JobStatusCompleted,
				PrintedAt: ts("2026-12-24T10:00:00Z"),
			},
			StatDate: day("2026-12-24"),
		},
	}
	for _, rec := range seedJobs {
		mustRecordSQLiteJob(t, ctx, store, rec)
	}

	page, err := store.GetJobs(ctx, domain.JobFilter{})
	if err != nil {
		t.Fatalf("GetJobs(): %v", err)
	}
	if page.Total != 5 || page.Limit != 50 || page.Offset != 0 || len(page.Items) != 5 {
		t.Fatalf("GetJobs() = total %d limit %d offset %d len %d", page.Total, page.Limit, page.Offset, len(page.Items))
	}
	wantUIDs := []string{"j5", "j4", "j3", "j2", "j1"}
	for i, want := range wantUIDs {
		if page.Items[i].JobUID != want {
			t.Errorf("GetJobs()[%d].JobUID = %q, want %q", i, page.Items[i].JobUID, want)
		}
	}
	j4 := page.Items[1]
	if j4.PrinterName != "P1" || j4.TotalPages != 8 || j4.Pages != 4 || j4.Copies != 2 ||
		!j4.IsColor || j4.UserName != "Carol" || j4.DocumentName != "quarterly REPORT appendix" ||
		j4.Status != domain.JobStatusCompleted || !j4.PrintedAt.Equal(ts("2026-12-23T10:00:00Z")) ||
		j4.CreatedAt.IsZero() {
		t.Errorf("unexpected j4 item: %+v", j4)
	}

	page1, err := store.GetJobs(ctx, domain.JobFilter{Limit: 2})
	if err != nil {
		t.Fatalf("GetJobs(page1): %v", err)
	}
	if page1.Total != 5 || page1.Limit != 2 || len(page1.Items) != 2 || page1.Items[0].JobUID != "j5" || page1.Items[1].JobUID != "j4" {
		t.Errorf("page1 = %+v", page1)
	}
	page2, err := store.GetJobs(ctx, domain.JobFilter{Limit: 2, Offset: 2})
	if err != nil {
		t.Fatalf("GetJobs(page2): %v", err)
	}
	if page2.Total != 5 || len(page2.Items) != 2 || page2.Items[0].JobUID != "j3" || page2.Items[1].JobUID != "j2" {
		t.Errorf("page2 = %+v", page2)
	}
	beyond, err := store.GetJobs(ctx, domain.JobFilter{Limit: 2, Offset: 10})
	if err != nil {
		t.Fatalf("GetJobs(beyond): %v", err)
	}
	if beyond.Total != 5 || beyond.Items == nil || len(beyond.Items) != 0 || beyond.Offset != 10 {
		t.Errorf("beyond = %+v", beyond)
	}

	assertUIDs := func(name string, filter domain.JobFilter, want ...string) {
		t.Helper()
		p, err := store.GetJobs(ctx, filter)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if p.Total != int64(len(want)) || len(p.Items) != len(want) {
			t.Errorf("%s: total=%d len=%d, want %d (%v)", name, p.Total, len(p.Items), len(want), want)
			return
		}
		for i, uid := range want {
			if p.Items[i].JobUID != uid {
				t.Errorf("%s: item[%d] = %q, want %q", name, i, p.Items[i].JobUID, uid)
			}
		}
	}

	assertUIDs("printer P1", domain.JobFilter{PrinterID: p1.ID}, "j4", "j3", "j1")
	assertUIDs("user alice", domain.JobFilter{UserName: "alice"}, "j3", "j1")
	assertUIDs("user exact", domain.JobFilter{UserName: "ali"})
	assertUIDs("status Failed", domain.JobFilter{Status: domain.JobStatusFailed}, "j3")
	assertUIDs("status Completed", domain.JobFilter{Status: domain.JobStatusCompleted}, "j5", "j4", "j2", "j1")
	assertUIDs("search case-insensitive", domain.JobFilter{Search: "quarterly report"}, "j4", "j1")
	assertUIDs("search literal percent", domain.JobFilter{Search: "100%"}, "j2")
	assertUIDs("search cyrillic case-insensitive", domain.JobFilter{Search: "ОТЧЁТ"}, "j5")
	assertUIDs("search cyrillic lowercase", domain.JobFilter{Search: "отчёт"}, "j5")
	assertUIDs("combined", domain.JobFilter{PrinterID: p1.ID, Search: "quarterly", Status: domain.JobStatusCompleted}, "j4", "j1")

	fromBoundary := ts("2026-12-21T10:00:00Z")
	toBoundary := ts("2026-12-23T10:00:00Z")
	assertUIDs("time range half-open", domain.JobFilter{From: &fromBoundary, To: &toBoundary}, "j3", "j2")
	assertUIDs("from inclusive", domain.JobFilter{From: &fromBoundary}, "j5", "j4", "j3", "j2")

	for name, f := range map[string]domain.JobFilter{
		"negative printer": {PrinterID: -1},
		"bad status":       {Status: "UnknownStatus"},
		"from after to":    {From: &toBoundary, To: &fromBoundary},
	} {
		if _, err := store.GetJobs(ctx, f); err == nil {
			t.Errorf("GetJobs(%s) = nil error", name)
		}
	}

	exported, err := store.ListJobsForExport(ctx, domain.JobFilter{Search: "quarterly", Limit: 1, Offset: 1})
	if err != nil {
		t.Fatalf("ListJobsForExport(): %v", err)
	}
	if len(exported) != 2 || exported[0].JobUID != "j4" || exported[1].JobUID != "j1" {
		t.Errorf("exported = %+v", exported)
	}
	exportedPrinter, err := store.ListJobsForExport(ctx, domain.JobFilter{PrinterID: p2.ID})
	if err != nil || len(exportedPrinter) != 2 || exportedPrinter[0].JobUID != "j5" || exportedPrinter[1].JobUID != "j2" {
		t.Errorf("exportedPrinter = (%+v, %v)", exportedPrinter, err)
	}
}

func TestSQLiteConcurrentWritesAndReads(t *testing.T) {
	store := openSQLiteTestStore(t)
	ctx := sqliteCtx(t)
	pr := mustEnsureSQLitePrinter(t, ctx, store, "Concurrent HP", domain.StatusOnline)

	// 1) Гонка за один и тот же job_uid: вставить должно ровно одно выполнение.
	const dupWorkers = 16
	dupRec := JobRecord{
		Job: domain.PrintJob{
			JobUID: "dup-uid", PrinterID: pr.ID, UserName: "race", DocumentName: "Dup",
			Pages: 2, Copies: 1, IsColor: true, Status: domain.JobStatusCompleted,
			PrintedAt: ts("2026-12-26T11:00:00Z"),
		},
		StatDate: day("2026-12-26"),
	}
	var dupInserted atomic.Int64
	var wg sync.WaitGroup
	errCh := make(chan error, dupWorkers)
	for i := 0; i < dupWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := store.RecordJob(ctx, dupRec)
			if err != nil {
				errCh <- err
				return
			}
			if ok {
				dupInserted.Add(1)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Errorf("concurrent duplicate RecordJob(): %v", err)
	}
	if got := dupInserted.Load(); got != 1 {
		t.Errorf("duplicate inserts = %d, want 1", got)
	}

	// 2) Параллельные разные задания + чтения аналитики не должны давать
	// SQLITE_BUSY/locked и должны сохранить точные суммы.
	const uniqueJobs = 40
	start := make(chan struct{})
	errCh = make(chan error, uniqueJobs+8)
	var readWG sync.WaitGroup
	for r := 0; r < 4; r++ {
		readWG.Add(1)
		go func() {
			defer readWG.Done()
			<-start
			for i := 0; i < 10; i++ {
				if _, err := store.GetOverview(ctx, OverviewParams{
					Today: day("2026-12-26"), Now: ts("2026-12-26T12:00:00Z"), AvgFrom: ts("2026-11-26T00:00:00Z"),
				}); err != nil {
					errCh <- fmt.Errorf("overview: %w", err)
					return
				}
				if _, err := store.GetJobs(ctx, domain.JobFilter{Limit: 10}); err != nil {
					errCh <- fmt.Errorf("jobs: %w", err)
					return
				}
				if _, err := store.GetHourlyStats(ctx, ts("2026-12-26T00:00:00Z"), ts("2026-12-27T00:00:00Z"), 0, time.UTC); err != nil {
					errCh <- fmt.Errorf("hourly: %w", err)
					return
				}
			}
		}()
	}
	var writeWG sync.WaitGroup
	for i := 0; i < uniqueJobs; i++ {
		writeWG.Add(1)
		go func(i int) {
			defer writeWG.Done()
			<-start
			rec := JobRecord{
				Job: domain.PrintJob{
					JobUID: fmt.Sprintf("uid-%02d", i), PrinterID: pr.ID, UserName: fmt.Sprintf("user-%d", i%5),
					DocumentName: "Doc", Pages: 1, Copies: 1, IsColor: i%2 == 0,
					Status: domain.JobStatusCompleted, PrintedAt: ts("2026-12-26T11:30:00Z"),
				},
				StatDate: day("2026-12-26"),
			}
			if _, err := store.RecordJob(ctx, rec); err != nil {
				errCh <- err
			}
		}(i)
	}
	close(start)
	writeWG.Wait()
	readWG.Wait()
	close(errCh)
	for err := range errCh {
		t.Errorf("concurrent operation: %v", err)
	}

	d := querySQLiteDailyStat(t, ctx, store, "2026-12-26", pr.ID)
	// dup: 2 страницы color; uniqueJobs: по 1 странице (20 color, 20 bw).
	if d.TotalPages != 2+uniqueJobs || d.ColorPages != 2+uniqueJobs/2 || d.BWPages != uniqueJobs/2 ||
		d.JobsCount != 1+uniqueJobs || d.ErrorsCount != 0 {
		t.Errorf("daily_stats after concurrent writes = %+v", d)
	}
	page, err := store.GetJobs(ctx, domain.JobFilter{Limit: 100})
	if err != nil || page.Total != 1+uniqueJobs || len(page.Items) != 1+uniqueJobs {
		t.Errorf("GetJobs after concurrent writes = (total=%d len=%d, %v)", page.Total, len(page.Items), err)
	}

	// 3) Конкурентный EnsureReady (миграции идемпотентны и сериализуются).
	cfg := sqliteTestConfig(t, filepath.Join(t.TempDir(), "concurrent-ready.db"))
	st, err := OpenSQLite(context.Background(), cfg)
	if err != nil {
		t.Fatalf("OpenSQLite(): %v", err)
	}
	defer st.Close()
	errCh = make(chan error, 6)
	for i := 0; i < 6; i++ {
		go func() { errCh <- st.EnsureReady(ctx) }()
	}
	for i := 0; i < 6; i++ {
		if err := <-errCh; err != nil {
			t.Errorf("concurrent EnsureReady(): %v", err)
		}
	}
}

func TestSQLiteOpenStoreInvalidDriverAndClosedDB(t *testing.T) {
	ctx := sqliteCtx(t)
	cfg := sqliteTestConfig(t, filepath.Join(t.TempDir(), "closed.db"))
	store, err := OpenSQLite(ctx, cfg)
	if err != nil {
		t.Fatalf("OpenSQLite(): %v", err)
	}
	if err := store.EnsureReady(ctx); err != nil {
		t.Fatalf("EnsureReady(): %v", err)
	}
	store.Close()
	store.Close() // повторный Close безопасен

	if err := store.Ping(ctx); err == nil {
		t.Error("Ping after Close() = nil error")
	}
	if _, err := store.RecordJobs(ctx, []JobRecord{{
		Job: domain.PrintJob{JobUID: "x", PrinterID: 1, Pages: 1, PrintedAt: time.Now()}, StatDate: day("2026-12-26"),
	}}); err == nil {
		t.Error("RecordJobs after Close() = nil error, want error")
	}
}

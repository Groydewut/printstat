package service

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"printstat/internal/collector"
	"printstat/internal/config"
	"printstat/internal/domain"
	"printstat/internal/repository"
)

func sqliteInt64Ptr(v int64) *int64 { return &v }

// TestServicePersistsToSQLite — сквозная проверка контура service → repository.Store
// на реальной встроенной SQLite (без фейков хранилища): буфер, миграции,
// запись задания/принтера и чтение аналитики после перезапуска.
func TestServicePersistsToSQLite(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.App.DataDir = dir
	cfg.Database.Driver = config.DatabaseDriverSQLite
	cfg.Database.Path = filepath.Join(dir, "printstat.db")
	cfg.Resilience.SpillFile = filepath.Join(dir, "state", "pending_events.jsonl")
	cfg.Resilience.FlushInterval = 10 * time.Millisecond
	cfg.Resilience.RetryMinInterval = 10 * time.Millisecond
	cfg.Resilience.RetryMaxInterval = 50 * time.Millisecond
	cfg.Notifications.Enabled = false
	cfg.UI.DashboardDays = 30

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	store, err := repository.OpenSQLite(ctx, cfg.Database)
	if err != nil {
		t.Fatalf("OpenSQLite(): %v", err)
	}
	svc, err := New(cfg, store, zerolog.Nop())
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("Start(): %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	svc.OnPrinter(collector.PrinterState{
		Name: "Office HP", PortName: "IP_192.168.1.50", DriverName: "HP Universal",
		IsNetwork: true, IPAddress: "192.168.1.50", IsDefault: true,
		Status: domain.StatusOnline, ObservedAt: now,
	})
	svc.OnJob(collector.Job{
		EventUID: "307:Office HP:7", JobID: 7, PrinterName: "Office HP",
		UserName: "Иван", DocumentName: "Отчёт за квартал", Pages: 2, Copies: 2,
		IsColor: true, DurationMs: sqliteInt64Ptr(1500), MachineName: "PC-1", PrintedAt: now,
	})

	deadline := time.Now().Add(10 * time.Second)
	for {
		if ctx.Err() != nil {
			t.Fatalf("context: %v", ctx.Err())
		}
		page, err := svc.GetJobs(ctx, domain.JobFilter{Search: "отчёт"})
		if err == nil && page.Total == 1 && svc.DBReady() {
			if len(page.Items) != 1 {
				t.Fatalf("GetJobs() items = %+v", page.Items)
			}
			got := page.Items[0]
			if got.PrinterName != "Office HP" || got.UserName != "Иван" ||
				got.TotalPages != 4 || !got.IsColor || got.JobUID != "307:Office HP:7" {
				t.Errorf("persisted job = %+v", got)
			}
			ov, err := svc.GetOverview(ctx)
			if err != nil {
				t.Fatalf("GetOverview(): %v", err)
			}
			if ov.TodayPages != 4 || ov.PrintersTotal != 1 || ov.ActivePrinters != 1 || ov.AvgDurationMs != 1500 {
				t.Errorf("overview = %+v", ov)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job was not persisted in time; last err=%v ready=%v", err, svc.DBReady())
		}
		time.Sleep(20 * time.Millisecond)
	}

	printers, err := svc.GetPrinters(ctx)
	if err != nil || len(printers) != 1 || printers[0].Name != "Office HP" ||
		printers[0].CurrentStatus != domain.StatusOnline {
		t.Fatalf("GetPrinters() = (%+v, %v)", printers, err)
	}

	svc.Stop()
	store.Close()

	// Перезапуск: данные сохраняются в файле SQLite.
	store2, err := repository.OpenSQLite(ctx, cfg.Database)
	if err != nil {
		t.Fatalf("reopen OpenSQLite(): %v", err)
	}
	defer store2.Close()
	svc2, err := New(cfg, store2, zerolog.Nop())
	if err != nil {
		t.Fatalf("New() restart: %v", err)
	}
	if err := svc2.Start(ctx); err != nil {
		t.Fatalf("Start() restart: %v", err)
	}
	defer svc2.Stop()
	// Start проверяет готовность БД и загружает принтеры из хранилища.
	if err := store2.EnsureReady(ctx); err != nil {
		t.Fatalf("EnsureReady() restart: %v", err)
	}
	page, err := store2.GetJobs(ctx, domain.JobFilter{})
	if err != nil || page.Total != 1 || page.Items[0].JobUID != "307:Office HP:7" {
		t.Errorf("jobs after restart = (%+v, %v)", page, err)
	}
}

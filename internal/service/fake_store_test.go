package service

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"printstat/internal/domain"
	"printstat/internal/repository"
)

// fakeStore — потокобезопасная реализация repository.Store для unit-тестов.
type fakeStore struct {
	mu sync.Mutex

	ensureErr error // ошибка EnsureReady
	writeErr  error // ошибка записи (Record*/SavePrinter)
	listErr   error // ошибка ListPrinters

	ensureReadyCalls int
	pingCalls        int
	closed           bool
	order            []string // порядок вызовов EnsureReady/ListPrinters (для тестов)

	nextPrinterID int
	printers      map[string]domain.Printer
	saveCalls     int

	jobs        []repository.JobRecord
	jobUIDs     map[string]struct{}
	jobAttempts map[string]int

	events        []domain.PrinterEvent
	eventUIDs     map[string]struct{}
	eventAttempts map[string]int

	// Настраиваемые ответы аналитики.
	overview       domain.Overview
	overviewParams []repository.OverviewParams

	dailyRows      []domain.DailyStat
	dailyFrom      time.Time
	dailyTo        time.Time
	dailyPrinterID int
	dailyCalled    bool

	hourlyRows      []domain.HourlyStat
	hourlyFrom      time.Time
	hourlyTo        time.Time
	hourlyPrinterID int
	hourlyLoc       *time.Location
	hourlyCalled    bool

	topUsersRows   []domain.UserStat
	topPrintersRow []domain.PrinterStat
	topUsers       struct {
		from, to time.Time
		limit    int
		called   bool
	}
	topPrinters struct {
		from, to time.Time
		limit    int
		called   bool
	}

	jobsPage     domain.JobsPage
	jobsFilter   domain.JobFilter
	jobsCalled   bool
	exportJobs   []domain.PrintJob
	exportFilter domain.JobFilter
	exportCalled bool
	analyticsErr error
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		nextPrinterID: 1,
		printers:      make(map[string]domain.Printer),
		jobUIDs:       make(map[string]struct{}),
		jobAttempts:   make(map[string]int),
		eventUIDs:     make(map[string]struct{}),
		eventAttempts: make(map[string]int),
	}
}

var _ repository.Store = (*fakeStore)(nil)

func (f *fakeStore) Ping(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pingCalls++
	return f.ensureErr
}

func (f *fakeStore) EnsureReady(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureReadyCalls++
	f.order = append(f.order, "EnsureReady")
	return f.ensureErr
}

func (f *fakeStore) Close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
}

func (f *fakeStore) EnsurePrinter(_ context.Context, name string) (domain.Printer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.TrimSpace(name) == "" {
		return domain.Printer{}, errors.New("fake: empty printer name")
	}
	if p, ok := f.printers[name]; ok {
		return p, nil
	}
	now := time.Now().UTC()
	p := domain.Printer{
		ID:            f.nextPrinterID,
		Name:          name,
		CurrentStatus: domain.StatusUnknown,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	f.nextPrinterID++
	f.printers[name] = p
	return p, nil
}

func (f *fakeStore) SavePrinter(_ context.Context, p domain.Printer) (domain.Printer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saveCalls++
	if f.writeErr != nil {
		return domain.Printer{}, f.writeErr
	}
	now := time.Now().UTC()
	old, exists := f.printers[p.Name]
	if exists {
		p.ID = old.ID
		if old.CreatedAt.IsZero() {
			p.CreatedAt = now
		} else {
			p.CreatedAt = old.CreatedAt
		}
	} else {
		if p.ID == 0 {
			p.ID = f.nextPrinterID
			f.nextPrinterID++
		}
		if p.CreatedAt.IsZero() {
			p.CreatedAt = now
		}
	}
	p.UpdatedAt = now
	if p.CurrentStatus == "" {
		p.CurrentStatus = domain.StatusUnknown
	}
	if p.TonerLevel != nil {
		v := *p.TonerLevel
		p.TonerLevel = &v
	}
	if p.LastSeenAt != nil {
		t := *p.LastSeenAt
		p.LastSeenAt = &t
	}
	f.printers[p.Name] = p
	return p, nil
}

func (f *fakeStore) ListPrinters(context.Context) ([]domain.Printer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.order = append(f.order, "ListPrinters")
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]domain.Printer, 0, len(f.printers))
	for _, p := range f.printers {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *fakeStore) orderSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.order...)
}

func (f *fakeStore) RecordJob(ctx context.Context, rec repository.JobRecord) (bool, error) {
	n, err := f.RecordJobs(ctx, []repository.JobRecord{rec})
	return n > 0, err
}

func (f *fakeStore) RecordJobs(_ context.Context, recs []repository.JobRecord) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	inserted := 0
	for _, rec := range recs {
		uid := rec.Job.JobUID
		f.jobAttempts[uid]++
		if uid != "" {
			if _, dup := f.jobUIDs[uid]; dup {
				continue
			}
			f.jobUIDs[uid] = struct{}{}
		}
		j := rec.Job
		j.ID = int64(len(f.jobs) + 1)
		if j.SpoolJobID != nil {
			v := *j.SpoolJobID
			j.SpoolJobID = &v
		}
		if j.DurationMs != nil {
			v := *j.DurationMs
			j.DurationMs = &v
		}
		rec.Job = j
		f.jobs = append(f.jobs, rec)
		inserted++
	}
	return inserted, nil
}

func (f *fakeStore) RecordEvent(ctx context.Context, ev domain.PrinterEvent) (bool, error) {
	n, err := f.RecordEvents(ctx, []domain.PrinterEvent{ev})
	return n > 0, err
}

func (f *fakeStore) RecordEvents(_ context.Context, events []domain.PrinterEvent) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	inserted := 0
	for _, ev := range events {
		f.eventAttempts[ev.EventUID]++
		if ev.EventUID != "" {
			if _, dup := f.eventUIDs[ev.EventUID]; dup {
				continue
			}
			f.eventUIDs[ev.EventUID] = struct{}{}
		}
		ev.ID = int64(len(f.events) + 1)
		f.events = append(f.events, ev)
		inserted++
	}
	return inserted, nil
}

func (f *fakeStore) GetOverview(_ context.Context, params repository.OverviewParams) (domain.Overview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.overviewParams = append(f.overviewParams, params)
	if f.analyticsErr != nil {
		return domain.Overview{}, f.analyticsErr
	}
	return f.overview, nil
}

func (f *fakeStore) GetDailyStats(_ context.Context, fromDate, toDate time.Time, printerID int) ([]domain.DailyStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dailyCalled = true
	f.dailyFrom, f.dailyTo, f.dailyPrinterID = fromDate, toDate, printerID
	if f.analyticsErr != nil {
		return nil, f.analyticsErr
	}
	return append([]domain.DailyStat(nil), f.dailyRows...), nil
}

func (f *fakeStore) GetHourlyStats(_ context.Context, from, to time.Time, printerID int, loc *time.Location) ([]domain.HourlyStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hourlyCalled = true
	f.hourlyFrom, f.hourlyTo, f.hourlyPrinterID, f.hourlyLoc = from, to, printerID, loc
	if f.analyticsErr != nil {
		return nil, f.analyticsErr
	}
	return append([]domain.HourlyStat(nil), f.hourlyRows...), nil
}

func (f *fakeStore) GetTopUsers(_ context.Context, from, to time.Time, limit int) ([]domain.UserStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.topUsers.called = true
	f.topUsers.from, f.topUsers.to, f.topUsers.limit = from, to, limit
	if f.analyticsErr != nil {
		return nil, f.analyticsErr
	}
	return append([]domain.UserStat(nil), f.topUsersRows...), nil
}

func (f *fakeStore) GetTopPrinters(_ context.Context, from, to time.Time, limit int) ([]domain.PrinterStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.topPrinters.called = true
	f.topPrinters.from, f.topPrinters.to, f.topPrinters.limit = from, to, limit
	if f.analyticsErr != nil {
		return nil, f.analyticsErr
	}
	return append([]domain.PrinterStat(nil), f.topPrintersRow...), nil
}

func (f *fakeStore) GetJobs(_ context.Context, filter domain.JobFilter) (domain.JobsPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobsCalled = true
	f.jobsFilter = filter
	if f.analyticsErr != nil {
		return domain.JobsPage{}, f.analyticsErr
	}
	return f.jobsPage, nil
}

func (f *fakeStore) ListJobsForExport(_ context.Context, filter domain.JobFilter) ([]domain.PrintJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exportCalled = true
	f.exportFilter = filter
	if f.analyticsErr != nil {
		return nil, f.analyticsErr
	}
	return append([]domain.PrintJob(nil), f.exportJobs...), nil
}

// --- helpers for tests ---

func (f *fakeStore) setWriteErr(err error) {
	f.mu.Lock()
	f.writeErr = err
	f.mu.Unlock()
}

func (f *fakeStore) setListErr(err error) {
	f.mu.Lock()
	f.listErr = err
	f.mu.Unlock()
}

func (f *fakeStore) jobsSnapshot() ([]repository.JobRecord, map[string]int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	attempts := make(map[string]int, len(f.jobAttempts))
	for k, v := range f.jobAttempts {
		attempts[k] = v
	}
	return append([]repository.JobRecord(nil), f.jobs...), attempts
}

func (f *fakeStore) eventsSnapshot() ([]domain.PrinterEvent, map[string]int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	attempts := make(map[string]int, len(f.eventAttempts))
	for k, v := range f.eventAttempts {
		attempts[k] = v
	}
	return append([]domain.PrinterEvent(nil), f.events...), attempts
}

func (f *fakeStore) printersSnapshot() map[string]domain.Printer {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]domain.Printer, len(f.printers))
	for k, v := range f.printers {
		out[k] = v
	}
	return out
}

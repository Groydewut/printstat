package service

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"printstat/internal/collector"
	"printstat/internal/config"
	"printstat/internal/domain"
)

// ---------------------------------------------------------------------------
// Тестовые двойники и помощники
// ---------------------------------------------------------------------------

// fakeNotifier implements service.Notifier.
type fakeNotifier struct {
	mu      sync.Mutex
	enabled bool
	sent    []notification
	err     error
	ch      chan notification // опционально: сигнал о вызове Notify
}

func (n *fakeNotifier) SetEnabled(enabled bool) {
	n.mu.Lock()
	n.enabled = enabled
	n.mu.Unlock()
}

func (n *fakeNotifier) Notify(title, message string) error {
	rec := notification{title: title, message: message}
	n.mu.Lock()
	n.sent = append(n.sent, rec)
	err := n.err
	ch := n.ch
	n.mu.Unlock()
	if ch != nil {
		ch <- rec
	}
	return err
}

func (n *fakeNotifier) messages() []notification {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]notification(nil), n.sent...)
}

type fakeEmitter struct {
	mu       sync.Mutex
	jobs     []domain.PrintJob
	printers []domain.Printer
}

func (e *fakeEmitter) JobAdded(job domain.PrintJob) {
	e.mu.Lock()
	e.jobs = append(e.jobs, job)
	e.mu.Unlock()
}

func (e *fakeEmitter) PrinterChanged(p domain.Printer) {
	e.mu.Lock()
	e.printers = append(e.printers, p)
	e.mu.Unlock()
}

func (e *fakeEmitter) jobsSnapshot() []domain.PrintJob {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]domain.PrintJob(nil), e.jobs...)
}

func (e *fakeEmitter) printersSnapshot() []domain.Printer {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]domain.Printer(nil), e.printers...)
}

func testConfig() *config.Config {
	cfg := config.Default()
	cfg.Resilience.SpillFile = "" // не писать в рабочий каталог
	cfg.Resilience.FlushInterval = 10 * time.Millisecond
	cfg.Resilience.RetryMinInterval = 10 * time.Millisecond
	cfg.Resilience.RetryMaxInterval = 30 * time.Millisecond
	cfg.Notifications.MinInterval = 0
	return cfg
}

func newTestService(t *testing.T, cfg *config.Config, store *fakeStore, opts ...Option) (*Service, *fakeNotifier, *fakeEmitter) {
	t.Helper()
	if cfg == nil {
		cfg = testConfig()
	}
	if store == nil {
		store = newFakeStore()
	}
	notifier := &fakeNotifier{}
	emitter := &fakeEmitter{}
	all := append([]Option{WithNotifier(notifier), WithEmitter(emitter)}, opts...)
	svc, err := New(cfg, store, zerolog.Nop(), all...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc, notifier, emitter
}

// drainServiceNotifications синхронно доставляет накопившиеся в notifyQ
// уведомления в fakeNotifier (без запуска фоновых горутин сервиса).
func drainServiceNotifications(t *testing.T, svc *Service, n *fakeNotifier) []notification {
	t.Helper()
	before := len(n.messages())
	for {
		select {
		case note := <-svc.notifyQ:
			if err := n.Notify(note.title, note.message); err != nil {
				t.Fatalf("fake Notify: %v", err)
			}
		default:
			msgs := n.messages()
			return msgs[before:]
		}
	}
}

func completedJob(uid, printer string, printedAt time.Time) collector.Job {
	return collector.Job{
		EventUID:     uid,
		JobID:        42,
		PrinterName:  printer,
		UserName:     "alice",
		DocumentName: "Report",
		Pages:        3,
		Copies:       2,
		SizeBytes:    1000,
		IsColor:      true,
		Status:       domain.JobStatusCompleted,
		PrintedAt:    printedAt,
	}
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

// ---------------------------------------------------------------------------
// Задания
// ---------------------------------------------------------------------------

func TestOnJobCompletedBuildsRecordAndDeduplicates(t *testing.T) {
	cfg := testConfig()
	cfg.App.Timezone = "Europe/Moscow"
	store := newFakeStore()
	fixed := time.Date(2026, 12, 26, 23, 30, 0, 0, time.UTC) // локально 27.12 02:30 MSK
	svc, _, emitter := newTestService(t, cfg, store, WithClock(func() time.Time { return fixed }))

	job := completedJob("uid-1", "  HP LaserJet  ", time.Date(2026, 12, 26, 22, 0, 0, 0, time.UTC))
	job.UserName = " alice "
	job.DocumentName = " Report "
	svc.OnJob(job)
	svc.OnJob(job) // повторная доставка того же события

	jobs := emitter.jobsSnapshot()
	if len(jobs) != 1 {
		t.Fatalf("JobAdded count = %d, want 1", len(jobs))
	}
	got := jobs[0]
	if got.JobUID != "uid-1" || got.PrinterName != "HP LaserJet" || got.UserName != "alice" || got.DocumentName != "Report" {
		t.Fatalf("unexpected emitted job: %+v", got)
	}
	if got.Pages != 3 || got.Copies != 2 || got.TotalPages != 6 || !got.IsColor || got.SizeBytes != 1000 {
		t.Fatalf("unexpected page/color fields: %+v", got)
	}
	if got.Status != domain.JobStatusCompleted {
		t.Fatalf("status = %q", got.Status)
	}
	if got.SpoolJobID == nil || *got.SpoolJobID != 42 {
		t.Fatalf("spool job id = %v", got.SpoolJobID)
	}
	if !got.PrintedAt.Equal(job.PrintedAt) || !got.CreatedAt.Equal(fixed) {
		t.Fatalf("times: printed=%v created=%v", got.PrintedAt, got.CreatedAt)
	}
	if st := svc.PendingStats(); st.Queued != 1 || st.Dropped != 0 {
		t.Fatalf("pending stats after duplicate = %+v", st)
	}

	if err := svc.flushAvailable(context.Background()); err != nil {
		t.Fatalf("flushAvailable: %v", err)
	}
	recs, attempts := store.jobsSnapshot()
	if len(recs) != 1 || attempts["uid-1"] != 1 {
		t.Fatalf("stored jobs=%d attempts=%v", len(recs), attempts)
	}
	rec := recs[0]
	if rec.Job.JobUID != "uid-1" || rec.Job.PrinterID <= 0 || rec.Job.PrinterName != "HP LaserJet" {
		t.Fatalf("stored job: %+v", rec.Job)
	}
	if rec.Job.TotalPages != 6 || rec.Job.Copies != 2 || !rec.Job.IsColor {
		t.Fatalf("stored job fields: %+v", rec.Job)
	}
	wantStatDate := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	if !rec.StatDate.Equal(wantStatDate) {
		t.Fatalf("StatDate = %v, want %v (локальная дата Europe/Moscow)", rec.StatDate, wantStatDate)
	}
	if !svc.DBReady() {
		t.Fatal("DBReady() = false after successful flush")
	}
}

func TestOnJobFailedRecordsPrintFailedEvent(t *testing.T) {
	store := newFakeStore()
	fixed := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	svc, _, _ := newTestService(t, testConfig(), store, WithClock(func() time.Time { return fixed }))

	job := collector.Job{
		EventUID:     "uid-fail",
		PrinterName:  "P1",
		UserName:     "bob",
		DocumentName: "photo.jpg",
		Pages:        2,
		Copies:       0, // должно стать 1
		SizeBytes:    2048,
		Status:       domain.JobStatusFailed,
		ErrorCode:    5,
		PrintedAt:    fixed.Add(-time.Minute),
	}
	svc.OnJob(job)
	svc.OnJob(job)
	if err := svc.flushAvailable(context.Background()); err != nil {
		t.Fatalf("flushAvailable: %v", err)
	}

	recs, _ := store.jobsSnapshot()
	if len(recs) != 1 {
		t.Fatalf("jobs = %d, want 1", len(recs))
	}
	j := recs[0].Job
	if j.Status != domain.JobStatusFailed || j.Copies != 1 || j.TotalPages != 2 {
		t.Fatalf("failed job: %+v", j)
	}
	events, attempts := store.eventsSnapshot()
	if len(events) != 1 || attempts["printfailed:uid-fail"] != 1 {
		t.Fatalf("events=%d attempts=%v", len(events), attempts)
	}
	ev := events[0]
	if ev.EventUID != "printfailed:uid-fail" || ev.EventType != domain.EventPrintFailed ||
		ev.ErrorCode != 5 || ev.PrinterName != "P1" || ev.PrinterID <= 0 {
		t.Fatalf("event: %+v", ev)
	}
	if ev.Message == "" || ev.CreatedAt.IsZero() {
		t.Fatalf("event message/created: %+v", ev)
	}
}

func TestOnJobSkipsInvalidUIDOrPrinter(t *testing.T) {
	store := newFakeStore()
	svc, _, emitter := newTestService(t, testConfig(), store)
	svc.OnJob(collector.Job{EventUID: "", PrinterName: "P1", Status: domain.JobStatusCompleted})
	svc.OnJob(collector.Job{EventUID: "u", PrinterName: "  ", Status: domain.JobStatusCompleted})
	if got := len(emitter.jobsSnapshot()); got != 0 {
		t.Fatalf("emitted %d jobs, want 0", got)
	}
	if st := svc.PendingStats(); st.Queued != 0 {
		t.Fatalf("pending queued = %d, want 0", st.Queued)
	}
}

// ---------------------------------------------------------------------------
// Буфер, spill и восстановление БД
// ---------------------------------------------------------------------------

func TestBufferRetrySpillThenDrainOnRecovery(t *testing.T) {
	cfg := testConfig()
	cfg.Resilience.BufferSize = 2
	cfg.Resilience.FlushBatchSize = 2
	cfg.Resilience.SpillFile = filepath.Join(t.TempDir(), "state", "pending.jsonl")
	cfg.Resilience.SpillMaxBytes = 1 << 20

	store := newFakeStore()
	store.setWriteErr(errors.New("БД недоступна"))
	fixed := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	svc, _, _ := newTestService(t, cfg, store, WithClock(func() time.Time { return fixed }))

	for i, uid := range []string{"a", "b", "c"} {
		svc.OnJob(completedJob(uid, "P1", fixed.Add(time.Duration(i)*time.Second)))
	}

	st := svc.PendingStats()
	if st.Queued != 2 || st.Printers != 0 || st.Spilled != 1 || st.Dropped != 0 || st.SpillPendingBytes <= 0 {
		t.Fatalf("pending stats before flush = %+v", st)
	}

	if err := svc.flushAvailable(context.Background()); err == nil {
		t.Fatal("flushAvailable succeeded while DB write fails")
	}
	if svc.DBReady() {
		t.Fatal("DBReady() = true after failed write")
	}
	if recs, _ := store.jobsSnapshot(); len(recs) != 0 {
		t.Fatalf("stored %d jobs while DB down", len(recs))
	}
	if st := svc.PendingStats(); st.Queued != 2 || st.SpillPendingBytes <= 0 {
		t.Fatalf("pending stats after failed flush = %+v", st)
	}

	store.setWriteErr(nil)
	if err := svc.flushAvailable(context.Background()); err != nil {
		t.Fatalf("flushAvailable after recovery: %v", err)
	}
	recs, attempts := store.jobsSnapshot()
	if len(recs) != 3 {
		t.Fatalf("stored jobs = %d, want 3", len(recs))
	}
	wantOrder := []string{"a", "b", "c"}
	for i, rec := range recs {
		if rec.Job.JobUID != wantOrder[i] {
			t.Fatalf("job[%d] = %q, want %q (сначала spill, затем память)", i, rec.Job.JobUID, wantOrder[i])
		}
		if attempts[wantOrder[i]] != 1 {
			t.Fatalf("attempts[%s] = %d, want 1", wantOrder[i], attempts[wantOrder[i]])
		}
	}
	st = svc.PendingStats()
	if st.Queued != 0 || st.SpillPendingBytes != 0 || st.Dropped != 0 {
		t.Fatalf("pending stats after recovery = %+v", st)
	}
	if !svc.DBReady() {
		t.Fatal("DBReady() = false after recovery")
	}
	// Повторный flush не должен ничего дописывать.
	if err := svc.flushAvailable(context.Background()); err != nil {
		t.Fatalf("second flushAvailable: %v", err)
	}
	if _, attempts := store.jobsSnapshot(); len(attempts) != 3 {
		t.Fatalf("unexpected extra writes: %v", attempts)
	}
}

func TestStopSpillsPendingAndRestartDrainsFile(t *testing.T) {
	cfg := testConfig()
	cfg.Resilience.SpillFile = filepath.Join(t.TempDir(), "state", "pending.jsonl")
	cfg.Resilience.SpillMaxBytes = 1 << 20

	store1 := newFakeStore()
	store1.setWriteErr(errors.New("db down"))
	fixed := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	svc1, _, _ := newTestService(t, cfg, store1, WithClock(func() time.Time { return fixed }))
	if err := svc1.Start(context.Background()); err != nil {
		t.Fatalf("svc1.Start: %v", err)
	}
	svc1.OnJob(completedJob("r1", "P1", fixed))
	svc1.OnJob(completedJob("r2", "P1", fixed.Add(time.Second)))
	svc1.Stop()
	if svc1.Running() {
		t.Fatal("svc1.Running() = true after Stop")
	}
	if pending := svc1.pending.spill.Pending(); pending <= 0 {
		t.Fatalf("spill pending after Stop = %d, want > 0", pending)
	}

	store2 := newFakeStore()
	svc2, _, _ := newTestService(t, cfg, store2, WithClock(func() time.Time { return fixed.Add(time.Minute) }))
	if err := svc2.Start(context.Background()); err != nil {
		t.Fatalf("svc2.Start: %v", err)
	}
	waitFor(t, 2*time.Second, "restart spill drain", func() bool {
		recs, _ := store2.jobsSnapshot()
		return len(recs) == 2
	})
	svc2.Stop()
	recs, _ := store2.jobsSnapshot()
	if len(recs) != 2 || recs[0].Job.JobUID != "r1" || recs[1].Job.JobUID != "r2" {
		t.Fatalf("restored jobs = %+v", recs)
	}
	if pending := svc2.pending.spill.Pending(); pending != 0 {
		t.Fatalf("spill pending after drain = %d, want 0", pending)
	}
}

func TestPendingStoreDeduplicatesQueuedUIDs(t *testing.T) {
	store := newPendingStore(10, nil, zerolog.Nop())
	job := completedJob("dup", "P1", time.Now())
	pj := pendingJob{PrinterName: "P1", Job: domain.PrintJob{JobUID: job.EventUID, PrinterName: "P1", Copies: 1, Status: domain.JobStatusCompleted}}
	store.enqueue(pendingRecord{Kind: pendingKindJob, Job: &pj})
	store.enqueue(pendingRecord{Kind: pendingKindJob, Job: &pj})
	ev := pendingEvent{PrinterName: "P1", EventUID: "ev-1", EventType: domain.EventError}
	store.enqueue(pendingRecord{Kind: pendingKindEvent, Event: &ev})
	store.enqueue(pendingRecord{Kind: pendingKindEvent, Event: &ev})
	if st := store.stats(); st.Queued != 2 || st.Dropped != 0 {
		t.Fatalf("stats = %+v, want Queued=2", st)
	}
	batch, last := store.peekBatch(10)
	if len(batch) != 2 || last != 2 {
		t.Fatalf("batch len=%d last=%d", len(batch), last)
	}
	store.dropUpTo(last)
	// После снятия записи с очереди тот же UID можно поставить снова.
	store.enqueue(pendingRecord{Kind: pendingKindJob, Job: &pj})
	if st := store.stats(); st.Queued != 1 {
		t.Fatalf("stats after re-enqueue = %+v", st)
	}
}

func TestPendingStoreCapacityWithoutSpillDropsOldest(t *testing.T) {
	store := newPendingStore(2, nil, zerolog.Nop())
	for _, uid := range []string{"1", "2", "3"} {
		pj := pendingJob{PrinterName: "P1", Job: domain.PrintJob{JobUID: uid, PrinterName: "P1", Copies: 1, Status: domain.JobStatusCompleted}}
		store.enqueue(pendingRecord{Kind: pendingKindJob, Job: &pj})
	}
	st := store.stats()
	if st.Queued != 2 || st.Dropped != 1 || st.Spilled != 0 {
		t.Fatalf("stats = %+v", st)
	}
	batch, _ := store.peekBatch(10)
	if len(batch) != 2 || batch[0].rec.Job.Job.JobUID != "2" || batch[1].rec.Job.Job.JobUID != "3" {
		t.Fatalf("unexpected queue contents: %+v", batch)
	}
}

func TestPrinterSnapshotsCoalesceByLastState(t *testing.T) {
	store := newPendingStore(10, nil, zerolog.Nop())
	for _, status := range []string{domain.StatusOnline, domain.StatusOffline, domain.StatusPaperJam} {
		p := domain.Printer{Name: "P1", CurrentStatus: status}
		store.enqueue(pendingRecord{Kind: pendingKindPrinter, Printer: &p})
	}
	snaps := store.printersSnapshot()
	if len(snaps) != 1 || snaps[0].printer.CurrentStatus != domain.StatusPaperJam {
		t.Fatalf("printer snapshots = %+v", snaps)
	}
	gen := snaps[0].gen
	p2 := domain.Printer{Name: "P1", CurrentStatus: domain.StatusOnline}
	store.enqueue(pendingRecord{Kind: pendingKindPrinter, Printer: &p2})
	store.ackPrinter("P1", gen) // старый ack не должен снять более новый снимок
	if got := store.printersSnapshot(); len(got) != 1 || got[0].printer.CurrentStatus != domain.StatusOnline {
		t.Fatalf("snapshot after stale ack = %+v", got)
	}
}

// ---------------------------------------------------------------------------
// Принтеры, статусы, уведомления
// ---------------------------------------------------------------------------

func printerState(name, status string, at time.Time) collector.PrinterState {
	return collector.PrinterState{
		Name:            name,
		PortName:        "IP_10.0.0.5",
		DriverName:      "Driver",
		IsNetwork:       true,
		IPAddress:       "10.0.0.5",
		Status:          status,
		StatusErrorCode: 0,
		ObservedAt:      at,
	}
}

func TestOnPrinterAntiSpamUntilOnline(t *testing.T) {
	store := newFakeStore()
	svc, notifier, emitter := newTestService(t, testConfig(), store)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	steps := []struct {
		status   string
		errCode  int
		wantNote bool
	}{
		{domain.StatusOnline, 0, false},  // первое наблюдение
		{domain.StatusOffline, 0, true},  // 1: Offline
		{domain.StatusOffline, 0, false}, // повтор той же ошибки
		{domain.StatusError, 7, true},    // 2: другая ошибка
		{domain.StatusOffline, 0, false}, // та же Offline до возврата Online — блок
		{domain.StatusOnline, 0, false},  // возврат в Online снимает блокировку
		{domain.StatusOffline, 0, true},  // 3: снова можно
		{domain.StatusBusy, 0, false},    // Busy не уведомляет
		{domain.StatusUnknown, 0, false}, // Unknown не уведомляет
		{domain.StatusPaperJam, 0, true}, // 4: PaperJam (в т.ч. после Unknown)
	}
	var notes []notification
	for i, step := range steps {
		st := printerState("P1", step.status, now.Add(time.Duration(i+1)*time.Second))
		st.StatusErrorCode = step.errCode
		svc.OnPrinter(st)
		got := drainServiceNotifications(t, svc, notifier)
		if step.wantNote {
			if len(got) != 1 {
				t.Fatalf("step %d (%s): уведомлений %d, want 1", i, step.status, len(got))
			}
			notes = append(notes, got...)
		} else if len(got) != 0 {
			t.Fatalf("step %d (%s): неожиданные уведомления %+v", i, step.status, got)
		}
	}
	if len(notifier.messages()) != 4 {
		t.Fatalf("total notifications = %d, want 4", len(notifier.messages()))
	}
	if notes[0].title != "PrintStat — P1" || notes[1].message == "" {
		t.Fatalf("unexpected notification title/body: %+v", notes)
	}
	if !strings.Contains(notes[0].message, "Offline") || !strings.Contains(notes[1].message, "код 7") || !strings.Contains(notes[3].message, "Замятие") {
		t.Fatalf("unexpected notification messages: %+v", notes)
	}

	// В БД уходят только снимок последнего состояния и события смен статуса.
	if err := svc.flushAvailable(context.Background()); err != nil {
		t.Fatalf("flushAvailable: %v", err)
	}
	printers := store.printersSnapshot()
	p, ok := printers["P1"]
	if !ok || p.CurrentStatus != domain.StatusPaperJam {
		t.Fatalf("stored printer = %+v, ok=%v", p, ok)
	}
	events, _ := store.eventsSnapshot()
	var types []string
	for _, ev := range events {
		types = append(types, ev.EventType)
	}
	wantEvents := []string{domain.EventOffline, domain.EventError, domain.EventOffline, domain.EventOnline, domain.EventOffline, domain.EventPaperJam}
	if len(types) != len(wantEvents) {
		t.Fatalf("event types = %v, want %v", types, wantEvents)
	}
	for i := range wantEvents {
		if types[i] != wantEvents[i] {
			t.Fatalf("event types = %v, want %v", types, wantEvents)
		}
	}
	if events[1].ErrorCode != 7 {
		t.Fatalf("Error event code = %d, want 7", events[1].ErrorCode)
	}
	// PrinterChanged отправляется только при видимых изменениях: одно из
	// десяти наблюдений (повторный Offline без изменений) события не даёт.
	if got := len(emitter.printersSnapshot()); got != len(steps)-1 {
		t.Fatalf("PrinterChanged count = %d, want %d", got, len(steps)-1)
	}
}

func TestServiceSetNotificationsEnabled(t *testing.T) {
	cfg := testConfig()
	cfg.Notifications.Enabled = false
	svc, notifier, _ := newTestService(t, cfg, nil)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	// Уведомления выключены в конфиге: событие Offline не ставится в очередь.
	svc.OnPrinter(printerState("P1", domain.StatusOnline, now))
	svc.OnPrinter(printerState("P1", domain.StatusOffline, now.Add(time.Second)))
	if got := drainServiceNotifications(t, svc, notifier); len(got) != 0 {
		t.Fatalf("при выключенных уведомлениях получено: %+v", got)
	}

	// Включаем на ходу: после возврата в Online новый Offline уведомляет.
	svc.SetNotificationsEnabled(true)
	svc.OnPrinter(printerState("P1", domain.StatusOnline, now.Add(2*time.Second)))
	svc.OnPrinter(printerState("P1", domain.StatusOffline, now.Add(3*time.Second)))
	got := drainServiceNotifications(t, svc, notifier)
	if len(got) != 1 || !strings.Contains(got[0].message, "Offline") {
		t.Fatalf("после включения уведомлений получено: %+v", got)
	}
	notifier.mu.Lock()
	if !notifier.enabled {
		t.Error("fakeNotifier не получил SetEnabled(true)")
	}
	notifier.mu.Unlock()

	// Выключаем на ходу: новые события не уведомляют.
	svc.SetNotificationsEnabled(false)
	svc.OnPrinter(printerState("P1", domain.StatusOnline, now.Add(4*time.Second)))
	svc.OnPrinter(printerState("P1", domain.StatusOffline, now.Add(5*time.Second)))
	if got := drainServiceNotifications(t, svc, notifier); len(got) != 0 {
		t.Fatalf("после выключения уведомлений получено: %+v", got)
	}
	notifier.mu.Lock()
	if notifier.enabled {
		t.Error("fakeNotifier не получил SetEnabled(false)")
	}
	notifier.mu.Unlock()
}

func TestStartEnsuresReadyBeforeLoadingPrinters(t *testing.T) {
	store := newFakeStore()
	store.printers["P1"] = domain.Printer{ID: 1, Name: "P1", CurrentStatus: domain.StatusOnline}
	svc, _, _ := newTestService(t, testConfig(), store)
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer svc.Stop()

	order := store.orderSnapshot()
	if len(order) < 2 || order[0] != "EnsureReady" || order[1] != "ListPrinters" {
		t.Fatalf("порядок инициализации = %v, want [EnsureReady ListPrinters ...]", order)
	}
	if !svc.DBReady() {
		t.Error("DBReady() = false после успешного EnsureReady при старте")
	}
	store.mu.Lock()
	readyCalls := store.ensureReadyCalls
	store.mu.Unlock()
	if readyCalls != 1 {
		t.Errorf("EnsureReady при старте вызван %d раз, want 1", readyCalls)
	}
	svc.stateMu.Lock()
	_, cached := svc.printers["P1"]
	svc.stateMu.Unlock()
	if !cached {
		t.Error("принтер из БД не загружен в кэш при старте")
	}
}

func TestStartContinuesWhenEnsureReadyFails(t *testing.T) {
	store := newFakeStore()
	store.ensureErr = errors.New("db down")
	svc, _, _ := newTestService(t, testConfig(), store)
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start при недоступной БД: %v", err)
	}
	defer svc.Stop()

	order := store.orderSnapshot()
	if len(order) < 2 || order[0] != "EnsureReady" || order[1] != "ListPrinters" {
		t.Fatalf("порядок инициализации = %v, want [EnsureReady ListPrinters ...]", order)
	}
	if svc.DBReady() {
		t.Error("DBReady() = true при ошибке EnsureReady")
	}
}

func TestOnPrinterSeededFromDBDoesNotRenotify(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	store.printers["P1"] = domain.Printer{ID: 7, Name: "P1", CurrentStatus: domain.StatusOffline, StatusErrorCode: 5, CreatedAt: now}
	svc, notifier, _ := newTestService(t, testConfig(), store)
	svc.loadPrinters(context.Background())

	svc.OnPrinter(printerState("P1", domain.StatusOffline, now.Add(time.Second)))
	if got := drainServiceNotifications(t, svc, notifier); len(got) != 0 {
		t.Fatalf("после рестарта повторно отправлено уведомление: %+v", got)
	}
	svc.OnPrinter(printerState("P1", domain.StatusOnline, now.Add(2*time.Second)))
	if got := drainServiceNotifications(t, svc, notifier); len(got) != 0 {
		t.Fatalf("Online не должен уведомлять: %+v", got)
	}
	svc.OnPrinter(printerState("P1", domain.StatusOffline, now.Add(3*time.Second)))
	got := drainServiceNotifications(t, svc, notifier)
	if len(got) != 1 || !strings.Contains(got[0].message, "Offline") {
		t.Fatalf("после возврата Online и нового Offline уведомления = %+v", got)
	}
	if err := svc.flushAvailable(context.Background()); err != nil {
		t.Fatalf("flushAvailable: %v", err)
	}
	if p := store.printersSnapshot()["P1"]; p.ID != 7 || p.CurrentStatus != domain.StatusOffline {
		t.Fatalf("stored printer = %+v", p)
	}
	events, _ := store.eventsSnapshot()
	if len(events) != 2 || events[0].EventType != domain.EventOnline || events[1].EventType != domain.EventOffline {
		t.Fatalf("stored events = %+v", events)
	}
}

func TestOnTonerLowTonerAntiSpamAndPersistence(t *testing.T) {
	cfg := testConfig()
	cfg.Notifications.LowTonerThreshold = 10
	store := newFakeStore()
	svc, notifier, emitter := newTestService(t, cfg, store)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	svc.OnToner(collector.TonerReading{PrinterName: "P1", IPAddress: "10.0.0.9", Level: 50, ObservedAt: now})
	if got := drainServiceNotifications(t, svc, notifier); len(got) != 0 {
		t.Fatalf("50%% toner notified: %+v", got)
	}
	svc.OnToner(collector.TonerReading{PrinterName: "P1", Level: 8, ObservedAt: now.Add(time.Minute)})
	got := drainServiceNotifications(t, svc, notifier)
	if len(got) != 1 || !strings.Contains(got[0].message, "8%") || !strings.Contains(got[0].message, "Низкий уровень тонера") {
		t.Fatalf("low toner notification = %+v", got)
	}
	// Повторное низкое показание не спамит.
	svc.OnToner(collector.TonerReading{PrinterName: "P1", Level: 5, ObservedAt: now.Add(2 * time.Minute)})
	if got := drainServiceNotifications(t, svc, notifier); len(got) != 0 {
		t.Fatalf("repeat low toner notified: %+v", got)
	}
	// Восстановление уровня сбрасывает антиспам.
	svc.OnToner(collector.TonerReading{PrinterName: "P1", Level: 20, ObservedAt: now.Add(3 * time.Minute)})
	if got := drainServiceNotifications(t, svc, notifier); len(got) != 0 {
		t.Fatalf("recovery notified: %+v", got)
	}
	svc.OnToner(collector.TonerReading{PrinterName: "P1", Level: 9, ObservedAt: now.Add(4 * time.Minute)})
	got = drainServiceNotifications(t, svc, notifier)
	if len(got) != 1 || !strings.Contains(got[0].message, "9%") {
		t.Fatalf("second low toner notification = %+v", got)
	}
	// Некорректное показание игнорируется.
	svc.OnToner(collector.TonerReading{PrinterName: "P1", Level: 101, ObservedAt: now.Add(5 * time.Minute)})
	if err := svc.flushAvailable(context.Background()); err != nil {
		t.Fatalf("flushAvailable: %v", err)
	}
	printers := store.printersSnapshot()
	p, ok := printers["P1"]
	if !ok || p.TonerLevel == nil || *p.TonerLevel != 9 || p.IPAddress != "10.0.0.9" {
		t.Fatalf("stored printer = %+v, ok=%v", p, ok)
	}
	last := emitter.printersSnapshot()
	if len(last) == 0 || last[len(last)-1].TonerLevel == nil || *last[len(last)-1].TonerLevel != 9 {
		t.Fatalf("emitted printer changes = %+v", last)
	}
}

func TestLoadedLowTonerDoesNotRenotifyAfterRestart(t *testing.T) {
	store := newFakeStore()
	level := int16(5)
	store.printers["P1"] = domain.Printer{ID: 1, Name: "P1", CurrentStatus: domain.StatusOnline, TonerLevel: &level}
	cfg := testConfig()
	cfg.Notifications.LowTonerThreshold = 10
	svc, notifier, _ := newTestService(t, cfg, store)
	svc.loadPrinters(context.Background())

	svc.OnToner(collector.TonerReading{PrinterName: "P1", Level: 4})
	if got := drainServiceNotifications(t, svc, notifier); len(got) != 0 {
		t.Fatalf("low toner repeated after restart: %+v", got)
	}
	svc.OnToner(collector.TonerReading{PrinterName: "P1", Level: 30})
	svc.OnToner(collector.TonerReading{PrinterName: "P1", Level: 3})
	if got := drainServiceNotifications(t, svc, notifier); len(got) != 1 {
		t.Fatalf("notifications after recovery = %+v", got)
	}
}

func TestNotifyLoopDeliversQueuedNotifications(t *testing.T) {
	store := newFakeStore()
	cfg := testConfig()
	notifier := &fakeNotifier{ch: make(chan notification, 4)}
	svc, err := New(cfg, store, zerolog.Nop(), WithNotifier(notifier))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer svc.Stop()
	svc.OnPrinter(printerState("P1", domain.StatusOffline, time.Now()))
	select {
	case got := <-notifier.ch:
		if !strings.Contains(got.message, "Offline") {
			t.Fatalf("notification = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for notification in notifyLoop")
	}
}

func TestNotificationsDisabledSuppressesToasts(t *testing.T) {
	cfg := testConfig()
	cfg.Notifications.Enabled = false
	svc, notifier, _ := newTestService(t, cfg, newFakeStore())
	svc.OnPrinter(printerState("P1", domain.StatusOffline, time.Now()))
	if got := drainServiceNotifications(t, svc, notifier); len(got) != 0 {
		t.Fatalf("notifications sent while disabled: %+v", got)
	}
}

func TestOnSpoolerStoresLatestAndReset(t *testing.T) {
	svc, _, _ := newTestService(t, testConfig(), newFakeStore())
	svc.OnSpooler(collector.SpoolerUpdate{QueueName: " ", PagesDelta: 1})
	svc.OnSpooler(collector.SpoolerUpdate{QueueName: "P1", PagesDelta: 5, JobsDelta: 1, TotalPagesPrinted: 100, Jobs: 2, ObservedAt: time.Unix(10, 0).UTC()})
	svc.OnSpooler(collector.SpoolerUpdate{QueueName: "P1", PagesDelta: 3, JobsDelta: 1, TotalPagesPrinted: 3, TotalJobsPrinted: 1, Reset: true, ObservedAt: time.Unix(20, 0).UTC()})
	qs := svc.SpoolerQueues()
	if len(qs) != 1 {
		t.Fatalf("queues = %+v", qs)
	}
	q := qs[0]
	if q.QueueName != "P1" || !q.Reset || q.PagesDelta != 3 || q.TotalPagesPrinted != 3 || !q.ObservedAt.Equal(time.Unix(20, 0).UTC()) {
		t.Fatalf("queue = %+v", q)
	}
}

func TestGetPrintersMergesRuntimeAndFallsBackToCache(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	store.printers["P1"] = domain.Printer{ID: 7, Name: "P1", CurrentStatus: domain.StatusOffline, CreatedAt: now}
	store.printers["P2"] = domain.Printer{ID: 8, Name: "P2", CurrentStatus: domain.StatusOnline, CreatedAt: now}
	svc, notifier, _ := newTestService(t, testConfig(), store)
	svc.loadPrinters(context.Background())
	svc.OnPrinter(printerState("P1", domain.StatusOnline, now.Add(time.Second)))
	drainServiceNotifications(t, svc, notifier)

	list, err := svc.GetPrinters(context.Background())
	if err != nil {
		t.Fatalf("GetPrinters: %v", err)
	}
	if len(list) != 2 || list[0].Name != "P1" || list[0].ID != 7 || list[0].CurrentStatus != domain.StatusOnline ||
		list[1].Name != "P2" || list[1].ID != 8 {
		t.Fatalf("merged printers = %+v", list)
	}

	store.setListErr(errors.New("db down"))
	svc.OnPrinter(printerState("P3", domain.StatusBusy, now.Add(2*time.Second)))
	list, err = svc.GetPrinters(context.Background())
	if err != nil {
		t.Fatalf("GetPrinters with DB down and cache: %v", err)
	}
	if len(list) != 3 || list[2].Name != "P3" || list[2].CurrentStatus != domain.StatusBusy {
		t.Fatalf("cached printers = %+v", list)
	}

	emptyStore := newFakeStore()
	emptyStore.setListErr(errors.New("db down"))
	svc2, _, _ := newTestService(t, testConfig(), emptyStore)
	if _, err := svc2.GetPrinters(context.Background()); err == nil {
		t.Fatal("GetPrinters with DB down and empty cache returned nil error")
	}
}

func TestUIDRingWrap(t *testing.T) {
	r := newUIDRing(2)
	if !r.addUnique("a") || !r.addUnique("b") || r.addUnique("a") {
		t.Fatal("initial addUnique sequence failed")
	}
	if !r.addUnique("c") { // вытесняет a
		t.Fatal("c should be new")
	}
	if r.addUnique("c") {
		t.Fatal("c must be duplicate")
	}
	if !r.addUnique("a") { // вытесняет b
		t.Fatal("a should be new after eviction")
	}
	if r.addUnique("c") || !r.addUnique("b") {
		t.Fatal("unexpected ring state after wrap")
	}
	if len(r.set) != 2 || len(r.ring) != 2 {
		t.Fatalf("ring size set=%d ring=%d, want 2", len(r.set), len(r.ring))
	}
}

func TestNewValidatesInputs(t *testing.T) {
	if _, err := New(nil, newFakeStore(), zerolog.Nop()); err == nil {
		t.Fatal("expected error for nil config")
	}
	cfg := testConfig()
	if _, err := New(cfg, nil, zerolog.Nop()); err == nil {
		t.Fatal("expected error for nil store")
	}
	bad := testConfig()
	bad.App.Timezone = "No/Such_Zone"
	if _, err := New(bad, newFakeStore(), zerolog.Nop()); err == nil {
		t.Fatal("expected error for bad timezone")
	}
	bad = testConfig()
	bad.Resilience.BufferSize = 0
	if _, err := New(bad, newFakeStore(), zerolog.Nop()); err == nil {
		t.Fatal("expected error for buffer_size=0")
	}
	bad = testConfig()
	bad.Resilience.SpillFile = "state/x.jsonl"
	bad.Resilience.SpillMaxBytes = 0
	if _, err := New(bad, newFakeStore(), zerolog.Nop()); err == nil {
		t.Fatal("expected error for empty spill max bytes")
	}
	svc, _ := New(testConfig(), newFakeStore(), zerolog.Nop())
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := svc.Start(context.Background()); err == nil {
		t.Fatal("expected error on second Start")
	}
	svc.Stop()
	svc.Stop() // повторный Stop безопасен
}

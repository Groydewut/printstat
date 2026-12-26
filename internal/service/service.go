// Package service — сервисный слой PrintStat: принимает данные от collector,
// ведёт актуальное состояние принтеров, формирует события и уведомления,
// пишет задания/события/снимки в БД через буфер отложенной записи
// (кольцевой буфер в памяти + spill-файл) и отдаёт данные для UI.
package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"

	"printstat/internal/config"
	"printstat/internal/domain"
	"printstat/internal/repository"
)

// Notifier — транспорт desktop-уведомлений (реализация — internal/notifications).
type Notifier interface {
	Notify(title, message string) error
	SetEnabled(enabled bool)
}

// Emitter — получатель push-событий для UI (реализуется app-слоем через Wails Events).
// Вызывается синхронно из горутин сервиса; реализация не должна блокироваться.
type Emitter interface {
	JobAdded(job domain.PrintJob)
	PrinterChanged(printer domain.Printer)
}

// Option настраивает сервис при создании.
type Option func(*Service)

func WithNotifier(n Notifier) Option        { return func(s *Service) { s.notifier = n } }
func WithEmitter(e Emitter) Option          { return func(s *Service) { s.emitter = e } }
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// Service — центральный сервис приложения.
type Service struct {
	cfg      *config.Config
	loc      *time.Location
	store    repository.Store
	log      zerolog.Logger
	notifier Notifier
	emitter  Emitter
	now      func() time.Time

	pending  *pendingStore
	notifyQ  chan notification
	notifyOn map[string]bool
	seenJobs *uidRing

	// stateMu защищает printers, spooler.
	stateMu  sync.Mutex
	printers map[string]*printerRuntime
	spooler  map[string]SpoolerQueue

	ready         atomic.Bool // подключение проверено и БД готова
	notifyEnabled atomic.Bool // уведомления включены (переключается из настроек)

	runMu   sync.Mutex
	running bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// New создаёт сервис. Start запускает фоновые горутины.
func New(cfg *config.Config, store repository.Store, logger zerolog.Logger, opts ...Option) (*Service, error) {
	if cfg == nil {
		return nil, errors.New("service: config is nil")
	}
	if store == nil {
		return nil, errors.New("service: store is nil")
	}
	loc, err := cfg.Location()
	if err != nil {
		return nil, fmt.Errorf("service: app.timezone: %w", err)
	}
	res := cfg.Resilience
	if res.BufferSize < 1 || res.FlushBatchSize < 1 {
		return nil, errors.New("service: resilience buffer_size and flush_batch_size must be >= 1")
	}
	if res.FlushInterval <= 0 || res.RetryMinInterval <= 0 || res.RetryMaxInterval < res.RetryMinInterval {
		return nil, errors.New("service: invalid resilience flush/retry intervals")
	}
	if strings.TrimSpace(res.SpillFile) != "" && res.SpillMaxBytes < 1 {
		return nil, errors.New("service: resilience.spill_max_bytes must be >= 1 when spill_file is set")
	}
	nc := cfg.Notifications
	if nc.Enabled {
		if nc.MinInterval < 0 {
			return nil, errors.New("service: notifications.min_interval must be >= 0")
		}
		if nc.LowTonerThreshold < 0 || nc.LowTonerThreshold > 100 {
			return nil, errors.New("service: notifications.low_toner_threshold must be in 0..100")
		}
		if strings.TrimSpace(nc.AppID) == "" {
			return nil, errors.New("service: notifications.app_id must not be empty when notifications are enabled")
		}
	}

	s := &Service{
		cfg:      cfg,
		loc:      loc,
		store:    store,
		log:      logger.With().Str("component", "service").Logger(),
		now:      time.Now,
		notifyQ:  make(chan notification, 64),
		notifyOn: make(map[string]bool),
		seenJobs: newUIDRing(4096),
		printers: make(map[string]*printerRuntime),
		spooler:  make(map[string]SpoolerQueue),
	}
	for _, o := range opts {
		o(s)
	}
	s.notifyEnabled.Store(nc.Enabled)
	if s.notifier != nil {
		s.notifier.SetEnabled(nc.Enabled)
	}
	for _, st := range cfg.Notifications.NotifyOn {
		if t := strings.TrimSpace(st); t != "" {
			s.notifyOn[t] = true
		}
	}
	var spill *spillFile
	if strings.TrimSpace(res.SpillFile) != "" {
		spill = newSpillFile(res.SpillFile, res.SpillMaxBytes)
	}
	s.pending = newPendingStore(res.BufferSize, spill, s.log)
	return s, nil
}

// Start запускает фоновые горутины: дозапись в БД и отправку уведомлений.
// Сначала best-effort проверяет готовность хранилища (для SQLite это создаёт
// схему/миграции в новом файле) и загружает принтеров из БД, чтобы переходы
// статусов после рестарта определялись относительно сохранённого состояния;
// недоступность БД старту не мешает — запись повторится по таймеру.
func (s *Service) Start(ctx context.Context) error {
	s.runMu.Lock()
	if s.running {
		s.runMu.Unlock()
		return errors.New("service: already running")
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.running = true
	s.runMu.Unlock()

	if err := s.ensureReady(ctx); err != nil {
		s.log.Warn().Err(err).Msg("service: хранилище пока недоступно при старте (запись повторится по таймеру)")
	} else {
		s.ready.Store(true)
		s.log.Info().Str("driver", s.cfg.Database.DriverName()).Msg("service: хранилище готово к записи")
	}
	s.loadPrinters(ctx)

	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		s.flushLoop(runCtx)
	}()
	go func() {
		defer s.wg.Done()
		s.notifyLoop(runCtx)
	}()
	s.log.Info().Msg("service: started")
	return nil
}

// Stop останавливает горутины, делает короткую финальную попытку дозаписи
// и переливает несохранённые записи в spill-файл (если он настроен).
// Повторный вызов и вызов до Start безопасны.
func (s *Service) Stop() {
	s.runMu.Lock()
	if !s.running {
		s.runMu.Unlock()
		return
	}
	cancel := s.cancel
	s.running = false
	s.cancel = nil
	s.runMu.Unlock()

	cancel()
	s.wg.Wait()

	fctx, fcancel := context.WithTimeout(context.Background(), 3*time.Second)
	err := s.flushAvailable(fctx)
	fcancel()
	if err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		s.log.Debug().Err(err).Msg("service: финальная дозапись не удалась")
	}
	if spilled, dropped := s.pending.spillAll(); spilled > 0 || dropped > 0 {
		s.log.Info().Int("spilled", spilled).Int("dropped", dropped).
			Msg("service: несохранённые записи перелиты в spill-файл")
	}
	s.log.Info().Msg("service: stopped")
}

// Running сообщает, запущены ли фоновые горутины сервиса.
func (s *Service) Running() bool {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	return s.running
}

// ensureReady ограничивает проверку/миграцию БД при старте, чтобы
// недоступный сервер не задерживал открытие окна.
func (s *Service) ensureReady(ctx context.Context) error {
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return s.store.EnsureReady(rctx)
}

// loadPrinters загружает принтеров из БД в кэш состояния (best effort).
func (s *Service) loadPrinters(ctx context.Context) {
	lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := s.store.ListPrinters(lctx)
	if err != nil {
		s.log.Warn().Err(err).Msg("service: не удалось загрузить принтеры из БД при старте (продолжаем без кэша)")
		return
	}
	s.stateMu.Lock()
	for _, p := range rows {
		if _, exists := s.printers[p.Name]; exists {
			continue
		}
		s.printers[p.Name] = s.newRuntimeFromDB(p)
	}
	s.stateMu.Unlock()
	s.log.Debug().Int("printers", len(rows)).Msg("service: кэш принтеров загружен из БД")
}

// flushLoop периодически дозаписывает отложенные данные в БД.
// При ошибках переходит на экспоненциальную задержку retry_min..retry_max,
// при успехе возвращается к flush_interval.
func (s *Service) flushLoop(ctx context.Context) {
	res := s.cfg.Resilience
	backoff := res.RetryMinInterval
	var lastWarn time.Time
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		err := s.flushAvailable(ctx)
		if ctx.Err() != nil {
			return
		}
		var wait time.Duration
		if err != nil {
			wait = backoff
			backoff = min(backoff*2, res.RetryMaxInterval)
			if lastWarn.IsZero() || time.Since(lastWarn) >= time.Minute {
				lastWarn = time.Now()
				s.log.Warn().Err(err).Dur("retry_in", wait).
					Msg("service: запись отложенных данных не удалась, повтор по таймеру")
			}
		} else {
			backoff = res.RetryMinInterval
			wait = res.FlushInterval
		}
		timer.Reset(wait)
	}
}

// flushAvailable проверяет готовность БД и вычитывает всё, что можно записать:
// сначала spill-файл (самые старые записи), затем очередь в памяти, затем
// последние снимки принтеров. При ошибке БД возвращает её; уже записанное
// снимается с очереди, поэтому повторная попытка не теряет и не дублирует
// данные (повторные вставки идемпотентны по job_uid/event_uid).
func (s *Service) flushAvailable(ctx context.Context) error {
	if !s.ready.Load() {
		if err := s.store.EnsureReady(ctx); err != nil {
			return err
		}
		s.ready.Store(true)
		s.log.Info().Str("driver", s.cfg.Database.DriverName()).Msg("service: хранилище готово к записи")
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		spill := s.pending.spill
		if spill != nil && spill.Pending() > 0 {
			recs, consumed, err := spill.PeekBatch(s.cfg.Resilience.FlushBatchSize)
			if err != nil {
				return err
			}
			if consumed > 0 {
				if len(recs) > 0 {
					if err := s.writeBatch(ctx, recs); err != nil {
						s.markNotReady(err)
						return err
					}
				}
				if err := spill.Commit(consumed); err != nil {
					return err
				}
				continue
			}
		}

		batch, lastSeq := s.pending.peekBatch(s.cfg.Resilience.FlushBatchSize)
		if len(batch) > 0 {
			recs := make([]pendingRecord, len(batch))
			for i := range batch {
				recs[i] = batch[i].rec
			}
			if err := s.writeBatch(ctx, recs); err != nil {
				s.markNotReady(err)
				return err
			}
			s.pending.dropUpTo(lastSeq)
			continue
		}

		snaps := s.pending.printersSnapshot()
		if len(snaps) > 0 {
			for _, snap := range snaps {
				if err := ctx.Err(); err != nil {
					return err
				}
				saved, err := s.store.SavePrinter(ctx, snap.printer)
				if err != nil {
					s.markNotReady(err)
					return err
				}
				s.pending.ackPrinter(snap.printer.Name, snap.gen)
				s.applySavedPrinter(saved)
			}
			continue
		}
		return nil
	}
}

func (s *Service) markNotReady(err error) {
	if s.ready.Swap(false) {
		s.log.Warn().Err(err).Msg("service: связь с БД потеряна; данные буферизуются")
	}
}

// writeBatch записывает смешанную пачку отложенных записей.
func (s *Service) writeBatch(ctx context.Context, recs []pendingRecord) error {
	if len(recs) == 0 {
		return nil
	}
	var jobs []pendingJob
	var events []pendingEvent
	var printers []domain.Printer
	for _, rec := range recs {
		switch rec.Kind {
		case pendingKindJob:
			if rec.Job != nil {
				jobs = append(jobs, *rec.Job)
			}
		case pendingKindEvent:
			if rec.Event != nil {
				events = append(events, *rec.Event)
			}
		case pendingKindPrinter:
			if rec.Printer != nil {
				printers = append(printers, *rec.Printer)
			}
		}
	}
	if err := s.flushJobs(ctx, jobs); err != nil {
		return err
	}
	if err := s.flushEvents(ctx, events); err != nil {
		return err
	}
	for _, p := range printers {
		saved, err := s.store.SavePrinter(ctx, p)
		if err != nil {
			return err
		}
		s.applySavedPrinter(saved)
	}
	return nil
}

// flushJobs резолвит принтеры по имени и пишет задания одной транзакцией.
func (s *Service) flushJobs(ctx context.Context, jobs []pendingJob) error {
	if len(jobs) == 0 {
		return nil
	}
	ids := make(map[string]int)
	recs := make([]repository.JobRecord, 0, len(jobs))
	for _, pj := range jobs {
		name := strings.TrimSpace(pj.PrinterName)
		job := pj.Job
		job.JobUID = strings.TrimSpace(job.JobUID)
		if name == "" || job.JobUID == "" {
			continue
		}
		id, ok := ids[name]
		if !ok {
			pr, err := s.store.EnsurePrinter(ctx, name)
			if err != nil {
				return fmt.Errorf("service: ensure printer %q: %w", name, err)
			}
			id = pr.ID
			ids[name] = id
		}
		job.PrinterID = id
		job.PrinterName = name
		job.PrintedAt = job.PrintedAt.UTC()
		if job.Pages < 0 {
			job.Pages = 0
		}
		if job.Copies < 1 {
			job.Copies = 1
		}
		if job.SizeBytes < 0 {
			job.SizeBytes = 0
		}
		if job.Status == "" {
			job.Status = domain.JobStatusCompleted
		}
		if job.DurationMs != nil && *job.DurationMs < 0 {
			job.DurationMs = nil
		}
		if job.SpoolJobID != nil && *job.SpoolJobID <= 0 {
			job.SpoolJobID = nil
		}
		statDate := pj.StatDate
		if statDate.IsZero() {
			statDate = localCivilDate(job.PrintedAt, s.loc)
		}
		recs = append(recs, repository.JobRecord{Job: job, StatDate: statDate})
	}
	if len(recs) == 0 {
		return nil
	}
	_, err := s.store.RecordJobs(ctx, recs)
	return err
}

// flushEvents резолвит принтеры по имени и пишет события одной транзакцией.
func (s *Service) flushEvents(ctx context.Context, events []pendingEvent) error {
	if len(events) == 0 {
		return nil
	}
	ids := make(map[string]int)
	recs := make([]domain.PrinterEvent, 0, len(events))
	for _, pe := range events {
		name := strings.TrimSpace(pe.PrinterName)
		evType := strings.TrimSpace(pe.EventType)
		if name == "" || evType == "" {
			continue
		}
		id, ok := ids[name]
		if !ok {
			pr, err := s.store.EnsurePrinter(ctx, name)
			if err != nil {
				return fmt.Errorf("service: ensure printer %q: %w", name, err)
			}
			id = pr.ID
			ids[name] = id
		}
		recs = append(recs, domain.PrinterEvent{
			EventUID:    strings.TrimSpace(pe.EventUID),
			PrinterID:   id,
			PrinterName: name,
			EventType:   evType,
			ErrorCode:   max(pe.ErrorCode, 0),
			Message:     pe.Message,
			CreatedAt:   pe.CreatedAt.UTC(),
		})
	}
	if len(recs) == 0 {
		return nil
	}
	_, err := s.store.RecordEvents(ctx, recs)
	return err
}

// localCivilDate возвращает гражданскую дату момента t в поясе loc
// как полночь UTC (Y/M/D — локальные для loc).
func localCivilDate(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// SetNotificationsEnabled включает или выключает desktop-уведомления
// без перезапуска сервиса. Потокобезопасен.
func (s *Service) SetNotificationsEnabled(enabled bool) {
	s.notifyEnabled.Store(enabled)
	if s.notifier != nil {
		s.notifier.SetEnabled(enabled)
	}
	s.log.Info().Bool("enabled", enabled).Msg("service: уведомления переключены")
}

// PendingStats — диагностика буфера отложенной записи.
func (s *Service) PendingStats() PendingStats {
	return s.pending.stats()
}

// DBReady сообщает, подтверждена ли готовность БД текущим циклом записи.
func (s *Service) DBReady() bool {
	return s.ready.Load()
}

// uidRing — ограниченное кольцо недавно обработанных job_uid для быстрой
// дедупликации повторно доставленных событий (окончательная дедупликация —
// UNIQUE(job_uid) в БД).
type uidRing struct {
	mu    sync.Mutex
	size  int
	set   map[string]struct{}
	ring  []string // фиксированное кольцо размера size
	next  int
	count int
}

func newUIDRing(size int) *uidRing {
	if size < 1 {
		size = 1
	}
	return &uidRing{
		size: size,
		set:  make(map[string]struct{}, size),
		ring: make([]string, size),
	}
}

// addUnique добавляет uid; возвращает false, если он уже был в кольце.
func (r *uidRing) addUnique(uid string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.set[uid]; ok {
		return false
	}
	if r.count == r.size {
		delete(r.set, r.ring[r.next])
	} else {
		r.count++
	}
	r.ring[r.next] = uid
	r.next = (r.next + 1) % r.size
	r.set[uid] = struct{}{}
	return true
}

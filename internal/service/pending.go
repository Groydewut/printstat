package service

import (
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"printstat/internal/domain"
)

const (
	pendingKindJob     = "job"
	pendingKindEvent   = "event"
	pendingKindPrinter = "printer"
)

// pendingRecord — единица отложенной записи в БД (в памяти или в
// spill-файле). Для принтеров в памяти хранится только последний снимок.
type pendingRecord struct {
	Kind    string          `json:"kind"`
	Job     *pendingJob     `json:"job,omitempty"`
	Event   *pendingEvent   `json:"event,omitempty"`
	Printer *domain.Printer `json:"printer,omitempty"`
}

type pendingJob struct {
	PrinterName string          `json:"printer_name"`
	Job         domain.PrintJob `json:"job"`
	StatDate    time.Time       `json:"stat_date"` // локальная дата (полночь UTC с Y/M/D приложения)
}

type pendingEvent struct {
	PrinterName string    `json:"printer_name"`
	EventUID    string    `json:"event_uid,omitempty"`
	EventType   string    `json:"event_type"`
	ErrorCode   int       `json:"error_code"`
	Message     string    `json:"message"`
	CreatedAt   time.Time `json:"created_at"`
}

// PendingStats — диагностика буфера отложенных записей.
type PendingStats struct {
	Queued            int   // заданий и событий в памяти
	Printers          int   // принтеров в отложенных снимках
	Spilled           int64 // записей вытеснено в spill-файл за время работы
	Dropped           int64 // записей потеряно (нет spill-файла/ошибка записи/переполнение spill)
	SpillPendingBytes int64 // необработанный объём spill-файла
}

type queuedRecord struct {
	rec pendingRecord
	seq uint64
}

type pendingPrinter struct {
	printer domain.Printer
	gen     uint64
}

// pendingStore — буфер отложенной записи в БД.
//
//   - задания и события лежат в FIFO-очереди (не более capacity; при
//     переполнении самые старые вытесняются в spill-файл либо отбрасываются);
//   - снимки состояния принтеров коалесцируются по имени (хранится последний);
//   - чтение для записи в БД идёт через peekBatch + dropUpTo(seq), поэтому
//     неудачная попытка ничего не теряет, а вытеснение старых записей в
//     spill-файл во время записи не приводит к удалению чужих записей.
type pendingStore struct {
	mu       sync.Mutex
	capacity int
	items    []queuedRecord
	keys     map[string]struct{} // ключи job_uid/event_uid записей в очереди (дедупликация)
	printers map[string]pendingPrinter
	nextSeq  uint64
	nextGen  uint64

	spill   *spillFile
	log     zerolog.Logger
	spilled int64
	dropped int64
}

// pendingKey возвращает ключ дедупликации ожидающей записи по job_uid/event_uid.
func pendingKey(rec pendingRecord) string {
	switch rec.Kind {
	case pendingKindJob:
		if rec.Job != nil {
			if uid := strings.TrimSpace(rec.Job.Job.JobUID); uid != "" {
				return "job:" + uid
			}
		}
	case pendingKindEvent:
		if rec.Event != nil {
			if uid := strings.TrimSpace(rec.Event.EventUID); uid != "" {
				return "event:" + uid
			}
		}
	}
	return ""
}

func newPendingStore(capacity int, spill *spillFile, log zerolog.Logger) *pendingStore {
	if capacity < 1 {
		capacity = 1
	}
	return &pendingStore{
		capacity: capacity,
		keys:     make(map[string]struct{}),
		printers: make(map[string]pendingPrinter),
		spill:    spill,
		log:      log.With().Str("component", "pending").Logger(),
	}
}

func (s *pendingStore) enqueue(rec pendingRecord) {
	switch rec.Kind {
	case pendingKindPrinter:
		if rec.Printer == nil || rec.Printer.Name == "" {
			return
		}
		s.mu.Lock()
		s.nextGen++
		s.printers[rec.Printer.Name] = pendingPrinter{printer: *rec.Printer, gen: s.nextGen}
		s.mu.Unlock()
	case pendingKindJob, pendingKindEvent:
		key := pendingKey(rec)
		s.mu.Lock()
		defer s.mu.Unlock()
		if key != "" {
			if _, dup := s.keys[key]; dup {
				return
			}
		}
		s.nextSeq++
		s.items = append(s.items, queuedRecord{rec: rec, seq: s.nextSeq})
		if key != "" {
			s.keys[key] = struct{}{}
		}
		for len(s.items) > s.capacity {
			oldest := s.items[0]
			s.items = s.items[1:]
			s.evictLocked(oldest.rec)
		}
		if cap(s.items) > 2*len(s.items)+128 {
			s.items = append([]queuedRecord(nil), s.items...)
		}
	}
}

// evictLocked вытесняет самую старую запись из переполненного буфера.
func (s *pendingStore) evictLocked(rec pendingRecord) {
	if key := pendingKey(rec); key != "" {
		delete(s.keys, key)
	}
	if s.spill == nil {
		s.dropped++
		if s.dropped == 1 || s.dropped%1000 == 0 {
			s.log.Warn().Int64("dropped_total", s.dropped).
				Msg("service: буфер переполнен, spill-файл не настроен — старые записи отбрасываются")
		}
		return
	}
	trimmed, err := s.spill.Append(rec)
	if err != nil {
		s.dropped++
		s.log.Warn().Err(err).Msg("service: ошибка записи в spill-файл — запись отброшена")
		return
	}
	s.spilled++
	s.dropped += int64(trimmed)
	if s.spilled == 1 || s.spilled%1000 == 0 || trimmed > 0 {
		s.log.Warn().Int64("spilled_total", s.spilled).Int64("dropped_total", s.dropped).
			Msg("service: буфер переполнен, старые записи вытесняются в spill-файл")
	}
}

// peekBatch возвращает копию первых limit записей (задания/события) и seq
// последней из них. Записи не удаляются до успешной записи в БД (dropUpTo).
func (s *pendingStore) peekBatch(limit int) (batch []queuedRecord, lastSeq uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || len(s.items) == 0 {
		return nil, 0
	}
	n := min(limit, len(s.items))
	batch = make([]queuedRecord, n)
	copy(batch, s.items[:n])
	return batch, batch[n-1].seq
}

// dropUpTo удаляет из головы очереди обработанные записи (seq <= lastSeq).
// Если часть из них уже была вытеснена в spill-файл, удаляются только
// оставшиеся; записи с большим seq не трогаются.
func (s *pendingStore) dropUpTo(lastSeq uint64) {
	if lastSeq == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for n < len(s.items) && s.items[n].seq <= lastSeq {
		n++
	}
	if n == 0 {
		return
	}
	for i := 0; i < n; i++ {
		if key := pendingKey(s.items[i].rec); key != "" {
			delete(s.keys, key)
		}
	}
	s.items = s.items[n:]
	if len(s.items) == 0 {
		s.items = nil
	} else if cap(s.items) > 2*len(s.items)+128 {
		s.items = append([]queuedRecord(nil), s.items...)
	}
}

// printersSnapshot возвращает отсортированный снимок последних состояний
// принтеров для записи в БД.
func (s *pendingStore) printersSnapshot() []pendingPrinter {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.printers) == 0 {
		return nil
	}
	names := make([]string, 0, len(s.printers))
	for name := range s.printers {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]pendingPrinter, 0, len(names))
	for _, name := range names {
		out = append(out, s.printers[name])
	}
	return out
}

// ackPrinter снимает снимок принтера, если за время записи его не обновили.
func (s *pendingStore) ackPrinter(name string, gen uint64) {
	s.mu.Lock()
	if cur, ok := s.printers[name]; ok && cur.gen == gen {
		delete(s.printers, name)
	}
	s.mu.Unlock()
}

// spillAll выгружает всё оставшееся в spill-файл (graceful shutdown).
// Возвращает количество выгруженных и потерянных записей.
func (s *pendingStore) spillAll() (spilled, dropped int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.items) == 0 && len(s.printers) == 0 {
		return 0, 0
	}
	recs := make([]pendingRecord, 0, len(s.items)+len(s.printers))
	for _, q := range s.items {
		recs = append(recs, q.rec)
	}
	names := make([]string, 0, len(s.printers))
	for name := range s.printers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		p := s.printers[name].printer
		recs = append(recs, pendingRecord{Kind: pendingKindPrinter, Printer: &p})
	}
	s.items = nil
	s.keys = make(map[string]struct{})
	s.printers = make(map[string]pendingPrinter)
	if s.spill == nil {
		s.dropped += int64(len(recs))
		return 0, len(recs)
	}
	for _, rec := range recs {
		trimmed, err := s.spill.Append(rec)
		if err != nil {
			s.dropped++
			dropped++
			s.log.Warn().Err(err).Msg("service: не удалось сохранить запись в spill-файл")
			continue
		}
		spilled++
		s.spilled++
		if trimmed > 0 {
			s.dropped += int64(trimmed)
			dropped += trimmed
		}
	}
	return spilled, dropped
}

func (s *pendingStore) stats() PendingStats {
	s.mu.Lock()
	st := PendingStats{
		Queued:   len(s.items),
		Printers: len(s.printers),
		Spilled:  s.spilled,
		Dropped:  s.dropped,
	}
	s.mu.Unlock()
	if s.spill != nil {
		st.SpillPendingBytes = s.spill.Pending()
	}
	return st
}

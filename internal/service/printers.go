package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"printstat/internal/collector"
	"printstat/internal/domain"
)

// SpoolerQueue — последнее наблюдение счётчиков очереди спулера.
type SpoolerQueue struct {
	QueueName         string
	PagesDelta        int64
	JobsDelta         int64
	TotalPagesPrinted int64
	TotalJobsPrinted  int64
	Jobs              int64
	JobsSpooling      int64
	JobErrors         int64
	Reset             bool
	ObservedAt        time.Time
}

// notification — элемент очереди desktop-уведомлений.
type notification struct {
	title   string
	message string
}

// printerRuntime — актуальное состояние принтера и состояние антиспама.
// Все поля защищены Service.stateMu.
type printerRuntime struct {
	printer          domain.Printer
	notified         map[string]bool // проблемные статусы, уже показанные с последнего Online
	lowTonerNotified bool            // LowToner по SNMP уже показан до восстановления уровня
}

func clonePrinter(p domain.Printer) domain.Printer {
	out := p
	if p.TonerLevel != nil {
		v := *p.TonerLevel
		out.TonerLevel = &v
	}
	if p.LastSeenAt != nil {
		t := *p.LastSeenAt
		out.LastSeenAt = &t
	}
	return out
}

func tonerValue(p *int16) int {
	if p == nil {
		return -1
	}
	return int(*p)
}

func tonerEqual(a, b *int16) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func printerVisiblyChanged(old, cur domain.Printer) bool {
	return old.PortName != cur.PortName ||
		old.DriverName != cur.DriverName ||
		old.IsNetwork != cur.IsNetwork ||
		old.IPAddress != cur.IPAddress ||
		old.IsDefault != cur.IsDefault ||
		old.CurrentStatus != cur.CurrentStatus ||
		old.StatusErrorCode != cur.StatusErrorCode ||
		!tonerEqual(old.TonerLevel, cur.TonerLevel)
}

func (s *Service) notificationsEnabled() bool {
	return s.notifyEnabled.Load() && s.notifier != nil
}

func eventTypeForStatus(status string) (string, bool) {
	switch status {
	case domain.StatusOnline:
		return domain.EventOnline, true
	case domain.StatusOffline:
		return domain.EventOffline, true
	case domain.StatusError:
		return domain.EventError, true
	case domain.StatusPaperJam:
		return domain.EventPaperJam, true
	case domain.StatusLowToner:
		return domain.EventLowToner, true
	default:
		return "", false
	}
}

func statusEventMessage(status string, errorCode int) string {
	switch status {
	case domain.StatusOnline:
		return "Принтер снова в сети (Online)"
	case domain.StatusOffline:
		return "Принтер недоступен (Offline)"
	case domain.StatusPaperJam:
		return "Замятие бумаги (PaperJam)"
	case domain.StatusError:
		if errorCode > 0 {
			return fmt.Sprintf("Ошибка принтера (Error, код %d)", errorCode)
		}
		return "Ошибка принтера (Error)"
	case domain.StatusLowToner:
		return "Низкий уровень тонера (LowToner)"
	default:
		return "Статус принтера: " + status
	}
}

func statusNotification(printerName, status string, errorCode int) notification {
	msg := statusEventMessage(status, errorCode)
	if status == domain.StatusError {
		msg = "Ошибка принтера"
		if errorCode > 0 {
			msg = fmt.Sprintf("Ошибка принтера (код %d)", errorCode)
		}
	}
	return notification{
		title:   "PrintStat — " + printerName,
		message: msg,
	}
}

func (s *Service) queueNotification(n notification) {
	if !s.notificationsEnabled() || strings.TrimSpace(n.message) == "" {
		return
	}
	select {
	case s.notifyQ <- n:
	default:
		s.log.Warn().Str("title", n.title).Msg("service: очередь уведомлений переполнена — уведомление отброшено")
	}
}

func (s *Service) notifyLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case n := <-s.notifyQ:
			if s.notifier == nil || n.message == "" {
				continue
			}
			if err := s.notifier.Notify(n.title, n.message); err != nil {
				s.log.Warn().Err(err).Str("title", n.title).Msg("service: не удалось показать уведомление")
			}
		}
	}
}

// OnPrinter реализует collector.Sink: обновляет актуальное состояние
// принтера, формирует событие смены статуса и уведомление с антиспамом,
// ставит снимок в очередь записи в БД и push-событие для UI.
//
// Антиспам: уведомление о проблемном статусе (Offline/PaperJam/Error/LowToner)
// отправляется один раз; повтор о той же ошибке блокируется до возврата
// принтера в Online (в том числе при чередовании ошибок до Online).
func (s *Service) OnPrinter(state collector.PrinterState) {
	name := strings.TrimSpace(state.Name)
	if name == "" {
		return
	}
	observed := state.ObservedAt
	if observed.IsZero() {
		observed = s.now()
	}
	observed = observed.UTC()
	now := s.now().UTC()

	status := strings.TrimSpace(state.Status)
	if !domain.ValidPrinterStatus(status) {
		status = domain.StatusUnknown
	}
	errCode := max(state.StatusErrorCode, 0)
	var newToner *int16
	if state.TonerLevel != nil && *state.TonerLevel >= 0 && *state.TonerLevel <= 100 {
		v := *state.TonerLevel
		newToner = &v
	}

	var (
		note *notification
		ev   *pendingEvent
		emit bool
		out  domain.Printer
	)

	s.stateMu.Lock()
	rt, existed := s.printers[name]
	if !existed {
		rt = &printerRuntime{
			printer: domain.Printer{
				Name:      name,
				CreatedAt: now,
				UpdatedAt: now,
			},
			notified: make(map[string]bool),
		}
		s.printers[name] = rt
	}
	old := clonePrinter(rt.printer)
	oldStatus := old.CurrentStatus

	p := clonePrinter(rt.printer)
	p.Name = name
	p.PortName = strings.TrimSpace(state.PortName)
	p.DriverName = strings.TrimSpace(state.DriverName)
	p.IsNetwork = state.IsNetwork
	p.IPAddress = strings.TrimSpace(state.IPAddress)
	p.IsDefault = state.IsDefault
	p.CurrentStatus = status
	p.StatusErrorCode = errCode
	if newToner != nil {
		p.TonerLevel = newToner
	}
	p.LastSeenAt = &observed
	p.UpdatedAt = now
	rt.printer = clonePrinter(p)

	emit = printerVisiblyChanged(old, p)
	if p.CurrentStatus == domain.StatusOnline {
		// Возврат в Online разрешает повторные уведомления о тех же ошибках.
		clear(rt.notified)
	}
	if oldStatus != "" && oldStatus != p.CurrentStatus {
		if t, ok := eventTypeForStatus(p.CurrentStatus); ok {
			ev = &pendingEvent{
				PrinterName: name,
				EventUID:    fmt.Sprintf("status:%s:%s:%d", name, p.CurrentStatus, observed.UnixNano()),
				EventType:   t,
				ErrorCode:   p.StatusErrorCode,
				Message:     statusEventMessage(p.CurrentStatus, p.StatusErrorCode),
				CreatedAt:   observed,
			}
		}
	}
	if p.CurrentStatus != domain.StatusOnline && s.notifyOn[p.CurrentStatus] && !rt.notified[p.CurrentStatus] {
		if s.notificationsEnabled() {
			n := statusNotification(name, p.CurrentStatus, p.StatusErrorCode)
			note = &n
		}
		// Флаг выставляется и при выключенных уведомлениях, чтобы не
		// накапливать «новые» ошибки, пока уведомления отключены.
		rt.notified[p.CurrentStatus] = true
	}

	snapshot := clonePrinter(rt.printer)
	s.pending.enqueue(pendingRecord{Kind: pendingKindPrinter, Printer: &snapshot})
	s.stateMu.Unlock()

	if ev != nil {
		s.pending.enqueue(pendingRecord{Kind: pendingKindEvent, Event: ev})
	}
	if note != nil {
		s.queueNotification(*note)
	}
	if emit && s.emitter != nil {
		out = clonePrinter(snapshot)
		s.emitter.PrinterChanged(out)
	}
}

// OnToner реализует collector.Sink: обновляет уровень тонера/чернил (SNMP),
// сохраняет снимок принтера и уведомляет о низком уровне с антиспамом до
// восстановления уровня выше порога.
func (s *Service) OnToner(reading collector.TonerReading) {
	name := strings.TrimSpace(reading.PrinterName)
	if name == "" {
		return
	}
	if reading.Level < 0 || reading.Level > 100 {
		s.log.Warn().Str("printer", name).Int("level", int(reading.Level)).
			Msg("service: некорректный уровень тонера — показание пропущено")
		return
	}
	observed := reading.ObservedAt
	if observed.IsZero() {
		observed = s.now()
	}
	observed = observed.UTC()
	now := s.now().UTC()
	ip := strings.TrimSpace(reading.IPAddress)

	var (
		note *notification
		emit bool
		out  domain.Printer
	)

	s.stateMu.Lock()
	rt, existed := s.printers[name]
	if !existed {
		rt = &printerRuntime{
			printer: domain.Printer{
				Name:          name,
				IPAddress:     ip,
				CurrentStatus: domain.StatusUnknown,
				CreatedAt:     now,
				UpdatedAt:     now,
			},
			notified: make(map[string]bool),
		}
		s.printers[name] = rt
	}
	old := clonePrinter(rt.printer)
	p := clonePrinter(rt.printer)
	if p.IPAddress == "" && ip != "" {
		p.IPAddress = ip
	}
	if tonerValue(p.TonerLevel) != int(reading.Level) {
		v := reading.Level
		p.TonerLevel = &v
	}
	if p.LastSeenAt == nil || observed.After(*p.LastSeenAt) {
		ls := observed
		p.LastSeenAt = &ls
	}
	p.UpdatedAt = now
	rt.printer = clonePrinter(p)
	emit = printerVisiblyChanged(old, p)

	threshold := s.cfg.Notifications.LowTonerThreshold
	if int(reading.Level) > threshold {
		rt.lowTonerNotified = false
	}
	if int(reading.Level) <= threshold && s.notifyOn[domain.StatusLowToner] && !rt.lowTonerNotified {
		rt.lowTonerNotified = true
		if s.notificationsEnabled() {
			note = &notification{
				title:   "PrintStat — " + name,
				message: fmt.Sprintf("Низкий уровень тонера: %d%% (порог %d%%)", reading.Level, threshold),
			}
		}
	}

	snapshot := clonePrinter(rt.printer)
	s.pending.enqueue(pendingRecord{Kind: pendingKindPrinter, Printer: &snapshot})
	s.stateMu.Unlock()

	if note != nil {
		s.queueNotification(*note)
	}
	if emit && s.emitter != nil {
		out = clonePrinter(snapshot)
		s.emitter.PrinterChanged(out)
	}
}

// OnSpooler реализует collector.Sink: хранит последние счётчики очередей
// спулера для диагностики/UI. Учёт страниц ведётся по событиям печати,
// поэтому здесь только коалесцируется последний снимок по имени очереди.
func (s *Service) OnSpooler(u collector.SpoolerUpdate) {
	name := strings.TrimSpace(u.QueueName)
	if name == "" {
		return
	}
	q := SpoolerQueue{
		QueueName:         name,
		PagesDelta:        max(u.PagesDelta, 0),
		JobsDelta:         max(u.JobsDelta, 0),
		TotalPagesPrinted: max(u.TotalPagesPrinted, 0),
		TotalJobsPrinted:  max(u.TotalJobsPrinted, 0),
		Jobs:              max(u.Jobs, 0),
		JobsSpooling:      max(u.JobsSpooling, 0),
		JobErrors:         max(u.JobErrors, 0),
		Reset:             u.Reset,
		ObservedAt:        u.ObservedAt.UTC(),
	}
	s.stateMu.Lock()
	if len(s.spooler) >= 1024 {
		if _, ok := s.spooler[name]; !ok {
			s.stateMu.Unlock()
			return
		}
	}
	s.spooler[name] = q
	s.stateMu.Unlock()
	if u.Reset {
		s.log.Info().Str("queue", name).Msg("service: счётчики очереди спулера сброшены (перезапуск спулера/очереди)")
	}
}

// SpoolerQueues возвращает последние наблюдения очередей спулера.
func (s *Service) SpoolerQueues() []SpoolerQueue {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	out := make([]SpoolerQueue, 0, len(s.spooler))
	for _, q := range s.spooler {
		out = append(out, q)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].QueueName < out[j].QueueName })
	return out
}

// applySavedPrinter переносит в кэш метаданные, присвоенные БД (ID, время
// создания/обновления), не затирая более свежее состояние из WMI/SNMP.
func (s *Service) applySavedPrinter(saved domain.Printer) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	rt, ok := s.printers[saved.Name]
	if !ok {
		return
	}
	if saved.ID > 0 {
		rt.printer.ID = saved.ID
	}
	if !saved.CreatedAt.IsZero() {
		rt.printer.CreatedAt = saved.CreatedAt
	}
	if !saved.UpdatedAt.IsZero() {
		rt.printer.UpdatedAt = saved.UpdatedAt
	}
	if saved.LastSeenAt != nil && (rt.printer.LastSeenAt == nil || saved.LastSeenAt.After(*rt.printer.LastSeenAt)) {
		t := *saved.LastSeenAt
		rt.printer.LastSeenAt = &t
	}
}

// newRuntimeFromDB создаёт runtime по строке из БД и восстанавливает
// антиспам-состояние, чтобы после рестарта не повторять уже показанные
// уведомления до возврата принтера в Online (или восстановления тонера).
func (s *Service) newRuntimeFromDB(p domain.Printer) *printerRuntime {
	rt := &printerRuntime{
		printer:  clonePrinter(p),
		notified: make(map[string]bool),
	}
	if p.CurrentStatus != domain.StatusOnline && s.notifyOn[p.CurrentStatus] {
		rt.notified[p.CurrentStatus] = true
	}
	if p.TonerLevel != nil && int(*p.TonerLevel) <= s.cfg.Notifications.LowTonerThreshold {
		rt.lowTonerNotified = true
	}
	return rt
}

// GetPrinters возвращает список принтеров для UI. Источник — БД (ID,
// CreatedAt), поверх которого накладывается актуальное состояние из памяти.
// При недоступности БД возвращается кэш состояния; если кэш пуст — ошибка.
func (s *Service) GetPrinters(ctx context.Context) ([]domain.Printer, error) {
	rows, err := s.store.ListPrinters(ctx)

	s.stateMu.Lock()
	if err != nil && len(s.printers) == 0 {
		s.stateMu.Unlock()
		return nil, err
	}
	byName := make(map[string]domain.Printer, len(rows)+len(s.printers))
	for _, p := range rows {
		byName[p.Name] = clonePrinter(p)
	}
	for name, rt := range s.printers {
		cur := clonePrinter(rt.printer)
		if p, ok := byName[name]; ok {
			cur.ID = p.ID
			if !p.CreatedAt.IsZero() {
				cur.CreatedAt = p.CreatedAt
			}
			if cur.Name == "" {
				cur.Name = p.Name
			}
		}
		byName[name] = cur
	}
	s.stateMu.Unlock()

	out := make([]domain.Printer, 0, len(byName))
	for _, p := range byName {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		li, lj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if li != lj {
			return li < lj
		}
		return out[i].Name < out[j].Name
	})
	if err != nil {
		s.log.Warn().Err(err).Msg("service: список принтеров из БД недоступен — возвращён кэш состояния")
	}
	return out, nil
}

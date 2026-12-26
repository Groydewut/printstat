// Package collector собирает данные о принтерах и печати из системных
// источников Windows (Event Log, WMI) и SNMP и передаёт их в Sink.
//
// Архитектура: collector → service → repository → app. Коллектор не знает
// о БД, буферизации и уведомлениях: он только наблюдает и сообщает факты.
// Методы Sink вызываются из горутин коллектора последовательно внутри
// каждого источника; реализация Sink не должна блокироваться.
package collector

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"printstat/internal/config"
	"printstat/internal/domain"
)

// Job — задание печати из журнала Microsoft-Windows-PrintService/Operational.
//
//   - Event 307 (Completed): JobID=Param1, DocumentName=Param2, UserName=Param3,
//     MachineName=Param4, PrinterName=Param5, SizeBytes=Param7, Pages=Param8.
//     Copies и IsColor обогащаются из Event 805 (RenderJobDiag) или WMI Win32_PrintJob.
//   - Event 372 (Failed): DocumentName=Param1, UserName=Param2, PrinterName=Param3,
//     SizeBytes=Param5 (размер spool-файла), Pages=Param7 (страниц в документе),
//     MachineName=Param9, ErrorCode=Param10 (Win32 error code). JobID неизвестен.
type Job struct {
	EventUID      string
	EventRecordID int64
	JobID         int64
	PrinterName   string
	UserName      string
	DocumentName  string
	Pages         int
	Copies        int
	SizeBytes     int64
	IsColor       bool
	Status        string // domain.JobStatusCompleted | domain.JobStatusFailed
	ErrorCode     int    // Win32 error code (372 Param10); 0 для 307
	DurationMs    *int64
	MachineName   string
	PrintedAt     time.Time
}

// PrinterState — снимок состояния принтера (WMI Win32_Printer).
type PrinterState struct {
	Name            string
	PortName        string
	DriverName      string
	IsNetwork       bool
	IPAddress       string
	IsDefault       bool
	Status          string // domain.Status*
	StatusErrorCode int
	TonerLevel      *int16 // WMI не отдаёт процент; заполняется SNMP-опросом
	ObservedAt      time.Time
}

// SpoolerUpdate — приращение счётчиков очереди спулера за интервал опроса.
// Reset=true означает, что суммарный счётчик уменьшился (перезапуск спулера
// или очереди): дельты равны новому значению счётчика с момента сброса.
type SpoolerUpdate struct {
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

// TonerReading — минимальный уровень расходника (тонер/чернила) в процентах.
type TonerReading struct {
	PrinterName string
	IPAddress   string
	Level       int16 // 0..100
	ObservedAt  time.Time
}

// Sink — потребитель данных коллектора (сервисный слой).
type Sink interface {
	OnJob(job Job)
	OnPrinter(state PrinterState)
	OnSpooler(update SpoolerUpdate)
	OnToner(reading TonerReading)
}

// Collector управляет фоновыми источниками данных.
type Collector struct {
	cfg      config.CollectorConfig
	sink     Sink
	log      zerolog.Logger
	reg      *printerRegistry
	eventLog *eventLogManager

	mu      sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
	running bool
}

// New создаёт коллектор. Запуск источников выполняет Start.
func New(cfg config.CollectorConfig, sink Sink, logger zerolog.Logger) (*Collector, error) {
	if sink == nil {
		return nil, errors.New("collector: sink is nil")
	}
	if cfg.PrintersPollInterval <= 0 || cfg.SpoolerPollInterval <= 0 || cfg.StatusStaleAfter <= 0 {
		return nil, errors.New("collector: printers/spooler poll intervals and status_stale_after must be > 0")
	}
	if cfg.EventLog.ReconnectDelay <= 0 {
		return nil, errors.New("collector: event_log.reconnect_delay must be > 0")
	}
	if strings.TrimSpace(cfg.EventLog.Channel) == "" {
		return nil, errors.New("collector: event_log.channel must not be empty")
	}
	if cfg.EventLog.CompletedEventID <= 0 || cfg.EventLog.ErrorEventID <= 0 {
		return nil, errors.New("collector: event_log event IDs must be > 0")
	}
	if cfg.PrintJobs.Enabled && cfg.PrintJobs.PollInterval <= 0 {
		return nil, errors.New("collector: print_jobs.poll_interval must be > 0")
	}
	if cfg.SNMP.Enabled {
		if strings.TrimSpace(cfg.SNMP.Community) == "" {
			return nil, errors.New("collector: snmp.community must not be empty")
		}
		if cfg.SNMP.Version != "1" && cfg.SNMP.Version != "2c" {
			return nil, errors.New("collector: snmp.version must be 1 or 2c")
		}
		if cfg.SNMP.Port < 1 || cfg.SNMP.Port > 65535 {
			return nil, errors.New("collector: snmp.port must be in 1..65535")
		}
		if cfg.SNMP.Timeout <= 0 || cfg.SNMP.PollInterval <= 0 || cfg.SNMP.Retries < 0 {
			return nil, errors.New("collector: invalid snmp timeout/retries/poll_interval")
		}
	}
	log := logger.With().Str("component", "collector").Logger()
	return &Collector{
		cfg:      cfg,
		sink:     sink,
		log:      log,
		reg:      newPrinterRegistry(),
		eventLog: newEventLogManager(cfg.EventLog, log),
	}, nil
}

// Start запускает сбор данных в фоне и сразу возвращает управление.
// Контекст управляет временем жизни; Stop также останавливает сбор.
func (c *Collector) Start(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running {
		return errors.New("collector: already running")
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	c.cancel = cancel
	c.done = done
	c.running = true

	go func() {
		defer close(done)
		if err := runPlatform(runCtx, c.cfg, c.sink, c.log, c.reg, c.eventLog); err != nil && runCtx.Err() == nil {
			c.log.Error().Err(err).Msg("collector: sources stopped with error")
		}
	}()
	c.log.Info().
		Str("eventlog_channel", c.cfg.EventLog.Channel).
		Bool("print_jobs", c.cfg.PrintJobs.Enabled).
		Bool("snmp", c.cfg.SNMP.Enabled).
		Msg("collector: started")
	return nil
}

// Stop останавливает сбор и дожидается завершения горутин источников.
// Безопасно вызывать повторно и до Start.
func (c *Collector) Stop() {
	c.mu.Lock()
	if !c.running {
		c.mu.Unlock()
		return
	}
	cancel, done := c.cancel, c.done
	c.running = false
	c.cancel, c.done = nil, nil
	c.mu.Unlock()

	cancel()
	<-done
	c.log.Info().Msg("collector: stopped")
}

// Running сообщает, запущен ли сбор.
func (c *Collector) Running() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.running
}

// EventLogStatus возвращает состояние канала журнала печати Windows.
func (c *Collector) EventLogStatus() EventLogStatus {
	if c == nil || c.eventLog == nil {
		return EventLogStatus{}
	}
	return c.eventLog.Status()
}

// EnableEventLog запрашивает права администратора (UAC) и включает журнал
// печати. Вызывается по кнопке в UI.
func (c *Collector) EnableEventLog(ctx context.Context) error {
	if c == nil || c.eventLog == nil {
		return errEventLogUnsupported
	}
	return c.eventLog.Enable(ctx, false)
}

// sleepCtx ждёт d или отмены ctx. Возвращает false, если ctx отменён.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// logLimiter ограничивает частоту одинаковых предупреждений: смена текста
// ошибки логируется сразу, повтор того же текста — не чаще раза в every.
type logLimiter struct {
	mu         sync.Mutex
	every      time.Duration
	lastMsg    string
	lastLogAt  time.Time
	suppressed int
}

func newLogLimiter(every time.Duration) *logLimiter {
	return &logLimiter{every: every}
}

// allow возвращает нужно ли логировать сообщение и сколько повторов подавлено.
func (l *logLimiter) allow(msg string, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if msg == l.lastMsg {
		if now.Sub(l.lastLogAt) < l.every {
			l.suppressed++
			return false, 0
		}
		n := l.suppressed
		l.suppressed = 0
		l.lastLogAt = now
		return true, n
	}
	l.lastMsg = msg
	l.lastLogAt = now
	l.suppressed = 0
	return true, 0
}

func (l *logLimiter) reset() {
	l.mu.Lock()
	l.lastMsg = ""
	l.lastLogAt = time.Time{}
	l.suppressed = 0
	l.mu.Unlock()
}

// warnPollError логирует ошибку опроса с ограничением частоты.
func warnPollError(log zerolog.Logger, lim *logLimiter, what string, err error, now time.Time) {
	if err == nil {
		lim.reset()
		return
	}
	ok, suppressed := lim.allow(err.Error(), now)
	if !ok {
		return
	}
	ev := log.Warn().Err(err)
	if suppressed > 0 {
		ev = ev.Int("suppressed", suppressed)
	}
	ev.Msg(what)
}

// printerAddress — сетевой адрес принтера для SNMP-опроса.
type printerAddress struct {
	Name string
	IP   string
}

// printerRegistry разделяет список сетевых принтеров между WMI (пишет)
// и SNMP-поллером (читает). Потокобезопасен.
type printerRegistry struct {
	mu  sync.RWMutex
	ips map[string]string
}

func newPrinterRegistry() *printerRegistry {
	return &printerRegistry{ips: make(map[string]string)}
}

// replace заменяет набор адресов результатом успешного опроса WMI.
func (r *printerRegistry) replace(ips map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ips = make(map[string]string, len(ips))
	for name, ip := range ips {
		r.ips[name] = ip
	}
}

// list возвращает адреса, отсортированные по имени принтера.
func (r *printerRegistry) list() []printerAddress {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]printerAddress, 0, len(r.ips))
	for name, ip := range r.ips {
		out = append(out, printerAddress{Name: name, IP: ip})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// DomainStatuses — компиляционная проверка, что коллектор использует
// статусы из доменного пакета (единый словарь статусов).
var _ = []string{
	domain.StatusOnline, domain.StatusOffline, domain.StatusError,
	domain.StatusPaperJam, domain.StatusLowToner, domain.StatusBusy,
	domain.StatusUnknown,
}

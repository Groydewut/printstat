package collector

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"github.com/rs/zerolog"

	"printstat/internal/config"
)

// evtVariantTypeBoolean — EVT_VARIANT.Type для EvtVarTypeBoolean.
const evtVariantTypeBoolean = 13

// parseBoolVariant разбирает EVT_VARIANT с булевым значением (EvtVarTypeBoolean).
// Раскладка: union @0 (8 байт на amd64, 4 на x86), ULONG Count после union,
// ULONG Type после Count; всего 16 байт на amd64 (12 на x86). Значение BOOL
// лежит в первых 4 байтах union.
func parseBoolVariant(buf []byte, used uint32) (bool, error) {
	unionSize := int(unsafe.Sizeof(uintptr(0)))
	typeOffset := unionSize + 4
	if int(used) < typeOffset+4 || typeOffset+4 > len(buf) {
		return false, fmt.Errorf("unexpected EVT_VARIANT size %d", used)
	}
	typ := *(*uint32)(unsafe.Pointer(&buf[typeOffset]))
	if typ != evtVariantTypeBoolean {
		return false, fmt.Errorf("unexpected EVT_VARIANT type %d", typ)
	}
	val := *(*uint32)(unsafe.Pointer(&buf[0]))
	return val != 0, nil
}

// Коды ошибок состояния журнала PrintService, передаваемые в UI
// (StatusDTO.event_log_error). Текст для пользователя подбирается фронтендом.
const (
	EventLogErrorCheckFailed = "check_failed"
	EventLogErrorCancelled   = "cancelled"
	EventLogErrorEnable      = "enable_failed"
	EventLogErrorUnsupported = "unsupported"
)

var (
	errEventLogUnsupported = errors.New("event log is supported only on Windows")
	errEventLogCancelled   = errors.New("UAC elevation was cancelled")
	errEventLogEnable      = errors.New("failed to enable the event log channel")
	errEventLogCheck       = errors.New("failed to check the event log channel")
)

// EventLogStatus — состояние канала Microsoft-Windows-PrintService/Operational.
// Known=false означает, что канал не удалось проверить; Error — машинный код
// последней ошибки (см. EventLogError*).
type EventLogStatus struct {
	Channel    string
	Enabled    bool
	Known      bool
	AutoEnable bool
	Subscribed bool
	Error      string
}

// eventLogManager хранит состояние журнала и сериализует попытки его включения
// (автоматическую после старта и ручную по кнопке в UI).
type eventLogManager struct {
	cfg config.EventLogConfig
	log zerolog.Logger

	mu        sync.RWMutex
	status    EventLogStatus
	autoTried bool
	enableMu  sync.Mutex
	wake      chan struct{}
}

func newEventLogManager(cfg config.EventLogConfig, log zerolog.Logger) *eventLogManager {
	return &eventLogManager{
		cfg: cfg,
		log: log.With().Str("source", "eventlog").Logger(),
		status: EventLogStatus{
			Channel:    cfg.Channel,
			AutoEnable: cfg.AutoEnable,
		},
		wake: make(chan struct{}, 1),
	}
}

// Status возвращает копию текущего состояния журнала.
func (m *eventLogManager) Status() EventLogStatus {
	if m == nil {
		return EventLogStatus{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.status
}

func (m *eventLogManager) signal() {
	if m == nil {
		return
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *eventLogManager) wait(ctx context.Context, d time.Duration) bool {
	if m == nil {
		return sleepCtx(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-m.wake:
		return true
	case <-t.C:
		return true
	}
}

// setCheckResult обновляет результат проверки канала. Ошибка проверки
// сбрасывает Known; при включённом канале прошлая ошибка включения очищается.
func (m *eventLogManager) setCheckResult(enabled bool) {
	m.mu.Lock()
	changed := !m.status.Known || m.status.Enabled != enabled || m.status.Error != ""
	m.status.Known = true
	m.status.Enabled = enabled
	if enabled {
		m.status.Error = ""
	} else {
		m.status.Subscribed = false
	}
	m.mu.Unlock()
	if changed {
		m.signal()
	}
}

func (m *eventLogManager) setCheckError(err error) {
	m.mu.Lock()
	changed := m.status.Known || m.status.Subscribed || m.status.Error != EventLogErrorCheckFailed
	m.status.Known = false
	m.status.Subscribed = false
	m.status.Error = EventLogErrorCheckFailed
	m.mu.Unlock()
	if changed {
		m.signal()
	}
	if err != nil && m.log.GetLevel() <= zerolog.DebugLevel {
		m.log.Debug().Err(err).Str("channel", m.cfg.Channel).Msg("eventlog: проверка канала не удалась")
	}
}

// Check проверяет состояние канала без запроса UAC и обновляет статус.
func (m *eventLogManager) Check() (bool, error) {
	if m == nil {
		return false, errEventLogUnsupported
	}
	enabled, err := queryChannelEnabled(m.cfg.Channel)
	if err != nil {
		m.setCheckError(err)
		return false, err
	}
	m.setCheckResult(enabled)
	return enabled, nil
}

func (m *eventLogManager) setSubscribed(v bool) {
	m.mu.Lock()
	m.status.Subscribed = v
	m.mu.Unlock()
}

func (m *eventLogManager) setEnableError(code string) {
	m.mu.Lock()
	m.status.Known = true
	m.status.Enabled = false
	m.status.Subscribed = false
	m.status.Error = code
	m.mu.Unlock()
	m.signal()
}

// claimAutoAttempt сообщает, разрешён ли однократный автоматический запрос
// UAC в текущей сессии приложения (повторный старт мониторинга его не повторяет).
func (m *eventLogManager) claimAutoAttempt() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.autoTried || !m.cfg.AutoEnable {
		return false
	}
	m.autoTried = true
	return true
}

func eventLogErrorCode(err error) string {
	switch {
	case errors.Is(err, errEventLogCancelled):
		return EventLogErrorCancelled
	case errors.Is(err, errEventLogUnsupported):
		return EventLogErrorUnsupported
	case errors.Is(err, errEventLogCheck):
		return EventLogErrorCheckFailed
	default:
		return EventLogErrorEnable
	}
}

// Enable проверяет канал и при необходимости запрашивает его включение через
// UAC (ShellExecuteExW runas -> wevtutil). auto=true — автоматическая попытка
// при старте, false — явное действие пользователя по кнопке в UI.
func (m *eventLogManager) Enable(ctx context.Context, auto bool) error {
	if m == nil {
		return errEventLogUnsupported
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	m.enableMu.Lock()
	defer m.enableMu.Unlock()

	enabled, err := queryChannelEnabled(m.cfg.Channel)
	if err != nil {
		m.setCheckError(err)
		m.log.Warn().Err(err).Str("channel", m.cfg.Channel).Msg("eventlog: не удалось проверить состояние журнала")
		return errors.Join(errEventLogCheck, err)
	}
	if enabled {
		m.setCheckResult(true)
		return nil
	}

	// Канал отключён: фиксируем это до запроса UAC, очищая прошлую ошибку.
	m.mu.Lock()
	m.status.Known = true
	m.status.Enabled = false
	m.status.Subscribed = false
	m.status.Error = ""
	m.mu.Unlock()
	m.signal()

	m.log.Info().
		Bool("auto", auto).
		Str("channel", m.cfg.Channel).
		Msg("eventlog: запрос прав администратора для включения журнала")

	if err := requestChannelEnable(ctx, m.cfg.Channel); err != nil {
		code := eventLogErrorCode(err)
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			code = EventLogErrorEnable
		}
		m.setEnableError(code)
		m.log.Warn().
			Err(err).
			Bool("auto", auto).
			Str("channel", m.cfg.Channel).
			Msg("eventlog: не удалось включить журнал")
		return err
	}

	enabled, checkErr := queryChannelEnabled(m.cfg.Channel)
	if checkErr != nil {
		m.setCheckError(checkErr)
		m.log.Warn().Err(checkErr).Str("channel", m.cfg.Channel).Msg("eventlog: не удалось проверить журнал после включения")
		return errors.Join(errEventLogCheck, checkErr)
	}
	if !enabled {
		m.setEnableError(EventLogErrorEnable)
		m.log.Warn().Str("channel", m.cfg.Channel).Msg("eventlog: команда включения выполнена, но канал остался отключён")
		return errEventLogEnable
	}

	m.setCheckResult(true)
	m.log.Info().
		Bool("auto", auto).
		Str("channel", m.cfg.Channel).
		Msg("eventlog: журнал включён")
	return nil
}

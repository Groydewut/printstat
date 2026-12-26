// Package notifications отправляет desktop-уведомления PrintStat через beeep
// (Windows Toast) с глобальным антиспам-кулдауном.
package notifications

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gen2brain/beeep"
	"github.com/rs/zerolog"

	"printstat/internal/config"
)

// Sender — транспорт доставки уведомления (по умолчанию beeep.Notify).
// Вынесен в функцию, чтобы тесты не зависели от D-Bus/Toast.
type Sender func(title, message string) error

// Option настраивает Notifier.
type Option func(*Notifier)

// WithSender заменяет транспорт уведомлений.
func WithSender(s Sender) Option {
	return func(n *Notifier) {
		if s != nil {
			n.send = s
		}
	}
}

// WithClock заменяет источник времени (для тестов кулдауна).
func WithClock(now func() time.Time) Option {
	return func(n *Notifier) {
		if now != nil {
			n.now = now
		}
	}
}

// Notifier реализует service.Notifier: отправляет уведомления не чаще
// MinInterval (если интервал не истёк — уведомление подавляется).
// Потокобезопасен; Notify можно вызывать из нескольких горутин.
type Notifier struct {
	enabled     atomic.Bool
	appID       string
	minInterval time.Duration
	log         zerolog.Logger
	send        Sender
	now         func() time.Time

	mu   sync.Mutex
	last time.Time // время последнего фактического вызова send
}

// New создаёт Notifier по секции notifications конфигурации.
func New(cfg config.NotificationsConfig, logger zerolog.Logger, opts ...Option) (*Notifier, error) {
	if cfg.Enabled {
		if strings.TrimSpace(cfg.AppID) == "" {
			return nil, errors.New("notifications: app_id must not be empty")
		}
		if cfg.MinInterval < 0 {
			return nil, errors.New("notifications: min_interval must be >= 0")
		}
		if cfg.LowTonerThreshold < 0 || cfg.LowTonerThreshold > 100 {
			return nil, errors.New("notifications: low_toner_threshold must be in 0..100")
		}
	}
	if cfg.MinInterval < 0 {
		cfg.MinInterval = 0
	}
	if strings.TrimSpace(cfg.AppID) == "" {
		cfg.AppID = "PrintStat"
	}
	beeep.AppName = cfg.AppID
	n := &Notifier{
		appID:       cfg.AppID,
		minInterval: cfg.MinInterval,
		log:         logger.With().Str("component", "notifications").Logger(),
		now:         time.Now,
	}
	n.enabled.Store(cfg.Enabled)
	n.send = func(title, message string) error {
		return beeep.Notify(title, message, "")
	}
	for _, o := range opts {
		o(n)
	}
	return n, nil
}

// Enabled сообщает, включены ли уведомления.
func (n *Notifier) Enabled() bool {
	return n != nil && n.enabled.Load()
}

// SetEnabled включает или выключает уведомления во время работы.
// Безопасен при конкурентных вызовах и для nil-приёмника.
func (n *Notifier) SetEnabled(enabled bool) {
	if n != nil {
		n.enabled.Store(enabled)
	}
}

// Notify отправляет уведомление, если оно включено и с прошлого отправленного
// уведомления прошло не менее MinInterval. Подавленные уведомления не считаются
// ошибкой. Ошибка транспорта возвращается вызывающему.
func (n *Notifier) Notify(title, message string) error {
	if n == nil || !n.enabled.Load() {
		return nil
	}
	title = strings.TrimSpace(title)
	message = strings.TrimSpace(message)
	if message == "" {
		return errors.New("notifications: empty message")
	}
	if title == "" {
		title = n.appID
	}

	n.mu.Lock()
	now := n.now()
	if n.minInterval > 0 && !n.last.IsZero() && now.Sub(n.last) < n.minInterval {
		n.mu.Unlock()
		n.log.Debug().Str("title", title).Msg("notifications: уведомление подавлено кулдауном")
		return nil
	}
	n.last = now
	n.mu.Unlock()

	if err := n.send(title, message); err != nil {
		return fmt.Errorf("notifications: send: %w", err)
	}
	return nil
}

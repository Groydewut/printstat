package app

import "github.com/rs/zerolog"

// WailsLogger адаптирует zerolog к интерфейсу logger.Logger Wails.
// Wails пишет через него сообщения WebView/жизненного цикла.
type WailsLogger struct {
	log zerolog.Logger
}

var _ interface {
	Print(string)
	Trace(string)
	Debug(string)
	Info(string)
	Warning(string)
	Error(string)
	Fatal(string)
} = (*WailsLogger)(nil)

// NewWailsLogger создаёт адаптер логгера для Wails.
func NewWailsLogger(log zerolog.Logger) *WailsLogger {
	return &WailsLogger{log: log.With().Str("component", "wails").Logger()}
}

func (l *WailsLogger) Print(message string)   { l.log.Info().Msg(message) }
func (l *WailsLogger) Trace(message string)   { l.log.Trace().Msg(message) }
func (l *WailsLogger) Debug(message string)   { l.log.Debug().Msg(message) }
func (l *WailsLogger) Info(message string)    { l.log.Info().Msg(message) }
func (l *WailsLogger) Warning(message string) { l.log.Warn().Msg(message) }
func (l *WailsLogger) Error(message string)   { l.log.Error().Msg(message) }

// Fatal не завершает процесс (это решает Wails); пишет запись уровня error.
func (l *WailsLogger) Fatal(message string) { l.log.Error().Str("wails_level", "fatal").Msg(message) }

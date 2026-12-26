// Package logging создаёт логгер zerolog с выводом в консоль и/или
// ротируемый файл (lumberjack).
package logging

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog"
	"gopkg.in/natefinch/lumberjack.v2"

	"printstat/internal/config"
)

// New создаёт логгер по секции logging конфигурации.
//
// Вывод:
//   - console=true — человекочитаемый формат в stderr;
//   - file!="" — JSON-строки в файл с ротацией lumberjack;
//   - оба выключены — логгер ничего не пишет.
//
// Возвращённый closer закрывает файл (безопасно вызывать для no-op логгера).
func New(cfg config.LoggingConfig) (zerolog.Logger, io.Closer, error) {
	level, err := zerolog.ParseLevel(strings.ToLower(strings.TrimSpace(cfg.Level)))
	if err != nil || level == zerolog.NoLevel {
		if err == nil {
			err = errors.New("empty level")
		}
		return zerolog.Nop(), nil, fmt.Errorf("logging: invalid level %q: %w", cfg.Level, err)
	}

	var writers []io.Writer
	closer := io.Closer(nopCloser{})

	if cfg.Console {
		writers = append(writers, zerolog.ConsoleWriter{
			Out:        os.Stderr,
			TimeFormat: "15:04:05",
		})
	}
	if file := strings.TrimSpace(cfg.File); file != "" {
		if dir := filepath.Dir(file); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return zerolog.Nop(), nil, fmt.Errorf("logging: create log directory %q: %w", dir, err)
			}
		}
		lj := &lumberjack.Logger{
			Filename:   file,
			MaxSize:    cfg.MaxSizeMB,
			MaxBackups: cfg.MaxBackups,
			MaxAge:     cfg.MaxAgeDays,
			Compress:   cfg.Compress,
			LocalTime:  true,
		}
		writers = append(writers, lj)
		closer = lj
	}
	if len(writers) == 0 {
		return zerolog.Nop(), closer, nil
	}

	var out io.Writer = writers[0]
	if len(writers) > 1 {
		out = zerolog.MultiLevelWriter(writers...)
	}
	logger := zerolog.New(out).Level(level).With().Timestamp().Logger()
	return logger, closer, nil
}

// nopCloser — io.Closer-заглушка для логгера без файла.
type nopCloser struct{}

func (nopCloser) Close() error { return nil }

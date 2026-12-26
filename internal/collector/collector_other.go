//go:build !windows

package collector

import (
	"context"

	"github.com/rs/zerolog"

	"printstat/internal/config"
)

// runPlatform на не-Windows: источники Windows (Event Log, WMI) недоступны.
// Коллектор остаётся запущенным (Running=true) до отмены ctx, чтобы
// сервисный слой и UI можно было отлаживать без Windows.
func runPlatform(ctx context.Context, cfg config.CollectorConfig, sink Sink, log zerolog.Logger, reg *printerRegistry, ev *eventLogManager) error {
	log.Warn().Msg("collector: сбор данных поддерживается только в Windows (Event Log/WMI недоступны)")
	<-ctx.Done()
	return nil
}

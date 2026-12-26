//go:build windows

package collector

import (
	"context"
	"sync"

	"github.com/rs/zerolog"

	"printstat/internal/config"
)

// runPlatform запускает Windows-источники данных в отдельных горутинах и
// блокируется до отмены ctx и завершения всех источников.
//
// Обогащение заданий (enrichCache) общее для подписки на Event Log (805→307)
// и WMI-поллера Win32_PrintJob (Color).
func runPlatform(ctx context.Context, cfg config.CollectorConfig, sink Sink, log zerolog.Logger, reg *printerRegistry, ev *eventLogManager) error {
	cache := newEnrichCache()

	var wg sync.WaitGroup
	start := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
		}()
	}

	start(func() { runEventLog(ctx, cfg.EventLog, sink, log, cache, ev) })
	start(func() { runWMI(ctx, cfg, sink, log, reg, cache) })
	if cfg.SNMP.Enabled {
		start(func() { runSNMP(ctx, cfg.SNMP, reg, sink, log) })
	}

	wg.Wait()
	return nil
}

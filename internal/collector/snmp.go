package collector

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/rs/zerolog"

	"printstat/internal/config"
)

// OID-таблицы Printer MIB (RFC 3805), prtMarkerSupplies:
//
//	.8 — prtMarkerSuppliesMaxCapacity (максимальная ёмкость расходника)
//	.9 — prtMarkerSuppliesLevel       (текущий уровень)
const (
	oidSuppliesMaxCapacity = ".1.3.6.1.2.1.43.11.1.1.8"
	oidSuppliesLevel       = ".1.3.6.1.2.1.43.11.1.1.9"
)

// oidIndex возвращает суффикс индекса таблицы, если oid лежит под base.
func oidIndex(oid, base string) string {
	o := strings.TrimPrefix(strings.TrimSpace(oid), ".")
	b := strings.TrimPrefix(base, ".")
	if !strings.HasPrefix(o, b+".") {
		return ""
	}
	return o[len(b)+1:]
}

func pduInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int8:
		return int64(x), true
	case int16:
		return int64(x), true
	case int32:
		return int64(x), true
	case int64:
		return x, true
	case uint:
		return int64(x), true
	case uint8:
		return int64(x), true
	case uint16:
		return int64(x), true
	case uint32:
		return int64(x), true
	case uint64:
		if x > 1<<62 {
			return 0, false
		}
		return int64(x), true
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

// minTonerLevel вычисляет минимальный процент заполнения расходников (0..100),
// сопоставляя записи таблиц maxCapacity и level по индексу.
// Уровни -2 (unknown) и -3 (some remaining) и записи с max <= 0 игнорируются.
func minTonerLevel(maxCapacity, levels []gosnmp.SnmpPDU) (int16, bool) {
	maxByIndex := make(map[string]int64, len(maxCapacity))
	for _, pdu := range maxCapacity {
		idx := oidIndex(pdu.Name, oidSuppliesMaxCapacity)
		if idx == "" {
			continue
		}
		v, ok := pduInt64(pdu.Value)
		if !ok || v <= 0 {
			continue
		}
		maxByIndex[idx] = v
	}

	best := int64(-1)
	for _, pdu := range levels {
		idx := oidIndex(pdu.Name, oidSuppliesLevel)
		if idx == "" {
			continue
		}
		maxCap, ok := maxByIndex[idx]
		if !ok {
			continue
		}
		level, ok := pduInt64(pdu.Value)
		if !ok || level < 0 {
			continue
		}
		pct := level * 100 / maxCap
		if pct > 100 {
			pct = 100
		}
		if best < 0 || pct < best {
			best = pct
		}
	}
	if best < 0 {
		return 0, false
	}
	return int16(best), true
}

// pollSNMP опрашивает один принтер и возвращает минимальный уровень
// расходников в процентах.
func pollSNMP(ctx context.Context, cfg config.SNMPConfig, ip string) (int16, error) {
	g := &gosnmp.GoSNMP{
		Target:    ip,
		Port:      uint16(cfg.Port),
		Community: cfg.Community,
		Version:   gosnmp.Version2c,
		Timeout:   cfg.Timeout,
		Retries:   cfg.Retries,
		Context:   ctx,
		Transport: "udp",
	}
	if cfg.Version == "1" {
		g.Version = gosnmp.Version1
	}
	if err := g.Connect(); err != nil {
		return 0, fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = g.Close() }()

	maxPDUs, err := g.WalkAll(oidSuppliesMaxCapacity)
	if err != nil {
		return 0, fmt.Errorf("walk max capacity: %w", err)
	}
	if len(maxPDUs) == 0 {
		return 0, errors.New("no prtMarkerSuppliesMaxCapacity entries")
	}
	levelPDUs, err := g.WalkAll(oidSuppliesLevel)
	if err != nil {
		return 0, fmt.Errorf("walk level: %w", err)
	}
	level, ok := minTonerLevel(maxPDUs, levelPDUs)
	if !ok {
		return 0, errors.New("no consumables with numeric level")
	}
	return level, nil
}

// runSNMP периодически опрашивает сетевые принтеры из реестра (адреса
// заполняет WMI-поллер) и отправляет минимальный уровень расходников.
func runSNMP(ctx context.Context, cfg config.SNMPConfig, reg *printerRegistry, sink Sink, log zerolog.Logger) {
	log = log.With().Str("source", "snmp").Logger()
	limiter := newLogLimiter(time.Minute)

	poll := func() {
		for _, target := range reg.list() {
			if ctx.Err() != nil {
				return
			}
			level, err := pollSNMP(ctx, cfg, target.IP)
			if err != nil {
				if ctx.Err() == nil {
					warnPollError(log, limiter, "snmp: опрос "+target.Name+" ("+target.IP+") не удался", err, time.Now())
				}
				continue
			}
			limiter.reset()
			sink.OnToner(TonerReading{
				PrinterName: target.Name,
				IPAddress:   target.IP,
				Level:       level,
				ObservedAt:  time.Now(),
			})
		}
	}

	// Первый опрос — вскоре после старта, когда WMI уже заполнил адреса.
	first := cfg.PollInterval
	if first > 5*time.Second {
		first = 5 * time.Second
	}
	timer := time.NewTimer(first)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			poll()
			timer.Reset(cfg.PollInterval)
		}
	}
}

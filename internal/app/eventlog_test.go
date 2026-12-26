package app

import (
	"context"
	"errors"
	"testing"

	"github.com/rs/zerolog"

	"printstat/internal/collector"
)

type eventLogCollector struct {
	fakeCollector
	status   collector.EventLogStatus
	enableFn func(ctx context.Context) error
	enables  int
}

func (c *eventLogCollector) EventLogStatus() collector.EventLogStatus {
	return c.status
}

func (c *eventLogCollector) EnableEventLog(ctx context.Context) error {
	c.enables++
	if c.enableFn != nil {
		return c.enableFn(ctx)
	}
	return nil
}

func TestGetStatusIncludesEventLog(t *testing.T) {
	cfg := testConfig(t)
	a, err := New(cfg, zerolog.Nop(), "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	col := &eventLogCollector{status: collector.EventLogStatus{
		Channel:    "Microsoft-Windows-PrintService/Operational",
		Enabled:    true,
		Known:      true,
		AutoEnable: true,
		Subscribed: true,
		Error:      "",
	}}
	if err := a.Attach(&fakeBackend{}, col); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	st := a.GetStatus()
	if st.EventLogChannel != col.status.Channel || !st.EventLogEnabled || !st.EventLogKnown ||
		!st.EventLogAutoEnable || !st.EventLogSubscribed || st.EventLogError != "" {
		t.Fatalf("GetStatus event log fields = %+v", st)
	}

	// EnableEventLog делегирует в коллектор и шлёт обновлённый статус.
	b := NewBindings(a)
	col.enableFn = func(ctx context.Context) error {
		if ctx == nil {
			t.Fatal("nil context")
		}
		col.status = collector.EventLogStatus{Channel: col.status.Channel, Enabled: true, Known: true, AutoEnable: true, Subscribed: false}
		return nil
	}
	if err := b.EnableEventLog(); err != nil {
		t.Fatalf("EnableEventLog: %v", err)
	}
	if col.enables != 1 {
		t.Fatalf("collector EnableEventLog calls = %d, want 1", col.enables)
	}
	col.enableFn = func(context.Context) error { return errors.New("UAC отменён") }
	if err := b.EnableEventLog(); err == nil {
		t.Fatal("expected error from collector")
	}

	// Без поддержки журнала коллектором биндинг возвращает понятную ошибку.
	a2, err := New(cfg, zerolog.Nop(), "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := a2.Attach(&fakeBackend{}, &fakeCollector{}); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if err := NewBindings(a2).EnableEventLog(); err == nil {
		t.Fatal("expected error for collector without EnableEventLog")
	}
}

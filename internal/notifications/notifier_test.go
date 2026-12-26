package notifications

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"printstat/internal/config"
)

func testCfg() config.NotificationsConfig {
	return config.NotificationsConfig{
		Enabled:           true,
		AppID:             "PrintStat",
		MinInterval:       10 * time.Second,
		LowTonerThreshold: 10,
	}
}

func TestNotifierCooldown(t *testing.T) {
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	var sent []string
	var sendErr error
	n, err := New(testCfg(), zerolog.Nop(),
		WithClock(func() time.Time { return now }),
		WithSender(func(title, message string) error {
			sent = append(sent, title+"|"+message)
			return sendErr
		}),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if !n.Enabled() {
		t.Fatal("Enabled() = false")
	}
	if err := n.Notify("T1", "M1"); err != nil {
		t.Fatalf("Notify 1: %v", err)
	}
	if len(sent) != 1 || sent[0] != "T1|M1" {
		t.Fatalf("sent = %v", sent)
	}

	now = now.Add(5 * time.Second)
	if err := n.Notify("T2", "M2"); err != nil {
		t.Fatalf("Notify 2 (suppressed): %v", err)
	}
	if len(sent) != 1 {
		t.Fatalf("suppressed notification was sent: %v", sent)
	}

	// Ровно min_interval спустя кулдаун истекает.
	now = now.Add(5 * time.Second)
	if err := n.Notify("  T3  ", "  M3  "); err != nil {
		t.Fatalf("Notify 3: %v", err)
	}
	if len(sent) != 2 || sent[1] != "T3|M3" {
		t.Fatalf("sent after cooldown = %v", sent)
	}

	// Ошибка транспорта возвращается, но кулдаун всё равно выдерживается.
	now = now.Add(11 * time.Second)
	sendErr = errors.New("no toast")
	if err := n.Notify("T4", "M4"); err == nil || !strings.Contains(err.Error(), "no toast") {
		t.Fatalf("Notify 4 error = %v, want wrapped transport error", err)
	}
	now = now.Add(time.Second)
	sendErr = nil
	if err := n.Notify("T5", "M5"); err != nil {
		t.Fatalf("Notify 5: %v", err)
	}
	if len(sent) != 3 {
		t.Fatalf("sent within cooldown after error = %v", sent)
	}
}

func TestNotifierDisabledAndValidation(t *testing.T) {
	called := false
	cfg := testCfg()
	cfg.Enabled = false
	n, err := New(cfg, zerolog.Nop(), WithSender(func(string, string) error {
		called = true
		return nil
	}))
	if err != nil {
		t.Fatalf("New disabled: %v", err)
	}
	if n.Enabled() {
		t.Fatal("Enabled() = true for disabled config")
	}
	if err := n.Notify("T", "M"); err != nil || called {
		t.Fatalf("disabled Notify: err=%v called=%v", err, called)
	}

	// nil-приёмник безопасен.
	var nilN *Notifier
	if nilN.Enabled() {
		t.Fatal("nil notifier Enabled() = true")
	}
	if err := nilN.Notify("T", "M"); err != nil {
		t.Fatalf("nil Notify: %v", err)
	}

	bad := testCfg()
	bad.AppID = "   "
	if _, err := New(bad, zerolog.Nop()); err == nil {
		t.Fatal("expected error for empty app_id")
	}
	bad = testCfg()
	bad.MinInterval = -time.Second
	if _, err := New(bad, zerolog.Nop()); err == nil {
		t.Fatal("expected error for negative min_interval")
	}
	bad = testCfg()
	bad.LowTonerThreshold = 101
	if _, err := New(bad, zerolog.Nop()); err == nil {
		t.Fatal("expected error for low_toner_threshold > 100")
	}
}

func TestNotifierSetEnabledAtRuntime(t *testing.T) {
	cfg := testCfg()
	cfg.Enabled = false
	cfg.MinInterval = 0
	sent := 0
	n, err := New(cfg, zerolog.Nop(), WithSender(func(string, string) error {
		sent++
		return nil
	}))
	if err != nil {
		t.Fatalf("New disabled: %v", err)
	}
	if err := n.Notify("T", "M1"); err != nil || sent != 0 {
		t.Fatalf("disabled Notify: sent=%d err=%v", sent, err)
	}
	n.SetEnabled(true)
	if !n.Enabled() {
		t.Fatal("Enabled() = false после SetEnabled(true)")
	}
	if err := n.Notify("T", "M2"); err != nil || sent != 1 {
		t.Fatalf("Notify после включения: sent=%d err=%v", sent, err)
	}
	n.SetEnabled(false)
	if n.Enabled() {
		t.Fatal("Enabled() = true после SetEnabled(false)")
	}
	if err := n.Notify("T", "M3"); err != nil || sent != 1 {
		t.Fatalf("Notify после выключения: sent=%d err=%v", sent, err)
	}
	var nilN *Notifier
	nilN.SetEnabled(true) // не должно паниковать
}

func TestNotifierEmptyTitleAndMessage(t *testing.T) {
	var gotTitle, gotMessage string
	cfg := testCfg()
	cfg.MinInterval = 0
	n, err := New(cfg, zerolog.Nop(), WithSender(func(title, message string) error {
		gotTitle, gotMessage = title, message
		return nil
	}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := n.Notify("", "M"); err != nil {
		t.Fatalf("Notify empty title: %v", err)
	}
	if gotTitle != "PrintStat" || gotMessage != "M" {
		t.Fatalf("title/message = %q/%q, want PrintStat/M", gotTitle, gotMessage)
	}
	if err := n.Notify("T", "   "); err == nil {
		t.Fatal("expected error for empty message")
	}
}

func TestNotifierZeroIntervalAllowsEveryNotification(t *testing.T) {
	count := 0
	cfg := testCfg()
	cfg.MinInterval = 0
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	n, err := New(cfg, zerolog.Nop(),
		WithClock(func() time.Time { return now }),
		WithSender(func(string, string) error { count++; return nil }),
	)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := n.Notify("T", "M"); err != nil {
			t.Fatal(err)
		}
	}
	if count != 3 {
		t.Fatalf("sent %d, want 3 with zero interval", count)
	}
}

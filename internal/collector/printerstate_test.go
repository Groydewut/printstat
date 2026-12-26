package collector

import (
	"testing"
	"time"

	"printstat/internal/domain"
)

func TestMapPrinterStatus(t *testing.T) {
	cases := []struct {
		name       string
		offline    bool
		ps, des    uint32
		wantStatus string
		wantCode   int
	}{
		{"idle no error", false, 3, 2, domain.StatusOnline, 0},
		{"idle unknown error state", false, 3, 0, domain.StatusOnline, 0},
		{"power save", false, 15, 2, domain.StatusOnline, 0},
		{"printing", false, 4, 2, domain.StatusBusy, 0},
		{"warmup", false, 5, 2, domain.StatusBusy, 0},
		{"busy", false, 10, 2, domain.StatusBusy, 0},
		{"processing", false, 13, 2, domain.StatusBusy, 0},
		{"io active", false, 17, 2, domain.StatusBusy, 0},
		{"waiting", false, 12, 2, domain.StatusBusy, 0},
		{"initialization", false, 14, 2, domain.StatusBusy, 0},
		{"stopped", false, 6, 2, domain.StatusError, 0},
		{"paused", false, 8, 2, domain.StatusError, 0},
		{"work offline", true, 3, 2, domain.StatusOffline, 0},
		{"offline status", false, 7, 2, domain.StatusOffline, 0},
		{"offline error state", false, 3, 9, domain.StatusOffline, 9},
		{"work offline with detected error", true, 7, 4, domain.StatusOffline, 4},
		{"paper jam", false, 3, 8, domain.StatusPaperJam, 8},
		{"jam wins over stopped", false, 6, 8, domain.StatusPaperJam, 8},
		{"low paper", false, 3, 3, domain.StatusError, 3},
		{"no paper", false, 3, 4, domain.StatusError, 4},
		{"low toner", false, 3, 5, domain.StatusLowToner, 5},
		{"no toner", false, 3, 6, domain.StatusLowToner, 6},
		{"door open", false, 3, 7, domain.StatusError, 7},
		{"service requested", false, 3, 10, domain.StatusError, 10},
		{"output bin full", false, 3, 11, domain.StatusError, 11},
		{"paper problem", false, 3, 12, domain.StatusError, 12},
		{"cannot print page", false, 3, 13, domain.StatusError, 13},
		{"user intervention", false, 3, 14, domain.StatusError, 14},
		{"out of memory", false, 3, 15, domain.StatusError, 15},
		{"other error state", false, 3, 1, domain.StatusError, 1},
		{"unknown status", false, 2, 2, domain.StatusUnknown, 0},
		{"nothing known", false, 0, 0, domain.StatusUnknown, 0},
		{"other with no detected error", false, 1, 2, domain.StatusOnline, 0},
		{"no error but error status", false, 9, 2, domain.StatusOnline, 0},
	}
	for _, tc := range cases {
		status, code := mapPrinterStatus(tc.offline, tc.ps, tc.des)
		if status != tc.wantStatus || code != tc.wantCode {
			t.Errorf("%s: mapPrinterStatus(%v,%d,%d) = (%s,%d), want (%s,%d)",
				tc.name, tc.offline, tc.ps, tc.des, status, code, tc.wantStatus, tc.wantCode)
		}
	}
}

func TestIPFromPortName(t *testing.T) {
	cases := map[string]string{
		"IP_192.168.1.50":        "192.168.1.50",
		"ip_10.0.0.7":            "10.0.0.7",
		"  IP_ 10.0.0.8  ":       "10.0.0.8",
		"192.168.1.60":           "192.168.1.60",
		"IP_192.168.1.50:9100":   "",
		"IP_":                    "",
		"USB001":                 "",
		"LPT1:":                  "",
		"WSD-1234-abcd":          "",
		"IP_2001:db8::1":         "",
		"IP_999.1.1.1":           "",
		"IP_192.168.1.50\\extra": "",
		"":                       "",
	}
	for port, want := range cases {
		if got := ipFromPortName(port); got != want {
			t.Errorf("ipFromPortName(%q) = %q, want %q", port, got, want)
		}
	}
}

func TestBuildPrinterState(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	st, ok := buildPrinterState(printerProps{
		Name:               " HP LaserJet ",
		PortName:           "IP_192.168.1.50",
		DriverName:         "HP Universal Printing PCL 6",
		IsDefault:          true,
		Network:            true,
		WorkOffline:        false,
		PrinterStatus:      4,
		DetectedErrorState: 5,
	}, now)
	if !ok {
		t.Fatal("expected valid state")
	}
	if st.Name != "HP LaserJet" || st.PortName != "IP_192.168.1.50" || !st.IsNetwork ||
		st.IPAddress != "192.168.1.50" || !st.IsDefault || st.Status != domain.StatusLowToner ||
		st.StatusErrorCode != 5 || !st.ObservedAt.Equal(now) || st.TonerLevel != nil {
		t.Fatalf("unexpected state: %+v", st)
	}

	// Не сетевой USB-принтер: IP пуст, IsNetwork=false.
	st, ok = buildPrinterState(printerProps{Name: "Local", PortName: "USB001", PrinterStatus: 3, DetectedErrorState: 2}, now)
	if !ok || st.IsNetwork || st.IPAddress != "" || st.Status != domain.StatusOnline {
		t.Fatalf("unexpected local state: %+v ok=%v", st, ok)
	}

	// IP_ порт делает принтер сетевым, даже если WMI Network=false.
	st, ok = buildPrinterState(printerProps{Name: "Net", PortName: "IP_10.0.0.5", PrinterStatus: 3, DetectedErrorState: 2}, now)
	if !ok || !st.IsNetwork || st.IPAddress != "10.0.0.5" {
		t.Fatalf("unexpected net state: %+v ok=%v", st, ok)
	}

	if _, ok := buildPrinterState(printerProps{Name: "   "}, now); ok {
		t.Fatal("state without name must be rejected")
	}
}

func TestStatusTrackerObserveAndStale(t *testing.T) {
	tracker := newStatusTracker(60 * time.Second)
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	online := func(name string, at time.Time) PrinterState {
		return PrinterState{Name: name, Status: domain.StatusOnline, ObservedAt: at}
	}
	names := func(states []PrinterState) []string {
		out := make([]string, len(states))
		for i, s := range states {
			out[i] = s.Name + "=" + s.Status
		}
		return out
	}

	got := tracker.Observe([]PrinterState{online("B", t0), online("A", t0)}, t0)
	if len(got) != 2 || got[0].Name != "A" || got[1].Name != "B" {
		t.Fatalf("first observe: %v", names(got))
	}

	// B пропал, но прошло меньше staleAfter — Unknown ещё не отправляется.
	got = tracker.Observe([]PrinterState{online("A", t0.Add(30*time.Second))}, t0.Add(30*time.Second))
	if len(got) != 1 || got[0].Name != "A" || got[0].Status != domain.StatusOnline {
		t.Fatalf("observe before stale: %v", names(got))
	}

	// Прошло 61с без B — однократный Unknown для B.
	got = tracker.Observe([]PrinterState{online("A", t0.Add(61*time.Second))}, t0.Add(61*time.Second))
	if len(got) != 2 || got[1].Name != "B" || got[1].Status != domain.StatusUnknown {
		t.Fatalf("observe after stale: %v", names(got))
	}

	// Повторно Unknown не отправляется.
	got = tracker.Observe([]PrinterState{online("A", t0.Add(90*time.Second))}, t0.Add(90*time.Second))
	if len(got) != 1 {
		t.Fatalf("repeated unknown must be suppressed: %v", names(got))
	}

	// B вернулся — его снова наблюдают, следующий пропуск снова даст Unknown.
	got = tracker.Observe([]PrinterState{online("A", t0.Add(100*time.Second)), online("B", t0.Add(100*time.Second))}, t0.Add(100*time.Second))
	if len(got) != 2 {
		t.Fatalf("B returned: %v", names(got))
	}
	got = tracker.Observe([]PrinterState{online("A", t0.Add(200*time.Second))}, t0.Add(200*time.Second))
	if len(got) != 2 || got[1].Name != "B" || got[1].Status != domain.StatusUnknown {
		t.Fatalf("B stale again: %v", names(got))
	}

	// Пустые имена игнорируются.
	got = tracker.Observe([]PrinterState{online("", t0.Add(300*time.Second)), online("A", t0.Add(300*time.Second))}, t0.Add(300*time.Second))
	for _, s := range got {
		if s.Name == "" {
			t.Fatalf("empty printer name leaked: %v", names(got))
		}
	}
}

func TestStatusTrackerFail(t *testing.T) {
	tracker := newStatusTracker(60 * time.Second)
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	tracker.Observe([]PrinterState{
		{Name: "A", Status: domain.StatusOnline, ObservedAt: t0},
		{Name: "B", Status: domain.StatusOnline, ObservedAt: t0},
	}, t0)

	// Сбой WMI до истечения staleAfter — ничего не отправляем.
	if got := tracker.Fail(t0.Add(30 * time.Second)); len(got) != 0 {
		t.Fatalf("fail before stale: %+v", got)
	}
	// После истечения — Unknown однократно для каждого принтера.
	got := tracker.Fail(t0.Add(61 * time.Second))
	if len(got) != 2 || got[0].Name != "A" || got[1].Name != "B" ||
		got[0].Status != domain.StatusUnknown || got[1].Status != domain.StatusUnknown {
		t.Fatalf("fail after stale: %+v", got)
	}
	if got = tracker.Fail(t0.Add(120 * time.Second)); len(got) != 0 {
		t.Fatalf("repeated fail must not resend Unknown: %+v", got)
	}

	// Восстановление A: B остаётся Unknown (уже отправлен), A снова Online.
	got = tracker.Observe([]PrinterState{{Name: "A", Status: domain.StatusOnline, ObservedAt: t0.Add(130 * time.Second)}}, t0.Add(130*time.Second))
	if len(got) != 1 || got[0].Name != "A" || got[0].Status != domain.StatusOnline {
		t.Fatalf("recovery: %+v", got)
	}
}

func TestStatusTrackerWithoutPriorSuccess(t *testing.T) {
	tracker := newStatusTracker(60 * time.Second)
	if got := tracker.Fail(time.Now()); len(got) != 0 {
		t.Fatalf("fail without known printers must be empty: %+v", got)
	}
}

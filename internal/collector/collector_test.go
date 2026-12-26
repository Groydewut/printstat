package collector

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"printstat/internal/config"
	"printstat/internal/domain"
)

func testLogger() zerolog.Logger { return zerolog.Nop() }

// captureSink — потокобезопасный Sink для тестов.
type captureSink struct {
	mu       sync.Mutex
	jobs     []Job
	printers []PrinterState
	spooler  []SpoolerUpdate
	toner    []TonerReading
}

func (s *captureSink) OnJob(j Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs = append(s.jobs, j)
}

func (s *captureSink) OnPrinter(st PrinterState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.printers = append(s.printers, st)
}

func (s *captureSink) OnSpooler(u SpoolerUpdate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spooler = append(s.spooler, u)
}

func (s *captureSink) OnToner(r TonerReading) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.toner = append(s.toner, r)
}

func (s *captureSink) jobsSnapshot() []Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Job(nil), s.jobs...)
}

func testCollectorConfig() config.CollectorConfig {
	return config.Default().Collector
}

func TestCollectorNewValidation(t *testing.T) {
	sink := &captureSink{}

	if _, err := New(testCollectorConfig(), nil, testLogger()); err == nil {
		t.Fatal("expected error for nil sink")
	}

	mutate := func(fn func(c *config.CollectorConfig)) config.CollectorConfig {
		c := testCollectorConfig()
		fn(&c)
		return c
	}
	cases := map[string]config.CollectorConfig{
		"zero printers interval": mutate(func(c *config.CollectorConfig) { c.PrintersPollInterval = 0 }),
		"zero spooler interval":  mutate(func(c *config.CollectorConfig) { c.SpoolerPollInterval = -1 }),
		"zero stale after":       mutate(func(c *config.CollectorConfig) { c.StatusStaleAfter = 0 }),
		"zero reconnect":         mutate(func(c *config.CollectorConfig) { c.EventLog.ReconnectDelay = 0 }),
		"empty channel":          mutate(func(c *config.CollectorConfig) { c.EventLog.Channel = "  " }),
		"zero completed id":      mutate(func(c *config.CollectorConfig) { c.EventLog.CompletedEventID = 0 }),
		"zero error id":          mutate(func(c *config.CollectorConfig) { c.EventLog.ErrorEventID = -5 }),
		"jobs zero interval": mutate(func(c *config.CollectorConfig) {
			c.PrintJobs.Enabled = true
			c.PrintJobs.PollInterval = 0
		}),
		"snmp empty community": mutate(func(c *config.CollectorConfig) {
			c.SNMP.Enabled = true
			c.SNMP.Community = ""
		}),
		"snmp bad version": mutate(func(c *config.CollectorConfig) {
			c.SNMP.Enabled = true
			c.SNMP.Version = "3"
		}),
		"snmp bad port": mutate(func(c *config.CollectorConfig) {
			c.SNMP.Enabled = true
			c.SNMP.Port = 70000
		}),
		"snmp bad timeout": mutate(func(c *config.CollectorConfig) {
			c.SNMP.Enabled = true
			c.SNMP.Timeout = 0
		}),
		"snmp bad interval": mutate(func(c *config.CollectorConfig) {
			c.SNMP.Enabled = true
			c.SNMP.PollInterval = 0
		}),
		"snmp negative retries": mutate(func(c *config.CollectorConfig) {
			c.SNMP.Enabled = true
			c.SNMP.Retries = -1
		}),
	}
	for name, cfg := range cases {
		if _, err := New(cfg, sink, testLogger()); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}

	// jobs выключен — нулевой poll_interval допустим.
	if _, err := New(mutate(func(c *config.CollectorConfig) {
		c.PrintJobs.Enabled = false
		c.PrintJobs.PollInterval = 0
	}), sink, testLogger()); err != nil {
		t.Fatalf("valid config with disabled print_jobs rejected: %v", err)
	}
	// snmp выключен — параметры не проверяются.
	if _, err := New(mutate(func(c *config.CollectorConfig) {
		c.SNMP.Enabled = false
		c.SNMP.Community = ""
		c.SNMP.Port = 0
	}), sink, testLogger()); err != nil {
		t.Fatalf("valid config with disabled snmp rejected: %v", err)
	}
}

func TestCollectorStartStop(t *testing.T) {
	cfg := testCollectorConfig()
	cfg.SNMP.Enabled = false
	c, err := New(cfg, &captureSink{}, testLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if c.Running() {
		t.Fatal("collector must not be running before Start")
	}
	// Stop до Start безопасен.
	c.Stop()

	if err := c.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !c.Running() {
		t.Fatal("collector must be running after Start")
	}
	if err := c.Start(t.Context()); err == nil {
		t.Fatal("second Start must fail while running")
	}

	done := make(chan struct{})
	go func() {
		c.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not return in time")
	}
	if c.Running() {
		t.Fatal("collector must not be running after Stop")
	}

	// После Stop можно запустить снова.
	if err := c.Start(t.Context()); err != nil {
		t.Fatalf("restart: %v", err)
	}
	c.Stop()
}

func TestLogLimiter(t *testing.T) {
	l := newLogLimiter(time.Minute)
	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	if ok, sup := l.allow("a", t0); !ok || sup != 0 {
		t.Fatalf("first message: ok=%v sup=%d", ok, sup)
	}
	if ok, _ := l.allow("a", t0.Add(10*time.Second)); ok {
		t.Fatal("repeat within interval must be suppressed")
	}
	if ok, _ := l.allow("a", t0.Add(20*time.Second)); ok {
		t.Fatal("repeat within interval must be suppressed")
	}
	ok, sup := l.allow("a", t0.Add(time.Minute+time.Second))
	if !ok || sup != 2 {
		t.Fatalf("after interval: ok=%v sup=%d, want true,2", ok, sup)
	}
	// Другой текст логируется сразу.
	if ok, sup := l.allow("b", t0.Add(time.Minute+2*time.Second)); !ok || sup != 0 {
		t.Fatalf("different message: ok=%v sup=%d", ok, sup)
	}
	l.reset()
	if ok, _ := l.allow("b", t0.Add(time.Minute+3*time.Second)); !ok {
		t.Fatal("after reset message must be logged")
	}
}

func TestPrinterRegistry(t *testing.T) {
	r := newPrinterRegistry()
	r.replace(map[string]string{
		"Zebra": "10.0.0.9",
		"Alpha": "10.0.0.2",
	})
	got := r.list()
	if len(got) != 2 || got[0].Name != "Alpha" || got[0].IP != "10.0.0.2" || got[1].Name != "Zebra" {
		t.Fatalf("unexpected list: %+v", got)
	}
	// replace заменяет набор целиком (принтер пропал — адрес удалён).
	r.replace(map[string]string{"Alpha": "10.0.0.2"})
	got = r.list()
	if len(got) != 1 || got[0].Name != "Alpha" {
		t.Fatalf("unexpected list after replace: %+v", got)
	}
}

func TestBuildEventQuery(t *testing.T) {
	got := buildEventQuery(307, 372)
	want := "*[System[(EventID=307 or EventID=372 or EventID=805 or EventID=800 or EventID=801)]]"
	if got != want {
		t.Fatalf("query = %q, want %q", got, want)
	}
	// Совпадение error ID с 805 не дублирует условие.
	got = buildEventQuery(805, 805)
	if strings.Count(got, "EventID=805") != 1 || strings.Contains(got, "307") {
		t.Fatalf("unexpected query for custom ids: %q", got)
	}
}

func TestBookmarkXMLShape(t *testing.T) {
	got := bookmarkXML("Microsoft-Windows-PrintService/Operational", 1042)
	want := `<BookmarkList><Bookmark Channel="Microsoft-Windows-PrintService/Operational" RecordId="1042" IsCurrent="True"/></BookmarkList>`
	if got != want {
		t.Fatalf("bookmark = %q, want %q", got, want)
	}
	if !strings.Contains(bookmarkXML(`A&B "C"`, 7), "A&amp;B &#34;C&#34;") &&
		!strings.Contains(bookmarkXML(`A&B "C"`, 7), "A&amp;B &quot;C&quot;") {
		t.Fatalf("bookmark did not escape channel: %q", bookmarkXML(`A&B "C"`, 7))
	}
}

func TestDomainStatusUnusedGuard(t *testing.T) {
	// Статусы, которые коллектор обязан уметь выставлять.
	for _, s := range []string{
		domain.StatusOnline, domain.StatusOffline, domain.StatusError,
		domain.StatusPaperJam, domain.StatusLowToner, domain.StatusBusy, domain.StatusUnknown,
	} {
		if strings.TrimSpace(s) == "" {
			t.Fatal("empty domain status")
		}
	}
}

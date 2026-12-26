package collector

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/rs/zerolog"

	"printstat/internal/config"
	"printstat/internal/domain"
)

func wrapEvent(id int, recordID int, at string, userData string) string {
	return `<Event xmlns="http://schemas.microsoft.com/win/2004/08/events/event"><System>` +
		`<EventID>` + itoa(id) + `</EventID>` +
		`<TimeCreated SystemTime="` + at + `" />` +
		`<EventRecordID>` + itoa(recordID) + `</EventRecordID>` +
		`<Channel>Microsoft-Windows-PrintService/Operational</Channel><Computer>PC-01</Computer>` +
		`</System><UserData>` + userData + `</UserData></Event>`
}

func itoa(n int) string {
	// маленькая замена strconv без лишних импортов в тесте
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func mustParseXML(t *testing.T, s string) RawEvent {
	t.Helper()
	ev, err := parseEventXML(s)
	if err != nil {
		t.Fatalf("parseEventXML: %v", err)
	}
	return ev
}

func TestEventProcessorDurationFromStartEvents(t *testing.T) {
	sink := &captureSink{}
	proc := &eventProcessor{completedID: 307, errorID: 372, cache: newEnrichCache(), sink: sink, log: testLogger()}

	// 800 (в очереди) в 09:15:00, 801 (начало печати) в 09:15:02, 307 в 09:15:06.500.
	proc.handle(mustParseXML(t, wrapEvent(800, 1038, "2026-12-26T09:15:00.0000000Z", `<SpoolJobDiag><JobId>42</JobId></SpoolJobDiag>`)))
	proc.handle(mustParseXML(t, wrapEvent(801, 1039, "2026-12-26T09:15:02.0000000Z", `<PrintJobDiag><JobId>42</JobId></PrintJobDiag>`)))
	proc.handle(mustParseXML(t, event307XML)) // 09:15:04.1234567 → старт 09:15:00 → 4123 мс

	jobs := sink.jobsSnapshot()
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d, want 1", len(jobs))
	}
	j := jobs[0]
	if j.DurationMs == nil || *j.DurationMs != 4123 {
		t.Fatalf("DurationMs = %v, want 4123", j.DurationMs)
	}

	// Более поздний 801 не должен сдвигать старт вперёд.
	proc.handle(mustParseXML(t, wrapEvent(801, 1040, "2026-12-26T09:15:09.0000000Z", `<PrintJobDiag><JobId>42</JobId></PrintJobDiag>`)))
	proc.handle(mustParseXML(t, strings.Replace(event307XML, "<EventRecordID>1042</EventRecordID>", "<EventRecordID>1043</EventRecordID>", 1)))
	jobs = sink.jobsSnapshot()
	if len(jobs) != 2 || jobs[1].DurationMs == nil || *jobs[1].DurationMs != 4123 {
		t.Fatalf("late 801 must not shift start: %+v", jobs)
	}

	// Без события старта duration остаётся nil (в UI «—»).
	proc.handle(mustParseXML(t, wrapEvent(307, 1044, "2026-12-26T09:20:00.0000000Z",
		`<DocumentPrinted><Param1>77</Param1><Param2>D</Param2><Param3>u</Param3><Param4>PC</Param4><Param5>HP LaserJet</Param5><Param7>100</Param7><Param8>1</Param8></DocumentPrinted>`)))
	jobs = sink.jobsSnapshot()
	if len(jobs) != 3 || jobs[2].DurationMs != nil {
		t.Fatalf("job without start event must have nil DurationMs: %+v", jobs[2])
	}

	// Старт не должен приписываться заданию с другим JobId.
	proc.handle(mustParseXML(t, wrapEvent(800, 1045, "2026-12-26T09:25:00.0000000Z", `<SpoolJobDiag><JobId>99</JobId></SpoolJobDiag>`)))
	proc.handle(mustParseXML(t, wrapEvent(307, 1046, "2026-12-26T09:25:05.0000000Z",
		`<DocumentPrinted><Param1>78</Param1><Param2>D</Param2><Param3>u</Param3><Param4>PC</Param4><Param5>HP LaserJet</Param5><Param7>100</Param7><Param8>1</Param8></DocumentPrinted>`)))
	jobs = sink.jobsSnapshot()
	if len(jobs) != 4 || jobs[3].DurationMs != nil {
		t.Fatalf("other job must not get duration: %+v", jobs[3])
	}
}

func TestEnrichCacheStartTTL(t *testing.T) {
	c := newEnrichCache()
	t0 := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	c.putStart(10, t0)
	if got, ok := c.lookupStart(10, t0.Add(5*time.Second)); !ok || !got.Equal(t0) {
		t.Fatalf("lookupStart fresh = %v,%v", got, ok)
	}
	if _, ok := c.lookupStart(10, t0.Add(startTTL+time.Second)); ok {
		t.Fatal("expired start must be ignored")
	}
	if _, ok := c.lookupStart(10, t0.Add(-startFutureLag-time.Second)); ok {
		t.Fatal("start too far in the future must be ignored")
	}
	if _, ok := c.lookupStart(0, t0); ok {
		t.Fatal("jobID 0 must not match")
	}
}

func TestEventProcessorUserFallback(t *testing.T) {
	orig := currentOSUserName
	currentOSUserName = func() string { return `PC\CurrentUser` }
	defer func() { currentOSUserName = orig }()

	sink := &captureSink{}
	cache := newEnrichCache()
	proc := &eventProcessor{completedID: 307, errorID: 372, cache: cache, sink: sink, log: testLogger()}

	// Пустой Param3 у 307 → владелец из WMI Win32_PrintJob.
	cache.putSpool("HP LaserJet", 42, spoolInfo{UserName: `DOMAIN\spooluser`, ColorKnown: true, ObservedAt: time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)})
	proc.handle(mustParseXML(t, strings.Replace(event307XML, `<Param3>DOMAIN\user</Param3>`, `<Param3> </Param3>`, 1)))
	jobs := sink.jobsSnapshot()
	if len(jobs) != 1 || jobs[0].UserName != `DOMAIN\spooluser` {
		t.Fatalf("user from WMI fallback = %+v", jobs)
	}

	// Если WMI не знает владельца — текущий пользователь Windows.
	proc.handle(mustParseXML(t, strings.Replace(event307XML, `<Param1>42</Param1>`, `<Param1>43</Param1>`, 1)))
	// параметр 3 в исходном XML не пустой — проверим пустой явно:
	xmlNoUser := strings.Replace(event307XML, `<Param3>DOMAIN\user</Param3>`, `<Param3></Param3>`, 1)
	xmlNoUser = strings.Replace(xmlNoUser, `<Param1>42</Param1>`, `<Param1>44</Param1>`, 1)
	proc.handle(mustParseXML(t, xmlNoUser))
	jobs = sink.jobsSnapshot()
	if len(jobs) != 3 {
		t.Fatalf("jobs = %d, want 3", len(jobs))
	}
	if jobs[1].UserName != `DOMAIN\user` {
		t.Fatalf("non-empty user must be preserved: %+v", jobs[1])
	}
	if jobs[2].UserName != `PC\CurrentUser` {
		t.Fatalf("user must fall back to current OS user, got %q", jobs[2].UserName)
	}

	// 372 с пустым Param2 → текущий пользователь.
	proc.handle(mustParseXML(t, strings.Replace(event372XML, `<Param2>DOMAIN\user</Param2>`, `<Param2></Param2>`, 1)))
	jobs = sink.jobsSnapshot()
	if len(jobs) != 4 || jobs[3].UserName != `PC\CurrentUser` {
		t.Fatalf("failed job user fallback = %+v", jobs[3])
	}
}

func TestParseStartEvent(t *testing.T) {
	cases := []struct {
		xml  string
		want int64
		ok   bool
	}{
		{`<Event><System><EventID>800</EventID><TimeCreated SystemTime="2026-12-26T09:15:00Z"/><EventRecordID>1</EventRecordID></System><UserData><X><JobId>42</JobId></X></UserData></Event>`, 42, true},
		{`<Event><System><EventID>801</EventID><TimeCreated SystemTime="2026-12-26T09:15:00Z"/><EventRecordID>2</EventRecordID></System><EventData><Data Name="JobID">7</Data></EventData></Event>`, 7, true},
		{`<Event><System><EventID>800</EventID><TimeCreated SystemTime="2026-12-26T09:15:00Z"/><EventRecordID>3</EventRecordID></System><UserData><X><Param1>9</Param1></X></UserData></Event>`, 9, true},
		{`<Event><System><EventID>800</EventID><TimeCreated SystemTime="2026-12-26T09:15:00Z"/><EventRecordID>4</EventRecordID></System><UserData><X><JobId>0</JobId></X></UserData></Event>`, 0, false},
	}
	for i, tc := range cases {
		ev := mustParseXML(t, tc.xml)
		got, err := parseStartEvent(ev)
		if tc.ok && (err != nil || got != tc.want) {
			t.Errorf("case %d: got %d,%v want %d", i, got, err, tc.want)
		}
		if !tc.ok && err == nil {
			t.Errorf("case %d: expected error", i)
		}
	}
}

func TestParseBoolVariantLayout(t *testing.T) {
	unionSize := int(unsafe.Sizeof(uintptr(0)))
	typeOffset := unionSize + 4
	makeBuf := func(val uint32, typ uint32) ([]byte, uint32) {
		buf := make([]byte, typeOffset+4)
		binary.LittleEndian.PutUint32(buf[0:4], val)
		binary.LittleEndian.PutUint32(buf[unionSize:unionSize+4], 1) // Count
		binary.LittleEndian.PutUint32(buf[typeOffset:typeOffset+4], typ)
		return buf, uint32(len(buf))
	}

	buf, used := makeBuf(1, 13)
	if v, err := parseBoolVariant(buf, used); err != nil || !v {
		t.Fatalf("true variant: %v,%v", v, err)
	}
	buf, used = makeBuf(0, 13)
	if v, err := parseBoolVariant(buf, used); err != nil || v {
		t.Fatalf("false variant: %v,%v", v, err)
	}
	// Тип не Boolean (например, UInt32) — ошибка, а не ложное «отключён».
	buf, used = makeBuf(1, 8)
	if _, err := parseBoolVariant(buf, used); err == nil {
		t.Fatal("expected type error")
	}
	// Старый ошибочный формат (Type по смещению 0) не должен считаться валидным.
	old := make([]byte, 16)
	binary.LittleEndian.PutUint32(old[0:4], 13)
	binary.LittleEndian.PutUint32(old[8:12], 1)
	if _, err := parseBoolVariant(old, uint32(len(old))); err == nil {
		t.Fatal("old mislayout must not parse as boolean")
	}
	// Слишком короткий буфер.
	if _, err := parseBoolVariant(make([]byte, 4), 4); err == nil {
		t.Fatal("expected short buffer error")
	}
}

func TestEventLogManagerAutoAttemptAndStatus(t *testing.T) {
	cfg := config.Default().Collector.EventLog
	cfg.AutoEnable = true
	m := newEventLogManager(cfg, zerolog.Nop())

	if got := m.Status(); got.Channel != cfg.Channel || !got.AutoEnable || got.Known || got.Enabled || got.Error != "" {
		t.Fatalf("unexpected initial status: %+v", got)
	}
	if !m.claimAutoAttempt() {
		t.Fatal("first auto attempt must be allowed")
	}
	if m.claimAutoAttempt() {
		t.Fatal("second auto attempt must be denied within session")
	}
	m.setCheckResult(false)
	st := m.Status()
	if !st.Known || st.Enabled || st.Subscribed || st.Error != "" {
		t.Fatalf("disabled status: %+v", st)
	}
	m.setEnableError(EventLogErrorCancelled)
	st = m.Status()
	if !st.Known || st.Enabled || st.Error != EventLogErrorCancelled {
		t.Fatalf("cancelled status: %+v", st)
	}
	m.setCheckResult(true)
	st = m.Status()
	if !st.Known || !st.Enabled || st.Error != "" {
		t.Fatalf("enabled status must clear error: %+v", st)
	}

	cfg.AutoEnable = false
	m2 := newEventLogManager(cfg, zerolog.Nop())
	if m2.claimAutoAttempt() {
		t.Fatal("auto attempt must be denied when auto_enable=false")
	}
}

// TestManagerStatusHelper защищает от случайного удаления полей статуса.
func TestEventLogReadyErrorKinds(t *testing.T) {
	for _, code := range []string{EventLogErrorCheckFailed, EventLogErrorCancelled, EventLogErrorEnable, EventLogErrorUnsupported} {
		if strings.TrimSpace(code) == "" {
			t.Fatal("empty error code")
		}
	}
	if domain.JobStatusCompleted == "" || domain.JobStatusFailed == "" {
		t.Fatal("empty domain job status")
	}
}

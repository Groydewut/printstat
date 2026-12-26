package collector

import (
	"strings"
	"testing"
	"time"

	"printstat/internal/domain"
)

const event307XML = `<Event xmlns="http://schemas.microsoft.com/win/2004/08/events/event">
  <System>
    <Provider Name="Microsoft-Windows-PrintService" Guid="{747EF6FD-E535-4D16-B510-42C90F6873A1}" />
    <EventID>307</EventID>
    <Version>1</Version>
    <Level>4</Level>
    <Task>307</Task>
    <Opcode>0</Opcode>
    <Keywords>0x8020000000000000</Keywords>
    <TimeCreated SystemTime="2026-12-26T09:15:04.1234567Z" />
    <EventRecordID>1042</EventRecordID>
    <Correlation />
    <Execution ProcessID="1234" ThreadID="5678" />
    <Channel>Microsoft-Windows-PrintService/Operational</Channel>
    <Computer>PC-01</Computer>
    <Security UserID="S-1-5-18" />
  </System>
  <UserData>
    <DocumentPrinted xmlns="http://manifold.microsoft.com">
      <Param1>42</Param1>
      <Param2>Отчёт.docx</Param2>
      <Param3>DOMAIN\user</Param3>
      <Param4>PC-01</Param4>
      <Param5>HP LaserJet</Param5>
      <Param6>IP_192.168.1.50</Param6>
      <Param7>102400</Param7>
      <Param8>5</Param8>
    </DocumentPrinted>
  </UserData>
</Event>`

const event372XML = `<Event xmlns="http://schemas.microsoft.com/win/2004/08/events/event">
  <System>
    <Provider Name="Microsoft-Windows-PrintService" />
    <EventID>372</EventID>
    <TimeCreated SystemTime="2026-12-26T10:00:00.0000000Z" />
    <EventRecordID>1043</EventRecordID>
    <Channel>Microsoft-Windows-PrintService/Operational</Channel>
    <Computer>PC-01</Computer>
  </System>
  <UserData>
    <PrintOnProcFailedEd xmlns="http://manifold.microsoft.com">
      <Param1>Бюллетень.pdf</Param1>
      <Param2>DOMAIN\user</Param2>
      <Param3>HP LaserJet</Param3>
      <Param4>RAW</Param4>
      <Param5>2048</Param5>
      <Param6>0</Param6>
      <Param7>12</Param7>
      <Param8>3</Param8>
      <Param9>PC-01</Param9>
      <Param10>0x00000709</Param10>
    </PrintOnProcFailedEd>
  </UserData>
</Event>`

const event805XML = `<Event xmlns="http://schemas.microsoft.com/win/2004/08/events/event">
  <System>
    <Provider Name="Microsoft-Windows-PrintService" />
    <EventID>805</EventID>
    <TimeCreated SystemTime="2026-12-26T09:15:02.0000000Z" />
    <EventRecordID>1041</EventRecordID>
    <Channel>Microsoft-Windows-PrintService/Operational</Channel>
    <Computer>PC-01</Computer>
  </System>
  <UserData>
    <RenderJobDiag xmlns="http://manifold.microsoft.com">
      <JobId>42</JobId>
      <Color>Color</Color>
      <Copies>3</Copies>
    </RenderJobDiag>
  </UserData>
</Event>`

func event805ColorXML(color string) string {
	return strings.Replace(event805XML, "<Color>Color</Color>", "<Color>"+color+"</Color>", 1)
}

func TestParseEventXML307(t *testing.T) {
	ev, err := parseEventXML(event307XML)
	if err != nil {
		t.Fatalf("parseEventXML: %v", err)
	}
	if ev.EventID != 307 || ev.RecordID != 1042 || ev.Computer != "PC-01" {
		t.Fatalf("unexpected header: %+v", ev)
	}
	if ev.Channel != "Microsoft-Windows-PrintService/Operational" {
		t.Fatalf("channel = %q", ev.Channel)
	}
	wantTime := time.Date(2026, 12, 26, 9, 15, 4, 123456700, time.UTC)
	if !ev.TimeCreated.Equal(wantTime) || ev.TimeCreated.Location() != time.UTC {
		t.Fatalf("TimeCreated = %v, want %v (UTC)", ev.TimeCreated, wantTime)
	}
	if ev.Fields["Param1"] != "42" || ev.Fields["Param2"] != "Отчёт.docx" ||
		ev.Fields["Param3"] != `DOMAIN\user` || ev.Fields["Param5"] != "HP LaserJet" ||
		ev.Fields["Param8"] != "5" {
		t.Fatalf("unexpected fields: %+v", ev.Fields)
	}

	job, err := buildCompletedJob(ev)
	if err != nil {
		t.Fatalf("buildCompletedJob: %v", err)
	}
	if job.JobID != 42 || job.PrinterName != "HP LaserJet" || job.DocumentName != "Отчёт.docx" ||
		job.UserName != `DOMAIN\user` || job.MachineName != "PC-01" {
		t.Fatalf("unexpected job identity: %+v", job)
	}
	if job.Pages != 5 || job.Copies != 1 || job.SizeBytes != 102400 || job.IsColor {
		t.Fatalf("unexpected job metrics: %+v", job)
	}
	if job.Status != domain.JobStatusCompleted || job.ErrorCode != 0 || job.JobID != 42 {
		t.Fatalf("unexpected job status: %+v", job)
	}
	if !job.PrintedAt.Equal(wantTime) {
		t.Fatalf("PrintedAt = %v", job.PrintedAt)
	}
	if job.EventRecordID != 1042 || job.EventUID == "" {
		t.Fatalf("missing event identity: %+v", job)
	}
	if !strings.HasPrefix(job.EventUID, "307:HP LaserJet:42:1042:") {
		t.Fatalf("unexpected EventUID %q", job.EventUID)
	}
}

func TestParseEventXML372(t *testing.T) {
	ev, err := parseEventXML(event372XML)
	if err != nil {
		t.Fatalf("parseEventXML: %v", err)
	}
	job, err := buildFailedJob(ev)
	if err != nil {
		t.Fatalf("buildFailedJob: %v", err)
	}
	if job.Status != domain.JobStatusFailed || job.JobID != 0 {
		t.Fatalf("unexpected status/jobid: %+v", job)
	}
	if job.PrinterName != "HP LaserJet" || job.DocumentName != "Бюллетень.pdf" ||
		job.UserName != `DOMAIN\user` || job.MachineName != "PC-01" {
		t.Fatalf("unexpected job identity: %+v", job)
	}
	if job.Pages != 12 || job.SizeBytes != 2048 || job.Copies != 1 {
		t.Fatalf("unexpected job metrics: %+v", job)
	}
	if job.ErrorCode != 0x709 {
		t.Fatalf("ErrorCode = %d, want %d", job.ErrorCode, 0x709)
	}
	if !strings.HasPrefix(job.EventUID, "372:HP LaserJet:0:1043:") {
		t.Fatalf("unexpected EventUID %q", job.EventUID)
	}
}

func TestParseEventXML805(t *testing.T) {
	ev, err := parseEventXML(event805XML)
	if err != nil {
		t.Fatalf("parseEventXML: %v", err)
	}
	if ev.EventID != 805 || ev.Fields["JobId"] != "42" || ev.Fields["Color"] != "Color" || ev.Fields["Copies"] != "3" {
		t.Fatalf("unexpected 805 event: %+v", ev)
	}
	info, err := parseRenderEvent(ev)
	if err != nil {
		t.Fatalf("parseRenderEvent: %v", err)
	}
	if info.JobID != 42 || info.Copies != 3 || !info.IsColor || !info.ColorKnown {
		t.Fatalf("unexpected render info: %+v", info)
	}

	// Отсутствующий/нераспознанный Color — Copies всё равно известны, цвет неизвестен.
	mono, err := parseEventXML(event805ColorXML("Monochrome"))
	if err != nil {
		t.Fatalf("parse monochrome 805: %v", err)
	}
	info, err = parseRenderEvent(mono)
	if err != nil {
		t.Fatalf("parseRenderEvent monochrome: %v", err)
	}
	if info.IsColor || !info.ColorKnown {
		t.Fatalf("monochrome must be recognized: %+v", info)
	}
	unknown, _ := parseEventXML(event805ColorXML(""))
	info, err = parseRenderEvent(unknown)
	if err != nil {
		t.Fatalf("parseRenderEvent empty color: %v", err)
	}
	if info.IsColor || info.ColorKnown {
		t.Fatalf("empty color must be unknown: %+v", info)
	}

	// Без JobId событие 805 непригодно.
	broken, err := parseEventXML(strings.Replace(event805XML, "<JobId>42</JobId>", "", 1))
	if err != nil {
		t.Fatalf("parse 805 without job id: %v", err)
	}
	if _, err := parseRenderEvent(broken); err == nil {
		t.Fatal("expected error for 805 without JobId")
	}
}

func TestParseEventXMLEventDataFallback(t *testing.T) {
	xmlText := `<Event xmlns="http://schemas.microsoft.com/win/2004/08/events/event">
  <System>
    <EventID>372</EventID>
    <TimeCreated SystemTime="2026-12-26T10:00:00Z" />
    <EventRecordID>7</EventRecordID>
    <Channel>Microsoft-Windows-PrintService/Operational</Channel>
  </System>
  <EventData>
    <Data Name="Param1">doc.txt</Data>
    <Data Name="Param2">user</Data>
    <Data Name="Param3">Printer A</Data>
    <Data Name="Param5">100</Data>
    <Data Name="Param7">2</Data>
    <Data Name="Param10">5</Data>
  </EventData>
</Event>`
	ev, err := parseEventXML(xmlText)
	if err != nil {
		t.Fatalf("parseEventXML: %v", err)
	}
	if ev.Fields["Param1"] != "doc.txt" || ev.Fields["Param10"] != "5" || ev.Fields["Param3"] != "Printer A" {
		t.Fatalf("unexpected EventData fields: %+v", ev.Fields)
	}
	job, err := buildFailedJob(ev)
	if err != nil {
		t.Fatalf("buildFailedJob: %v", err)
	}
	if job.ErrorCode != 5 || job.Pages != 2 || job.SizeBytes != 100 {
		t.Fatalf("unexpected job: %+v", job)
	}
}

func TestParseEventXMLInvalid(t *testing.T) {
	cases := map[string]string{
		"not xml":          `broken`,
		"missing event id": `<Event><System><TimeCreated SystemTime="2026-12-26T10:00:00Z"/></System></Event>`,
		"missing time":     `<Event><System><EventID>307</EventID></System></Event>`,
		"bad time":         `<Event><System><EventID>307</EventID><TimeCreated SystemTime="yesterday"/></System></Event>`,
	}
	for name, xmlText := range cases {
		if _, err := parseEventXML(xmlText); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestBuildCompletedJobValidation(t *testing.T) {
	// Нет имени принтера (Param5) — задание отбрасывается.
	ev, err := parseEventXML(strings.Replace(event307XML, "<Param5>HP LaserJet</Param5>", "<Param5> </Param5>", 1))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, err := buildCompletedJob(ev); err == nil {
		t.Fatal("expected error for 307 without printer name")
	}

	// Нет Param3 (пользователя/принтера в 372) — отбрасывается.
	failed, err := parseEventXML(strings.Replace(event372XML, "<Param3>HP LaserJet</Param3>", "", 1))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, err := buildFailedJob(failed); err == nil {
		t.Fatal("expected error for 372 without printer name")
	}
}

func TestBuildCompletedJobDefaultsOnGarbageNumbers(t *testing.T) {
	xmlText := `<Event><System><EventID>307</EventID>
<TimeCreated SystemTime="2026-12-26T10:00:00Z"/><EventRecordID>9</EventRecordID></System>
<UserData><DocumentPrinted><Param1>abc</Param1><Param2>Doc</Param2><Param3>u</Param3>
<Param4>pc</Param4><Param5>P</Param5><Param7>-10</Param7><Param8>-3</Param8></DocumentPrinted></UserData></Event>`
	ev, err := parseEventXML(xmlText)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	job, err := buildCompletedJob(ev)
	if err != nil {
		t.Fatalf("buildCompletedJob: %v", err)
	}
	if job.JobID != 0 || job.Pages != 0 || job.SizeBytes != 0 {
		t.Fatalf("garbage numbers must clamp to zero: %+v", job)
	}
}

func TestMakeEventUIDStableAndDistinct(t *testing.T) {
	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	a := makeEventUID(307, "P", 5, 10, t0)
	b := makeEventUID(307, "P", 5, 10, t0)
	if a != b {
		t.Fatalf("same event must produce same UID: %q != %q", a, b)
	}
	if a == makeEventUID(307, "P", 5, 11, t0) || a == makeEventUID(307, "P2", 5, 10, t0) ||
		a == makeEventUID(372, "P", 5, 10, t0) || a == makeEventUID(307, "P", 5, 10, t0.Add(time.Second)) {
		t.Fatal("distinct events must produce distinct UIDs")
	}
}

func TestEventProcessorEnrichment(t *testing.T) {
	sink := &captureSink{}
	cache := newEnrichCache()
	proc := &eventProcessor{
		completedID: 307,
		errorID:     372,
		cache:       cache,
		sink:        sink,
		log:         testLogger(),
	}

	handleXML := func(xmlText string) {
		t.Helper()
		ev, err := parseEventXML(xmlText)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		proc.handle(ev)
	}

	// 805 приходит раньше 307 и обогащает его копиями и цветом.
	handleXML(event805XML)
	handleXML(event307XML)
	// Постороннее событие игнорируется.
	handleXML(strings.Replace(event307XML, "<EventID>307</EventID>", "<EventID>999</EventID>", 1))

	jobs := sink.jobsSnapshot()
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d, want 1", len(jobs))
	}
	job := jobs[0]
	if job.Copies != 3 || !job.IsColor {
		t.Fatalf("307 not enriched from 805: copies=%d color=%v", job.Copies, job.IsColor)
	}
	if job.Pages != 5 {
		t.Fatalf("pages must remain pages-per-copy: %d", job.Pages)
	}

	// 372 проходит без обогащения.
	handleXML(event372XML)
	jobs = sink.jobsSnapshot()
	if len(jobs) != 2 || jobs[1].Status != domain.JobStatusFailed || jobs[1].ErrorCode != 0x709 {
		t.Fatalf("372 not delivered: %+v", jobs)
	}

	// Повторная доставка того же 307 даёт тот же EventUID (дедупликация в сервисе/БД).
	handleXML(event307XML)
	jobs = sink.jobsSnapshot()
	if len(jobs) != 3 || jobs[2].EventUID != jobs[0].EventUID {
		t.Fatalf("duplicate 307 must keep the same EventUID: %+v", jobs)
	}
}

func TestEventProcessorRenderOnlyForMatchingJobID(t *testing.T) {
	sink := &captureSink{}
	proc := &eventProcessor{completedID: 307, errorID: 372, cache: newEnrichCache(), sink: sink, log: testLogger()}

	// 805 для JobId=42 не должен обогащать 307 с JobId=77.
	ev805, _ := parseEventXML(event805XML)
	proc.handle(ev805)
	ev307, _ := parseEventXML(strings.Replace(event307XML, "<Param1>42</Param1>", "<Param1>77</Param1>", 1))
	proc.handle(ev307)

	jobs := sink.jobsSnapshot()
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d, want 1", len(jobs))
	}
	if jobs[0].Copies != 1 || jobs[0].IsColor {
		t.Fatalf("unrelated 805 must not enrich job: copies=%d color=%v", jobs[0].Copies, jobs[0].IsColor)
	}
}

func TestEventProcessorColorFromSpoolWhenRenderColorUnknown(t *testing.T) {
	sink := &captureSink{}
	cache := newEnrichCache()
	proc := &eventProcessor{completedID: 307, errorID: 372, cache: cache, sink: sink, log: testLogger()}

	ev805, _ := parseEventXML(event805ColorXML(""))
	proc.handle(ev805)
	cache.putSpool("HP LaserJet", 42, spoolInfo{IsColor: true, ColorKnown: true, ObservedAt: ev805.TimeCreated.Add(time.Second)})

	ev307, _ := parseEventXML(event307XML)
	proc.handle(ev307)

	jobs := sink.jobsSnapshot()
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d, want 1", len(jobs))
	}
	if jobs[0].Copies != 3 {
		t.Fatalf("copies from 805 = %d, want 3", jobs[0].Copies)
	}
	if !jobs[0].IsColor {
		t.Fatal("color must fall back to Win32_PrintJob spool info")
	}
}

func TestEventProcessorSkipsMalformedEvents(t *testing.T) {
	sink := &captureSink{}
	proc := &eventProcessor{completedID: 307, errorID: 372, cache: newEnrichCache(), sink: sink, log: testLogger()}

	proc.handle(RawEvent{EventID: 307, RecordID: 1, TimeCreated: time.Now().UTC(), Fields: map[string]string{}})
	proc.handle(RawEvent{EventID: 372, RecordID: 2, TimeCreated: time.Now().UTC(), Fields: map[string]string{}})
	proc.handle(RawEvent{EventID: 805, RecordID: 3, TimeCreated: time.Now().UTC(), Fields: map[string]string{}})

	if jobs := sink.jobsSnapshot(); len(jobs) != 0 {
		t.Fatalf("malformed events must not produce jobs: %+v", jobs)
	}
}

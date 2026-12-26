package collector

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os/user"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"printstat/internal/domain"
)

const (
	eventIDCompleted  = 307 // документ напечатан
	eventIDFailed     = 372 // ошибка печати задания
	eventIDStartSpool = 800 // задание встало в очередь печати (старт)
	eventIDStartPrint = 801 // задание начало печататься
	eventIDRender     = 805 // параметры рендеринга: JobId, Copies, Color
)

// RawEvent — событие журнала Windows, разобранное из XML EvtRender.
type RawEvent struct {
	EventID     int
	RecordID    int64
	TimeCreated time.Time
	Computer    string
	Channel     string
	Fields      map[string]string // Param1.. / JobId / Copies / Color ... (локальные имена элементов)
}

type xmlEvent struct {
	System struct {
		Provider struct {
			Name string `xml:"Name,attr"`
		} `xml:"Provider"`
		EventID     int `xml:"EventID"`
		TimeCreated struct {
			SystemTime string `xml:"SystemTime,attr"`
		} `xml:"TimeCreated"`
		EventRecordID int64  `xml:"EventRecordID"`
		Computer      string `xml:"Computer"`
		Channel       string `xml:"Channel"`
	} `xml:"System"`
	UserData struct {
		Inner []byte `xml:",innerxml"`
	} `xml:"UserData"`
	EventData struct {
		Data []struct {
			Name  string `xml:"Name,attr"`
			Value string `xml:",chardata"`
		} `xml:"Data"`
	} `xml:"EventData"`
}

type xmlNode struct {
	XMLName xml.Name
	Text    string    `xml:",chardata"`
	Nodes   []xmlNode `xml:",any"`
}

func collectLeafFields(n *xmlNode, fields map[string]string) {
	if len(n.Nodes) == 0 {
		if v := strings.TrimSpace(n.Text); v != "" {
			if _, exists := fields[n.XMLName.Local]; !exists {
				fields[n.XMLName.Local] = v
			}
		}
		return
	}
	for i := range n.Nodes {
		collectLeafFields(&n.Nodes[i], fields)
	}
}

// parseEventXML разбирает XML одного события Windows.
// Поддерживает UserData с произвольной вложенностью (PrintService использует
// DocumentPrinted/PrintOnProcFailedEd/RenderJobDiag с дочерними ParamN/JobId/...)
// и резервный вариант с EventData/Data Name="...".
func parseEventXML(xmlText string) (RawEvent, error) {
	var xe xmlEvent
	if err := xml.Unmarshal([]byte(xmlText), &xe); err != nil {
		return RawEvent{}, fmt.Errorf("event xml: %w", err)
	}
	sys := xe.System
	if sys.EventID == 0 {
		return RawEvent{}, errors.New("event xml: missing System.EventID")
	}
	ts := strings.TrimSpace(sys.TimeCreated.SystemTime)
	if ts == "" {
		return RawEvent{}, errors.New("event xml: missing System.TimeCreated")
	}
	created, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return RawEvent{}, fmt.Errorf("event xml: TimeCreated %q: %w", ts, err)
	}

	fields := make(map[string]string)
	if inner := bytes.TrimSpace(xe.UserData.Inner); len(inner) > 0 {
		wrapped := make([]byte, 0, len(inner)+13)
		wrapped = append(wrapped, "<root>"...)
		wrapped = append(wrapped, inner...)
		wrapped = append(wrapped, "</root>"...)
		var root xmlNode
		if err := xml.Unmarshal(wrapped, &root); err != nil {
			return RawEvent{}, fmt.Errorf("event xml: UserData: %w", err)
		}
		for i := range root.Nodes {
			collectLeafFields(&root.Nodes[i], fields)
		}
	}
	for _, d := range xe.EventData.Data {
		name := strings.TrimSpace(d.Name)
		if name == "" {
			continue
		}
		if _, exists := fields[name]; !exists {
			fields[name] = strings.TrimSpace(d.Value)
		}
	}

	return RawEvent{
		EventID:     sys.EventID,
		RecordID:    sys.EventRecordID,
		TimeCreated: created.UTC(),
		Computer:    strings.TrimSpace(sys.Computer),
		Channel:     strings.TrimSpace(sys.Channel),
		Fields:      fields,
	}, nil
}

// buildEventQuery формирует XPath-запрос подписки на 307, 372, 800/801 и 805.
func buildEventQuery(completedID, errorID int) string {
	ids := make([]string, 0, 5)
	add := func(id int) {
		s := strconv.Itoa(id)
		for _, existing := range ids {
			if existing == s {
				return
			}
		}
		ids = append(ids, s)
	}
	add(completedID)
	add(errorID)
	add(eventIDRender)
	add(eventIDStartSpool)
	add(eventIDStartPrint)
	return "*[System[(EventID=" + strings.Join(ids, " or EventID=") + ")]]"
}

func fieldInt(fields map[string]string, name string) (int64, error) {
	s := strings.TrimSpace(fields[name])
	if s == "" {
		return 0, fmt.Errorf("field %s is empty", name)
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("field %s = %q: %w", name, s, err)
	}
	return v, nil
}

func fieldIntOrZero(fields map[string]string, name string) int64 {
	v, err := fieldInt(fields, name)
	if err != nil {
		return 0
	}
	return v
}

func clampPages(n int64) int {
	if n <= 0 {
		return 0
	}
	maxInt := int64(^uint(0) >> 1)
	if n > maxInt {
		return int(maxInt)
	}
	return int(n)
}

// makeEventUID строит стабильный ключ дедупликации задания:
// EventID, принтер, JobId (0 для 372), EventRecordID и время события.
// Повторная доставка того же события даёт тот же UID.
func makeEventUID(eventID int, printer string, jobID, recordID int64, at time.Time) string {
	return fmt.Sprintf("%d:%s:%d:%d:%d", eventID, strings.TrimSpace(printer), jobID, recordID, at.UTC().UnixNano())
}

// buildCompletedJob преобразует событие 307 в задание (без обогащения из 805/WMI).
func buildCompletedJob(ev RawEvent) (Job, error) {
	f := ev.Fields
	printer := strings.TrimSpace(f["Param5"])
	if printer == "" {
		return Job{}, errors.New("event 307: empty printer name (Param5)")
	}
	jobID := fieldIntOrZero(f, "Param1")
	pages := fieldIntOrZero(f, "Param8")
	size := fieldIntOrZero(f, "Param7")
	if size < 0 {
		size = 0
	}
	return Job{
		EventUID:      makeEventUID(ev.EventID, printer, jobID, ev.RecordID, ev.TimeCreated),
		EventRecordID: ev.RecordID,
		JobID:         jobID,
		PrinterName:   printer,
		UserName:      strings.TrimSpace(f["Param3"]),
		DocumentName:  strings.TrimSpace(f["Param2"]),
		Pages:         clampPages(pages),
		Copies:        1,
		SizeBytes:     size,
		Status:        domain.JobStatusCompleted,
		MachineName:   strings.TrimSpace(f["Param4"]),
		PrintedAt:     ev.TimeCreated,
	}, nil
}

// buildFailedJob преобразует событие 372 в задание со статусом Failed.
func buildFailedJob(ev RawEvent) (Job, error) {
	f := ev.Fields
	printer := strings.TrimSpace(f["Param3"])
	if printer == "" {
		return Job{}, errors.New("event 372: empty printer name (Param3)")
	}
	pages := fieldIntOrZero(f, "Param7")
	if pages <= 0 {
		pages = fieldIntOrZero(f, "Param8")
	}
	size := fieldIntOrZero(f, "Param5")
	if size < 0 {
		size = 0
	}
	var errCode int
	if raw := strings.TrimSpace(f["Param10"]); raw != "" {
		if v, err := strconv.ParseUint(raw, 0, 32); err == nil {
			errCode = int(v)
		}
	}
	return Job{
		EventUID:      makeEventUID(ev.EventID, printer, 0, ev.RecordID, ev.TimeCreated),
		EventRecordID: ev.RecordID,
		JobID:         0,
		PrinterName:   printer,
		UserName:      strings.TrimSpace(f["Param2"]),
		DocumentName:  strings.TrimSpace(f["Param1"]),
		Pages:         clampPages(pages),
		Copies:        1,
		SizeBytes:     size,
		Status:        domain.JobStatusFailed,
		ErrorCode:     errCode,
		MachineName:   strings.TrimSpace(f["Param9"]),
		PrintedAt:     ev.TimeCreated,
	}, nil
}

// renderInfo — параметры рендеринга задания из события 805 (RenderJobDiag).
type renderInfo struct {
	JobID      int64
	Copies     int
	IsColor    bool
	ColorKnown bool
	ObservedAt time.Time
}

func parseRenderEvent(ev RawEvent) (renderInfo, error) {
	f := ev.Fields
	jobID := fieldIntOrZero(f, "JobId")
	if jobID == 0 {
		jobID = fieldIntOrZero(f, "JobID")
	}
	if jobID == 0 {
		jobID = fieldIntOrZero(f, "Param1")
	}
	if jobID <= 0 {
		return renderInfo{}, errors.New("event 805: missing or invalid JobId")
	}
	copies := int(fieldIntOrZero(f, "Copies"))
	if copies <= 0 {
		copies = 1
	}
	color, colorKnown := parseColorValue(f["Color"])
	return renderInfo{
		JobID:      jobID,
		Copies:     copies,
		IsColor:    color,
		ColorKnown: colorKnown,
		ObservedAt: ev.TimeCreated,
	}, nil
}

// parseStartEvent извлекает JobId из событий старта задания (800/801).
func parseStartEvent(ev RawEvent) (int64, error) {
	f := ev.Fields
	jobID := fieldIntOrZero(f, "JobId")
	if jobID == 0 {
		jobID = fieldIntOrZero(f, "JobID")
	}
	if jobID == 0 {
		jobID = fieldIntOrZero(f, "Param1")
	}
	if jobID <= 0 {
		return 0, fmt.Errorf("event %d: missing or invalid JobId", ev.EventID)
	}
	return jobID, nil
}

// parseColorValue интерпретирует значение Color из 805 (RenderJobDiag)
// и Win32_PrintJob.Color. known=false — поле отсутствует или не распознано.
func parseColorValue(s string) (value, known bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "color", "colour", "true", "1", "yes":
		return true, true
	case "monochrome", "mono", "false", "0", "no":
		return false, true
	default:
		return false, false
	}
}

// eventProcessor преобразует события журнала в задания и передаёт их в Sink.
// Вызывается последовательно из одной горутины (eventlog).
type eventProcessor struct {
	completedID int
	errorID     int
	cache       *enrichCache
	sink        Sink
	log         zerolog.Logger
}

func (p *eventProcessor) handle(ev RawEvent) {
	switch ev.EventID {
	case eventIDStartSpool, eventIDStartPrint:
		jobID, err := parseStartEvent(ev)
		if err != nil {
			p.log.Warn().Err(err).Int64("record_id", ev.RecordID).Msg("eventlog: событие старта задания пропущено")
			return
		}
		if p.cache != nil {
			p.cache.putStart(jobID, ev.TimeCreated)
		}
	case eventIDRender:
		info, err := parseRenderEvent(ev)
		if err != nil {
			p.log.Warn().Err(err).Int64("record_id", ev.RecordID).Msg("eventlog: событие 805 пропущено")
			return
		}
		if p.cache != nil {
			p.cache.putRender(info)
		}
	case p.completedID:
		job, err := buildCompletedJob(ev)
		if err != nil {
			p.log.Warn().Err(err).Int64("record_id", ev.RecordID).Msg("eventlog: событие 307 пропущено")
			return
		}
		if p.cache != nil {
			job.Copies, job.IsColor = p.cache.lookup(job.JobID, job.PrinterName, ev.TimeCreated)
			if start, ok := p.cache.lookupStart(job.JobID, ev.TimeCreated); ok {
				ms := ev.TimeCreated.Sub(start).Milliseconds()
				if ms < 0 {
					ms = 0
				}
				job.DurationMs = &ms
			}
		}
		p.resolveUser(&job, ev.TimeCreated, true)
		p.sink.OnJob(job)
	case p.errorID:
		job, err := buildFailedJob(ev)
		if err != nil {
			p.log.Warn().Err(err).Int64("record_id", ev.RecordID).Msg("eventlog: событие 372 пропущено")
			return
		}
		p.resolveUser(&job, ev.TimeCreated, false)
		p.sink.OnJob(job)
	default:
		// Постороннее событие (например, если ID в конфиге изменены) — игнорируем.
	}
}

// currentOSUserName — имя текущего пользователя Windows (для fallback, когда
// в событии нет пользователя). Переменная для подмены в тестах.
var currentOSUserName = func() string {
	u, err := user.Current()
	if err != nil || u == nil {
		return ""
	}
	return strings.TrimSpace(u.Username)
}

// isUsableUserName отсекает пустые и заведомо служебные значения имени.
func isUsableUserName(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	switch strings.ToLower(s) {
	case "-", "—", "n/a", "unknown", "неизвестно":
		return false
	}
	return true
}

// resolveUser дополняет имя пользователя: WMI Win32_PrintJob (Owner), затем
// текущий пользователь Windows.
func (p *eventProcessor) resolveUser(job *Job, at time.Time, trySpool bool) {
	if isUsableUserName(job.UserName) {
		job.UserName = strings.TrimSpace(job.UserName)
		return
	}
	if trySpool && p.cache != nil {
		if u := p.cache.lookupSpoolUser(job.JobID, job.PrinterName, at); isUsableUserName(u) {
			job.UserName = strings.TrimSpace(u)
			return
		}
	}
	if u := currentOSUserName(); isUsableUserName(u) {
		job.UserName = u
		return
	}
	job.UserName = ""
}

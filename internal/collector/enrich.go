package collector

import (
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	renderTTL       = 2 * time.Minute
	spoolTTL        = 5 * time.Minute
	startTTL        = 30 * time.Minute
	renderFutureLag = 5 * time.Second
	spoolFutureLag  = 2 * time.Minute
	startFutureLag  = 5 * time.Second
)

type cachedRender struct {
	copies     int
	isColor    bool
	colorKnown bool
	observedAt time.Time
}

type cachedSpool struct {
	isColor    bool
	colorKnown bool
	userName   string
	observedAt time.Time
}

type cachedStart struct {
	observedAt time.Time
}

// spoolInfo — данные активного задания из WMI Win32_PrintJob.
type spoolInfo struct {
	IsColor    bool
	ColorKnown bool
	UserName   string
	ObservedAt time.Time
}

// enrichCache сопоставляет событию 307 (Completed) параметры, которые есть
// только в других источниках: Copies/Color из события 805 (RenderJobDiag),
// время старта из 800 (Spooling job) / 801 (Printing job), а Color и Owner —
// из WMI Win32_PrintJob. JobId спулера переиспользуется (wrap после
// 255/65535), поэтому записи ограничены по времени и по близости к событию.
type enrichCache struct {
	mu     sync.Mutex
	render map[int64]cachedRender
	spool  map[string]cachedSpool
	start  map[int64]cachedStart
}

func newEnrichCache() *enrichCache {
	return &enrichCache{
		render: make(map[int64]cachedRender),
		spool:  make(map[string]cachedSpool),
		start:  make(map[int64]cachedStart),
	}
}

func spoolKey(printer string, jobID int64) string {
	return strings.ToLower(strings.TrimSpace(printer)) + "|" + strconv.FormatInt(jobID, 10)
}

func (c *enrichCache) putRender(info renderInfo) {
	if info.JobID <= 0 || info.ObservedAt.IsZero() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.render[info.JobID] = cachedRender{
		copies:     info.Copies,
		isColor:    info.IsColor,
		colorKnown: info.ColorKnown,
		observedAt: info.ObservedAt,
	}
	cutoff := info.ObservedAt.Add(-renderTTL)
	for id, r := range c.render {
		if r.observedAt.Before(cutoff) {
			delete(c.render, id)
		}
	}
}

// putStart запоминает время старта задания (события 800/801).
func (c *enrichCache) putStart(jobID int64, at time.Time) {
	if jobID <= 0 || at.IsZero() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if prev, ok := c.start[jobID]; ok && !prev.observedAt.After(at) {
		return // 801 после 800 не сдвигает старт вперёд
	}
	c.start[jobID] = cachedStart{observedAt: at}
	cutoff := at.Add(-startTTL)
	for id, s := range c.start {
		if s.observedAt.Before(cutoff) {
			delete(c.start, id)
		}
	}
}

// lookupStart возвращает время старта задания для события 307.
func (c *enrichCache) lookupStart(jobID int64, at time.Time) (time.Time, bool) {
	if jobID <= 0 {
		return time.Time{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.start[jobID]
	if !ok {
		return time.Time{}, false
	}
	if s.observedAt.After(at.Add(startFutureLag)) || at.Sub(s.observedAt) > startTTL {
		return time.Time{}, false
	}
	return s.observedAt, true
}

func (c *enrichCache) putSpool(printer string, jobID int64, info spoolInfo) {
	if jobID <= 0 || strings.TrimSpace(printer) == "" || info.ObservedAt.IsZero() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.spool[spoolKey(printer, jobID)] = cachedSpool{
		isColor:    info.IsColor,
		colorKnown: info.ColorKnown,
		userName:   strings.TrimSpace(info.UserName),
		observedAt: info.ObservedAt,
	}
	cutoff := info.ObservedAt.Add(-spoolTTL)
	for k, s := range c.spool {
		if s.observedAt.Before(cutoff) {
			delete(c.spool, k)
		}
	}
}

// lookup возвращает Copies и IsColor для события 307.
// Copies берутся из 805 (иначе 1); цвет — из 805, при его отсутствии из WMI.
func (c *enrichCache) lookup(jobID int64, printer string, at time.Time) (copies int, isColor bool) {
	copies = 1
	if jobID <= 0 {
		return copies, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	renderColor, renderColorKnown := false, false
	if r, ok := c.render[jobID]; ok &&
		!r.observedAt.After(at.Add(renderFutureLag)) &&
		at.Sub(r.observedAt) <= renderTTL {
		if r.copies > 0 {
			copies = r.copies
		}
		renderColor, renderColorKnown = r.isColor, r.colorKnown
	}
	if renderColorKnown {
		return copies, renderColor
	}
	if s, ok := c.spoolEntryLocked(printer, jobID, at); ok && s.colorKnown {
		return copies, s.isColor
	}
	return copies, false
}

// spoolEntryLocked — spoolEntry для вызова под уже взятым c.mu.
func (c *enrichCache) spoolEntryLocked(printer string, jobID int64, at time.Time) (cachedSpool, bool) {
	if jobID <= 0 || strings.TrimSpace(printer) == "" {
		return cachedSpool{}, false
	}
	s, ok := c.spool[spoolKey(printer, jobID)]
	if !ok {
		return cachedSpool{}, false
	}
	if s.observedAt.After(at.Add(spoolFutureLag)) || at.Sub(s.observedAt) > spoolTTL {
		return cachedSpool{}, false
	}
	return s, true
}

// lookupSpoolUser возвращает владельца задания из WMI Win32_PrintJob.
func (c *enrichCache) lookupSpoolUser(jobID int64, printer string, at time.Time) string {
	if jobID <= 0 || strings.TrimSpace(printer) == "" {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := c.spoolEntryLocked(printer, jobID, at); ok {
		return s.userName
	}
	return ""
}

// parseWin32PrintJobName разбирает Win32_PrintJob.Name вида "Printer Name, 42".
// Если JobId не передан (<= 0), он извлекается из Name.
func parseWin32PrintJobName(name string, jobID int64) (printer string, id int64) {
	name = strings.TrimSpace(name)
	id = jobID
	if i := strings.LastIndex(name, ","); i >= 0 {
		if n, err := strconv.ParseInt(strings.TrimSpace(name[i+1:]), 10, 64); err == nil && n > 0 {
			if id <= 0 {
				id = n
			}
			return strings.TrimSpace(name[:i]), id
		}
	}
	return name, id
}

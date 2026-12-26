package collector

import (
	"strings"
	"time"
)

// SpoolerSnapshot — сырые счётчики одной очереди из
// Win32_PerfFormattedData_Spooler_PrintQueue.
type SpoolerSnapshot struct {
	Name              string
	Jobs              int64
	JobsSpooling      int64
	JobErrors         int64
	TotalJobsPrinted  int64
	TotalPagesPrinted int64
}

type spoolerBaseline struct {
	totalJobs  int64
	totalPages int64
}

// spoolerTracker превращает накопительные счётчики очередей в приращения
// и корректно обрабатывает сброс счётчиков (перезапуск спулера/очереди).
type spoolerTracker struct {
	last map[string]spoolerBaseline
}

func newSpoolerTracker() *spoolerTracker {
	return &spoolerTracker{last: make(map[string]spoolerBaseline)}
}

// Apply принимает снимок счётчиков и возвращает обновления по очередям.
// Служебная очередь "_Total" пропускается.
// Если счётчик стал меньше предыдущего, считается, что он сброшен:
// Reset=true, а дельта равна новому значению (накоплено после сброса).
func (t *spoolerTracker) Apply(snaps []SpoolerSnapshot, now time.Time) []SpoolerUpdate {
	out := make([]SpoolerUpdate, 0, len(snaps))
	for _, s := range snaps {
		name := strings.TrimSpace(s.Name)
		if name == "" || strings.EqualFold(name, "_Total") {
			continue
		}
		if s.TotalPagesPrinted < 0 {
			s.TotalPagesPrinted = 0
		}
		if s.TotalJobsPrinted < 0 {
			s.TotalJobsPrinted = 0
		}

		u := SpoolerUpdate{
			QueueName:         name,
			TotalPagesPrinted: s.TotalPagesPrinted,
			TotalJobsPrinted:  s.TotalJobsPrinted,
			Jobs:              s.Jobs,
			JobsSpooling:      s.JobsSpooling,
			JobErrors:         s.JobErrors,
			ObservedAt:        now,
		}

		prev, ok := t.last[name]
		switch {
		case !ok:
			// Первое наблюдение — только базовый уровень, без дельты.
		case s.TotalPagesPrinted < prev.totalPages:
			u.Reset = true
			u.PagesDelta = s.TotalPagesPrinted
		default:
			u.PagesDelta = s.TotalPagesPrinted - prev.totalPages
		}
		switch {
		case !ok:
		case s.TotalJobsPrinted < prev.totalJobs:
			u.Reset = true
			u.JobsDelta = s.TotalJobsPrinted
		default:
			u.JobsDelta = s.TotalJobsPrinted - prev.totalJobs
		}

		t.last[name] = spoolerBaseline{totalJobs: s.TotalJobsPrinted, totalPages: s.TotalPagesPrinted}
		out = append(out, u)
	}
	return out
}

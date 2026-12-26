package collector

import (
	"net"
	"sort"
	"strings"
	"time"

	"printstat/internal/domain"
)

// printerProps — необходимые свойства объекта Win32_Printer.
type printerProps struct {
	Name               string
	PortName           string
	DriverName         string
	IsDefault          bool
	Network            bool
	WorkOffline        bool
	PrinterStatus      uint32
	DetectedErrorState uint32
}

// buildPrinterState превращает свойства Win32_Printer в PrinterState.
// Снимок без имени принтера отбрасывается (ok=false).
func buildPrinterState(p printerProps, observedAt time.Time) (PrinterState, bool) {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return PrinterState{}, false
	}
	status, errCode := mapPrinterStatus(p.WorkOffline, p.PrinterStatus, p.DetectedErrorState)
	ip := ipFromPortName(p.PortName)
	return PrinterState{
		Name:            name,
		PortName:        strings.TrimSpace(p.PortName),
		DriverName:      strings.TrimSpace(p.DriverName),
		IsNetwork:       p.Network || ip != "",
		IPAddress:       ip,
		IsDefault:       p.IsDefault,
		Status:          status,
		StatusErrorCode: errCode,
		ObservedAt:      observedAt,
	}, true
}

// mapPrinterStatus переводит свойства Win32_Printer (WorkOffline,
// PrinterStatus, DetectedErrorState) в статус PrintStat и код ошибки.
//
// Win32_Printer.PrinterStatus: 1 Other, 2 Unknown, 3 Idle, 4 Printing,
// 5 Warmup, 6 Stopped printing, 7 Offline, 8 Paused, 9 Error, 10 Busy,
// 11 Not Available, 12 Waiting, 13 Processing, 14 Initialization,
// 15 Power Save, 16 Pending Deletion, 17 I/O Active, 18 Manual Feed.
//
// Win32_Printer.DetectedErrorState: 0 Unknown, 1 Other, 2 No Error,
// 3 Low Paper, 4 No Paper, 5 Low Toner, 6 No Toner, 7 Door Open, 8 Jammed,
// 9 Offline, 10 Service Requested, 11 Output Bin Full, 12 Paper Problem,
// 13 Cannot Print Page, 14 User Intervention Required, 15 Out of Memory, ...
func mapPrinterStatus(workOffline bool, printerStatus, detectedErrorState uint32) (status string, errorCode int) {
	errCode := func() int {
		if detectedErrorState >= 3 {
			return int(detectedErrorState)
		}
		return 0
	}

	switch {
	case workOffline || printerStatus == 7 || detectedErrorState == 9:
		return domain.StatusOffline, errCode()
	case detectedErrorState == 8:
		return domain.StatusPaperJam, errCode()
	case detectedErrorState == 5 || detectedErrorState == 6:
		return domain.StatusLowToner, errCode()
	case detectedErrorState >= 3:
		return domain.StatusError, errCode()
	case detectedErrorState == 1:
		return domain.StatusError, 1
	case printerStatus == 4 || printerStatus == 5 || printerStatus == 10 || printerStatus == 13 || printerStatus == 17:
		return domain.StatusBusy, 0
	case printerStatus == 6 || printerStatus == 8:
		// Остановленная печать / пауза — принтер не печатает, хотя ошибки WMI не видит.
		return domain.StatusError, 0
	case printerStatus == 12 || printerStatus == 14:
		return domain.StatusBusy, 0
	case printerStatus == 3 || printerStatus == 15 || (detectedErrorState == 2 && printerStatus != 2):
		// Idle / Power Save или явное «No Error» при известном PrinterStatus.
		return domain.StatusOnline, 0
	default:
		return domain.StatusUnknown, 0
	}
}

// ipFromPortName извлекает IPv4-адрес из имени порта принтера.
// Стандартный TCP/IP-порт Windows: "IP_192.168.1.50"; допускается и голый IP.
func ipFromPortName(port string) string {
	p := strings.TrimSpace(port)
	if len(p) > 3 && strings.EqualFold(p[:3], "IP_") {
		p = strings.TrimSpace(p[3:])
	}
	ip := net.ParseIP(p)
	if ip == nil || ip.To4() == nil {
		return ""
	}
	return ip.To4().String()
}

// statusTracker отслеживает, какие принтеры давно не наблюдались успешно,
// и однократно отдаёт для них статус Unknown (status_stale_after).
type statusTracker struct {
	staleAfter time.Duration
	known      map[string]time.Time // принтер -> время последнего успешного наблюдения
	unknown    map[string]bool      // Unknown уже отправлен
}

func newStatusTracker(staleAfter time.Duration) *statusTracker {
	return &statusTracker{
		staleAfter: staleAfter,
		known:      make(map[string]time.Time),
		unknown:    make(map[string]bool),
	}
}

// Observe обрабатывает успешный опрос: states — актуальные снимки.
// Возвращает актуальные снимки (статус мог не измениться) и однократные
// Unknown для принтеров, пропавших из выдачи и устаревших.
func (t *statusTracker) Observe(states []PrinterState, now time.Time) []PrinterState {
	seen := make(map[string]bool, len(states))
	out := make([]PrinterState, 0, len(states))
	for _, s := range states {
		if strings.TrimSpace(s.Name) == "" {
			continue
		}
		seen[s.Name] = true
		t.known[s.Name] = now
		delete(t.unknown, s.Name) // принтер вернулся — разрешаем следующий Unknown
		out = append(out, s)
	}
	for name, last := range t.known {
		if seen[name] || t.unknown[name] {
			continue
		}
		if now.Sub(last) >= t.staleAfter {
			t.unknown[name] = true
			out = append(out, PrinterState{Name: name, Status: domain.StatusUnknown, ObservedAt: now})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Fail обрабатывает неудачный опрос WMI: принтеры, не видавшие успешного
// наблюдения дольше staleAfter, получают статус Unknown (однократно).
func (t *statusTracker) Fail(now time.Time) []PrinterState {
	out := make([]PrinterState, 0)
	for name, last := range t.known {
		if t.unknown[name] {
			continue
		}
		if now.Sub(last) >= t.staleAfter {
			t.unknown[name] = true
			out = append(out, PrinterState{Name: name, Status: domain.StatusUnknown, ObservedAt: now})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

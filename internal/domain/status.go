package domain

// Статусы принтера (хранятся в printers.current_status).
const (
	StatusOnline   = "Online"
	StatusOffline  = "Offline"
	StatusError    = "Error"
	StatusPaperJam = "PaperJam"
	StatusLowToner = "LowToner"
	StatusBusy     = "Busy"
	StatusUnknown  = "Unknown"
)

// Статусы задания печати (print_jobs.status).
const (
	JobStatusCompleted = "Completed"
	JobStatusFailed    = "Failed"
	JobStatusCancelled = "Cancelled"
	JobStatusUnknown   = "Unknown"
)

// Типы событий принтера (printer_events.event_type).
const (
	EventOnline      = "Online"
	EventOffline     = "Offline"
	EventError       = "Error"
	EventPaperJam    = "PaperJam"
	EventLowToner    = "LowToner"
	EventPrintFailed = "PrintFailed"
)

// ValidPrinterStatus сообщает, является ли статус известным статусом принтера.
func ValidPrinterStatus(s string) bool {
	switch s {
	case StatusOnline, StatusOffline, StatusError, StatusPaperJam,
		StatusLowToner, StatusBusy, StatusUnknown:
		return true
	default:
		return false
	}
}

// IsActivePrinterStatus — принтер доступен для печати (учитывается в KPI
// «Активные принтеры»). LowToner считается активным, пока печать возможна.
func IsActivePrinterStatus(s string) bool {
	switch s {
	case StatusOnline, StatusBusy, StatusLowToner:
		return true
	default:
		return false
	}
}

// ValidJobStatus сообщает, является ли статус известным статусом задания.
func ValidJobStatus(s string) bool {
	switch s {
	case JobStatusCompleted, JobStatusFailed, JobStatusCancelled, JobStatusUnknown:
		return true
	default:
		return false
	}
}

package service

import (
	"fmt"
	"strings"

	"printstat/internal/collector"
	"printstat/internal/domain"
)

func (s *Service) emitJob(job domain.PrintJob) {
	if s.emitter == nil {
		return
	}
	job = cloneJob(job)
	s.emitter.JobAdded(job)
}

func cloneJob(j domain.PrintJob) domain.PrintJob {
	out := j
	if j.SpoolJobID != nil {
		v := *j.SpoolJobID
		out.SpoolJobID = &v
	}
	if j.DurationMs != nil {
		v := *j.DurationMs
		out.DurationMs = &v
	}
	return out
}

// OnJob реализует collector.Sink: принимает задание из Event Log (307/372).
//
// Задание сразу ставится в очередь отложенной записи (даже если БД
// сейчас недоступен), а UI получает событие JobAdded. Повторная доставка
// того же события (тот же EventUID) отбрасывается кольцом недавних UID;
// окончательная дедупликация — UNIQUE(job_uid) в БД.
func (s *Service) OnJob(job collector.Job) {
	uid := strings.TrimSpace(job.EventUID)
	printer := strings.TrimSpace(job.PrinterName)
	if uid == "" || printer == "" {
		s.log.Warn().Str("event_uid", uid).Str("printer", printer).
			Msg("service: задание без EventUID/имени принтера пропущено")
		return
	}
	if !s.seenJobs.addUnique(uid) {
		s.log.Debug().Str("event_uid", uid).Msg("service: повтор задания проигнорирован")
		return
	}

	printedAt := job.PrintedAt
	if printedAt.IsZero() {
		printedAt = s.now()
	}
	printedAt = printedAt.UTC()
	now := s.now().UTC()

	pages := max(job.Pages, 0)
	copies := job.Copies
	if copies < 1 {
		copies = 1
	}
	status := domain.JobStatusCompleted
	if job.Status == domain.JobStatusFailed {
		status = domain.JobStatusFailed
	}
	errCode := max(job.ErrorCode, 0)

	var spoolID *int64
	if job.JobID > 0 {
		id := job.JobID
		spoolID = &id
	}
	var duration *int64
	if job.DurationMs != nil && *job.DurationMs >= 0 {
		d := *job.DurationMs
		duration = &d
	}

	p := domain.PrintJob{
		JobUID:       uid,
		PrinterName:  printer,
		SpoolJobID:   spoolID,
		UserName:     strings.TrimSpace(job.UserName),
		DocumentName: strings.TrimSpace(job.DocumentName),
		Pages:        pages,
		Copies:       copies,
		TotalPages:   int64(pages) * int64(copies),
		SizeBytes:    max(job.SizeBytes, int64(0)),
		IsColor:      job.IsColor,
		Status:       status,
		DurationMs:   duration,
		MachineName:  strings.TrimSpace(job.MachineName),
		PrintedAt:    printedAt,
		CreatedAt:    now,
	}

	// PrinterID для UI: если принтер уже известен (из БД/предыдущих опросов).
	s.stateMu.Lock()
	if rt, ok := s.printers[printer]; ok {
		p.PrinterID = rt.printer.ID
	}
	statDate := localCivilDate(printedAt, s.loc)
	pj := pendingJob{PrinterName: printer, Job: p, StatDate: statDate}
	s.pending.enqueue(pendingRecord{Kind: pendingKindJob, Job: &pj})

	if status == domain.JobStatusFailed {
		doc := p.DocumentName
		if doc == "" {
			doc = "(без имени)"
		}
		pe := pendingEvent{
			PrinterName: printer,
			EventUID:    "printfailed:" + uid,
			EventType:   domain.EventPrintFailed,
			ErrorCode:   errCode,
			Message:     fmt.Sprintf("Ошибка печати задания %q", doc),
			CreatedAt:   printedAt,
		}
		s.pending.enqueue(pendingRecord{Kind: pendingKindEvent, Event: &pe})
	}
	s.stateMu.Unlock()

	s.emitJob(p)
}

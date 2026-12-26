package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"printstat/internal/domain"
)

func jobPending(uid string, date time.Time) pendingRecord {
	return pendingRecord{
		Kind: pendingKindJob,
		Job: &pendingJob{
			PrinterName: "P1",
			Job: domain.PrintJob{
				JobUID:      uid,
				PrinterName: "P1",
				Pages:       1,
				Copies:      1,
				TotalPages:  1,
				Status:      domain.JobStatusCompleted,
				PrintedAt:   date,
			},
			StatDate: date,
		},
	}
}

func TestSpillFileAppendPeekCommitCompaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "pending.jsonl")
	f := newSpillFile(path, 1<<20)
	date := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	recs := []pendingRecord{
		jobPending("job-1", date),
		{Kind: pendingKindEvent, Event: &pendingEvent{PrinterName: "P1", EventUID: "ev-1", EventType: domain.EventOffline, CreatedAt: date}},
		jobPending("job-3", date),
	}
	for i, rec := range recs {
		dropped, err := f.Append(rec)
		if err != nil || dropped != 0 {
			t.Fatalf("Append[%d] = dropped %d, err %v", i, dropped, err)
		}
	}
	totalPending := f.Pending()
	if totalPending <= 0 {
		t.Fatalf("Pending = %d, want > 0", totalPending)
	}

	first, consumed, err := f.PeekBatch(2)
	if err != nil {
		t.Fatalf("PeekBatch: %v", err)
	}
	if len(first) != 2 || consumed <= 0 || consumed >= totalPending {
		t.Fatalf("first batch len=%d consumed=%d total=%d", len(first), consumed, totalPending)
	}
	if first[0].Job == nil || first[0].Job.Job.JobUID != "job-1" || first[1].Event == nil || first[1].Event.EventUID != "ev-1" {
		t.Fatalf("unexpected first batch: %+v", first)
	}
	if err := f.Commit(consumed); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	remaining := f.Pending()
	if remaining <= 0 || remaining >= consumed {
		// после вычитывания >= половины файл компактится до одной записи
		t.Fatalf("remaining pending = %d (consumed %d)", remaining, consumed)
	}

	// Повторное чтение после компактизации отдаёт только последнюю запись.
	if _, _, err := f.PeekBatch(2); err != nil { // сдвигает offset? нет: PeekBatch не меняет offset
		t.Fatalf("PeekBatch after compact: %v", err)
	}
	rest, consumed2, err := f.PeekBatch(10)
	if err != nil {
		t.Fatalf("PeekBatch rest: %v", err)
	}
	if len(rest) != 1 || rest[0].Job == nil || rest[0].Job.Job.JobUID != "job-3" {
		t.Fatalf("rest batch = %+v", rest)
	}
	if consumed2 != remaining {
		t.Fatalf("consumed2 = %d, want %d", consumed2, remaining)
	}
	if err := f.Commit(consumed2); err != nil {
		t.Fatalf("Commit rest: %v", err)
	}
	if f.Pending() != 0 {
		t.Fatalf("Pending after full commit = %d", f.Pending())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("spill file still exists after full commit: %v", err)
	}
}

func TestSpillFileMaxBytesTrimsOldestToLowWater(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.jsonl")
	date := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	line, err := encodeRecord(jobPending("1", date))
	if err != nil {
		t.Fatalf("encodeRecord: %v", err)
	}
	// 2.5 строки: две записи помещаются, третья вызывает отбрасывание старых
	// до low-water (3/4 лимита), т.е. до одной строки.
	f := newSpillFile(path, int64(len(line)*5/2))

	if dropped, err := f.Append(jobPending("1", date)); err != nil || dropped != 0 {
		t.Fatalf("append 1: dropped=%d err=%v", dropped, err)
	}
	if dropped, err := f.Append(jobPending("2", date)); err != nil || dropped != 0 {
		t.Fatalf("append 2: dropped=%d err=%v", dropped, err)
	}
	dropped, err := f.Append(jobPending("3", date))
	if err != nil || dropped != 2 {
		t.Fatalf("append 3: dropped=%d err=%v, want dropped=2", dropped, err)
	}
	recs, consumed, err := f.PeekBatch(10)
	if err != nil || len(recs) != 1 || recs[0].Job.Job.JobUID != "3" {
		t.Fatalf("after trim: recs=%+v consumed=%d err=%v", recs, consumed, err)
	}
	if st, err := os.Stat(path); err != nil || st.Size() > int64(len(line)*5/2) {
		t.Fatalf("file size after trim: stat=%v err=%v", st, err)
	}
	// Четвёртая запись снова помещается рядом с третьей.
	if dropped, err := f.Append(jobPending("4", date)); err != nil || dropped != 0 {
		t.Fatalf("append 4: dropped=%d err=%v", dropped, err)
	}
	recs, _, err = f.PeekBatch(10)
	if err != nil || len(recs) != 2 || recs[0].Job.Job.JobUID != "3" || recs[1].Job.Job.JobUID != "4" {
		t.Fatalf("after append 4: recs=%+v err=%v", recs, err)
	}
}

func TestSpillFileTrimAfterPartialCommitReadsOnlyUnprocessedTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.jsonl")
	date := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	line, err := encodeRecord(jobPending("1", date))
	if err != nil {
		t.Fatal(err)
	}
	// 3.5 строки: после Commit первой записи (offset = 1 строка, без
	// компактизации) в файле остаётся прочитанный префикс + 2 необработанные.
	f := newSpillFile(path, int64(len(line)*7/2))
	for _, uid := range []string{"1", "2", "3"} {
		if dropped, err := f.Append(jobPending(uid, date)); err != nil || dropped != 0 {
			t.Fatalf("append %s: dropped=%d err=%v", uid, dropped, err)
		}
	}
	recs, consumed, err := f.PeekBatch(1)
	if err != nil || len(recs) != 1 || recs[0].Job.Job.JobUID != "1" {
		t.Fatalf("first peek: recs=%+v consumed=%d err=%v", recs, consumed, err)
	}
	if err := f.Commit(consumed); err != nil {
		t.Fatal(err)
	}
	if f.offset == 0 {
		t.Fatal("test setup: Commit compacted file, offset must stay > 0 for this case")
	}
	if f.Pending() != 2*int64(len(line)) {
		t.Fatalf("Pending after partial commit = %d, want %d", f.Pending(), 2*len(line))
	}
	// 4-я запись дописывается в хвост (3 необработанные строки <= 3.5).
	if dropped, err := f.Append(jobPending("4", date)); err != nil || dropped != 0 {
		t.Fatalf("append 4: dropped=%d err=%v", dropped, err)
	}
	// 5-я вызывает trim: читаться должен только необработанный хвост (2,3,4),
	// а не прочитанный префикс (1) с начала файла.
	dropped, err := f.Append(jobPending("5", date))
	if err != nil || dropped != 2 {
		t.Fatalf("append 5: dropped=%d err=%v, want 2", dropped, err)
	}
	recs, _, err = f.PeekBatch(10)
	if err != nil {
		t.Fatalf("PeekBatch after trim: %v", err)
	}
	if len(recs) != 2 || recs[0].Job.Job.JobUID != "4" || recs[1].Job.Job.JobUID != "5" {
		t.Fatalf("records after trim = %+v, want [4 5]", recs)
	}
	if f.offset != 0 {
		t.Fatalf("offset after trim = %d, want 0", f.offset)
	}
}

func TestSpillFileRejectsOversizedRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.jsonl")
	f := newSpillFile(path, 32)
	rec := jobPending("too-big-for-file", time.Now().UTC())
	dropped, err := f.Append(rec)
	if err != nil || dropped != 1 {
		t.Fatalf("Append oversized = dropped %d, err %v; want 1, nil", dropped, err)
	}
	if f.Pending() != 0 {
		t.Fatalf("Pending = %d, want 0", f.Pending())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("oversized record created file: %v", err)
	}
}

func TestSpillFileSkipsCorruptLineAndPartialTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	date := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	line, err := encodeRecord(jobPending("valid", date))
	if err != nil {
		t.Fatal(err)
	}
	// Повреждённая строка + валидная запись без завершающего '\n' (обрыв записи).
	raw := append([]byte("{broken json\n"), []byte(strings.TrimSuffix(string(line), "\n"))...)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	f := newSpillFile(path, 1<<20)
	recs, consumed, err := f.PeekBatch(10)
	if err != nil {
		t.Fatalf("PeekBatch: %v", err)
	}
	if len(recs) != 1 || recs[0].Job == nil || recs[0].Job.Job.JobUID != "valid" {
		t.Fatalf("recs = %+v", recs)
	}
	if consumed != int64(len(raw)) {
		t.Fatalf("consumed = %d, want %d", consumed, len(raw))
	}
	if err := f.Commit(consumed); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if f.Pending() != 0 {
		t.Fatalf("Pending = %d, want 0", f.Pending())
	}
}

func TestSpillFileAppendAfterPartialTailInsertsSeparator(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.jsonl")
	date := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	// Имитируем оборванный хвост прошлой записи без завершающего '\n'.
	if err := os.WriteFile(path, []byte(`{"kind":"job","job":`), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newSpillFile(path, 1<<20)
	if dropped, err := f.Append(jobPending("after-partial", date)); err != nil || dropped != 0 {
		t.Fatalf("Append after partial tail: dropped=%d err=%v", dropped, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "{\"kind\":\"job\",\"job\":\n{") {
		t.Fatalf("new record was glued to partial tail: %q", raw)
	}
	recs, consumed, err := f.PeekBatch(10)
	if err != nil {
		t.Fatalf("PeekBatch: %v", err)
	}
	if len(recs) != 1 || recs[0].Job == nil || recs[0].Job.Job.JobUID != "after-partial" {
		t.Fatalf("recs = %+v (partial tail must be skipped, new record kept)", recs)
	}
	if consumed != int64(len(raw)) {
		t.Fatalf("consumed = %d, want %d", consumed, len(raw))
	}
}

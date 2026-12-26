package collector

import (
	"testing"
	"time"
)

func TestSpoolerTrackerBaselineAndDelta(t *testing.T) {
	tr := newSpoolerTracker()
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	// Первое наблюдение — только база, без дельт и без Reset.
	got := tr.Apply([]SpoolerSnapshot{
		{Name: "_Total", TotalJobsPrinted: 100, TotalPagesPrinted: 500},
		{Name: "HP LaserJet", Jobs: 2, JobsSpooling: 1, JobErrors: 3, TotalJobsPrinted: 10, TotalPagesPrinted: 40},
	}, t0)
	if len(got) != 1 {
		t.Fatalf("expected 1 update (_Total skipped), got %d", len(got))
	}
	u := got[0]
	if u.QueueName != "HP LaserJet" || u.PagesDelta != 0 || u.JobsDelta != 0 || u.Reset {
		t.Fatalf("first observation must be baseline only: %+v", u)
	}
	if u.TotalPagesPrinted != 40 || u.TotalJobsPrinted != 10 || u.Jobs != 2 || u.JobsSpooling != 1 || u.JobErrors != 3 {
		t.Fatalf("unexpected snapshot fields: %+v", u)
	}
	if !u.ObservedAt.Equal(t0) {
		t.Fatalf("ObservedAt = %v", u.ObservedAt)
	}

	// Прирост счётчиков — дельты.
	got = tr.Apply([]SpoolerSnapshot{
		{Name: "HP LaserJet", Jobs: 0, TotalJobsPrinted: 13, TotalPagesPrinted: 55},
	}, t0.Add(15*time.Second))
	u = got[0]
	if u.Reset || u.PagesDelta != 15 || u.JobsDelta != 3 {
		t.Fatalf("delta: %+v", u)
	}

	// Без изменений — нулевые дельты.
	got = tr.Apply([]SpoolerSnapshot{
		{Name: "HP LaserJet", TotalJobsPrinted: 13, TotalPagesPrinted: 55},
	}, t0.Add(30*time.Second))
	if u = got[0]; u.Reset || u.PagesDelta != 0 || u.JobsDelta != 0 {
		t.Fatalf("no change: %+v", u)
	}
}

func TestSpoolerTrackerReset(t *testing.T) {
	tr := newSpoolerTracker()
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	tr.Apply([]SpoolerSnapshot{{Name: "Q", TotalJobsPrinted: 100, TotalPagesPrinted: 1000}}, t0)

	// Сброс счётчиков (рестарт спулера): значения уменьшились.
	// Дельта равна новому значению (накоплено после сброса), Reset=true.
	got := tr.Apply([]SpoolerSnapshot{{Name: "Q", TotalJobsPrinted: 4, TotalPagesPrinted: 25}}, t0.Add(15*time.Second))
	u := got[0]
	if !u.Reset || u.PagesDelta != 25 || u.JobsDelta != 4 {
		t.Fatalf("reset: %+v", u)
	}

	// После сброса база — новые значения: следующий прирост считается от них.
	got = tr.Apply([]SpoolerSnapshot{{Name: "Q", TotalJobsPrinted: 6, TotalPagesPrinted: 45}}, t0.Add(30*time.Second))
	u = got[0]
	if u.Reset || u.PagesDelta != 20 || u.JobsDelta != 2 {
		t.Fatalf("after reset: %+v", u)
	}

	// Сброс только страниц: Reset=true, JobsDelta обычная разница.
	got = tr.Apply([]SpoolerSnapshot{{Name: "Q", TotalJobsPrinted: 8, TotalPagesPrinted: 3}}, t0.Add(45*time.Second))
	u = got[0]
	if !u.Reset || u.PagesDelta != 3 || u.JobsDelta != 2 {
		t.Fatalf("partial reset: %+v", u)
	}
}

func TestSpoolerTrackerMultipleQueuesAndNames(t *testing.T) {
	tr := newSpoolerTracker()
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	got := tr.Apply([]SpoolerSnapshot{
		{Name: "  ", TotalPagesPrinted: 10},
		{Name: "_total", TotalPagesPrinted: 10},
		{Name: " Q2 ", TotalPagesPrinted: 5},
		{Name: "Q1", TotalPagesPrinted: 7, TotalJobsPrinted: -3},
	}, t0)
	if len(got) != 2 {
		t.Fatalf("expected 2 queues, got %+v", got)
	}
	if got[0].QueueName != "Q2" || got[1].QueueName != "Q1" {
		t.Fatalf("unexpected queue order/names: %+v", got)
	}
	if got[1].TotalJobsPrinted != 0 {
		t.Fatalf("negative counter must clamp to 0: %+v", got[1])
	}

	// Очередь исчезла, затем вернулась с нуля — снова первое наблюдение (база).
	got = tr.Apply([]SpoolerSnapshot{{Name: "Q1", TotalPagesPrinted: 0}}, t0.Add(15*time.Second))
	if !got[0].Reset || got[0].PagesDelta != 0 {
		t.Fatalf("zero counter after previous 7 must look like reset with zero delta: %+v", got[0])
	}
}

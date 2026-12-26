package collector

import (
	"testing"
	"time"
)

func TestEnrichCacheRenderTTL(t *testing.T) {
	c := newEnrichCache()
	t0 := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	c.putRender(renderInfo{JobID: 10, Copies: 4, IsColor: true, ColorKnown: true, ObservedAt: t0})

	cases := []struct {
		name       string
		at         time.Time
		wantCopies int
		wantColor  bool
	}{
		{"805 slightly before 307", t0.Add(2 * time.Second), 4, true},
		{"same time", t0, 4, true},
		{"805 slightly after 307 within lag", t0.Add(-2 * time.Second), 4, true},
		{"805 too far after 307", t0.Add(-renderFutureLag - time.Second), 1, false},
		{"at TTL boundary", t0.Add(renderTTL), 4, true},
		{"expired", t0.Add(renderTTL + time.Second), 1, false},
	}
	for _, tc := range cases {
		copies, color := c.lookup(10, "P", tc.at)
		if copies != tc.wantCopies || color != tc.wantColor {
			t.Errorf("%s: got copies=%d color=%v, want %d %v", tc.name, copies, color, tc.wantCopies, tc.wantColor)
		}
	}
}

func TestEnrichCacheRenderColorUnknownFallsBackToSpool(t *testing.T) {
	c := newEnrichCache()
	t0 := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	c.putRender(renderInfo{JobID: 11, Copies: 2, ColorKnown: false, ObservedAt: t0})

	// Без данных WMI цвет неизвестен.
	if copies, color := c.lookup(11, "HP", t0.Add(time.Second)); copies != 2 || color {
		t.Fatalf("no spool: copies=%d color=%v, want 2 false", copies, color)
	}

	// WMI сообщил цвет — он используется, Copies остаются из 805.
	c.putSpool("hp", 11, spoolInfo{IsColor: true, ColorKnown: true, ObservedAt: t0.Add(time.Second)})
	if copies, color := c.lookup(11, "HP", t0.Add(2*time.Second)); copies != 2 || !color {
		t.Fatalf("with spool: copies=%d color=%v, want 2 true", copies, color)
	}

	// Другой принтер с тем же JobId не обогащается.
	if copies, color := c.lookup(11, "Other", t0.Add(2*time.Second)); copies != 2 || color {
		t.Fatalf("other printer: copies=%d color=%v, want 2 false", copies, color)
	}
}

func TestEnrichCacheRenderColorWinsOverSpool(t *testing.T) {
	c := newEnrichCache()
	t0 := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	c.putRender(renderInfo{JobID: 12, Copies: 1, IsColor: true, ColorKnown: true, ObservedAt: t0})
	c.putSpool("HP", 12, spoolInfo{ColorKnown: true, ObservedAt: t0})
	if _, color := c.lookup(12, "HP", t0.Add(time.Second)); !color {
		t.Fatal("known color from 805 must win over WMI spool color")
	}
}

func TestEnrichCacheSpoolOnlyTTL(t *testing.T) {
	c := newEnrichCache()
	t0 := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	c.putSpool("HP", 20, spoolInfo{IsColor: true, ColorKnown: true, ObservedAt: t0})

	if copies, color := c.lookup(20, "HP", t0.Add(10*time.Second)); copies != 1 || !color {
		t.Fatalf("fresh spool: copies=%d color=%v, want 1 true", copies, color)
	}
	if _, color := c.lookup(20, "HP", t0.Add(spoolTTL+time.Second)); color {
		t.Fatal("expired spool record must be ignored")
	}
	if _, color := c.lookup(20, "HP", t0.Add(-spoolFutureLag-time.Second)); color {
		t.Fatal("spool record too far in the future must be ignored")
	}
}

func TestEnrichCacheJobIDReuse(t *testing.T) {
	c := newEnrichCache()
	t0 := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	// Спулер переиспользует JobId: старая запись 805 не должна обогащать новое задание.
	c.putRender(renderInfo{JobID: 5, Copies: 9, IsColor: true, ColorKnown: true, ObservedAt: t0})
	if copies, color := c.lookup(5, "HP", t0.Add(renderTTL+time.Second)); copies != 1 || color {
		t.Fatalf("old render record reused: copies=%d color=%v", copies, color)
	}
	// Новая запись вытесняет старую.
	c.putRender(renderInfo{JobID: 5, Copies: 2, IsColor: false, ColorKnown: true, ObservedAt: t0.Add(3 * time.Minute)})
	if copies, color := c.lookup(5, "HP", t0.Add(3*time.Minute+time.Second)); copies != 2 || color {
		t.Fatalf("new render record: copies=%d color=%v, want 2 false", copies, color)
	}
}

func TestEnrichCachePruning(t *testing.T) {
	c := newEnrichCache()
	t0 := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	c.putRender(renderInfo{JobID: 1, Copies: 2, ObservedAt: t0})
	c.putRender(renderInfo{JobID: 2, Copies: 2, ObservedAt: t0.Add(renderTTL + time.Minute)})
	if _, ok := c.render[1]; ok {
		t.Fatal("expired render record must be pruned on insert")
	}
	if _, ok := c.render[2]; !ok {
		t.Fatal("fresh render record must be kept")
	}

	c.putSpool("A", 1, spoolInfo{IsColor: true, ColorKnown: true, ObservedAt: t0})
	c.putSpool("B", 2, spoolInfo{IsColor: true, ColorKnown: true, ObservedAt: t0.Add(spoolTTL + time.Minute)})
	if _, ok := c.spool[spoolKey("A", 1)]; ok {
		t.Fatal("expired spool record must be pruned on insert")
	}
	if _, ok := c.spool[spoolKey("B", 2)]; !ok {
		t.Fatal("fresh spool record must be kept")
	}
}

func TestEnrichCacheIgnoresInvalid(t *testing.T) {
	c := newEnrichCache()
	t0 := time.Now()
	c.putRender(renderInfo{JobID: 0, Copies: 2, ObservedAt: t0})
	c.putRender(renderInfo{JobID: 3, Copies: 2, ObservedAt: time.Time{}})
	c.putSpool("", 1, spoolInfo{IsColor: true, ColorKnown: true, ObservedAt: t0})
	c.putSpool("HP", 0, spoolInfo{IsColor: true, ColorKnown: true, ObservedAt: t0})
	c.putSpool("HP", 1, spoolInfo{IsColor: true, ColorKnown: true})
	if len(c.render) != 0 || len(c.spool) != 0 {
		t.Fatalf("invalid records stored: render=%d spool=%d", len(c.render), len(c.spool))
	}
	if copies, color := c.lookup(0, "HP", t0); copies != 1 || color {
		t.Fatalf("lookup(0): copies=%d color=%v", copies, color)
	}
}

func TestParseWin32PrintJobName(t *testing.T) {
	cases := []struct {
		name        string
		jobID       int64
		wantPrinter string
		wantID      int64
	}{
		{"HP LaserJet, 42", 0, "HP LaserJet", 42},
		{"HP LaserJet, 42", 42, "HP LaserJet", 42},
		{"Printer, with, comma, 7", 0, "Printer, with, comma", 7},
		{"HP LaserJet, 42", 99, "HP LaserJet", 99},
		{"NoComma", 0, "NoComma", 0},
		{"HP LaserJet, abc", 5, "HP LaserJet, abc", 5},
		{"HP LaserJet, 42", -1, "HP LaserJet", 42},
		{"  , 5", 0, "", 5},
		{"HP LaserJet, 0", 0, "HP LaserJet, 0", 0},
		{"", 0, "", 0},
	}
	for _, tc := range cases {
		printer, id := parseWin32PrintJobName(tc.name, tc.jobID)
		if printer != tc.wantPrinter || id != tc.wantID {
			t.Errorf("parseWin32PrintJobName(%q, %d) = (%q, %d), want (%q, %d)",
				tc.name, tc.jobID, printer, id, tc.wantPrinter, tc.wantID)
		}
	}
}

func TestParseColorValue(t *testing.T) {
	for _, s := range []string{"Color", "color", " COLOUR ", "true", "1", "yes"} {
		v, known := parseColorValue(s)
		if !known || !v {
			t.Errorf("parseColorValue(%q) = (%v,%v), want (true,true)", s, v, known)
		}
	}
	for _, s := range []string{"Monochrome", "mono", "FALSE", "0", "No"} {
		v, known := parseColorValue(s)
		if !known || v {
			t.Errorf("parseColorValue(%q) = (%v,%v), want (false,true)", s, v, known)
		}
	}
	for _, s := range []string{"", "  ", "unknown", "420"} {
		if v, known := parseColorValue(s); known || v {
			t.Errorf("parseColorValue(%q) = (%v,%v), want (false,false)", s, v, known)
		}
	}
}

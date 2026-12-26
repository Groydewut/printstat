package collector

import (
	"testing"

	"github.com/gosnmp/gosnmp"
)

func pdu(oid string, value any) gosnmp.SnmpPDU {
	return gosnmp.SnmpPDU{Name: oid, Type: gosnmp.OctetString, Value: value}
}

func TestOIDIndex(t *testing.T) {
	if got := oidIndex(".1.3.6.1.2.1.43.11.1.1.9.1.1", oidSuppliesLevel); got != "1.1" {
		t.Fatalf("index = %q, want 1.1", got)
	}
	if got := oidIndex("1.3.6.1.2.1.43.11.1.1.9.2", oidSuppliesLevel); got != "2" {
		t.Fatalf("index = %q, want 2", got)
	}
	// Похожий OID с другим префиксом не должен матчиться.
	if got := oidIndex(".1.3.6.1.2.1.43.11.1.1.99.1", oidSuppliesLevel); got != "" {
		t.Fatalf("unrelated oid must not match, got %q", got)
	}
	if got := oidIndex(".1.3.6.1.2.1.43.11.1.1.9", oidSuppliesLevel); got != "" {
		t.Fatalf("base oid without index must not match, got %q", got)
	}
}

func TestPDUInt64(t *testing.T) {
	cases := []struct {
		val  any
		want int64
		ok   bool
	}{
		{int(5), 5, true},
		{int32(6), 6, true},
		{uint32(7), 7, true},
		{uint64(8), 8, true},
		{uint64(1 << 63), 0, false},
		{" 42 ", 42, true},
		{"abc", 0, false},
		{-2, -2, true},
		{1.5, 0, false},
		{nil, 0, false},
	}
	for _, tc := range cases {
		got, ok := pduInt64(tc.val)
		if got != tc.want || ok != tc.ok {
			t.Errorf("pduInt64(%#v) = (%d,%v), want (%d,%v)", tc.val, got, ok, tc.want, tc.ok)
		}
	}
}

func TestMinTonerLevel(t *testing.T) {
	maxOID := oidSuppliesMaxCapacity
	lvlOID := oidSuppliesLevel

	// Несколько расходников: берём минимальный процент (black 100/200=50%, cyan 40/100=40%).
	maxCap := []gosnmp.SnmpPDU{
		pdu(maxOID+".1.1", 200),
		pdu(maxOID+".1.2", 100),
		pdu(maxOID+".1.3", 0), // некорректная ёмкость — игнорируется
	}
	levels := []gosnmp.SnmpPDU{
		pdu(lvlOID+".1.1", 100),
		pdu(lvlOID+".1.2", 40),
		pdu(lvlOID+".1.3", 10),
		pdu(lvlOID+".1.4", 0),  // нет maxCapacity — игнорируется
		pdu(lvlOID+".1.5", -2), // unknown
	}
	got, ok := minTonerLevel(maxCap, levels)
	if !ok || got != 40 {
		t.Fatalf("minTonerLevel = (%d,%v), want (40,true)", got, ok)
	}

	// Уровень выше ёмкости обрезается до 100; -3 «some remaining» игнорируется.
	got, ok = minTonerLevel(
		[]gosnmp.SnmpPDU{pdu(maxOID+".2", 100), pdu(maxOID+".3", 100)},
		[]gosnmp.SnmpPDU{pdu(lvlOID+".2", 150), pdu(lvlOID+".3", -3)},
	)
	if !ok || got != 100 {
		t.Fatalf("clamp: got (%d,%v), want (100,true)", got, ok)
	}

	// Строковые значения (некоторые агенты отдают строки) поддерживаются.
	got, ok = minTonerLevel(
		[]gosnmp.SnmpPDU{pdu(maxOID+".4", "300")},
		[]gosnmp.SnmpPDU{pdu(lvlOID+".4", "30")},
	)
	if !ok || got != 10 {
		t.Fatalf("string values: got (%d,%v), want (10,true)", got, ok)
	}

	// Нет пригодных данных.
	if got, ok := minTonerLevel(nil, nil); ok || got != 0 {
		t.Fatalf("empty: got (%d,%v), want (0,false)", got, ok)
	}
	if got, ok := minTonerLevel(
		[]gosnmp.SnmpPDU{pdu(maxOID+".1", 100)},
		[]gosnmp.SnmpPDU{pdu(lvlOID+".2", 50)},
	); ok || got != 0 {
		t.Fatalf("index mismatch: got (%d,%v), want (0,false)", got, ok)
	}
	if got, ok := minTonerLevel(
		[]gosnmp.SnmpPDU{pdu(maxOID+".1", 100)},
		[]gosnmp.SnmpPDU{pdu(lvlOID+".1", -2), pdu(lvlOID+".1", -3)},
	); ok || got != 0 {
		t.Fatalf("only special levels: got (%d,%v), want (0,false)", got, ok)
	}
}

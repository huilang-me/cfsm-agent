//go:build windows

package cfprobe

import (
	"testing"
	"unsafe"
)

func TestWindowsMibIfRow2Layout(t *testing.T) {
	var row windowsMibIfRow2
	if got := unsafe.Sizeof(row); got != 1352 {
		t.Fatalf("windowsMibIfRow2 size = %d, want 1352", got)
	}
	if got := unsafe.Offsetof(row.InterfaceAndOperStatusFlags); got != 1152 {
		t.Fatalf("InterfaceAndOperStatusFlags offset = %d, want 1152", got)
	}
	if got := unsafe.Offsetof(row.ConnectionType); got != 1184 {
		t.Fatalf("ConnectionType offset = %d, want 1184", got)
	}
	if got := unsafe.Offsetof(row.TransmitLinkSpeed); got != 1192 {
		t.Fatalf("TransmitLinkSpeed offset = %d, want 1192", got)
	}
	if got := unsafe.Offsetof(row.InOctets); got != 1208 {
		t.Fatalf("InOctets offset = %d, want 1208", got)
	}
	if got := unsafe.Offsetof(row.OutOctets); got != 1280 {
		t.Fatalf("OutOctets offset = %d, want 1280", got)
	}
	var tbl windowsMibIfTable2
	if got := unsafe.Offsetof(tbl.Table); got != 8 {
		t.Fatalf("windowsMibIfTable2.Table offset = %d, want 8", got)
	}
	if got := unsafe.Sizeof(tbl); got != 1360 {
		t.Fatalf("windowsMibIfTable2 size = %d, want 1360", got)
	}
}

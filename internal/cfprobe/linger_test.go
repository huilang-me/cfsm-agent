//go:build !windows

package cfprobe

import (
	"errors"
	"testing"
)

// TestLingerStateFromEvidence pins the decision table that lets non-root
// installs proceed on hosts where logind denies its read interfaces. A denied
// query must never be treated as "not enabled": that turned a working linger
// setup into a hard install failure at 'loginctl enable-linger'.
func TestLingerStateFromEvidence(t *testing.T) {
	denied := errors.New("Failed to get user: Access denied")
	cases := []struct {
		name         string
		markerExists bool
		value        string
		queryErr     error
		want         lingerState
	}{
		{name: "marker exists beats denied query", markerExists: true, queryErr: denied, want: lingerEnabled},
		{name: "marker exists beats no answer", markerExists: true, value: "no", want: lingerEnabled},
		{name: "query yes", value: "yes", want: lingerEnabled},
		{name: "query yes is case and space insensitive", value: " YES \n", want: lingerEnabled},
		{name: "query no", value: "no", want: lingerDisabled},
		{name: "denied query without marker is unknown", queryErr: denied, want: lingerUnknown},
		{name: "unexpected output is unknown", value: "maybe", want: lingerUnknown},
		{name: "empty answer is unknown", value: "", want: lingerUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := lingerStateFromEvidence(tc.markerExists, tc.value, tc.queryErr); got != tc.want {
				t.Fatalf("lingerStateFromEvidence(%v, %q, %v) = %v, want %v",
					tc.markerExists, tc.value, tc.queryErr, got, tc.want)
			}
		})
	}
}

func TestLingerMarkerExistsRejectsEmptyUser(t *testing.T) {
	if lingerMarkerExists("") {
		t.Fatal("lingerMarkerExists(\"\") should be false")
	}
	if lingerMarkerExists("   ") {
		t.Fatal("lingerMarkerExists(blank) should be false")
	}
}

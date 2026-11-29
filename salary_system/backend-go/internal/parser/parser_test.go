package parser

import "testing"

func TestParseMultiEmployee(t *testing.T) {
	raw := `Name: Ramesh Kumar
01-10-2026 08:15 17:00
07-10-2026 08:30 —

Name: Suresh Verma
01-10-2026 20:00 05:30 next day`

	groups := ParseMultiEmployee(raw)
	if len(groups) != 2 {
		t.Fatalf("expected 2 employees, got %d", len(groups))
	}
	if groups[0].Name != "Ramesh Kumar" || len(groups[0].Punches) != 2 {
		t.Fatalf("unexpected group 0: %+v", groups[0])
	}
	if groups[0].Punches[1].ExitTimeStr != "—" {
		t.Fatalf("expected missing exit '—', got %q", groups[0].Punches[1].ExitTimeStr)
	}
	if groups[1].Name != "Suresh Verma" || !groups[1].Punches[0].IsNextDayExit {
		t.Fatalf("unexpected group 1: %+v", groups[1])
	}
}

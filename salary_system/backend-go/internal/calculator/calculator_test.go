package calculator

import (
	"testing"

	"haaziri/salary_system/backend-go/internal/models"
)

func TestPhase1CoreRules(t *testing.T) {
	rules := models.DefaultCompanyRules()
	calc := New(rules)

	punches := []models.PunchEntry{
		{DateStr: "2026-10-01", EntryTimeStr: "08:15", ExitTimeStr: "17:00"},
		{DateStr: "2026-10-02", EntryTimeStr: "08:30", ExitTimeStr: "17:00"},
		{DateStr: "2026-10-03", EntryTimeStr: "08:38", ExitTimeStr: "17:00"},
		{DateStr: "2026-10-04", EntryTimeStr: "09:00", ExitTimeStr: "15:30"},
		{DateStr: "2026-10-05", EntryTimeStr: "08:30", ExitTimeStr: "14:00"},
		{DateStr: "2026-10-06", EntryTimeStr: "08:45", ExitTimeStr: "17:45"},
		{DateStr: "2026-10-07", EntryTimeStr: "08:30", ExitTimeStr: "—"},
		{DateStr: "2026-10-08", EntryTimeStr: "08:30", ExitTimeStr: "13:00"},
		{DateStr: "2026-10-08", EntryTimeStr: "13:20", ExitTimeStr: "17:30"},
		{DateStr: "2026-10-09", EntryTimeStr: "08:30", ExitTimeStr: "17:00"},
		{DateStr: "2026-10-09", EntryTimeStr: "19:00", ExitTimeStr: "22:30"},
		{DateStr: "2026-10-20", EntryTimeStr: "08:30", ExitTimeStr: "17:30"},
	}

	sheet := calc.ProcessMonth("Ramesh Kumar", 2026, 10, punches)

	rowsByDate := make(map[string][]models.DayRowResult)
	for _, r := range sheet.Rows {
		rowsByDate[r.DateISO] = append(rowsByDate[r.DateISO], r)
	}

	assertOT := func(dateISO, wantOT string) {
		t.Helper()
		got := rowsByDate[dateISO][0].OTDisplay
		if got != wantOT {
			t.Fatalf("%s: expected OT %q, got %q", dateISO, wantOT, got)
		}
	}

	assertOT("2026-10-01", "0:00")
	assertOT("2026-10-02", "8:00")
	if rowsByDate["2026-10-02"][0].CountsAsRegularDay {
		t.Fatalf("2026-10-02 holiday should not count as regular day")
	}
	assertOT("2026-10-03", "0:00")
	assertOT("2026-10-04", "6:00")
	if rowsByDate["2026-10-04"][0].CountsAsRegularDay {
		t.Fatalf("2026-10-04 sunday should not count as regular day")
	}
	assertOT("2026-10-05", "-3:00")
	if !rowsByDate["2026-10-05"][0].IsNegativeOT {
		t.Fatalf("2026-10-05 should be marked negative OT")
	}
	assertOT("2026-10-06", "0:30")
	assertOT("2026-10-07", "—")
	if rowsByDate["2026-10-07"][0].RowType != "missing" {
		t.Fatalf("2026-10-07 expected missing row type")
	}

	if len(rowsByDate["2026-10-08"]) != 2 || rowsByDate["2026-10-08"][1].OTDisplay != "incl. above" {
		t.Fatalf("2026-10-08 double shift merge failed: %+v", rowsByDate["2026-10-08"])
	}
	if len(rowsByDate["2026-10-09"]) != 2 || rowsByDate["2026-10-09"][1].OTDisplay != "3:00" {
		t.Fatalf("2026-10-09 separate double shift failed: %+v", rowsByDate["2026-10-09"])
	}

	cfg := models.DefaultSalaryConfig()
	sal := calc.CalculateSalary(sheet, cfg)
	if sal.DaysPayable != 6 {
		t.Fatalf("expected 6 regular days payable, got %v", sal.DaysPayable)
	}
	if sal.BasePay != 4200.0 {
		t.Fatalf("expected 4200 base pay, got %v", sal.BasePay)
	}
}

func TestNightShiftAndLivePunchPairing(t *testing.T) {
	rules := models.DefaultCompanyRules()
	calc := New(rules)

	workers := []models.WorkerProfile{
		{WorkerID: "102", Name: "Suresh Verma", DailyWage: 750},
	}
	live := []models.LivePunch{
		{ID: "1", DateStr: "2026-10-01", WorkerID: "102", WorkerName: "Suresh Verma", PunchType: "IN", TimeStr: "20:00"},
		{ID: "2", DateStr: "2026-10-02", WorkerID: "102", WorkerName: "Suresh Verma", PunchType: "OUT", TimeStr: "05:30"},
	}

	groups := BuildMonthlyPunchesFromLive(live, workers, 2026, 10)
	if len(groups) != 1 || len(groups[0].Punches) != 1 {
		t.Fatalf("expected 1 overnight punch paired, got %+v", groups)
	}
	if !groups[0].Punches[0].IsNextDayExit {
		t.Fatalf("expected overnight punch to set IsNextDayExit")
	}

	sheet := calc.ProcessMonth(groups[0].EmployeeName, 2026, 10, groups[0].Punches)
	if sheet.Rows[0].ExitTimeDisplay != "05:30 (next day)" {
		t.Fatalf("expected '05:30 (next day)', got %q", sheet.Rows[0].ExitTimeDisplay)
	}
}

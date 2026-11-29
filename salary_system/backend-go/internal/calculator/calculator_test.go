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

func TestEmployeePayTypes(t *testing.T) {
	rules := models.DefaultCompanyRules()
	calc := New(rules)

	sheet := models.MonthlyAttendanceSheet{
		EmployeeName:       "Test Worker",
		MonthYearLabel:     "October 2026",
		RegularWorkingDays: 20,
		TotalOTMinutes:     120, // 2 hours
	}

	// 1. Monthly with Overtime (Normal)
	cfgMonthlyOT := models.SalaryConfig{
		WageType:            "monthly_ot",
		BaseRate:            26000.0, // 1000/day, 125/hr
		StandardMonthlyDays: 26,
		StandardHoursPerDay: 8.0,
		OTMultiplier:        1.0,
		CurrencySymbol:      "₹",
	}
	salOT := calc.CalculateSalary(sheet, cfgMonthlyOT)
	if salOT.BasePay != 20000.0 {
		t.Fatalf("expected BasePay 20000, got %v", salOT.BasePay)
	}
	if salOT.TotalOTHours != 2.0 {
		t.Fatalf("expected 2 OT hours, got %v", salOT.TotalOTHours)
	}
	if salOT.OTPay != 250.0 {
		t.Fatalf("expected OTPay 250 (2 hrs * 125), got %v", salOT.OTPay)
	}
	if salOT.GrossSalary != 20250.0 {
		t.Fatalf("expected GrossSalary 20250, got %v", salOT.GrossSalary)
	}

	// 2. Monthly attendance only (No Overtime)
	cfgMonthlyNoOT := models.SalaryConfig{
		WageType:            "monthly_no_ot",
		BaseRate:            26000.0,
		StandardMonthlyDays: 26,
		StandardHoursPerDay: 8.0,
		OTMultiplier:        1.0,
		CurrencySymbol:      "₹",
	}
	salNoOT := calc.CalculateSalary(sheet, cfgMonthlyNoOT)
	if salNoOT.BasePay != 20000.0 {
		t.Fatalf("expected BasePay 20000, got %v", salNoOT.BasePay)
	}
	if salNoOT.OTPay != 0.0 {
		t.Fatalf("expected OTPay 0, got %v", salNoOT.OTPay)
	}
	if salNoOT.GrossSalary != 20000.0 {
		t.Fatalf("expected GrossSalary 20000, got %v", salNoOT.GrossSalary)
	}

	// 3. Hourly basis
	cfgHourly := models.SalaryConfig{
		WageType:            "hourly",
		BaseRate:            100.0, // 100/hr
		StandardMonthlyDays: 26,
		StandardHoursPerDay: 8.0,
		OTMultiplier:        1.5,
		CurrencySymbol:      "₹",
	}
	salHourly := calc.CalculateSalary(sheet, cfgHourly)
	// 20 days * 8 hrs * 100 = 16000 base pay
	if salHourly.BasePay != 16000.0 {
		t.Fatalf("expected BasePay 16000, got %v", salHourly.BasePay)
	}
	// 2 hrs * 100 * 1.5 = 300 OT pay
	if salHourly.OTPay != 300.0 {
		t.Fatalf("expected OTPay 300, got %v", salHourly.OTPay)
	}
	if salHourly.GrossSalary != 16300.0 {
		t.Fatalf("expected GrossSalary 16300, got %v", salHourly.GrossSalary)
	}
}

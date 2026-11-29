package pdfgen

import (
	"bytes"
	"testing"

	"haaziri/salary_system/backend-go/internal/calculator"
	"haaziri/salary_system/backend-go/internal/models"
)

func TestGenerateAttendancePDF(t *testing.T) {
	rules := models.DefaultCompanyRules()
	calc := calculator.New(rules)

	punches := []models.PunchEntry{
		{DateStr: "2026-10-01", EntryTimeStr: "08:15", ExitTimeStr: "17:00"},
		{DateStr: "2026-10-02", EntryTimeStr: "08:30", ExitTimeStr: "17:00"},
		{DateStr: "2026-10-05", EntryTimeStr: "08:30", ExitTimeStr: "14:00"},
		{DateStr: "2026-10-07", EntryTimeStr: "08:30", ExitTimeStr: "—"},
	}

	sheet := calc.ProcessMonth("Ramesh Kumar", 2026, 10, punches)
	sal := calc.CalculateSalary(sheet, models.DefaultSalaryConfig())

	pdfBytes, err := GenerateAttendancePDF(PDFInput{
		Sheets:         []models.MonthlyAttendanceSheet{sheet},
		SalaryResults:  []models.SalaryResult{sal},
		CompanyName:    rules.CompanyName,
		CompanySubtext: rules.CompanySub,
		Rules:          rules,
	})
	if err != nil {
		t.Fatalf("GenerateAttendancePDF failed: %v", err)
	}
	if len(pdfBytes) < 1000 || !bytes.HasPrefix(pdfBytes, []byte("%PDF-")) {
		t.Fatalf("expected valid PDF bytes, got %d bytes", len(pdfBytes))
	}
}

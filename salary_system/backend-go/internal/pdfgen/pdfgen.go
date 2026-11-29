package pdfgen

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-pdf/fpdf"

	"haaziri/salary_system/backend-go/internal/models"
)

// PDFInput packages all parameters required to render a multi-employee A4 PDF.
type PDFInput struct {
	Sheets         []models.MonthlyAttendanceSheet
	SalaryResults  []models.SalaryResult
	CompanyName    string
	CompanySubtext string
	LogoBytes      []byte
	LogoExt        string
	Rules          models.CompanyRules
}

func pdfSafeText(tr func(string) string, s string) string {
	s = strings.ReplaceAll(s, "₹", "Rs.")
	return tr(s)
}

func detectImageType(data []byte, fallbackExt string) string {
	ct := http.DetectContentType(data)
	switch {
	case strings.Contains(ct, "png"):
		return "PNG"
	case strings.Contains(ct, "jpeg") || strings.Contains(ct, "jpg"):
		return "JPG"
	case strings.Contains(ct, "gif"):
		return "GIF"
	}
	ext := strings.ToLower(strings.TrimPrefix(fallbackExt, "."))
	if ext == "jpeg" {
		return "JPG"
	}
	if ext == "png" || ext == "jpg" || ext == "gif" {
		return strings.ToUpper(ext)
	}
	return "PNG"
}

// GenerateAttendancePDF renders an A4 Portrait multi-page PDF matching Haaziri's exact layout.
func GenerateAttendancePDF(in PDFInput) ([]byte, error) {
	pdf := fpdf.New("P", "pt", "A4", "")
	pdf.SetMargins(22, 18, 22)
	pdf.SetAutoPageBreak(false, 22)
	pdf.AliasNbPages("{nb}")

	tr := pdf.UnicodeTranslatorFromDescriptor("")

	pdf.SetFooterFunc(func() {
		pdf.SetY(-18)
		pdf.SetFont("Helvetica", "", 8)
		pdf.SetTextColor(85, 85, 85)
		pageText := fmt.Sprintf("Page %d of {nb}", pdf.PageNo())
		pdf.CellFormat(551, 10, pageText, "", 0, "R", false, 0, "")
	})

	const logoName = "company_logo"
	hasLogo := false
	if len(in.LogoBytes) > 0 {
		imgType := detectImageType(in.LogoBytes, in.LogoExt)
		info := pdf.RegisterImageOptionsReader(logoName, fpdf.ImageOptions{ImageType: imgType}, bytes.NewReader(in.LogoBytes))
		if info != nil && pdf.Ok() {
			hasLogo = true
		} else {
			pdf.ClearError()
		}
	}

	colWidths := []float64{32, 179, 75, 95, 90, 80}
	totalW := 551.0

	drawTableHeader := func() {
		pdf.SetFillColor(31, 58, 95) // #1f3a5f
		pdf.SetTextColor(255, 255, 255)
		pdf.SetDrawColor(31, 58, 95)
		pdf.SetFont("Helvetica", "B", 7.5)

		headers := []struct {
			txt   string
			align string
		}{
			{"S.No", "C"},
			{"Date", "L"},
			{"Entry Time", "C"},
			{"Exit Time", "C"},
			{"Shift (assumed)", "C"},
			{"OT (h:mm)", "R"},
		}
		for i, h := range headers {
			pdf.CellFormat(colWidths[i], 15, " "+h.txt+" ", "1", 0, h.align, true, 0, "")
		}
		pdf.Ln(-1)
	}

	for idx, sheet := range in.Sheets {
		pdf.AddPage()

		// 1. Company header block
		startY := pdf.GetY()
		if hasLogo {
			pdf.ImageOptions(logoName, 22, startY, 36, 36, false, fpdf.ImageOptions{}, 0, "")
			pdf.SetXY(64, startY+4)
			pdf.SetFont("Helvetica", "B", 12)
			pdf.SetTextColor(31, 58, 95)
			pdf.CellFormat(509, 14, pdfSafeText(tr, strings.ToUpper(in.CompanyName)), "", 1, "L", false, 0, "")
			if in.CompanySubtext != "" {
				pdf.SetX(64)
				pdf.SetFont("Helvetica", "", 7)
				pdf.SetTextColor(100, 116, 139)
				pdf.CellFormat(509, 10, pdfSafeText(tr, in.CompanySubtext), "", 1, "L", false, 0, "")
			}
			if pdf.GetY() < startY+40 {
				pdf.SetY(startY + 40)
			}
		} else {
			pdf.SetFont("Helvetica", "B", 12)
			pdf.SetTextColor(31, 58, 95)
			pdf.CellFormat(totalW, 14, pdfSafeText(tr, strings.ToUpper(in.CompanyName)), "", 1, "C", false, 0, "")
			if in.CompanySubtext != "" {
				pdf.SetFont("Helvetica", "", 7)
				pdf.SetTextColor(100, 116, 139)
				pdf.CellFormat(totalW, 10, pdfSafeText(tr, in.CompanySubtext), "", 1, "C", false, 0, "")
			}
		}

		pdf.Ln(3)
		pdf.SetFont("Helvetica", "B", 13)
		pdf.SetTextColor(15, 23, 42)
		pdf.CellFormat(totalW, 15, "ATTENDANCE SHEET", "", 1, "C", false, 0, "")

		pdf.SetFont("Helvetica", "B", 10)
		pdf.SetTextColor(30, 41, 59)
		pdf.CellFormat(totalW, 13, pdfSafeText(tr, "Name: "+sheet.EmployeeName), "", 1, "C", false, 0, "")

		pdf.SetFont("Helvetica", "", 7.5)
		pdf.SetTextColor(51, 65, 85)
		metaLine := fmt.Sprintf(
			"Month: %s  |  Days with a recorded entry/exit: %d (Regular working days: %d)  |  Total OT: %s hrs",
			sheet.MonthYearLabel, sheet.TotalPresentDays, sheet.RegularWorkingDays, sheet.TotalOTDisplay,
		)
		pdf.CellFormat(totalW, 11, pdfSafeText(tr, metaLine), "", 1, "C", false, 0, "")
		pdf.Ln(4)

		// 2. 6-column table
		drawTableHeader()
		pdf.SetDrawColor(176, 190, 197) // #b0bec5

		const rowH = 13.5
		const pageBreakY = 785.0

		for _, r := range sheet.Rows {
			if pdf.GetY()+rowH > pageBreakY {
				pdf.AddPage()
				drawTableHeader()
				pdf.SetDrawColor(176, 190, 197)
			}

			switch r.RowType {
			case "sunday":
				pdf.SetFillColor(250, 219, 216) // #fadbd8
			case "holiday":
				pdf.SetFillColor(214, 234, 248) // #d6eaf8
			case "missing":
				pdf.SetFillColor(255, 242, 204) // #fff2cc
			default:
				pdf.SetFillColor(255, 255, 255) // #ffffff
			}

			snoTxt := ""
			if r.SNo != nil {
				snoTxt = fmt.Sprintf("%d", *r.SNo)
			}

			pdf.SetTextColor(30, 41, 59)
			pdf.SetFont("Helvetica", "", 7)
			pdf.CellFormat(colWidths[0], rowH, snoTxt, "1", 0, "C", true, 0, "")

			if r.RowType == "sunday" || r.RowType == "holiday" {
				pdf.SetFont("Helvetica", "B", 7)
			} else {
				pdf.SetFont("Helvetica", "", 7)
			}
			pdf.CellFormat(colWidths[1], rowH, " "+pdfSafeText(tr, r.DateLabel), "1", 0, "L", true, 0, "")

			pdf.SetFont("Helvetica", "", 7)
			pdf.CellFormat(colWidths[2], rowH, pdfSafeText(tr, r.EntryTimeDisplay), "1", 0, "C", true, 0, "")
			pdf.CellFormat(colWidths[3], rowH, pdfSafeText(tr, r.ExitTimeDisplay), "1", 0, "C", true, 0, "")
			pdf.CellFormat(colWidths[4], rowH, pdfSafeText(tr, r.ShiftAssigned), "1", 0, "C", true, 0, "")

			if r.IsNegativeOT {
				pdf.SetTextColor(220, 38, 38) // #dc2626
				pdf.SetFont("Helvetica", "B", 7)
			} else {
				pdf.SetTextColor(30, 41, 59)
				pdf.SetFont("Helvetica", "", 7)
			}
			pdf.CellFormat(colWidths[5], rowH, pdfSafeText(tr, r.OTDisplay)+" ", "1", 0, "R", true, 0, "")
			pdf.Ln(-1)
		}

		// Total OT row (#e8e8e8)
		pdf.SetFillColor(232, 232, 232)
		pdf.SetTextColor(0, 0, 0)
		pdf.SetFont("Helvetica", "B", 8.5)
		pdf.CellFormat(colWidths[0]+colWidths[1]+colWidths[2]+colWidths[3]+colWidths[4], 15, "Total OT  ", "1", 0, "R", true, 0, "")
		pdf.SetFont("Helvetica", "B", 9.5)
		pdf.CellFormat(colWidths[5], 15, pdfSafeText(tr, sheet.TotalOTDisplay)+" ", "1", 0, "R", true, 0, "")
		pdf.Ln(19)

		// 3. Legend & rules box
		if pdf.GetY()+85 > pageBreakY {
			pdf.AddPage()
		}

		shiftParts := make([]string, 0, len(in.Rules.Shifts))
		for _, s := range in.Rules.Shifts {
			shiftParts = append(shiftParts, fmt.Sprintf("%s (%gh)", s.Name, s.ClockHours))
		}
		shiftsSummary := strings.Join(shiftParts, ", ")
		if shiftsSummary == "" {
			shiftsSummary = "Custom Shifts"
		}

		legendBody := fmt.Sprintf(
			"COLOR CODING & CALCULATION RULES:\n"+
				"- Table Colors: Navy Header (#1f3a5f) | Total OT (#e8e8e8) | Pink Sundays (#fadbd8) | Blue Holidays (#d6eaf8) | Yellow Missing (#fff2cc).\n"+
				"- Shifts & Break: %s. A %d-min food break is deducted (net = clock - %dm). Night shifts append '(next day)'.\n"+
				"- Overtime Rules: Late entries past %dm grace shift expected departure forward. Incomplete shifts (<%gh net) count as Negative OT (-h:mm). Sundays & holidays count 100%% OT. Double shifts <=%dm gap merge as 'incl. above'.",
			shiftsSummary,
			in.Rules.Rules.FoodBreakMinutes,
			in.Rules.Rules.FoodBreakMinutes,
			in.Rules.Rules.GracePeriodMinutes,
			in.Rules.Rules.StandardNetHours,
			in.Rules.Rules.DoubleShiftMergeThresholdMin,
		)

		pdf.SetFillColor(248, 250, 252)
		pdf.SetDrawColor(203, 213, 225)
		pdf.SetTextColor(51, 65, 85)
		pdf.SetFont("Helvetica", "", 6.5)
		pdf.MultiCell(totalW, 9.5, pdfSafeText(tr, legendBody), "1", "L", true)

		// 4. Payroll summary strip
		if idx < len(in.SalaryResults) {
			sal := in.SalaryResults[idx]
			unit := "day"
			if sal.WageType == "monthly" || sal.WageType == "monthly_ot" || sal.WageType == "monthly_no_ot" {
				unit = "month"
			} else if sal.WageType == "hourly" {
				unit = "hr"
			}
			pdf.Ln(4)
			pdf.SetFillColor(236, 253, 245) // #ecfdf5
			pdf.SetDrawColor(167, 243, 208) // #a7f3d0
			pdf.SetTextColor(6, 95, 70)     // #065f46
			pdf.SetFont("Helvetica", "B", 7.5)
			salLine := fmt.Sprintf(
				"Payroll Summary: Rate: Rs.%.2f/%s  |  Payable Days: %.0f (Base: Rs.%.2f)  |  OT Pay: +Rs.%.2f (%.2f hrs @ Rs.%.2f/hr)  |  Deductions: -Rs.%.2f  |  Net Payable: Rs.%.2f",
				sal.BaseRate, unit, sal.DaysPayable, sal.BasePay, sal.OTPay, sal.TotalOTHours, sal.OTHourlyRate, sal.Deductions, sal.NetPayable,
			)
			pdf.CellFormat(totalW, 16, " "+pdfSafeText(tr, salLine), "1", 1, "L", true, 0, "")
		}
	}

	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

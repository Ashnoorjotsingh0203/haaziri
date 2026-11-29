package calculator

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"haaziri/salary_system/backend-go/internal/models"
)

// ClockTime represents a parsed time-of-day in minutes from midnight.
type ClockTime struct {
	Hour   int
	Minute int
}

// TotalMinutes returns minutes since 00:00.
func (c ClockTime) TotalMinutes() int {
	return c.Hour*60 + c.Minute
}

// FormatHHMM formats the time as "HH:MM".
func (c ClockTime) FormatHHMM() string {
	return fmt.Sprintf("%02d:%02d", c.Hour, c.Minute)
}

// ParseTimeStr parses "HH:MM", "H:MM", "HH:MM AM/PM", or "HH:MM:SS".
func ParseTimeStr(raw string) (ClockTime, bool) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" || s == "—" || s == "-" || s == "NONE" {
		return ClockTime{}, false
	}
	layouts := []string{
		"15:04",
		"3:04 PM",
		"3:04PM",
		"15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return ClockTime{Hour: t.Hour(), Minute: t.Minute()}, true
		}
	}
	return ClockTime{}, false
}

// FormatMinutesToHMM formats signed minutes to "h:mm" or "-h:mm".
func FormatMinutesToHMM(mins *int) string {
	if mins == nil {
		return "—"
	}
	v := *mins
	prefix := ""
	if v < 0 {
		prefix = "-"
		v = -v
	}
	return fmt.Sprintf("%s%d:%02d", prefix, v/60, v%60)
}

// GetCircularMinuteDiff computes circular minute distance on a 24-hour clock (0..720).
func GetCircularMinuteDiff(t1, t2 ClockTime) int {
	diff := t1.TotalMinutes() - t2.TotalMinutes()
	if diff < 0 {
		diff = -diff
	}
	if 1440-diff < diff {
		return 1440 - diff
	}
	return diff
}

// FindNearestShift matches an entry time to the closest shift start time.
func FindNearestShift(entry ClockTime, shifts []models.ShiftDefinition) *models.ShiftDefinition {
	if len(shifts) == 0 {
		return nil
	}
	var best *models.ShiftDefinition
	minDiff := 999999
	for i := range shifts {
		st, ok := ParseTimeStr(shifts[i].StartTime)
		if !ok {
			continue
		}
		d := GetCircularMinuteDiff(entry, st)
		if d < minDiff {
			minDiff = d
			best = &shifts[i]
		}
	}
	return best
}

// CalculateClockMinutes computes elapsed minutes between entry and exit, handling midnight crossings.
func CalculateClockMinutes(entry, exit ClockTime, isOvernight, forceNextDay bool) int {
	eM := entry.TotalMinutes()
	xM := exit.TotalMinutes()
	if xM < eM || isOvernight || forceNextDay {
		xM += 1440
	}
	if xM <= eM {
		return 0
	}
	return xM - eM
}

// CalculateNetWorkedMinutes deducts the food break unless duration is within the break length.
func CalculateNetWorkedMinutes(clockMins, foodBreakMins int) int {
	if clockMins <= foodBreakMins {
		return clockMins
	}
	return clockMins - foodBreakMins
}

// CalcShiftHours computes clock hours and net hours for a shift definition.
func CalcShiftHours(startStr, endStr string, isOvernight bool, breakMins int) (float64, float64) {
	st, ok1 := ParseTimeStr(startStr)
	et, ok2 := ParseTimeStr(endStr)
	if !ok1 || !ok2 {
		return 8.5, 8.0
	}
	sM := st.TotalMinutes()
	eM := et.TotalMinutes()
	if eM <= sM || isOvernight {
		eM += 1440
	}
	clockHrs := math.Round((float64(eM-sM)/60.0)*100) / 100
	netMins := float64(eM - sM - breakMins)
	if netMins < 0 {
		netMins = 0
	}
	netHrs := math.Round((netMins/60.0)*100) / 100
	return clockHrs, netHrs
}

// AttendanceCalculator evaluates monthly punches and salaries against company rules.
type AttendanceCalculator struct {
	Rules models.CompanyRules
}

// New creates an AttendanceCalculator with the supplied company rules.
func New(rules models.CompanyRules) *AttendanceCalculator {
	return &AttendanceCalculator{Rules: rules}
}

func (c *AttendanceCalculator) isHoliday(isoDate string) bool {
	for _, h := range c.Rules.Rules.MarkedHolidays {
		if h == isoDate {
			return true
		}
	}
	return false
}

type parsedEntry struct {
	raw          models.PunchEntry
	entryTime    ClockTime
	exitTime     ClockTime
	hasEntry     bool
	hasExit      bool
	isMissing    bool
	forceNextDay bool
}

// ProcessMonth computes all daily attendance rows and overtime totals for a calendar month.
func (c *AttendanceCalculator) ProcessMonth(employeeName string, year, month int, punches []models.PunchEntry) models.MonthlyAttendanceSheet {
	punchesByDate := make(map[string][]models.PunchEntry)
	for _, p := range punches {
		punchesByDate[p.DateStr] = append(punchesByDate[p.DateStr], p)
	}

	firstOfMonth := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	daysInMonth := firstOfMonth.AddDate(0, 1, -1).Day()
	monthLabel := fmt.Sprintf("%s %d", time.Month(month).String(), year)

	rows := make([]models.DayRowResult, 0, daysInMonth+4)
	uniquePresent := make(map[string]struct{})
	regularWorkingDays := 0
	totalOTMinutes := 0

	for dayNum := 1; dayNum <= daysInMonth; dayNum++ {
		currDate := time.Date(year, time.Month(month), dayNum, 0, 0, 0, 0, time.UTC)
		dateISO := currDate.Format("2006-01-02")
		isSun := currDate.Weekday() == time.Sunday
		isHol := c.isHoliday(dateISO)

		dateDDMMYYYY := currDate.Format("02-01-2006")
		dateLabel := dateDDMMYYYY
		if isSun {
			dateLabel = fmt.Sprintf("%s (Sun) - Sunday", dateDDMMYYYY)
		} else if isHol {
			dateLabel = fmt.Sprintf("%s (%s) - Marked", dateDDMMYYYY, currDate.Format("Mon"))
		}

		dayPunches := punchesByDate[dateISO]
		sno := dayNum

		// 1. Absent day
		if len(dayPunches) == 0 {
			rowType := "absent"
			if isSun {
				rowType = "sunday"
			} else if isHol {
				rowType = "holiday"
			}
			rows = append(rows, models.DayRowResult{
				SNo:       &sno,
				DateISO:   dateISO,
				DateLabel: dateLabel,
				RowType:   rowType,
			})
			continue
		}

		// 2. Present day
		uniquePresent[dateISO] = struct{}{}
		parsed := make([]parsedEntry, 0, len(dayPunches))
		for _, p := range dayPunches {
			et, okE := ParseTimeStr(p.EntryTimeStr)
			xt, okX := ParseTimeStr(p.ExitTimeStr)
			parsed = append(parsed, parsedEntry{
				raw:          p,
				entryTime:    et,
				exitTime:     xt,
				hasEntry:     okE,
				hasExit:      okX,
				isMissing:    !okE || !okX,
				forceNextDay: p.IsNextDayExit,
			})
		}

		// Double shift check when exactly 2 complete punches occur on the same day
		if len(parsed) == 2 && !parsed[0].isMissing && !parsed[1].isMissing {
			e1, x1 := parsed[0].entryTime, parsed[0].exitTime
			e2, x2 := parsed[1].entryTime, parsed[1].exitTime
			gap := e2.TotalMinutes() - x1.TotalMinutes()

			if gap >= 0 && gap <= c.Rules.Rules.DoubleShiftMergeThresholdMin {
				// Continuous shift merged as "incl. above"
				combinedClock := CalculateClockMinutes(e1, x2, false, parsed[1].forceNextDay)
				r1 := c.computeSingleShiftOT(dateISO, e1, x1, isSun, isHol, &combinedClock, parsed[0].forceNextDay)
				r1.SNo = &sno
				r1.DateLabel = dateLabel
				rows = append(rows, r1)
				if r1.OTMinutes != nil {
					totalOTMinutes += *r1.OTMinutes
				}
				if r1.CountsAsRegularDay {
					regularWorkingDays++
				}

				x2Disp := x2.FormatHHMM()
				if parsed[1].forceNextDay || x2.TotalMinutes() < e2.TotalMinutes() {
					x2Disp += " (next day)"
				}
				zeroOT := 0
				rows = append(rows, models.DayRowResult{
					SNo:              nil,
					DateISO:          dateISO,
					DateLabel:        "",
					EntryTimeDisplay: e2.FormatHHMM(),
					ExitTimeDisplay:  x2Disp,
					ShiftAssigned:    "",
					OTMinutes:        &zeroOT,
					OTDisplay:        "incl. above",
					RowType:          "second_shift",
				})
				continue
			}

			// Separate double shift: longer is regular, shorter is 100% OT
			clock1 := CalculateClockMinutes(e1, x1, false, parsed[0].forceNextDay)
			clock2 := CalculateClockMinutes(e2, x2, false, parsed[1].forceNextDay)
			priIdx, secIdx := 0, 1
			if clock2 > clock1 {
				priIdx, secIdx = 1, 0
			}
			pEntry := parsed[priIdx]
			sEntry := parsed[secIdx]

			rPri := c.computeSingleShiftOT(dateISO, pEntry.entryTime, pEntry.exitTime, isSun, isHol, nil, pEntry.forceNextDay)
			rPri.SNo = &sno
			rPri.DateLabel = dateLabel
			rows = append(rows, rPri)
			if rPri.OTMinutes != nil {
				totalOTMinutes += *rPri.OTMinutes
			}
			if rPri.CountsAsRegularDay {
				regularWorkingDays++
			}

			sClock := clock2
			if priIdx == 1 {
				sClock = clock1
			}
			sNet := CalculateNetWorkedMinutes(sClock, c.Rules.Rules.FoodBreakMinutes)
			sShift := FindNearestShift(sEntry.entryTime, c.Rules.Shifts)
			sShiftName := ""
			if sShift != nil {
				sShiftName = sShift.Name
			}
			sExitDisp := sEntry.exitTime.FormatHHMM()
			if sEntry.forceNextDay || sEntry.exitTime.TotalMinutes() < sEntry.entryTime.TotalMinutes() {
				sExitDisp += " (next day)"
			}
			rows = append(rows, models.DayRowResult{
				SNo:              nil,
				DateISO:          dateISO,
				DateLabel:        "",
				EntryTimeDisplay: sEntry.entryTime.FormatHHMM(),
				ExitTimeDisplay:  sExitDisp,
				ShiftAssigned:    sShiftName,
				OTMinutes:        &sNet,
				OTDisplay:        FormatMinutesToHMM(&sNet),
				RowType:          "second_shift",
			})
			totalOTMinutes += sNet
			continue
		}

		// Process single or multiple entries
		for idx, item := range parsed {
			var snoPtr *int
			lbl := ""
			if idx == 0 {
				v := dayNum
				snoPtr = &v
				lbl = dateLabel
			}

			if item.isMissing {
				eDisp := "—"
				if item.hasEntry {
					eDisp = item.entryTime.FormatHHMM()
				}
				xDisp := "—"
				if item.hasExit {
					xDisp = item.exitTime.FormatHHMM()
				}
				rows = append(rows, models.DayRowResult{
					SNo:                snoPtr,
					DateISO:            dateISO,
					DateLabel:          lbl,
					EntryTimeDisplay:   eDisp,
					ExitTimeDisplay:    xDisp,
					ShiftAssigned:      "",
					OTMinutes:          nil,
					OTDisplay:          "—",
					RowType:            "missing",
					CountsAsPresentDay: true,
				})
				continue
			}

			r := c.computeSingleShiftOT(dateISO, item.entryTime, item.exitTime, isSun, isHol, nil, item.forceNextDay)
			r.SNo = snoPtr
			r.DateLabel = lbl
			rows = append(rows, r)
			if r.OTMinutes != nil {
				totalOTMinutes += *r.OTMinutes
			}
			if r.CountsAsRegularDay {
				regularWorkingDays++
			}
		}
	}

	return models.MonthlyAttendanceSheet{
		EmployeeName:       employeeName,
		MonthYearLabel:     monthLabel,
		TotalPresentDays:   len(uniquePresent),
		RegularWorkingDays: regularWorkingDays,
		TotalOTMinutes:     totalOTMinutes,
		TotalOTDisplay:     FormatMinutesToHMM(&totalOTMinutes),
		Rows:               rows,
	}
}

func (c *AttendanceCalculator) computeSingleShiftOT(
	dateISO string,
	entryT, exitT ClockTime,
	isSun, isHol bool,
	overrideClockMins *int,
	forceNextDay bool,
) models.DayRowResult {
	nearestShift := FindNearestShift(entryT, c.Rules.Shifts)
	isNextDay := forceNextDay || exitT.TotalMinutes() < entryT.TotalMinutes()

	entryMinsVal := entryT.TotalMinutes()
	shiftStartMins := entryMinsVal
	if nearestShift != nil {
		if st, ok := ParseTimeStr(nearestShift.StartTime); ok {
			shiftStartMins = st.TotalMinutes()
		}
	}

	lateMins := 0
	if entryMinsVal > shiftStartMins {
		lateMins = entryMinsVal - shiftStartMins
	}
	isWithinGrace := lateMins > 0 && lateMins <= c.Rules.Rules.GracePeriodMinutes

	var clockMins int
	if overrideClockMins != nil {
		clockMins = *overrideClockMins
	} else {
		evalEntry := entryT
		if isWithinGrace && nearestShift != nil {
			if st, ok := ParseTimeStr(nearestShift.StartTime); ok {
				evalEntry = st
			}
		}
		clockMins = CalculateClockMinutes(evalEntry, exitT, isNextDay, forceNextDay)
	}

	netWorkedMins := CalculateNetWorkedMinutes(clockMins, c.Rules.Rules.FoodBreakMinutes)
	stdNetMins := int(c.Rules.Rules.StandardNetHours * 60)

	exitDisplay := exitT.FormatHHMM()
	if isNextDay {
		exitDisplay += " (next day)"
	}

	shiftName := ""
	if nearestShift != nil {
		shiftName = nearestShift.Name
	}

	// Sunday or marked holiday -> 100% positive OT
	if (isSun && c.Rules.Rules.SundayIsFullOT) || isHol {
		rowType := "holiday"
		if isSun {
			rowType = "sunday"
		}
		ot := netWorkedMins
		return models.DayRowResult{
			DateISO:            dateISO,
			EntryTimeDisplay:   entryT.FormatHHMM(),
			ExitTimeDisplay:    exitDisplay,
			ShiftAssigned:      shiftName,
			OTMinutes:          &ot,
			OTDisplay:          FormatMinutesToHMM(&ot),
			RowType:            rowType,
			CountsAsPresentDay: true,
		}
	}

	// Regular day rules
	shiftClockLenMins := int(8.5 * 60)
	if nearestShift != nil {
		shiftClockLenMins = int(nearestShift.ClockHours * 60)
	}

	var effectiveStartMins int
	if entryMinsVal < shiftStartMins && c.Rules.Rules.EarlyEntryCountsOT {
		effectiveStartMins = entryMinsVal
	} else if c.Rules.Rules.LateEntryShiftsEnd && lateMins > c.Rules.Rules.GracePeriodMinutes {
		effectiveStartMins = entryMinsVal
	} else {
		effectiveStartMins = shiftStartMins
	}

	// Incomplete regular shift -> negative OT
	if c.Rules.Rules.NegativeOTEnabled && netWorkedMins < stdNetMins {
		ot := netWorkedMins - stdNetMins
		return models.DayRowResult{
			DateISO:            dateISO,
			EntryTimeDisplay:   entryT.FormatHHMM(),
			ExitTimeDisplay:    exitDisplay,
			ShiftAssigned:      shiftName,
			OTMinutes:          &ot,
			OTDisplay:          FormatMinutesToHMM(&ot),
			RowType:            "regular",
			IsNegativeOT:       true,
			CountsAsRegularDay: true,
			CountsAsPresentDay: true,
		}
	}

	exitMinsVal := exitT.TotalMinutes()
	if isNextDay || exitMinsVal < entryMinsVal {
		exitMinsVal += 1440
	}
	workedFromEffective := exitMinsVal - effectiveStartMins
	if workedFromEffective < 0 {
		workedFromEffective = 0
	}
	calcOT := workedFromEffective - shiftClockLenMins
	if calcOT < 0 {
		calcOT = 0
	}

	return models.DayRowResult{
		DateISO:            dateISO,
		EntryTimeDisplay:   entryT.FormatHHMM(),
		ExitTimeDisplay:    exitDisplay,
		ShiftAssigned:      shiftName,
		OTMinutes:          &calcOT,
		OTDisplay:          FormatMinutesToHMM(&calcOT),
		RowType:            "regular",
		CountsAsRegularDay: true,
		CountsAsPresentDay: true,
	}
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// CalculateSalary computes base pay, OT pay, gross salary, and net payable.
func (c *AttendanceCalculator) CalculateSalary(sheet models.MonthlyAttendanceSheet, cfg models.SalaryConfig) models.SalaryResult {
	if cfg.StandardMonthlyDays <= 0 {
		cfg.StandardMonthlyDays = 26
	}
	if cfg.StandardHoursPerDay <= 0 {
		cfg.StandardHoursPerDay = 8.0
	}
	if cfg.CurrencySymbol == "" {
		cfg.CurrencySymbol = "₹"
	}

	daysPayable := float64(sheet.RegularWorkingDays)
	var perHourRate, basePay float64

	switch cfg.WageType {
	case "monthly", "monthly_ot":
		perDayRate := cfg.BaseRate / float64(cfg.StandardMonthlyDays)
		perHourRate = perDayRate / cfg.StandardHoursPerDay
		basePay = round2(perDayRate * daysPayable)
	case "monthly_fixed", "monthly_no_ot":
		perDayRate := cfg.BaseRate / float64(cfg.StandardMonthlyDays)
		perHourRate = 0.0
		basePay = round2(perDayRate * daysPayable)
	case "hourly":
		perHourRate = cfg.BaseRate
		basePay = round2(daysPayable * cfg.StandardHoursPerDay * perHourRate)
	default: // "daily"
		perDayRate := cfg.BaseRate
		perHourRate = perDayRate / cfg.StandardHoursPerDay
		basePay = round2(perDayRate * daysPayable)
	}

	var otHourlyRate, totalOTHours, otPay float64
	if cfg.WageType == "monthly_fixed" || cfg.WageType == "monthly_no_ot" {
		otHourlyRate = 0.0
		totalOTHours = round2(float64(sheet.TotalOTMinutes) / 60.0)
		otPay = 0.0
	} else {
		otHourlyRate = round2(perHourRate * cfg.OTMultiplier)
		totalOTHours = round2(float64(sheet.TotalOTMinutes) / 60.0)
		otPay = round2(totalOTHours * otHourlyRate)
	}
	grossSalary := round2(basePay + otPay)
	netPayable := round2(math.Max(0.0, grossSalary-cfg.Deductions))

	return models.SalaryResult{
		EmployeeName:   sheet.EmployeeName,
		MonthYearLabel: sheet.MonthYearLabel,
		WageType:       cfg.WageType,
		BaseRate:       cfg.BaseRate,
		DaysPayable:    daysPayable,
		BasePay:        basePay,
		TotalOTHours:   totalOTHours,
		OTHourlyRate:   otHourlyRate,
		OTPay:          otPay,
		GrossSalary:    grossSalary,
		Deductions:     cfg.Deductions,
		NetPayable:     netPayable,
		Currency:       cfg.CurrencySymbol,
	}
}

// EmployeePunchGroup pairs an employee name with their punches for batch processing.
type EmployeePunchGroup struct {
	EmployeeName string
	Punches      []models.PunchEntry
}

// BuildMonthlyPunchesFromLive converts raw mobile IN/OUT punch events into daily PunchEntry rows.
func BuildMonthlyPunchesFromLive(punches []models.LivePunch, workers []models.WorkerProfile, year, month int) []EmployeePunchGroup {
	monthPrefix := fmt.Sprintf("%04d-%02d-", year, month)
	workerNames := make(map[string]string, len(workers))
	orderedIDs := make([]string, 0, len(workers))
	for _, w := range workers {
		workerNames[w.WorkerID] = w.Name
		orderedIDs = append(orderedIDs, w.WorkerID)
	}

	// Group events by worker_id
	byWorker := make(map[string][]models.LivePunch)
	for _, p := range punches {
		if !strings.HasPrefix(p.DateStr, monthPrefix) {
			continue
		}
		if _, ok := workerNames[p.WorkerID]; !ok {
			workerNames[p.WorkerID] = p.WorkerName
			orderedIDs = append(orderedIDs, p.WorkerID)
		}
		byWorker[p.WorkerID] = append(byWorker[p.WorkerID], p)
	}

	if len(byWorker) == 0 {
		return nil
	}

	groups := make([]EmployeePunchGroup, 0, len(orderedIDs))
	for _, wid := range orderedIDs {
		events := byWorker[wid]
		if len(events) == 0 {
			continue
		}
		// Sort chronologically by date + time
		sort.Slice(events, func(i, j int) bool {
			if events[i].DateStr == events[j].DateStr {
				return events[i].TimeStr < events[j].TimeStr
			}
			return events[i].DateStr < events[j].DateStr
		})

		var entries []models.PunchEntry
		for i := 0; i < len(events); i++ {
			ev := events[i]
			if strings.ToUpper(ev.PunchType) == "IN" {
				// Look for next OUT on same date or next morning
				if i+1 < len(events) && strings.ToUpper(events[i+1].PunchType) == "OUT" {
					nextEv := events[i+1]
					if nextEv.DateStr == ev.DateStr {
						entries = append(entries, models.PunchEntry{
							DateStr:      ev.DateStr,
							EntryTimeStr: ev.TimeStr,
							ExitTimeStr:  nextEv.TimeStr,
						})
						i++
						continue
					}
					// Next-day overnight checkout if morning exit (< 12:00) on consecutive day
					t1, err1 := time.Parse("2006-01-02", ev.DateStr)
					t2, err2 := time.Parse("2006-01-02", nextEv.DateStr)
					if err1 == nil && err2 == nil && t2.Sub(t1) == 24*time.Hour && nextEv.TimeStr < "12:00" {
						entries = append(entries, models.PunchEntry{
							DateStr:       ev.DateStr,
							EntryTimeStr:  ev.TimeStr,
							ExitTimeStr:   nextEv.TimeStr,
							IsNextDayExit: true,
						})
						i++
						continue
					}
				}
				entries = append(entries, models.PunchEntry{
					DateStr:      ev.DateStr,
					EntryTimeStr: ev.TimeStr,
					ExitTimeStr:  "—",
				})
			} else {
				entries = append(entries, models.PunchEntry{
					DateStr:      ev.DateStr,
					EntryTimeStr: "—",
					ExitTimeStr:  ev.TimeStr,
				})
			}
		}

		groups = append(groups, EmployeePunchGroup{
			EmployeeName: workerNames[wid],
			Punches:      entries,
		})
	}
	return groups
}

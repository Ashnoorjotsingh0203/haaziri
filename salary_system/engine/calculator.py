from datetime import date, time, datetime, timedelta
import calendar
from typing import List, Dict, Tuple, Optional
from .models import ShiftDefinition, CompanyRules, PunchEntry, DayRowResult, MonthlyAttendanceSheet, SalaryConfig, SalaryResult

def parse_time_str(t_str: str) -> Optional[time]:
    """Parses 'HH:MM' or 'H:MM' or 'HH:MM AM/PM' into a time object."""
    if not t_str or t_str.strip() in ["—", "-", "", "None"]:
        return None
    s = t_str.strip().upper()
    for fmt in ["%H:%M", "%I:%M %p", "%I:%M%p", "%H:%M:%S"]:
        try:
            return datetime.strptime(s, fmt).time()
        except ValueError:
            continue
    return None

def format_minutes_to_hmm(mins: Optional[int]) -> str:
    """Formats signed integer minutes to 'h:mm' or '-h:mm'."""
    if mins is None:
        return "—"
    is_neg = mins < 0
    abs_m = abs(mins)
    h = abs_m // 60
    m = abs_m % 60
    prefix = "-" if is_neg else ""
    return f"{prefix}{h}:{m:02d}"

def get_circular_minute_diff(t1: time, t2: time) -> int:
    """Calculates the absolute circular difference in minutes between two times of day (0..720)."""
    m1 = t1.hour * 60 + t1.minute
    m2 = t2.hour * 60 + t2.minute
    diff = abs(m1 - m2)
    return min(diff, 1440 - diff)

def find_nearest_shift(entry_time: time, shifts: List[ShiftDefinition]) -> Optional[ShiftDefinition]:
    """Finds the closest shift based on entry time."""
    if not shifts:
        return None
    best_shift = None
    min_diff = float("inf")
    for s in shifts:
        diff = get_circular_minute_diff(entry_time, s.start_time)
        if diff < min_diff:
            min_diff = diff
            best_shift = s
    return best_shift

def calculate_clock_minutes(entry_t: time, exit_t: time, is_overnight: bool = False, force_next_day: bool = False) -> int:
    """Calculates elapsed clock minutes between entry and exit."""
    entry_m = entry_t.hour * 60 + entry_t.minute
    exit_m = exit_t.hour * 60 + exit_t.minute
    if exit_m < entry_m or is_overnight or force_next_day:
        exit_m += 1440
    return max(0, exit_m - entry_m)

def calculate_net_worked_minutes(clock_mins: int, food_break_mins: int = 30) -> int:
    """Applies food break deduction (unless punch duration <= break length)."""
    if clock_mins <= food_break_mins:
        return clock_mins
    return clock_mins - food_break_mins

class AttendanceCalculator:
    def __init__(self, rules: Optional[CompanyRules] = None):
        self.rules = rules or CompanyRules.get_default_rules()

    def is_sunday(self, d: date) -> bool:
        return d.weekday() == 6  # 6 = Sunday

    def is_holiday(self, d: date) -> bool:
        return d.isoformat() in self.rules.marked_holidays

    def process_month(
        self,
        employee_name: str,
        year: int,
        month: int,
        punches: List[PunchEntry]
    ) -> MonthlyAttendanceSheet:
        """
        Processes a full calendar month (days 1 to 28/29/30/31) and computes
        all attendance rows and monthly summaries according to company rules.
        """
        # Map punches by date
        punches_by_date: Dict[str, List[PunchEntry]] = {}
        for p in punches:
            punches_by_date.setdefault(p.date_str, []).append(p)

        days_in_month = calendar.monthrange(year, month)[1]
        month_label = f"{calendar.month_name[month]} {year}"

        rows: List[DayRowResult] = []
        unique_present_dates = set()
        regular_working_days_count = 0
        total_ot_minutes = 0

        for day_num in range(1, days_in_month + 1):
            curr_date = date(year, month, day_num)
            date_iso = curr_date.isoformat()
            is_sun = self.is_sunday(curr_date)
            is_hol = self.is_holiday(curr_date)

            day_punches = punches_by_date.get(date_iso, [])

            # Format Date Label
            date_ddmmyyyy = curr_date.strftime("%d-%m-%Y")
            if is_sun:
                date_label = f"{date_ddmmyyyy} (Sun) - Sunday"
            elif is_hol:
                day_abbr = curr_date.strftime("%a")
                date_label = f"{date_ddmmyyyy} ({day_abbr}) - Marked"
            else:
                date_label = date_ddmmyyyy

            # 1. ABSENT DAY (no punches recorded)
            if not day_punches:
                row_type = "sunday" if is_sun else ("holiday" if is_hol else "absent")
                rows.append(DayRowResult(
                    s_no=day_num,
                    date_obj=curr_date,
                    date_label=date_label,
                    entry_time_display="",
                    exit_time_display="",
                    shift_assigned="",
                    ot_minutes=None,
                    ot_display="",
                    row_type=row_type,
                    is_negative_ot=False,
                    counts_as_regular_day=False,
                    counts_as_present_day=False,
                ))
                continue

            # 2. HAS PUNCHES (Day present)
            unique_present_dates.add(curr_date)

            # Check if same-day multiple punches need continuous merge
            # e.g., if re-entry occurs within merge_threshold (30 mins)
            parsed_entries = []
            for p in day_punches:
                e_t = parse_time_str(p.entry_time_str)
                x_t = parse_time_str(p.exit_time_str)
                parsed_entries.append({
                    "raw": p,
                    "entry_time": e_t,
                    "exit_time": x_t,
                    "is_missing": (e_t is None or x_t is None),
                    "force_next_day": p.is_next_day_exit
                })

            # Check for double shifts (2 entries on the same date)
            if len(parsed_entries) == 2 and not parsed_entries[0]["is_missing"] and not parsed_entries[1]["is_missing"]:
                e1, x1 = parsed_entries[0]["entry_time"], parsed_entries[0]["exit_time"]
                e2, x2 = parsed_entries[1]["entry_time"], parsed_entries[1]["exit_time"]

                # Check gap between first exit and second entry
                exit1_mins = x1.hour * 60 + x1.minute
                entry2_mins = e2.hour * 60 + e2.minute
                gap = entry2_mins - exit1_mins

                if 0 <= gap <= self.rules.double_shift_merge_threshold_mins:
                    # Treat as continuous duty
                    # Compute combined OT on first row, mark second row as "incl. above"
                    combined_clock = calculate_clock_minutes(e1, x2, force_next_day=parsed_entries[1]["force_next_day"])
                    r1 = self._compute_single_shift_ot(
                        curr_date=curr_date,
                        entry_t=e1,
                        exit_t=x1,
                        is_sun=is_sun,
                        is_hol=is_hol,
                        override_clock_mins=combined_clock,
                        force_next_day=parsed_entries[0]["force_next_day"]
                    )
                    r1.s_no = day_num
                    r1.date_label = date_label
                    rows.append(r1)

                    if r1.ot_minutes is not None:
                        total_ot_minutes += r1.ot_minutes
                    if r1.counts_as_regular_day:
                        regular_working_days_count += 1

                    # Second row
                    r2_exit_disp = e2.strftime("%H:%M") if e2 else ""
                    x2_disp = x2.strftime("%H:%M") if x2 else ""
                    if parsed_entries[1]["force_next_day"] or (x2 and e2 and x2 < e2):
                        x2_disp += " (next day)"

                    rows.append(DayRowResult(
                        s_no=None,  # Blank serial number for second entry
                        date_obj=curr_date,
                        date_label="",
                        entry_time_display=e2.strftime("%H:%M"),
                        exit_time_display=x2_disp,
                        shift_assigned="",
                        ot_minutes=0,
                        ot_display="incl. above",
                        row_type="second_shift",
                        is_negative_ot=False,
                        counts_as_regular_day=False,
                        counts_as_present_day=False
                    ))
                    continue

                else:
                    # Not continuous: longer shift is regular, other shift is 100% OT
                    clock1 = calculate_clock_minutes(e1, x1, force_next_day=parsed_entries[0]["force_next_day"])
                    clock2 = calculate_clock_minutes(e2, x2, force_next_day=parsed_entries[1]["force_next_day"])

                    primary_idx = 0 if clock1 >= clock2 else 1
                    secondary_idx = 1 if primary_idx == 0 else 0

                    p_entry = parsed_entries[primary_idx]
                    s_entry = parsed_entries[secondary_idx]

                    # Process primary shift
                    r_pri = self._compute_single_shift_ot(
                        curr_date=curr_date,
                        entry_t=p_entry["entry_time"],
                        exit_t=p_entry["exit_time"],
                        is_sun=is_sun,
                        is_hol=is_hol,
                        force_next_day=p_entry["force_next_day"]
                    )
                    r_pri.s_no = day_num
                    r_pri.date_label = date_label
                    rows.append(r_pri)

                    if r_pri.ot_minutes is not None:
                        total_ot_minutes += r_pri.ot_minutes
                    if r_pri.counts_as_regular_day:
                        regular_working_days_count += 1

                    # Process secondary shift (100% OT after 30-min break, no extra working day count)
                    s_clock = clock2 if primary_idx == 0 else clock1
                    s_net = calculate_net_worked_minutes(s_clock, self.rules.food_break_minutes)
                    s_shift = find_nearest_shift(s_entry["entry_time"], self.rules.shifts)
                    s_shift_name = s_shift.name if s_shift else ""

                    s_exit_disp = s_entry["exit_time"].strftime("%H:%M")
                    is_s_next_day = s_entry["force_next_day"] or (s_entry["exit_time"] < s_entry["entry_time"])
                    if is_s_next_day:
                        s_exit_disp += " (next day)"

                    r_sec = DayRowResult(
                        s_no=None,
                        date_obj=curr_date,
                        date_label="",
                        entry_time_display=s_entry["entry_time"].strftime("%H:%M"),
                        exit_time_display=s_exit_disp,
                        shift_assigned=s_shift_name,
                        ot_minutes=s_net,
                        ot_display=format_minutes_to_hmm(s_net),
                        row_type="second_shift",
                        is_negative_ot=False,
                        counts_as_regular_day=False,
                        counts_as_present_day=False
                    )
                    rows.append(r_sec)
                    total_ot_minutes += s_net
                    continue

            # Process single entries (or missing punch entries)
            for idx, p_item in enumerate(parsed_entries):
                s_no_val = day_num if idx == 0 else None
                label_val = date_label if idx == 0 else ""

                if p_item["is_missing"]:
                    # Missing punch handling
                    e_disp = p_item["entry_time"].strftime("%H:%M") if p_item["entry_time"] else "—"
                    x_disp = p_item["exit_time"].strftime("%H:%M") if p_item["exit_time"] else "—"
                    rows.append(DayRowResult(
                        s_no=s_no_val,
                        date_obj=curr_date,
                        date_label=label_val,
                        entry_time_display=e_disp,
                        exit_time_display=x_disp,
                        shift_assigned="",
                        ot_minutes=None,
                        ot_display="—",
                        row_type="missing",
                        is_negative_ot=False,
                        counts_as_regular_day=False,
                        counts_as_present_day=True,
                    ))
                    continue

                r = self._compute_single_shift_ot(
                    curr_date=curr_date,
                    entry_t=p_item["entry_time"],
                    exit_t=p_item["exit_time"],
                    is_sun=is_sun,
                    is_hol=is_hol,
                    force_next_day=p_item["force_next_day"]
                )
                r.s_no = s_no_val
                r.date_label = label_val
                rows.append(r)

                if r.ot_minutes is not None:
                    total_ot_minutes += r.ot_minutes
                if r.counts_as_regular_day:
                    regular_working_days_count += 1

        total_ot_str = format_minutes_to_hmm(total_ot_minutes)
        return MonthlyAttendanceSheet(
            employee_name=employee_name,
            month_year_label=month_label,
            total_present_days=len(unique_present_dates),
            regular_working_days=regular_working_days_count,
            total_ot_minutes=total_ot_minutes,
            total_ot_display=total_ot_str,
            rows=rows
        )

    def calculate_salary(
        self,
        sheet: MonthlyAttendanceSheet,
        salary_config: Optional[SalaryConfig] = None,
        deductions: float = 0.0
    ) -> SalaryResult:
        """Calculates base salary, overtime pay, and net payable."""
        cfg = salary_config or SalaryConfig()

        # Determine effective hourly rate for OT
        if cfg.wage_type in ("monthly", "monthly_ot"):
            per_day_rate = cfg.base_rate / max(1, cfg.standard_monthly_days)
            per_hour_rate = per_day_rate / max(1.0, cfg.standard_hours_per_day)
            days_payable = sheet.regular_working_days
            base_pay = round(per_day_rate * days_payable, 2)
        elif cfg.wage_type in ("monthly_fixed", "monthly_no_ot"):
            per_day_rate = cfg.base_rate / max(1, cfg.standard_monthly_days)
            per_hour_rate = 0.0
            days_payable = sheet.regular_working_days
            base_pay = round(per_day_rate * days_payable, 2)
        elif cfg.wage_type == "daily":
            per_day_rate = cfg.base_rate
            per_hour_rate = per_day_rate / max(1.0, cfg.standard_hours_per_day)
            days_payable = sheet.regular_working_days
            base_pay = round(per_day_rate * days_payable, 2)
        else:  # hourly
            per_hour_rate = cfg.base_rate
            days_payable = sheet.regular_working_days
            base_pay = round(days_payable * cfg.standard_hours_per_day * per_hour_rate, 2)

        if cfg.wage_type in ("monthly_fixed", "monthly_no_ot"):
            ot_hourly_rate = 0.0
            total_ot_hours = round(sheet.total_ot_minutes / 60.0, 2)
            ot_pay = 0.0
        else:
            ot_hourly_rate = round(per_hour_rate * cfg.ot_multiplier, 2)
            total_ot_hours = round(sheet.total_ot_minutes / 60.0, 2)
            ot_pay = round(total_ot_hours * ot_hourly_rate, 2)

        gross_salary = round(base_pay + ot_pay, 2)
        net_payable = round(max(0.0, gross_salary - deductions), 2)

        return SalaryResult(
            employee_name=sheet.employee_name,
            month_year_label=sheet.month_year_label,
            wage_type=cfg.wage_type,
            base_rate=cfg.base_rate,
            days_payable=days_payable,
            base_pay=base_pay,
            total_ot_hours=total_ot_hours,
            ot_hourly_rate=ot_hourly_rate,
            ot_pay=ot_pay,
            gross_salary=gross_salary,
            deductions=deductions,
            net_payable=net_payable,
            currency=cfg.currency_symbol
        )

    def _compute_single_shift_ot(
        self,
        curr_date: date,
        entry_t: time,
        exit_t: time,
        is_sun: bool,
        is_hol: bool,
        override_clock_mins: Optional[int] = None,
        force_next_day: bool = False
    ) -> DayRowResult:
        """Calculates shift matching, break deduction, and OT for a single duty."""
        nearest_shift = find_nearest_shift(entry_t, self.rules.shifts)
        is_next_day = force_next_day or (exit_t < entry_t)

        # Convert to relative minutes from midnight
        entry_mins_val = entry_t.hour * 60 + entry_t.minute
        shift_start_mins = nearest_shift.start_time.hour * 60 + nearest_shift.start_time.minute if nearest_shift else entry_mins_val

        # Late entry adjustment with configurable buffer / grace period
        late_mins = max(0, entry_mins_val - shift_start_mins)
        is_within_grace = (0 < late_mins <= self.rules.grace_period_minutes)

        if override_clock_mins is not None:
            clock_mins = override_clock_mins
        else:
            # If within grace buffer, treat arrival as shift start for on-time duty
            eval_entry_t = nearest_shift.start_time if (is_within_grace and nearest_shift) else entry_t
            clock_mins = calculate_clock_minutes(eval_entry_t, exit_t, is_overnight=is_next_day, force_next_day=force_next_day)

        net_worked_mins = calculate_net_worked_minutes(clock_mins, self.rules.food_break_minutes)
        std_net_mins = int(self.rules.standard_net_hours * 60)  # 480 mins

        exit_display = exit_t.strftime("%H:%M")
        if is_next_day:
            exit_display += " (next day)"

        shift_name = nearest_shift.name if nearest_shift else ""

        # SUNDAY OR MARKED HOLIDAY
        if (is_sun and self.rules.sunday_is_full_ot) or is_hol:
            # Entire shift is 100% positive overtime after food break
            ot_mins = net_worked_mins
            row_type = "sunday" if is_sun else "holiday"
            return DayRowResult(
                s_no=None,
                date_obj=curr_date,
                date_label="",
                entry_time_display=entry_t.strftime("%H:%M"),
                exit_time_display=exit_display,
                shift_assigned=shift_name,
                ot_minutes=ot_mins,
                ot_display=format_minutes_to_hmm(ot_mins),
                row_type=row_type,
                is_negative_ot=False,
                counts_as_regular_day=False,   # Excluded from regular working days
                counts_as_present_day=True
            )

        # REGULAR WORKING DAY
        # Late & Early Entries rule:
        # effective_start = max(entry_time, shift_start)
        # If entry_time > shift_start, shift the shift end time later by same amount
        # Early entry before shift start is not counted as OT.
        shift_clock_len_mins = int(nearest_shift.clock_hours * 60) if nearest_shift else int(8.5 * 60)

        # Convert to relative minutes from midnight
        entry_mins_val = entry_t.hour * 60 + entry_t.minute
        shift_start_mins = nearest_shift.start_time.hour * 60 + nearest_shift.start_time.minute if nearest_shift else entry_mins_val

        # Late & Early entry adjustment with configurable buffer / grace period
        late_mins = max(0, entry_mins_val - shift_start_mins)
        if entry_mins_val < shift_start_mins and self.rules.early_entry_counts_ot:
            effective_start_mins = entry_mins_val
        elif self.rules.late_entry_shifts_end and late_mins > self.rules.grace_period_minutes:
            effective_start_mins = entry_mins_val
        else:
            effective_start_mins = shift_start_mins

        # Case A: Incomplete regular shift (clock duration < 8:30 hrs or net_worked < 8:00 hrs)
        if self.rules.negative_ot_enabled and net_worked_mins < std_net_mins:
            ot_mins = net_worked_mins - std_net_mins  # Negative value
            return DayRowResult(
                s_no=None,
                date_obj=curr_date,
                date_label="",
                entry_time_display=entry_t.strftime("%H:%M"),
                exit_time_display=exit_display,
                shift_assigned=shift_name,
                ot_minutes=ot_mins,
                ot_display=format_minutes_to_hmm(ot_mins),
                row_type="regular",
                is_negative_ot=True,
                counts_as_regular_day=True,
                counts_as_present_day=True
            )

        # Case B: Regular shift positive OT
        # Worked beyond adjusted shift end: OT = max(0, exit_time - effective_start - shift_clock_length)
        # Note: (exit_mins_val - effective_start_mins) is the actual duration from effective start to exit.
        exit_mins_val = exit_t.hour * 60 + exit_t.minute
        if is_next_day or exit_mins_val < entry_mins_val:
            exit_mins_val += 1440

        worked_from_effective_start = max(0, exit_mins_val - effective_start_mins)
        calculated_ot = max(0, worked_from_effective_start - shift_clock_len_mins)

        return DayRowResult(
            s_no=None,
            date_obj=curr_date,
            date_label="",
            entry_time_display=entry_t.strftime("%H:%M"),
            exit_time_display=exit_display,
            shift_assigned=shift_name,
            ot_minutes=calculated_ot,
            ot_display=format_minutes_to_hmm(calculated_ot),
            row_type="regular",
            is_negative_ot=False,
            counts_as_regular_day=True,
            counts_as_present_day=True
        )

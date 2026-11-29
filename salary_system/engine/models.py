from dataclasses import dataclass, field
from datetime import date, time, datetime, timedelta
from typing import List, Optional, Dict, Any

@dataclass
class ShiftDefinition:
    name: str                        # e.g., "8:30a-5p"
    start_time: time                 # e.g., time(8, 30)
    end_time: time                   # e.g., time(17, 0)
    clock_hours: float               # e.g., 8.5
    net_hours: float                 # e.g., 8.0
    is_overnight: bool = False       # True for shifts crossing midnight

@dataclass
class GeoFenceConfig:
    enabled: bool = True
    latitude: float = 28.5355         # Default factory coordinates (e.g. Okhla, New Delhi)
    longitude: float = 77.2732
    radius_meters: int = 150          # Must be within 150 meters of factory

@dataclass
class WorkerProfile:
    worker_id: str                   # e.g., "101", "EMP-101"
    name: str                        # e.g., "Ramesh Kumar"
    hindi_name: str                  # e.g., "रमेश कुमार"
    daily_wage: float = 700.0
    monthly_salary: float = 0.0
    pay_type: str = "monthly_ot"     # "monthly_ot", "monthly_no_ot", "hourly"
    role: str = "Machine Operator"

@dataclass
class CompanyRules:
    company_id: str = "APEX-882"     # Unique Classroom Workspace Code
    company_name: str = "Apex Precision Engineering Works Ltd."
    company_subtext: str = "Plot No. 42, Okhla Industrial Area Phase-III, New Delhi - 110020"
    company_logo_path: Optional[str] = None  # Absolute path to logo image
    geofence: GeoFenceConfig = field(default_factory=GeoFenceConfig)
    shifts: List[ShiftDefinition] = field(default_factory=list)
    food_break_minutes: int = 30
    grace_period_minutes: int = 10           # e.g., arrive up to 10 mins late with no penalty
    standard_net_hours: float = 8.0          # 8.0 hours = 480 mins
    negative_ot_enabled: bool = True
    late_entry_shifts_end: bool = True
    early_entry_counts_ot: bool = False
    sunday_is_full_ot: bool = True
    marked_holidays: List[str] = field(default_factory=list)  # ["YYYY-MM-DD", ...]
    double_shift_merge_threshold_mins: int = 30

    @classmethod
    def get_default_rules(cls) -> "CompanyRules":
        """Returns the user's exact default 6 shifts and calculation rules."""
        shifts = [
            ShiftDefinition("6a-2p", time(6, 0), time(14, 0), clock_hours=8.0, net_hours=7.5, is_overnight=False),
            ShiftDefinition("8:30a-5p", time(8, 30), time(17, 0), clock_hours=8.5, net_hours=8.0, is_overnight=False),
            ShiftDefinition("9a-6p", time(9, 0), time(18, 0), clock_hours=9.0, net_hours=8.5, is_overnight=False),
            ShiftDefinition("7p-3:30a", time(19, 0), time(3, 30), clock_hours=8.5, net_hours=8.0, is_overnight=True),
            ShiftDefinition("7:30p-4:30a", time(19, 30), time(4, 30), clock_hours=9.0, net_hours=8.5, is_overnight=True),
            ShiftDefinition("8p-5:30a", time(20, 0), time(5, 30), clock_hours=9.5, net_hours=9.0, is_overnight=True),
        ]
        return cls(
            company_id="APEX-882",
            company_name="Apex Precision Engineering Works Ltd.",
            company_subtext="Plot No. 42, Okhla Industrial Area Phase-III, New Delhi - 110020",
            geofence=GeoFenceConfig(enabled=True, latitude=28.5355, longitude=77.2732, radius_meters=150),
            shifts=shifts,
            food_break_minutes=30,
            grace_period_minutes=10,
            standard_net_hours=8.0,
            negative_ot_enabled=True,
            late_entry_shifts_end=True,
            early_entry_counts_ot=False,
            sunday_is_full_ot=True,
            marked_holidays=["2026-10-02", "2026-10-20"],
            double_shift_merge_threshold_mins=30,
        )

@dataclass
class PunchEntry:
    date_str: str                    # "YYYY-MM-DD"
    entry_time_str: str              # "HH:MM" (or "—" / empty)
    exit_time_str: str               # "HH:MM" (or "—" / empty)
    is_next_day_exit: bool = False

@dataclass
class DayRowResult:
    s_no: Optional[int]              # 1..31 or None for 2nd shift on same day
    date_obj: date
    date_label: str                  # e.g., "01-10-2026" or "04-10-2026 (Sun) - Sunday"
    entry_time_display: str          # "08:30" or "—" or ""
    exit_time_display: str           # "17:30" or "05:30 (next day)" or "—" or ""
    shift_assigned: str              # "8:30a-5p" or ""
    ot_minutes: Optional[int]        # Signed minutes (positive or negative), or None if missing/absent
    ot_display: str                  # "1:00", "-1:30", "incl. above", "—", or ""
    row_type: str                    # "regular", "sunday", "holiday", "missing", "absent", "second_shift"
    is_negative_ot: bool = False
    counts_as_regular_day: bool = False
    counts_as_present_day: bool = False

@dataclass
class MonthlyAttendanceSheet:
    employee_name: str
    month_year_label: str            # e.g., "October 2026"
    total_present_days: int          # Unique days with recorded punch
    regular_working_days: int        # Excluding Sundays & marked holidays
    total_ot_minutes: int            # Sum of positive & negative OT
    total_ot_display: str            # "14:30" or "-2:00"
    rows: List[DayRowResult] = field(default_factory=list)

@dataclass
class SalaryConfig:
    wage_type: str = "daily"         # "monthly", "daily", "hourly"
    base_rate: float = 650.0         # ₹650/day or ₹18,000/month or ₹80/hr
    standard_monthly_days: int = 26  # Standard working days per month
    standard_hours_per_day: float = 8.0
    ot_multiplier: float = 1.0       # 1.0x, 1.5x, 2.0x
    currency_symbol: str = "₹"

@dataclass
class SalaryResult:
    employee_name: str
    month_year_label: str
    wage_type: str
    base_rate: float
    days_payable: float
    base_pay: float
    total_ot_hours: float
    ot_hourly_rate: float
    ot_pay: float
    gross_salary: float
    deductions: float = 0.0
    net_payable: float = 0.0
    currency: str = "₹"

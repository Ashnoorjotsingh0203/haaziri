"""
Phase 2 Test Script: Verification of A4 PDF Attendance Sheet Generation.
Generates a multi-page A4 PDF with 2 employees (one per page) testing:
1. Exact user prompt layout & table geometry
2. Navy header (#1f3a5f), Pink Sundays (#fadbd8), Blue holidays (#d6eaf8), Yellow missing (#fff2cc), Bold red negative OT (#dc2626)
3. Total OT summary row (#e8e8e8)
4. Footer legend and Page X of Y numbering
5. Payroll summary card
"""

import os
from engine.models import CompanyRules, PunchEntry, SalaryConfig
from engine.calculator import AttendanceCalculator
from engine.pdf_generator import AttendancePDFGenerator

def generate_sample_pdf():
    rules = CompanyRules.get_default_rules()
    calc = AttendanceCalculator(rules)

    # Employee 1: Ramesh Kumar (10 active days, mixed shifts, OT, holidays, double shift)
    punches_ramesh = [
        PunchEntry(date_str="2026-10-01", entry_time_str="08:15", exit_time_str="17:00"),
        PunchEntry(date_str="2026-10-02", entry_time_str="08:30", exit_time_str="17:00"),
        PunchEntry(date_str="2026-10-03", entry_time_str="08:38", exit_time_str="17:00"),
        PunchEntry(date_str="2026-10-04", entry_time_str="09:00", exit_time_str="15:30"),
        PunchEntry(date_str="2026-10-05", entry_time_str="08:30", exit_time_str="14:00"),
        PunchEntry(date_str="2026-10-06", entry_time_str="08:45", exit_time_str="17:45"),
        PunchEntry(date_str="2026-10-07", entry_time_str="08:30", exit_time_str="—"),
        PunchEntry(date_str="2026-10-08", entry_time_str="08:30", exit_time_str="13:00"),
        PunchEntry(date_str="2026-10-08", entry_time_str="13:20", exit_time_str="17:30"),
        PunchEntry(date_str="2026-10-09", entry_time_str="08:30", exit_time_str="17:00"),
        PunchEntry(date_str="2026-10-09", entry_time_str="19:00", exit_time_str="22:30"),
        PunchEntry(date_str="2026-10-20", entry_time_str="08:30", exit_time_str="17:30"),
    ]

    # Employee 2: Suresh Verma (Night shifts & different punch pattern)
    punches_suresh = [
        PunchEntry(date_str="2026-10-01", entry_time_str="20:00", exit_time_str="05:30", is_next_day_exit=True),
        PunchEntry(date_str="2026-10-02", entry_time_str="20:00", exit_time_str="06:00", is_next_day_exit=True),
        PunchEntry(date_str="2026-10-03", entry_time_str="20:00", exit_time_str="05:30", is_next_day_exit=True),
        PunchEntry(date_str="2026-10-05", entry_time_str="06:00", exit_time_str="14:00"),
        PunchEntry(date_str="2026-10-06", entry_time_str="06:00", exit_time_str="14:30"),
        PunchEntry(date_str="2026-10-11", entry_time_str="08:30", exit_time_str="17:00"), # Sunday
        PunchEntry(date_str="2026-10-15", entry_time_str="08:30", exit_time_str="16:30"), # Negative OT
        PunchEntry(date_str="2026-10-20", entry_time_str="09:00", exit_time_str="18:00"), # Marked holiday
        PunchEntry(date_str="2026-10-25", entry_time_str="08:30", exit_time_str="17:00"), # Sunday
        PunchEntry(date_str="2026-10-28", entry_time_str="08:30", exit_time_str="20:00"), # Heavy OT
    ]

    sheet_ramesh = calc.process_month("Ramesh Kumar", 2026, 10, punches_ramesh)
    sheet_suresh = calc.process_month("Suresh Verma", 2026, 10, punches_suresh)

    sal_cfg1 = SalaryConfig(wage_type="daily", base_rate=700.0, ot_multiplier=1.0)
    sal_cfg2 = SalaryConfig(wage_type="daily", base_rate=750.0, ot_multiplier=1.25)

    salary_ramesh = calc.calculate_salary(sheet_ramesh, sal_cfg1, deductions=500.0)
    salary_suresh = calc.calculate_salary(sheet_suresh, sal_cfg2, deductions=0.0)

    output_pdf_path = os.path.abspath("salary_system/attendance_sheet_october_2026.pdf")
    logo_path = os.path.abspath("salary_system/assets/company_logo.png")

    pdf_file = AttendancePDFGenerator.generate_pdf(
        sheets=[sheet_ramesh, sheet_suresh],
        output_filepath=output_pdf_path,
        company_name="Apex Precision Engineering Works Ltd.",
        company_subtext="Plot No. 42, Okhla Industrial Area Phase-III, New Delhi - 110020",
        company_logo_path=logo_path,
        salary_results=[salary_ramesh, salary_suresh]
    )

    print("======================================================================")
    print("PHASE 2: MULTI-PAGE A4 PDF ATTENDANCE SHEET GENERATED SUCCESSFULLY!")
    print(f"Output File: {pdf_file}")
    print(f"File Size: {os.path.getsize(pdf_file) / 1024:.1f} KB")
    print("Sheets included:")
    print(f"  1. {sheet_ramesh.employee_name} -> Total OT: {sheet_ramesh.total_ot_display} hrs | Net: {salary_ramesh.currency}{salary_ramesh.net_payable:.2f}")
    print(f"  2. {sheet_suresh.employee_name} -> Total OT: {sheet_suresh.total_ot_display} hrs | Net: {salary_suresh.currency}{salary_suresh.net_payable:.2f}")
    print("======================================================================")

if __name__ == "__main__":
    generate_sample_pdf()

import os
from datetime import date
from typing import List, Optional
from reportlab.lib.pagesizes import A4
from reportlab.lib import colors
from reportlab.platypus import (
    SimpleDocTemplate, Paragraph, Spacer, Table, TableStyle, PageBreak, Image
)
from reportlab.lib.styles import getSampleStyleSheet, ParagraphStyle
from reportlab.pdfgen import canvas
from .models import MonthlyAttendanceSheet, DayRowResult, SalaryResult, CompanyRules

# User Prompt Specified Color Palette
COLOR_NAVY_HEADER = colors.HexColor("#1f3a5f")
COLOR_TOTAL_ROW = colors.HexColor("#e8e8e8")
COLOR_SUNDAY = colors.HexColor("#fadbd8")
COLOR_HOLIDAY = colors.HexColor("#d6eaf8")
COLOR_MISSING = colors.HexColor("#fff2cc")
COLOR_REGULAR = colors.HexColor("#ffffff")
COLOR_NEGATIVE_OT = colors.HexColor("#dc2626")
COLOR_BORDER = colors.HexColor("#b0bec5")

class NumberedCanvas(canvas.Canvas):
    """Adds 'Page X of Y' on each page."""
    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        self._saved_page_states = []

    def showPage(self):
        self._saved_page_states.append(dict(self.__dict__))
        self._startPage()

    def save(self):
        num_pages = len(self._saved_page_states)
        for state in self._saved_page_states:
            self.__dict__.update(state)
            self.draw_page_number(num_pages)
            super().showPage()
        super().save()

    def draw_page_number(self, page_count):
        self.saveState()
        self.setFont("Helvetica", 8)
        self.setFillColor(colors.HexColor("#555555"))
        # Draw page number on bottom right
        page_text = f"Page {self._pageNumber} of {page_count}"
        self.drawRightString(A4[0] - 28, 16, page_text)
        self.restoreState()


class AttendancePDFGenerator:
    """
    Generates multi-page A4 Portrait PDFs titled 'ATTENDANCE SHEET',
    with one individual employee per page adhering strictly to the user's layout,
    shift assignments, row color codes, and overtime calculation rules.
    """

    @classmethod
    def generate_pdf(
        cls,
        sheets: List[MonthlyAttendanceSheet],
        output_filepath: str,
        company_name: str = "Precision Engineering Works Ltd.",
        company_subtext: str = "Industrial Area Phase II, New Delhi - 110020",
        company_logo_path: Optional[str] = None,
        salary_results: Optional[List[SalaryResult]] = None,
        rules: Optional[CompanyRules] = None
    ) -> str:
        # A4: 595.27 x 841.89 points
        # Margins: 22 points (~0.3 in) to comfortably house company branding + 31 rows + legend on 1 page
        doc = SimpleDocTemplate(
            output_filepath,
            pagesize=A4,
            leftMargin=22,
            rightMargin=22,
            topMargin=18,
            bottomMargin=22
        )

        styles = getSampleStyleSheet()

        company_title_style = ParagraphStyle(
            'CompanyTitle',
            parent=styles['Normal'],
            fontName='Helvetica-Bold',
            fontSize=12,
            leading=14,
            alignment=1,
            textColor=COLOR_NAVY_HEADER
        )

        company_sub_style = ParagraphStyle(
            'CompanySub',
            parent=styles['Normal'],
            fontName='Helvetica',
            fontSize=7,
            leading=9,
            alignment=1,
            textColor=colors.HexColor("#64748b")
        )

        title_style = ParagraphStyle(
            'SheetTitle',
            parent=styles['Normal'],
            fontName='Helvetica-Bold',
            fontSize=13,
            leading=15,
            alignment=1,  # Centered
            textColor=colors.HexColor("#0f172a")
        )

        name_style = ParagraphStyle(
            'EmployeeName',
            parent=styles['Normal'],
            fontName='Helvetica-Bold',
            fontSize=10,
            leading=12,
            alignment=1,
            textColor=colors.HexColor("#1e293b")
        )

        meta_style = ParagraphStyle(
            'SheetMeta',
            parent=styles['Normal'],
            fontName='Helvetica',
            fontSize=7.5,
            leading=10,
            alignment=1,
            textColor=colors.HexColor("#334155")
        )

        legend_title_style = ParagraphStyle(
            'LegendTitle',
            parent=styles['Normal'],
            fontName='Helvetica-Bold',
            fontSize=7,
            leading=8.5,
            textColor=colors.HexColor("#1e293b")
        )

        legend_text_style = ParagraphStyle(
            'LegendText',
            parent=styles['Normal'],
            fontName='Helvetica',
            fontSize=6,
            leading=7.8,
            textColor=colors.HexColor("#475569")
        )

        story = []

        for sheet_idx, sheet in enumerate(sheets):
            # 1. Company Brand Header Block
            header_elements = []
            
            # Check for Logo
            if company_logo_path and os.path.exists(company_logo_path):
                try:
                    logo_img = Image(company_logo_path, width=42, height=42)
                    brand_info = [
                        Paragraph(f"<b>{company_name.upper()}</b>", ParagraphStyle('CompLeft', parent=company_title_style, alignment=0)),
                        Paragraph(company_subtext, ParagraphStyle('CompSubLeft', parent=company_sub_style, alignment=0))
                    ]
                    brand_table = Table([[logo_img, brand_info]], colWidths=[48, 503], style=[
                        ('VALIGN', (0, 0), (-1, -1), 'MIDDLE'),
                        ('LEFTPADDING', (0, 0), (-1, -1), 0),
                        ('BOTTOMPADDING', (0, 0), (-1, -1), 2),
                    ])
                    story.append(brand_table)
                except Exception:
                    story.append(Paragraph(f"<b>{company_name.upper()}</b>", company_title_style))
                    if company_subtext:
                        story.append(Paragraph(company_subtext, company_sub_style))
            else:
                story.append(Paragraph(f"<b>{company_name.upper()}</b>", company_title_style))
                if company_subtext:
                    story.append(Paragraph(company_subtext, company_sub_style))

            story.append(Spacer(1, 2))

            # Document Title & Employee Details (per user specifications)
            story.append(Paragraph("ATTENDANCE SHEET", title_style))
            story.append(Spacer(1, 1))
            story.append(Paragraph(f"Name: {sheet.employee_name}", name_style))
            story.append(Spacer(1, 1))

            header_meta = (
                f"<b>Month:</b> {sheet.month_year_label} &nbsp;|&nbsp; "
                f"<b>Days with a recorded entry/exit:</b> {sheet.total_present_days} "
                f"(Regular working days: {sheet.regular_working_days}) &nbsp;|&nbsp; "
                f"<b>Total OT:</b> {sheet.total_ot_display} hrs"
            )
            story.append(Paragraph(header_meta, meta_style))
            story.append(Spacer(1, 4))

            # 2. 6-Column Table Construction
            # Columns: S.No | Date | Entry Time | Exit Time | Shift (assumed) | OT (h:mm)
            # Available width = 595.27 - 44 = 551.27
            col_widths = [32, 179, 75, 95, 90, 80]

            table_data = []

            # Header Row
            table_data.append([
                Paragraph("<b>S.No</b>", cls._cell_style(is_header=True, align="center")),
                Paragraph("<b>Date</b>", cls._cell_style(is_header=True, align="left")),
                Paragraph("<b>Entry Time</b>", cls._cell_style(is_header=True, align="center")),
                Paragraph("<b>Exit Time</b>", cls._cell_style(is_header=True, align="center")),
                Paragraph("<b>Shift (assumed)</b>", cls._cell_style(is_header=True, align="center")),
                Paragraph("<b>OT (h:mm)</b>", cls._cell_style(is_header=True, align="right")),
            ])

            table_styles = [
                ('BACKGROUND', (0, 0), (-1, 0), COLOR_NAVY_HEADER),
                ('ALIGN', (0, 0), (0, -1), 'CENTER'),
                ('ALIGN', (1, 0), (1, -1), 'LEFT'),
                ('ALIGN', (2, 0), (4, -1), 'CENTER'),
                ('ALIGN', (5, 0), (5, -1), 'RIGHT'),
                ('VALIGN', (0, 0), (-1, -1), 'MIDDLE'),
                ('INNERGRID', (0, 0), (-1, -1), 0.4, COLOR_BORDER),
                ('BOX', (0, 0), (-1, -1), 0.8, COLOR_NAVY_HEADER),
                ('TOPPADDING', (0, 0), (-1, -1), 1.8),
                ('BOTTOMPADDING', (0, 0), (-1, -1), 1.8),
            ]

            # Populate Calendar Rows
            row_idx = 1
            for r in sheet.rows:
                s_no_text = str(r.s_no) if r.s_no is not None else ""
                date_text = r.date_label
                entry_text = r.entry_time_display
                exit_text = r.exit_time_display
                shift_text = r.shift_assigned
                ot_text = r.ot_display

                # Determine Row Background Color based on user's exact specification:
                # - Sundays: Soft pink (#fadbd8)
                # - Holidays: Soft blue (#d6eaf8)
                # - Missing Time ("—"): Soft yellow (#fff2cc)
                # - Regular Working Days: White (#ffffff)
                if r.row_type == "sunday":
                    row_bg = COLOR_SUNDAY
                elif r.row_type == "holiday":
                    row_bg = COLOR_HOLIDAY
                elif r.row_type == "missing":
                    row_bg = COLOR_MISSING
                else:
                    row_bg = COLOR_REGULAR

                table_styles.append(('BACKGROUND', (0, row_idx), (-1, row_idx), row_bg))

                # Text styles for cells
                is_neg = r.is_negative_ot
                ot_cell_style = cls._cell_style(is_header=False, align="right", is_negative=is_neg)
                gen_cell_style = cls._cell_style(is_header=False, align="left")
                center_cell_style = cls._cell_style(is_header=False, align="center")

                table_data.append([
                    Paragraph(s_no_text, center_cell_style),
                    Paragraph(f"<b>{date_text}</b>" if (r.row_type in ["sunday", "holiday"]) else date_text, gen_cell_style),
                    Paragraph(entry_text, center_cell_style),
                    Paragraph(exit_text, center_cell_style),
                    Paragraph(shift_text, center_cell_style),
                    Paragraph(f"<b>{ot_text}</b>" if is_neg else ot_text, ot_cell_style),
                ])
                row_idx += 1

            # Total OT Summary Row at the bottom
            # - Total OT Row: Light gray (#e8e8e8) background with bold black text
            total_style_lbl = ParagraphStyle(
                'TotalLbl',
                fontName='Helvetica-Bold',
                fontSize=8.5,
                leading=10,
                alignment=2, # Right
                textColor=colors.HexColor("#000000")
            )
            total_style_val = ParagraphStyle(
                'TotalVal',
                fontName='Helvetica-Bold',
                fontSize=9.5,
                leading=11,
                alignment=2, # Right
                textColor=colors.HexColor("#111827")
            )

            table_data.append([
                Paragraph("", total_style_lbl),
                Paragraph("<b>Total OT</b>", total_style_lbl),
                Paragraph("", total_style_lbl),
                Paragraph("", total_style_lbl),
                Paragraph("", total_style_lbl),
                Paragraph(f"<b>{sheet.total_ot_display}</b>", total_style_val),
            ])

            table_styles.append(('BACKGROUND', (0, row_idx), (-1, row_idx), COLOR_TOTAL_ROW))
            table_styles.append(('SPAN', (1, row_idx), (4, row_idx)))
            table_styles.append(('LINEABOVE', (0, row_idx), (-1, row_idx), 1.0, colors.HexColor("#475569")))

            # Build Table Flowable
            attendance_table = Table(table_data, colWidths=col_widths, repeatRows=1)
            attendance_table.setStyle(TableStyle(table_styles))
            story.append(attendance_table)

            story.append(Spacer(1, 6))

            # 3. Page Footer & Legend (concise legend summarizing colors, shifts, breaks, OT rules)
            active_rules = rules or CompanyRules.get_default_rules()
            shifts_summary = ", ".join([f"{s.name} ({s.clock_hours:g}h)" for s in active_rules.shifts]) or "Custom Shifts"
            brk_m = active_rules.food_break_minutes
            grace_m = active_rules.grace_period_minutes
            std_h = active_rules.standard_net_hours
            merge_m = active_rules.double_shift_merge_threshold_mins

            legend_content = [
                Paragraph("<b>COLOR CODING & CALCULATION RULES:</b>", legend_title_style),
                Paragraph(
                    "• <b>Table Colors:</b> Dark Navy Header (#1f3a5f) | Total OT Row (#e8e8e8) | "
                    "<font color='#922b21'><b>Sundays (#fadbd8)</b></font>: labeled as 'dd-mm-yyyy (Sun) - Sunday' | "
                    "<font color='#1f618d'><b>Holidays (#d6eaf8)</b></font>: labeled as 'dd-mm-yyyy (Day) - Marked' | "
                    "<b>Missing Punches (#fff2cc)</b>: entry/exit '—' highlighted yellow.<br/>"
                    f"• <b>Shifts & Food Break:</b> Assumed shifts: {shifts_summary}. "
                    f"A {brk_m}-min food break is deducted across shifts (net = clock - {brk_m}m). "
                    "Night shifts exiting next morning append '(next day)'.<br/>"
                    f"• <b>Overtime Rules:</b> Late entries past {grace_m}m grace buffer shift expected departure forward. "
                    f"Incomplete shifts (<{std_h:g}h net) count as <font color='#dc2626'><b>Negative OT (-h:mm)</b></font>. "
                    "Sundays and marked holidays count 100% as positive OT (excluded from regular days). "
                    f"Double shifts on same day: &le;{merge_m}m re-entry merged as 'incl. above'; separate shift counts as 100% positive OT.",
                    legend_text_style
                )
            ]
            story.append(Table([[col] for col in legend_content], colWidths=[sum(col_widths)], style=[
                ('BACKGROUND', (0, 0), (-1, -1), colors.HexColor("#f8fafc")),
                ('BOX', (0, 0), (-1, -1), 0.5, colors.HexColor("#cbd5e1")),
                ('TOPPADDING', (0, 0), (-1, -1), 4),
                ('BOTTOMPADDING', (0, 0), (-1, -1), 4),
                ('LEFTPADDING', (0, 0), (-1, -1), 6),
                ('RIGHTPADDING', (0, 0), (-1, -1), 6),
            ]))

            # Optional Salary Slip info block if provided
            if salary_results and sheet_idx < len(salary_results):
                sal = salary_results[sheet_idx]
                rate_unit = {"daily": "day", "monthly": "month", "hourly": "hr"}.get(sal.wage_type, "day")
                sal_p = Paragraph(
                    f"<b>Payroll Summary:</b> Rate: {sal.currency}{sal.base_rate:.2f}/{rate_unit} | "
                    f"Payable Days: {sal.days_payable} (Base: {sal.currency}{sal.base_pay:.2f}) | "
                    f"OT Pay: +{sal.currency}{sal.ot_pay:.2f} ({sal.total_ot_hours} hrs @ {sal.currency}{sal.ot_hourly_rate:.2f}/hr) | "
                    f"Deductions: -{sal.currency}{sal.deductions:.2f} | "
                    f"<b>Net Payable: {sal.currency}{sal.net_payable:.2f}</b>",
                    ParagraphStyle('SalSumm', fontName='Helvetica', fontSize=7.5, leading=9.5, textColor=colors.HexColor("#065f46"))
                )
                story.append(Spacer(1, 3))
                story.append(Table([[sal_p]], colWidths=[sum(col_widths)], style=[
                    ('BACKGROUND', (0, 0), (-1, -1), colors.HexColor("#ecfdf5")),
                    ('BOX', (0, 0), (-1, -1), 0.5, colors.HexColor("#a7f3d0")),
                    ('TOPPADDING', (0, 0), (-1, -1), 3),
                    ('BOTTOMPADDING', (0, 0), (-1, -1), 3),
                    ('LEFTPADDING', (0, 0), (-1, -1), 6),
                ]))

            # Page break between employees (each employee on their own A4 page)
            if sheet_idx < len(sheets) - 1:
                story.append(PageBreak())

        # Build document with custom canvas for page numbers
        doc.build(story, canvasmaker=NumberedCanvas)
        return output_filepath

    @staticmethod
    def _cell_style(is_header=False, align="left", is_negative=False):
        align_code = 0 if align == "left" else (1 if align == "center" else 2)
        if is_header:
            return ParagraphStyle(
                'TH',
                fontName='Helvetica-Bold',
                fontSize=7.5,
                leading=9.5,
                textColor=colors.HexColor("#ffffff"),
                alignment=align_code
            )
        text_color = COLOR_NEGATIVE_OT if is_negative else colors.HexColor("#1e293b")
        font_name = 'Helvetica-Bold' if is_negative else 'Helvetica'
        return ParagraphStyle(
            'TD',
            fontName=font_name,
            fontSize=7,
            leading=8.5,
            textColor=text_color,
            alignment=align_code
        )

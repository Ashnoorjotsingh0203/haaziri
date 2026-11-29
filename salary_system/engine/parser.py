import io
import re
from datetime import datetime
from typing import List, Tuple, Dict, Any, Optional
import pypdf
from .models import PunchEntry


class PunchLogParser:
    """
    Parses messy biometric machine exports, PDF attendance reports, Excel copy-pastes,
    or raw text logs. Supports single or multiple employees in a single document.
    """

    DATE_PATTERNS = [
        r"\b(\d{4}[-/.]\d{1,2}[-/.]\d{1,2})\b",   # 2026-10-01, 2026/10/01
        r"\b(\d{1,2}[-/.]\d{1,2}[-/.]\d{4})\b",   # 01-10-2026, 01/10/2026
    ]

    TIME_PATTERN = r"(\b\d{1,2}:\d{2}(?::\d{2})?(?:\s*[AaPp][Mm])?\b|—|-)"

    @classmethod
    def normalize_date(cls, raw_date_str: str) -> Optional[str]:
        raw = raw_date_str.strip().replace("/", "-").replace(".", "-")
        for fmt in ["%Y-%m-%d", "%d-%m-%Y", "%m-%d-%Y"]:
            try:
                dt = datetime.strptime(raw, fmt)
                return dt.strftime("%Y-%m-%d")
            except ValueError:
                continue
        return None

    @classmethod
    def extract_text_from_pdf(cls, pdf_bytes: bytes) -> str:
        """Extracts plain text page by page from an uploaded attendance PDF."""
        reader = pypdf.PdfReader(io.BytesIO(pdf_bytes))
        pages_text = []
        for page in reader.pages:
            txt = page.extract_text() or ""
            if txt.strip():
                pages_text.append(txt)
        return "\n".join(pages_text)

    @classmethod
    def parse_multi_employee(cls, text: str) -> List[Tuple[str, List[PunchEntry]]]:
        """
        Parses multi-employee text/PDF logs into a list of (employee_name, List[PunchEntry]).
        Detects employee section headers like 'Name: ...', 'Employee: ...', 'Worker: ...'
        or standalone name headers between date blocks.
        """
        lines = [line.strip() for line in text.strip().splitlines() if line.strip()]
        employees: List[Tuple[str, List[PunchEntry]]] = []
        current_name: Optional[str] = None
        current_punches: List[PunchEntry] = []

        def flush_current():
            nonlocal current_name, current_punches
            if current_punches:
                employees.append((current_name or f"Employee {len(employees) + 1}", current_punches))
                current_punches = []

        for line in lines:
            # Explicit Employee Name header
            name_match = re.search(
                r"^(?:emp(?:loyee)?\s*name|worker\s*name|name|worker|employee)\s*[:=-]\s*([A-Za-z\u0900-\u097F.\s]+?)(?:\s*\||$)",
                line,
                re.IGNORECASE
            )
            if name_match:
                extracted = name_match.group(1).strip()
                if extracted:
                    flush_current()
                    current_name = extracted
                    continue

            # Look for date in line
            found_date = None
            date_match = None
            for dp in cls.DATE_PATTERNS:
                m = re.search(dp, line)
                if m:
                    norm = cls.normalize_date(m.group(1))
                    if norm:
                        found_date = norm
                        date_match = m
                        break

            if not found_date:
                # Heuristic: standalone short name line (no digits, <= 4 words)
                # Ignore known column headers or sheet titles
                lower = line.lower()
                ignore_words = ["attendance", "sheet", "date", "entry", "exit", "shift", "total", "s.no", "month", "page", "legend"]
                if (
                    len(line.split()) <= 4
                    and not any(char.isdigit() for char in line)
                    and not any(w in lower for w in ignore_words)
                    and len(line) >= 3
                ):
                    flush_current()
                    current_name = line.strip()
                continue

            # Extract times after the date
            remainder = line[date_match.end():]
            times = re.findall(cls.TIME_PATTERN, remainder)

            entry_str = "—"
            exit_str = "—"
            is_next_day = bool(re.search(r"next\s*day|\+1", remainder, re.IGNORECASE))

            if len(times) >= 2:
                entry_str = times[0]
                exit_str = times[1]
            elif len(times) == 1:
                entry_str = times[0]

            current_punches.append(PunchEntry(
                date_str=found_date,
                entry_time_str=entry_str,
                exit_time_str=exit_str,
                is_next_day_exit=is_next_day
            ))

        flush_current()
        if not employees:
            return [("Employee", [])]
        return employees

    @classmethod
    def parse_text_lines(cls, text: str) -> Tuple[str, List[PunchEntry]]:
        """Backward-compatible helper returning the first employee's name and punches."""
        parsed = cls.parse_multi_employee(text)
        return parsed[0]

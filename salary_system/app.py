import io
import json
import math
import os
import shutil
from datetime import datetime
from typing import List, Optional, Dict, Any

import qrcode
import qrcode.image.svg
import uvicorn
from fastapi import FastAPI, UploadFile, File, Form, Request, Body
from fastapi.middleware.cors import CORSMiddleware
from fastapi.responses import HTMLResponse, FileResponse, JSONResponse, Response
from fastapi.staticfiles import StaticFiles

from engine.models import ShiftDefinition, CompanyRules, PunchEntry, SalaryConfig
from engine.calculator import AttendanceCalculator
from engine.parser import PunchLogParser
from engine.pdf_generator import AttendancePDFGenerator
from engine.store import WorkspaceStore

app = FastAPI(title="Haaziri - Attendance & Payroll Platform")

app.add_middleware(
    CORSMiddleware,
    allow_origins=["*"],
    allow_credentials=True,
    allow_methods=["*"],
    allow_headers=["*"],
)

BASE_DIR = os.path.dirname(os.path.abspath(__file__))
STATIC_DIR = os.path.join(BASE_DIR, "static")
VENDOR_DIR = os.path.join(STATIC_DIR, "vendor")
ASSETS_DIR = os.path.join(BASE_DIR, "assets")
OUTPUT_DIR = os.path.join(BASE_DIR, "output")
DATA_DIR = os.path.join(BASE_DIR, "data")

os.makedirs(STATIC_DIR, exist_ok=True)
os.makedirs(VENDOR_DIR, exist_ok=True)
os.makedirs(ASSETS_DIR, exist_ok=True)
os.makedirs(OUTPUT_DIR, exist_ok=True)
os.makedirs(DATA_DIR, exist_ok=True)

store = WorkspaceStore(os.path.join(DATA_DIR, "workspaces.json"))

app.mount("/assets", StaticFiles(directory=ASSETS_DIR), name="assets")
app.mount("/vendor", StaticFiles(directory=VENDOR_DIR), name="vendor")


def _serve_static_html(filename: str) -> HTMLResponse:
    target = os.path.join(STATIC_DIR, filename)
    if os.path.exists(target):
        with open(target, "r", encoding="utf-8") as f:
            return HTMLResponse(content=f.read())
    return HTMLResponse(f"<h1>{filename} not found</h1>", status_code=404)


@app.get("/", response_class=HTMLResponse)
@app.get("/landing.html", response_class=HTMLResponse)
async def serve_landing():
    return _serve_static_html("landing.html")


@app.get("/dashboard", response_class=HTMLResponse)
@app.get("/dashboard.html", response_class=HTMLResponse)
@app.get("/index.html", response_class=HTMLResponse)
async def serve_dashboard():
    return _serve_static_html("dashboard.html")


@app.get("/worker", response_class=HTMLResponse)
@app.get("/worker.html", response_class=HTMLResponse)
async def serve_worker():
    return _serve_static_html("worker.html")


@app.get("/haaziri.css")
async def serve_stylesheet():
    target = os.path.join(STATIC_DIR, "haaziri.css")
    if os.path.exists(target):
        return FileResponse(target, media_type="text/css")
    return JSONResponse({"error": "haaziri.css not found"}, status_code=404)


def _serve_asset_file(filename: str, media_type: str):
    target = os.path.join(ASSETS_DIR, filename)
    if os.path.exists(target):
        return FileResponse(target, media_type=media_type)
    return JSONResponse({"error": f"{filename} not found"}, status_code=404)


@app.get("/favicon.ico")
async def serve_favicon_ico():
    return _serve_asset_file("favicon.ico", "image/x-icon")


@app.get("/favicon.svg")
async def serve_favicon_svg():
    return _serve_asset_file("favicon.svg", "image/svg+xml")


@app.get("/apple-touch-icon.png")
async def serve_apple_touch_icon():
    return _serve_asset_file("apple-touch-icon.png", "image/png")


# ----------------------------------------------------------------------
# Multi-Tenant Workspace ("Classroom") APIs
# ----------------------------------------------------------------------

@app.get("/api/workspaces")
async def list_workspaces():
    return JSONResponse({"workspaces": store.list_workspaces_summary()})


@app.post("/api/workspaces")
async def create_workspace(payload: Dict[str, Any] = Body(...)):
    name = str(payload.get("company_name", "")).strip()
    subtext = str(payload.get("company_subtext", "")).strip()
    if not name:
        return JSONResponse({"error": "Company name is required."}, status_code=400)
    ws = store.create_workspace(name, subtext)
    return JSONResponse({"workspace": ws})


@app.get("/api/workspaces/{code}")
async def get_workspace(code: str):
    ws = store.get_workspace(code)
    if not ws:
        return JSONResponse({"error": f"Workspace '{code}' not found."}, status_code=404)
    return JSONResponse({"workspace": ws})


@app.delete("/api/workspaces/{code}")
async def delete_workspace(code: str):
    if store.delete_workspace(code):
        return JSONResponse({"success": True, "message": f"Workspace '{code}' deleted."})
    return JSONResponse({"error": f"Workspace '{code}' not found."}, status_code=404)


@app.delete("/api/workspaces/{code}/punches")
async def delete_punches(code: str, payload: Dict[str, Any] = Body(default={})):
    ids = payload.get("ids", [])
    count = store.delete_punches(code, ids)
    return JSONResponse({"success": True, "deleted_count": count})


@app.put("/api/workspaces/{code}/rules")
async def update_workspace_rules(code: str, payload: Dict[str, Any] = Body(...)):
    ws = store.update_workspace_config(code, payload)
    if not ws:
        return JSONResponse({"error": f"Workspace '{code}' not found."}, status_code=404)
    return JSONResponse({"workspace": ws})


@app.post("/api/workspaces/{code}/workers")
async def add_workspace_worker(code: str, payload: Dict[str, Any] = Body(...)):
    worker_id = str(payload.get("worker_id", "")).strip()
    name = str(payload.get("name", "")).strip()
    hindi_name = str(payload.get("hindi_name", "")).strip()
    role = str(payload.get("role", "Operator")).strip()
    daily_wage = float(payload.get("daily_wage", 700.0))
    if not worker_id or not name:
        return JSONResponse({"error": "Worker ID and name are required."}, status_code=400)
    w = store.add_worker(code, worker_id, name, hindi_name, role, daily_wage)
    if not w:
        return JSONResponse({"error": f"Workspace '{code}' not found."}, status_code=404)
    return JSONResponse({"worker": w, "workspace": store.get_workspace(code)})


@app.get("/api/workspaces/{code}/qr.svg")
async def get_workspace_qr(code: str, request: Request):
    ws = store.get_workspace(code)
    if not ws:
        return JSONResponse({"error": "Workspace not found"}, status_code=404)
    base_url = str(request.base_url).rstrip("/")
    target_url = f"{base_url}/worker?code={ws['company_id']}"
    factory = qrcode.image.svg.SvgPathImage
    img = qrcode.make(target_url, image_factory=factory, box_size=10, border=2)
    buf = io.BytesIO()
    img.save(buf)
    return Response(content=buf.getvalue(), media_type="image/svg+xml")


@app.post("/api/upload-logo")
async def upload_company_logo(
    file: UploadFile = File(...),
    company_code: str = Form("APEX-882")
):
    ext = os.path.splitext(file.filename or "")[1].lower() or ".png"
    safe_code = "".join([c for c in company_code.upper() if c.isalnum() or c == "-"]) or "COMPANY"
    dest_filename = f"logo_{safe_code}{ext}"
    dest_path = os.path.join(ASSETS_DIR, dest_filename)

    with open(dest_path, "wb") as buffer:
        shutil.copyfileobj(file.file, buffer)

    store.update_workspace_config(safe_code, {"logo_filename": dest_filename})

    return JSONResponse({
        "success": True,
        "filename": dest_filename,
        "url": f"/assets/{dest_filename}?t={int(os.path.getmtime(dest_path))}"
    })


# ----------------------------------------------------------------------
# Worker Self-Punch Portal Endpoint (with Real Geofence & Persistence)
# ----------------------------------------------------------------------

@app.get("/api/worker/workspace/{code}")
async def get_worker_workspace(code: str):
    ws = store.get_workspace(code)
    if not ws:
        return JSONResponse({"error": f"Workspace '{code}' not found."}, status_code=404)
    public_workers = [
        {
            "worker_id": w.get("worker_id", ""),
            "name": w.get("name", ""),
            "hindi_name": w.get("hindi_name", ""),
            "has_pin": bool(w.get("has_pin", False)),
        }
        for w in ws.get("workers", [])
    ]
    return JSONResponse({
        "workspace": {
            "company_id": ws["company_id"],
            "company_name": ws["company_name"],
            "geofence": ws.get("geofence", {}),
            "workers": public_workers,
        }
    })


@app.get("/api/worker/attendance")
@app.get("/api/worker/attendance/{rest:path}")
@app.get("/api/worker/history")
@app.get("/api/worker/history/{rest:path}")
@app.get("/api/worker/punches")
@app.get("/api/worker/punches/{rest:path}")
async def worker_history_forbidden(rest: str = ""):
    return JSONResponse(
        {
            "error": "FORBIDDEN",
            "message": "Workers cannot view past attendance. Only the owner can view attendance records.",
        },
        status_code=403,
    )


def _geodesic_meters(lat1: float, lng1: float, lat2: float, lng2: float) -> float:
    if lat1 == lat2 and lng1 == lng2:
        return 0.0
    a = 6378137.0
    f = 1.0 / 298.257223563
    b = (1.0 - f) * a
    phi1 = math.radians(lat1)
    phi2 = math.radians(lat2)
    L = math.radians(lng2 - lng1)
    while L > math.pi:
        L -= 2.0 * math.pi
    while L < -math.pi:
        L += 2.0 * math.pi

    u1 = math.atan((1.0 - f) * math.tan(phi1))
    u2 = math.atan((1.0 - f) * math.tan(phi2))
    sin_u1, cos_u1 = math.sin(u1), math.cos(u1)
    sin_u2, cos_u2 = math.sin(u2), math.cos(u2)

    lam = L
    converged = False
    sin_sigma = cos_sigma = sigma = cos_sq_alpha = cos_2sigma_m = 0.0
    for _ in range(200):
        sin_lam = math.sin(lam)
        cos_lam = math.cos(lam)
        t1 = cos_u2 * sin_lam
        t2 = cos_u1 * sin_u2 - sin_u1 * cos_u2 * cos_lam
        sin_sigma = math.sqrt(t1 * t1 + t2 * t2)
        if sin_sigma == 0.0:
            return 0.0
        cos_sigma = sin_u1 * sin_u2 + cos_u1 * cos_u2 * cos_lam
        sigma = math.atan2(sin_sigma, cos_sigma)
        sin_alpha = cos_u1 * cos_u2 * sin_lam / sin_sigma
        cos_sq_alpha = 1.0 - sin_alpha * sin_alpha
        cos_2sigma_m = (cos_sigma - 2.0 * sin_u1 * sin_u2 / cos_sq_alpha) if cos_sq_alpha != 0.0 else 0.0
        c_coeff = (f / 16.0) * cos_sq_alpha * (4.0 + f * (4.0 - 3.0 * cos_sq_alpha))
        prev_lam = lam
        lam = L + (1.0 - c_coeff) * f * sin_alpha * (
            sigma + c_coeff * sin_sigma * (cos_2sigma_m + c_coeff * cos_sigma * (-1.0 + 2.0 * cos_2sigma_m * cos_2sigma_m))
        )
        if abs(lam - prev_lam) <= 1e-12:
            converged = True
            break

    if not converged:
        r_earth = 6371000.0
        d_phi = math.radians(lat2 - lat1)
        d_lam = math.radians(lng2 - lng1)
        hav = math.sin(d_phi / 2.0) ** 2 + math.cos(phi1) * math.cos(phi2) * math.sin(d_lam / 2.0) ** 2
        hav = min(1.0, max(0.0, hav))
        return round(r_earth * 2.0 * math.atan2(math.sqrt(hav), math.sqrt(1.0 - hav)), 1)

    u_sq = cos_sq_alpha * (a * a - b * b) / (b * b)
    big_a = 1.0 + (u_sq / 16384.0) * (4096.0 + u_sq * (-768.0 + u_sq * (320.0 - 175.0 * u_sq)))
    big_b = (u_sq / 1024.0) * (256.0 + u_sq * (-128.0 + u_sq * (74.0 - 47.0 * u_sq)))
    delta_sigma = big_b * sin_sigma * (
        cos_2sigma_m + (big_b / 4.0) * (
            cos_sigma * (-1.0 + 2.0 * cos_2sigma_m * cos_2sigma_m)
            - (big_b / 6.0) * cos_2sigma_m * (-3.0 + 4.0 * sin_sigma * sin_sigma) * (-3.0 + 4.0 * cos_2sigma_m * cos_2sigma_m)
        )
    )
    return round(b * big_a * (sigma - delta_sigma), 1)


def _parse_coord(raw: Optional[str], min_v: float, max_v: float) -> tuple[float, bool, bool]:
    if raw is None or raw.strip() == "":
        return 0.0, False, False
    try:
        v = float(raw.strip())
    except ValueError:
        return 0.0, True, False
    if not math.isfinite(v) or v < min_v or v > max_v:
        return 0.0, True, False
    return v, True, True


@app.post("/api/worker/punch")
async def record_worker_punch(
    company_code: str = Form("APEX-882"),
    worker_id: str = Form("101"),
    punch_type: str = Form("IN"),
    latitude: Optional[str] = Form(None),
    longitude: Optional[str] = Form(None)
):
    lat, lat_provided, lat_valid = _parse_coord(latitude, -90.0, 90.0)
    lng, lng_provided, lng_valid = _parse_coord(longitude, -180.0, 180.0)
    if (lat_provided != lng_provided) or (lat_provided and not lat_valid) or (lng_provided and not lng_valid):
        return JSONResponse({
            "success": False,
            "error": "INVALID_COORDINATES",
            "speech_hi": "अमान्य जीपीएस निर्देशांक प्राप्त हुए। कृपया लोकेशन ताज़ा करें और पुनः प्रयास करें।",
            "speech_en": "Invalid GPS coordinates received. Please refresh location and try again."
        }, status_code=400)
    has_coords = lat_provided and lng_provided

    ws = store.get_workspace(company_code)
    if not ws:
        return JSONResponse({
            "success": False,
            "error": "WORKSPACE_NOT_FOUND",
            "speech_hi": "क्षमा करें, यह कंपनी कोड मान्य नहीं है।",
            "speech_en": "Company workspace code not found."
        }, status_code=404)

    geo = ws.get("geofence", {})
    geo_enabled = bool(geo.get("enabled", True))
    factory_lat = float(geo.get("latitude", 28.5355))
    factory_lng = float(geo.get("longitude", 77.2732))
    max_radius = float(geo.get("radius_meters", 150))

    if geo_enabled and not has_coords:
        return JSONResponse({
            "success": False,
            "error": "GPS_REQUIRED",
            "speech_hi": "हाज़िरी लगाने के लिए लाइव जीपीएस स्थान आवश्यक है। कृपया लोकेशन चालू करें।",
            "speech_en": "Live GPS coordinates are required to punch in or out."
        }, status_code=400)

    dist_meters = _geodesic_meters(factory_lat, factory_lng, lat, lng) if has_coords else -1.0

    now = datetime.now()
    date_str = now.strftime("%Y-%m-%d")
    time_str = now.strftime("%H:%M")

    if geo_enabled and dist_meters > max_radius:
        dist_txt = f"{dist_meters / 1000.0:.2f} km" if dist_meters >= 1000 else f"{dist_meters}m"
        dist_txt_hi = f"{dist_meters / 1000.0:.2f} किमी" if dist_meters >= 1000 else f"{dist_meters} मीटर"
        return JSONResponse({
            "success": False,
            "error": "OUTSIDE_GEOFENCE",
            "distance_meters": dist_meters,
            "max_radius": max_radius,
            "speech_hi": f"चेतावनी! आप कारखाने से {dist_txt_hi} बाहर हैं (सीमा {int(max_radius)} मीटर)। हाजिरी दर्ज नहीं की जा सकती।",
            "speech_en": f"Outside factory boundary ({dist_txt} away, limit {int(max_radius)}m). Move closer and try again."
        }, status_code=400)

    record = store.record_punch(
        code=ws["company_id"],
        worker_id=worker_id,
        punch_type=punch_type,
        date_str=date_str,
        time_str=time_str,
        distance_meters=dist_meters
    )

    w_hi = record["worker_hindi"]
    w_en = record["worker_name"]
    action_hi = "आगमन" if punch_type.upper() == "IN" else "प्रस्थान"
    action_en = "Punch in" if punch_type.upper() == "IN" else "Punch out"

    return JSONResponse({
        "success": True,
        "record": record,
        "worker_id": worker_id,
        "worker_name_hi": w_hi,
        "worker_name_en": w_en,
        "punch_type": punch_type.upper(),
        "time": time_str,
        "distance_meters": dist_meters,
        "gps_available": has_coords,
        "speech_hi": f"नमस्ते {w_hi} जी! आपकी {action_hi} दर्ज हो गई है। समय: {time_str}।",
        "speech_en": f"{w_en}, {action_en} recorded at {time_str}."
    })


# ----------------------------------------------------------------------
# Attendance File Upload (PDF / TXT / CSV) & Batch Calculation Engine
# ----------------------------------------------------------------------

@app.post("/api/parse-upload")
async def parse_uploaded_attendance(file: UploadFile = File(...)):
    content = await file.read()
    filename = (file.filename or "").lower()
    if filename.endswith(".pdf"):
        try:
            extracted_text = PunchLogParser.extract_text_from_pdf(content)
        except Exception as exc:
            return JSONResponse({"error": f"Could not read PDF file: {exc}"}, status_code=400)
    else:
        try:
            extracted_text = content.decode("utf-8", errors="replace")
        except Exception as exc:
            return JSONResponse({"error": f"Could not read text file: {exc}"}, status_code=400)

    employees = PunchLogParser.parse_multi_employee(extracted_text)
    return JSONResponse({
        "filename": file.filename,
        "extracted_text": extracted_text,
        "employee_count": len(employees),
        "employees": [{"name": name, "punch_count": len(p)} for name, p in employees]
    })


def _get_demo_punches_for_month(year: int, month: int) -> List[tuple[str, List[PunchEntry]]]:
    p1 = [
        PunchEntry(date_str=f"{year}-{month:02d}-01", entry_time_str="08:15", exit_time_str="17:00"),
        PunchEntry(date_str=f"{year}-{month:02d}-02", entry_time_str="08:30", exit_time_str="17:00"),
        PunchEntry(date_str=f"{year}-{month:02d}-03", entry_time_str="08:38", exit_time_str="17:00"),
        PunchEntry(date_str=f"{year}-{month:02d}-04", entry_time_str="09:00", exit_time_str="15:30"),
        PunchEntry(date_str=f"{year}-{month:02d}-05", entry_time_str="08:30", exit_time_str="14:00"),
        PunchEntry(date_str=f"{year}-{month:02d}-06", entry_time_str="08:45", exit_time_str="17:45"),
        PunchEntry(date_str=f"{year}-{month:02d}-07", entry_time_str="08:30", exit_time_str="—"),
        PunchEntry(date_str=f"{year}-{month:02d}-08", entry_time_str="08:30", exit_time_str="13:00"),
        PunchEntry(date_str=f"{year}-{month:02d}-08", entry_time_str="13:20", exit_time_str="17:30"),
        PunchEntry(date_str=f"{year}-{month:02d}-09", entry_time_str="08:30", exit_time_str="17:00"),
        PunchEntry(date_str=f"{year}-{month:02d}-09", entry_time_str="19:00", exit_time_str="22:30"),
        PunchEntry(date_str=f"{year}-{month:02d}-20", entry_time_str="08:30", exit_time_str="17:30"),
    ]
    p2 = [
        PunchEntry(date_str=f"{year}-{month:02d}-01", entry_time_str="20:00", exit_time_str="05:30", is_next_day_exit=True),
        PunchEntry(date_str=f"{year}-{month:02d}-02", entry_time_str="20:00", exit_time_str="06:00", is_next_day_exit=True),
        PunchEntry(date_str=f"{year}-{month:02d}-03", entry_time_str="20:00", exit_time_str="05:30", is_next_day_exit=True),
        PunchEntry(date_str=f"{year}-{month:02d}-05", entry_time_str="06:00", exit_time_str="14:00"),
        PunchEntry(date_str=f"{year}-{month:02d}-06", entry_time_str="06:00", exit_time_str="14:30"),
        PunchEntry(date_str=f"{year}-{month:02d}-11", entry_time_str="08:30", exit_time_str="17:00"),
        PunchEntry(date_str=f"{year}-{month:02d}-15", entry_time_str="08:30", exit_time_str="16:30"),
        PunchEntry(date_str=f"{year}-{month:02d}-20", entry_time_str="09:00", exit_time_str="18:00"),
        PunchEntry(date_str=f"{year}-{month:02d}-25", entry_time_str="08:30", exit_time_str="17:00"),
        PunchEntry(date_str=f"{year}-{month:02d}-28", entry_time_str="08:30", exit_time_str="20:00"),
    ]
    return [("Ramesh Kumar", p1), ("Suresh Verma", p2)]


def _prepare_calculation(payload: Dict[str, Any]):
    code = str(payload.get("company_code", "APEX-882")).strip().upper()
    ws = store.get_workspace(code) or store.get_workspace("APEX-882")

    year = int(payload.get("year", 2026))
    month = int(payload.get("month", 10))
    raw_text = str(payload.get("raw_punch_text", "")).strip()

    rules = store.build_company_rules(ws)
    sal_dict = ws.get("salary_config", {})
    sal_override = payload.get("salary_config", {}) or {}

    sal_cfg = SalaryConfig(
        wage_type=str(sal_override.get("wage_type", sal_dict.get("wage_type", "daily"))),
        base_rate=float(sal_override.get("base_rate", sal_dict.get("base_rate", 700.0))),
        standard_monthly_days=int(sal_override.get("standard_monthly_days", sal_dict.get("standard_monthly_days", 26))),
        standard_hours_per_day=float(sal_override.get("standard_hours_per_day", sal_dict.get("standard_hours_per_day", 8.0))),
        ot_multiplier=float(sal_override.get("ot_multiplier", sal_dict.get("ot_multiplier", 1.0))),
    )
    deductions = float(sal_override.get("deductions", sal_dict.get("deductions", 500.0)))

    calc = AttendanceCalculator(rules)

    if raw_text:
        emp_groups = PunchLogParser.parse_multi_employee(raw_text)
    elif ws["company_id"] == "APEX-882":
        emp_groups = _get_demo_punches_for_month(year, month)
    else:
        emp_groups = [(w["name"], []) for w in ws.get("workers", [])]

    sheets = []
    salaries = []
    for emp_name, punches in emp_groups:
        sheet = calc.process_month(emp_name, year, month, punches)
        # Check if worker has specific wage rate configured
        worker_match = next((w for w in ws.get("workers", []) if w["name"].lower() == emp_name.lower()), None)
        emp_sal_cfg = sal_cfg
        if worker_match and sal_cfg.wage_type == "daily" and "salary_config" not in payload:
            emp_sal_cfg = SalaryConfig(
                wage_type=sal_cfg.wage_type,
                base_rate=float(worker_match.get("daily_wage", sal_cfg.base_rate)),
                standard_monthly_days=sal_cfg.standard_monthly_days,
                standard_hours_per_day=sal_cfg.standard_hours_per_day,
                ot_multiplier=sal_cfg.ot_multiplier,
            )
        salary = calc.calculate_salary(sheet, emp_sal_cfg, deductions=deductions)
        sheets.append(sheet)
        salaries.append(salary)

    return ws, rules, sheets, salaries


@app.post("/api/calculate-batch")
async def calculate_batch(payload: Dict[str, Any] = Body(...)):
    ws, rules, sheets, salaries = _prepare_calculation(payload)

    employees_out = []
    for sheet, salary in zip(sheets, salaries):
        rows_data = []
        for r in sheet.rows:
            rows_data.append({
                "s_no": r.s_no,
                "date_iso": r.date_obj.isoformat(),
                "date_label": r.date_label,
                "entry_time": r.entry_time_display,
                "exit_time": r.exit_time_display,
                "shift": r.shift_assigned,
                "ot": r.ot_display,
                "row_type": r.row_type,
                "is_negative_ot": r.is_negative_ot
            })
        employees_out.append({
            "employee_name": sheet.employee_name,
            "month_year": sheet.month_year_label,
            "total_present_days": sheet.total_present_days,
            "regular_working_days": sheet.regular_working_days,
            "total_ot_display": sheet.total_ot_display,
            "total_ot_minutes": sheet.total_ot_minutes,
            "salary": {
                "wage_type": salary.wage_type,
                "base_rate": salary.base_rate,
                "days_payable": salary.days_payable,
                "base_pay": salary.base_pay,
                "total_ot_hours": salary.total_ot_hours,
                "ot_hourly_rate": salary.ot_hourly_rate,
                "ot_pay": salary.ot_pay,
                "gross_salary": salary.gross_salary,
                "deductions": salary.deductions,
                "net_payable": salary.net_payable,
                "currency": salary.currency
            },
            "rows": rows_data
        })

    return JSONResponse({
        "company_id": ws["company_id"],
        "company_name": ws["company_name"],
        "employees": employees_out
    })


@app.post("/api/generate-pdf")
async def generate_pdf_endpoint(request: Request):
    content_type = request.headers.get("content-type", "")
    if "application/json" in content_type:
        payload = await request.json()
    else:
        form = await request.form()
        payload = dict(form)

    ws, rules, sheets, salaries = _prepare_calculation(payload)

    logo_full_path = None
    logo_name = ws.get("logo_filename")
    if logo_name:
        candidate = os.path.join(ASSETS_DIR, logo_name)
        if os.path.exists(candidate):
            logo_full_path = candidate
    if not logo_full_path:
        default_logo = os.path.join(ASSETS_DIR, "company_logo.png")
        if os.path.exists(default_logo):
            logo_full_path = default_logo

    year = int(payload.get("year", 2026))
    month = int(payload.get("month", 10))
    output_pdf = os.path.join(OUTPUT_DIR, f"Attendance_Sheet_{ws['company_id']}_{month}_{year}.pdf")

    AttendancePDFGenerator.generate_pdf(
        sheets=sheets,
        output_filepath=output_pdf,
        company_name=ws["company_name"],
        company_subtext=ws.get("company_subtext", ""),
        company_logo_path=logo_full_path,
        salary_results=salaries,
        rules=rules
    )

    safe_company = ws["company_name"].replace(" ", "_").replace(".", "")[:25]
    return FileResponse(
        output_pdf,
        media_type="application/pdf",
        filename=f"{safe_company}_Attendance_{month}_{year}.pdf"
    )


if __name__ == "__main__":
    uvicorn.run("app:app", host="127.0.0.1", port=8000, reload=True)

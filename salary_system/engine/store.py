import json
import os
import random
import string
from datetime import datetime, time
from typing import Dict, List, Optional, Any
from .models import CompanyRules, ShiftDefinition, GeoFenceConfig, SalaryConfig


def _calc_clock_and_net(start_str: str, end_str: str, is_overnight: bool, break_mins: int) -> tuple[float, float]:
    st = datetime.strptime(start_str, "%H:%M")
    et = datetime.strptime(end_str, "%H:%M")
    s_m = st.hour * 60 + st.minute
    e_m = et.hour * 60 + et.minute
    if e_m <= s_m or is_overnight:
        e_m += 1440
    clock_hrs = round((e_m - s_m) / 60.0, 2)
    net_hrs = round(max(0.0, (e_m - s_m - break_mins) / 60.0), 2)
    return clock_hrs, net_hrs


class WorkspaceStore:
    """
    Isolated multi-tenant JSON store implementing the Google Classroom model.
    Each company has its own private workspace identified by a unique code (e.g. APEX-882).
    """

    def __init__(self, data_file: str):
        self.data_file = data_file
        os.makedirs(os.path.dirname(data_file), exist_ok=True)
        self._data: Dict[str, Any] = self._load_or_seed()

    def _default_workspace_payload(
        self,
        code: str,
        name: str,
        subtext: str,
        seed_demo_logs: bool = False
    ) -> Dict[str, Any]:
        default_shifts = [
            {"name": "6a-2p", "start_time": "06:00", "end_time": "14:00", "clock_hours": 8.0, "net_hours": 7.5, "is_overnight": False},
            {"name": "8:30a-5p", "start_time": "08:30", "end_time": "17:00", "clock_hours": 8.5, "net_hours": 8.0, "is_overnight": False},
            {"name": "9a-6p", "start_time": "09:00", "end_time": "18:00", "clock_hours": 9.0, "net_hours": 8.5, "is_overnight": False},
            {"name": "7p-3:30a", "start_time": "19:00", "end_time": "03:30", "clock_hours": 8.5, "net_hours": 8.0, "is_overnight": True},
            {"name": "7:30p-4:30a", "start_time": "19:30", "end_time": "04:30", "clock_hours": 9.0, "net_hours": 8.5, "is_overnight": True},
            {"name": "8p-5:30a", "start_time": "20:00", "end_time": "05:30", "clock_hours": 9.5, "net_hours": 9.0, "is_overnight": True},
        ]
        workers = [
            {"worker_id": "101", "name": "Ramesh Kumar", "hindi_name": "रमेश कुमार", "role": "Lathe Operator", "daily_wage": 700.0},
            {"worker_id": "102", "name": "Suresh Verma", "hindi_name": "सुरेश वर्मा", "role": "Press Technician", "daily_wage": 750.0},
            {"worker_id": "103", "name": "Anita Devi", "hindi_name": "अनीता देवी", "role": "Quality Inspector", "daily_wage": 680.0},
        ] if seed_demo_logs else []
        return {
            "company_id": code,
            "company_name": name,
            "company_subtext": subtext,
            "logo_filename": "company_logo.png" if seed_demo_logs else None,
            "shifts": default_shifts,
            "rules": {
                "food_break_minutes": 30,
                "grace_period_minutes": 10,
                "standard_net_hours": 8.0,
                "negative_ot_enabled": True,
                "late_entry_shifts_end": True,
                "early_entry_counts_ot": False,
                "sunday_is_full_ot": True,
                "marked_holidays": ["2026-10-02", "2026-10-20"] if seed_demo_logs else [],
                "double_shift_merge_threshold_mins": 30,
            },
            "salary_config": {
                "wage_type": "daily",
                "base_rate": 700.0 if seed_demo_logs else 0.0,
                "standard_monthly_days": 26,
                "standard_hours_per_day": 8.0,
                "ot_multiplier": 1.0,
                "deductions": 500.0 if seed_demo_logs else 0.0,
            },
            "geofence": {
                "enabled": True,
                "latitude": 28.5355,
                "longitude": 77.2732,
                "radius_meters": 150,
            },
            "workers": workers,
            "live_punches": []
        }

    def _load_or_seed(self) -> Dict[str, Any]:
        if os.path.exists(self.data_file):
            try:
                with open(self.data_file, "r", encoding="utf-8") as f:
                    data = json.load(f)
                    if isinstance(data, dict) and data.get("workspaces"):
                        return data
            except Exception:
                pass
        seeded = {
            "workspaces": {
                "APEX-882": self._default_workspace_payload(
                    code="APEX-882",
                    name="Apex Precision Engineering Works Ltd.",
                    subtext="Plot No. 42, Okhla Industrial Area Phase-III, New Delhi - 110020",
                    seed_demo_logs=True,
                )
            }
        }
        self._save(seeded)
        return seeded

    def _save(self, data: Optional[Dict[str, Any]] = None) -> None:
        target = data if data is not None else self._data
        with open(self.data_file, "w", encoding="utf-8") as f:
            json.dump(target, f, indent=2, ensure_ascii=False)

    def list_workspaces_summary(self) -> List[Dict[str, Any]]:
        out = []
        for code, ws in self._data["workspaces"].items():
            out.append({
                "company_id": code,
                "company_name": ws["company_name"],
                "worker_count": len(ws.get("workers", [])),
                "shift_count": len(ws.get("shifts", [])),
            })
        return out

    def get_workspace(self, code: str) -> Optional[Dict[str, Any]]:
        return self._data["workspaces"].get(code.strip().upper())

    def create_workspace(self, company_name: str, company_subtext: str = "") -> Dict[str, Any]:
        prefix = "".join([c for c in company_name.upper() if c.isalpha()])[:4] or "COMP"
        while True:
            digits = "".join(random.choices(string.digits, k=3))
            code = f"{prefix}-{digits}"
            if code not in self._data["workspaces"]:
                break
        ws = self._default_workspace_payload(
            code=code,
            name=company_name.strip(),
            subtext=company_subtext.strip() or "Registered Workplace",
            seed_demo_logs=False
        )
        self._data["workspaces"][code] = ws
        self._save()
        return ws

    def update_workspace_config(self, code: str, payload: Dict[str, Any]) -> Optional[Dict[str, Any]]:
        ws = self.get_workspace(code)
        if not ws:
            return None

        if "company_name" in payload:
            ws["company_name"] = payload["company_name"]
        if "company_subtext" in payload:
            ws["company_subtext"] = payload["company_subtext"]
        if "logo_filename" in payload:
            ws["logo_filename"] = payload["logo_filename"]
        if "rules" in payload and isinstance(payload["rules"], dict):
            ws["rules"].update(payload["rules"])
        if "salary_config" in payload and isinstance(payload["salary_config"], dict):
            ws["salary_config"].update(payload["salary_config"])
        if "geofence" in payload and isinstance(payload["geofence"], dict):
            ws["geofence"].update(payload["geofence"])
        if "shifts" in payload and isinstance(payload["shifts"], list):
            break_mins = int(ws["rules"].get("food_break_minutes", 30))
            cleaned_shifts = []
            for s in payload["shifts"]:
                name = str(s.get("name", "")).strip()
                st = str(s.get("start_time", "09:00")).strip()
                et = str(s.get("end_time", "18:00")).strip()
                if not name:
                    continue
                is_ov = bool(s.get("is_overnight", False))
                # Auto-detect overnight if end <= start
                if et <= st:
                    is_ov = True
                clock_h, net_h = _calc_clock_and_net(st, et, is_ov, break_mins)
                cleaned_shifts.append({
                    "name": name,
                    "start_time": st,
                    "end_time": et,
                    "clock_hours": clock_h,
                    "net_hours": net_h,
                    "is_overnight": is_ov,
                })
            if cleaned_shifts:
                ws["shifts"] = cleaned_shifts

        self._save()
        return ws

    def add_worker(self, code: str, worker_id: str, name: str, hindi_name: str = "", role: str = "Operator", daily_wage: float = 700.0) -> Optional[Dict[str, Any]]:
        ws = self.get_workspace(code)
        if not ws:
            return None
        wid = str(worker_id).strip()
        existing = [w for w in ws["workers"] if w["worker_id"] == wid]
        worker_obj = {
            "worker_id": wid,
            "name": name.strip(),
            "hindi_name": hindi_name.strip() or name.strip(),
            "role": role.strip() or "Staff",
            "daily_wage": float(daily_wage),
        }
        if existing:
            idx = ws["workers"].index(existing[0])
            ws["workers"][idx] = worker_obj
        else:
            ws["workers"].append(worker_obj)
        self._save()
        return worker_obj

    def record_punch(
        self,
        code: str,
        worker_id: str,
        punch_type: str,
        date_str: str,
        time_str: str,
        distance_meters: float
    ) -> Optional[Dict[str, Any]]:
        ws = self.get_workspace(code)
        if not ws:
            return None
        worker = next((w for w in ws["workers"] if w["worker_id"] == str(worker_id)), None)
        worker_name = worker["name"] if worker else f"Worker {worker_id}"
        worker_hindi = worker["hindi_name"] if worker else worker_name

        punch_record = {
            "id": f"P-{int(datetime.now().timestamp() * 1000)}",
            "date_str": date_str,
            "worker_id": str(worker_id),
            "worker_name": worker_name,
            "worker_hindi": worker_hindi,
            "punch_type": punch_type.upper(),
            "time_str": time_str,
            "distance_meters": distance_meters,
            "recorded_at": datetime.now().isoformat(timespec="seconds")
        }
        ws.setdefault("live_punches", []).insert(0, punch_record)
        self._save()
        return punch_record

    def delete_workspace(self, code: str) -> bool:
        norm = str(code).upper().strip()
        if norm in self.data:
            del self.data[norm]
            self._save()
            return True
        return False

    def delete_punches(self, code: str, ids: Optional[List[str]] = None) -> int:
        ws = self.get_workspace(code)
        if not ws:
            return 0
        punches = ws.get("live_punches", [])
        if not ids:
            count = len(punches)
            ws["live_punches"] = []
            self._save()
            return count
        id_set = set(ids)
        kept = [p for p in punches if p.get("id") not in id_set]
        deleted = len(punches) - len(kept)
        ws["live_punches"] = kept
        self._save()
        return deleted

    def build_company_rules(self, ws: Dict[str, Any]) -> CompanyRules:
        shifts: List[ShiftDefinition] = []
        for s in ws.get("shifts", []):
            st_t = datetime.strptime(s["start_time"], "%H:%M").time()
            et_t = datetime.strptime(s["end_time"], "%H:%M").time()
            shifts.append(ShiftDefinition(
                name=s["name"],
                start_time=st_t,
                end_time=et_t,
                clock_hours=float(s["clock_hours"]),
                net_hours=float(s["net_hours"]),
                is_overnight=bool(s.get("is_overnight", False)),
            ))
        r = ws.get("rules", {})
        g = ws.get("geofence", {})
        return CompanyRules(
            company_id=ws["company_id"],
            company_name=ws["company_name"],
            company_subtext=ws.get("company_subtext", ""),
            company_logo_path=None,
            geofence=GeoFenceConfig(
                enabled=bool(g.get("enabled", True)),
                latitude=float(g.get("latitude", 28.5355)),
                longitude=float(g.get("longitude", 77.2732)),
                radius_meters=int(g.get("radius_meters", 150)),
            ),
            shifts=shifts,
            food_break_minutes=int(r.get("food_break_minutes", 30)),
            grace_period_minutes=int(r.get("grace_period_minutes", 10)),
            standard_net_hours=float(r.get("standard_net_hours", 8.0)),
            negative_ot_enabled=bool(r.get("negative_ot_enabled", True)),
            late_entry_shifts_end=bool(r.get("late_entry_shifts_end", True)),
            early_entry_counts_ot=bool(r.get("early_entry_counts_ot", False)),
            sunday_is_full_ot=bool(r.get("sunday_is_full_ot", True)),
            marked_holidays=list(r.get("marked_holidays", [])),
            double_shift_merge_threshold_mins=int(r.get("double_shift_merge_threshold_mins", 30)),
        )

package store

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sampleVec(idx int) []float64 {
	v := make([]float64, 128)
	v[idx] = 1.0
	return v
}

func TestIsValidBackupPIN(t *testing.T) {
	valid := []string{"0000", "1234", "12345", "123456"}
	for _, pin := range valid {
		if !isValidBackupPIN(pin) {
			t.Fatalf("expected valid backup PIN %q", pin)
		}
	}
	invalid := []string{"", "12", "123", "1234567", "12a4", "abcd", " 1234", "1234 ", "١٢٣٤"}
	for _, pin := range invalid {
		if isValidBackupPIN(pin) {
			t.Fatalf("expected invalid backup PIN %q", pin)
		}
	}
}

func TestJSONStoreFaceEnrollmentAndPersistence(t *testing.T) {
	ctx := context.Background()
	fp := filepath.Join(t.TempDir(), "workspaces.json")
	st := NewJSONFallbackStore(fp)

	// Worker 101 in APEX-882 starts without PIN or face -> enrolling without backupPIN must fail
	if _, err := st.SetWorkerFace(ctx, "APEX-882", "101", sampleVec(0), "data:image/jpeg;base64,/9j/", ""); !errors.Is(err, ErrBackupPINRequired) {
		t.Fatalf("expected ErrBackupPINRequired, got %v", err)
	}
	if _, err := st.SetWorkerFace(ctx, "APEX-882", "101", sampleVec(0), "", "12"); !errors.Is(err, ErrInvalidBackupPIN) {
		t.Fatalf("expected ErrInvalidBackupPIN for 2-digit PIN, got %v", err)
	}
	if _, err := st.SetWorkerFace(ctx, "APEX-882", "101", sampleVec(0), "", "12a4"); !errors.Is(err, ErrInvalidBackupPIN) {
		t.Fatalf("expected ErrInvalidBackupPIN for non-digit PIN, got %v", err)
	}
	if _, err := st.SetWorkerFace(ctx, "APEX-882", "101", sampleVec(0), "", "1234567"); !errors.Is(err, ErrInvalidBackupPIN) {
		t.Fatalf("expected ErrInvalidBackupPIN for 7-digit PIN, got %v", err)
	}

	// Invalid embedding and thumbnail payloads must wrap ErrInvalidFacePayload
	if _, err := st.SetWorkerFace(ctx, "APEX-882", "101", []float64{1, 0, 0}, "", "4321"); !errors.Is(err, ErrInvalidFacePayload) {
		t.Fatalf("expected ErrInvalidFacePayload for short embedding, got %v", err)
	}
	if _, err := st.SetWorkerFace(ctx, "APEX-882", "101", make([]float64, 128), "", "4321"); !errors.Is(err, ErrInvalidFacePayload) {
		t.Fatalf("expected ErrInvalidFacePayload for zero-norm embedding, got %v", err)
	}
	nanVec := sampleVec(0)
	nanVec[5] = math.NaN()
	if _, err := st.SetWorkerFace(ctx, "APEX-882", "101", nanVec, "", "4321"); !errors.Is(err, ErrInvalidFacePayload) {
		t.Fatalf("expected ErrInvalidFacePayload for NaN embedding, got %v", err)
	}
	if _, err := st.SetWorkerFace(ctx, "APEX-882", "101", sampleVec(0), "data:image/png;base64,abc", "4321"); !errors.Is(err, ErrInvalidFacePayload) {
		t.Fatalf("expected ErrInvalidFacePayload for non-JPEG thumb, got %v", err)
	}
	oversizedThumb := "data:image/jpeg;base64," + strings.Repeat("A", 33*1024)
	if _, err := st.SetWorkerFace(ctx, "APEX-882", "101", sampleVec(0), oversizedThumb, "4321"); !errors.Is(err, ErrInvalidFacePayload) {
		t.Fatalf("expected ErrInvalidFacePayload for oversized thumb, got %v", err)
	}

	// Unknown workspace / unknown worker must return ErrNotFound
	if _, err := st.SetWorkerFace(ctx, "NOPE-999", "101", sampleVec(0), "", "4321"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown workspace, got %v", err)
	}
	if _, err := st.SetWorkerFace(ctx, "APEX-882", "999", sampleVec(0), "", "4321"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown worker, got %v", err)
	}

	// Enroll with valid 4-digit backup PIN and non-unit vector (must L2-normalize)
	unnorm := make([]float64, 128)
	unnorm[0] = 3.0
	unnorm[1] = 4.0
	wk, err := st.SetWorkerFace(ctx, "APEX-882", "101", unnorm, "data:image/jpeg;base64,/9j/", "4321")
	if err != nil {
		t.Fatalf("SetWorkerFace failed: %v", err)
	}
	if !wk.HasFace || !wk.HasPIN || wk.FaceEnrolledAt == "" || wk.FaceThumb != "data:image/jpeg;base64,/9j/" {
		t.Fatalf("expected HasFace=true, HasPIN=true, FaceEnrolledAt and FaceThumb set, got %+v", wk)
	}

	// Re-enrolling with invalid backupPIN when PIN already exists must still fail ErrInvalidBackupPIN
	if _, err := st.SetWorkerFace(ctx, "APEX-882", "101", sampleVec(1), "", "99"); !errors.Is(err, ErrInvalidBackupPIN) {
		t.Fatalf("expected ErrInvalidBackupPIN when invalid backupPIN supplied on re-enroll, got %v", err)
	}

	// Subsequent re-enrollment without backupPIN preserves existing PIN
	if _, err := st.SetWorkerFace(ctx, "APEX-882", "101", sampleVec(1), "data:image/jpeg;base64,/9j/2", ""); err != nil {
		t.Fatalf("re-enroll failed when PIN already exists: %v", err)
	}

	// Reload from disk to verify persistence across restarts (including PIN hash and face vector)
	st2 := NewJSONFallbackStore(fp)
	okPIN, err := st2.VerifyWorkerPIN(ctx, "APEX-882", "101", "4321")
	if err != nil || !okPIN {
		t.Fatalf("expected persisted backup PIN to verify after reload, ok=%v err=%v", okPIN, err)
	}
	badPIN, err := st2.VerifyWorkerPIN(ctx, "APEX-882", "101", "0000")
	if err != nil || badPIN {
		t.Fatalf("expected wrong PIN to fail after reload, badPIN=%v err=%v", badPIN, err)
	}
	recs, err := st2.GetWorkerFaceRecords(ctx, "APEX-882")
	if err != nil || len(recs) != 1 || recs[0].FaceEmbedding[1] != 1.0 || recs[0].FaceThumb != "data:image/jpeg;base64,/9j/2" || !recs[0].HasPIN {
		t.Fatalf("expected persisted face vector and thumb after reload, got %+v err=%v", recs, err)
	}

	// Workspace public clone must never contain face embeddings or thumbnails in JSON
	ws, err := st2.GetWorkspace(ctx, "APEX-882")
	if err != nil || !ws.Workers[0].HasFace || ws.Workers[0].FaceThumb != "" {
		t.Fatalf("expected worker HasFace=true and empty FaceThumb in GetWorkspace, got %+v err=%v", ws, err)
	}
	wsJSON, err := json.Marshal(ws)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wsJSON), "face_embedding") || strings.Contains(string(wsJSON), "/9j/2") {
		t.Fatalf("GetWorkspace JSON leaked biometric data: %s", string(wsJSON))
	}

	// Clear face preserves PIN and removes face
	cleared, err := st2.ClearWorkerFace(ctx, "APEX-882", "101")
	if err != nil || cleared.HasFace || !cleared.HasPIN || cleared.FaceEnrolledAt != "" || cleared.FaceThumb != "" {
		t.Fatalf("expected HasFace=false and HasPIN=true after clear, got %+v err=%v", cleared, err)
	}
	recsAfterClear, err := st2.GetWorkerFaceRecords(ctx, "APEX-882")
	if err != nil || len(recsAfterClear) != 0 {
		t.Fatalf("expected 0 face records after clear, got %+v err=%v", recsAfterClear, err)
	}

	// Re-enroll and verify UpsertWorker (e.g. wage/name edit without PIN) preserves face enrollment and PIN across reload
	if _, err := st2.SetWorkerFace(ctx, "APEX-882", "101", sampleVec(2), "data:image/jpeg;base64,/9j/", ""); err != nil {
		t.Fatal(err)
	}
	edited, err := st2.UpsertWorker(ctx, "APEX-882", WorkerInput{WorkerID: "101", Name: "Ramesh Kumar", DailyWage: 800})
	if err != nil || !edited.HasFace || !edited.HasPIN || edited.FaceEnrolledAt == "" {
		t.Fatalf("expected UpsertWorker to preserve HasFace, FaceEnrolledAt, and HasPIN, got %+v err=%v", edited, err)
	}

	st3 := NewJSONFallbackStore(fp)
	ws3, err := st3.GetWorkspace(ctx, "APEX-882")
	if err != nil || !ws3.Workers[0].HasFace || !ws3.Workers[0].HasPIN || ws3.Workers[0].DailyWage != 800 {
		t.Fatalf("expected preserved face + PIN + updated wage after reload, got %+v err=%v", ws3.Workers[0], err)
	}
	recs3, err := st3.GetWorkerFaceRecords(ctx, "APEX-882")
	if err != nil || len(recs3) != 1 || recs3[0].FaceEmbedding[2] != 1.0 {
		t.Fatalf("expected face embedding preserved across UpsertWorker + reload, got %+v err=%v", recs3, err)
	}

	// UpsertWorker with an explicit new 6-digit PIN updates PIN while still preserving face
	editedPin, err := st3.UpsertWorker(ctx, "APEX-882", WorkerInput{WorkerID: "101", Name: "Ramesh Kumar", DailyWage: 850, PIN: "654321"})
	if err != nil || !editedPin.HasFace || !editedPin.HasPIN {
		t.Fatalf("expected UpsertWorker with PIN to preserve face, got %+v err=%v", editedPin, err)
	}
	okNewPIN, err := st3.VerifyWorkerPIN(ctx, "APEX-882", "101", "654321")
	if err != nil || !okNewPIN {
		t.Fatalf("expected updated PIN 654321 to verify, ok=%v err=%v", okNewPIN, err)
	}

	// ClearWorkerFace and GetWorkerFaceRecords for unknown targets return ErrNotFound
	if _, err := st3.ClearWorkerFace(ctx, "APEX-882", "999"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for ClearWorkerFace unknown worker, got %v", err)
	}
	if _, err := st3.GetWorkerFaceRecords(ctx, "NOPE-999"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for GetWorkerFaceRecords unknown workspace, got %v", err)
	}

	// UpsertWorker with PIN persists across reload so subsequent SetWorkerFace needs no backupPIN
	wsCreated, err := st3.CreateWorkspace(ctx, "Beta Forge", "Pune", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st3.UpsertWorker(ctx, wsCreated.CompanyID, WorkerInput{WorkerID: "201", Name: "Sita", DailyWage: 750, PIN: "7788"}); err != nil {
		t.Fatal(err)
	}
	st4 := NewJSONFallbackStore(fp)
	wk201, err := st4.SetWorkerFace(ctx, wsCreated.CompanyID, "201", sampleVec(3), "", "")
	if err != nil || !wk201.HasFace || !wk201.HasPIN {
		t.Fatalf("expected SetWorkerFace without backupPIN to succeed when PIN persisted from UpsertWorker, got %+v err=%v", wk201, err)
	}
	if err := st4.DeleteWorkspace(ctx, wsCreated.CompanyID); err != nil {
		t.Fatal(err)
	}
	prefix := wsCreated.CompanyID + ":"
	for k := range st4.pins {
		if strings.HasPrefix(k, prefix) {
			t.Fatalf("expected DeleteWorkspace to remove pin key %s", k)
		}
	}
	for k := range st4.data.FaceEmbeddings {
		if strings.HasPrefix(k, prefix) {
			t.Fatalf("expected DeleteWorkspace to remove face embedding key %s", k)
		}
	}
}

func TestJSONStoreLegacyFileBackwardCompatibility(t *testing.T) {
	ctx := context.Background()
	fp := filepath.Join(t.TempDir(), "legacy.json")
	legacyJSON := `{
  "workspaces": {
    "APEX-882": {
      "company_id": "APEX-882",
      "company_name": "Legacy Works",
      "company_subtext": "Delhi",
      "shifts": [],
      "rules": {"food_break_minutes": 30},
      "salary_config": {"wage_type": "daily", "base_rate": 700},
      "geofence": {"enabled": true, "latitude": 28.5, "longitude": 77.2, "radius_meters": 150},
      "workers": [
        {"worker_id": "101", "name": "Ramesh Kumar", "hindi_name": "रमेश कुमार", "role": "Staff", "daily_wage": 700, "monthly_salary": 18200, "pay_type": "monthly_ot"}
      ],
      "live_punches": []
    }
  }
}`
	if err := os.WriteFile(fp, []byte(legacyJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	st := NewJSONFallbackStore(fp)
	recs, err := st.GetWorkerFaceRecords(ctx, "APEX-882")
	if err != nil || len(recs) != 0 {
		t.Fatalf("expected empty face records on legacy file, got %+v err=%v", recs, err)
	}
	wk, err := st.SetWorkerFace(ctx, "APEX-882", "101", sampleVec(0), "", "123456")
	if err != nil || !wk.HasFace || !wk.HasPIN {
		t.Fatalf("expected SetWorkerFace to succeed on legacy file, got %+v err=%v", wk, err)
	}

	st2 := NewJSONFallbackStore(fp)
	ok, err := st2.VerifyWorkerPIN(ctx, "APEX-882", "101", "123456")
	if err != nil || !ok {
		t.Fatalf("expected persisted PIN to verify on legacy file upgrade, ok=%v err=%v", ok, err)
	}
}

func TestJSONStoreRecentPunch(t *testing.T) {
	ctx := context.Background()
	st := NewJSONFallbackStore(filepath.Join(t.TempDir(), "workspaces.json"))
	if _, err := st.RecordPunch(ctx, "APEX-882", "101", "IN", "2026-12-02", "20:00", 5.0, "face_gps"); err != nil {
		t.Fatal(err)
	}
	d, tm, pt, err := st.GetWorkerRecentPunch(ctx, "APEX-882", "101", "2026-12-03", "2026-12-02")
	if err != nil || d != "2026-12-02" || tm != "20:00" || pt != "IN" {
		t.Fatalf("unexpected recent punch: %s %s %s err=%v", d, tm, pt, err)
	}

	// Same-day punch beats yesterday's punch, and later time beats earlier time
	if _, err := st.RecordPunch(ctx, "APEX-882", "101", "OUT", "2026-12-03", "05:30", 5.0, "face_gps"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordPunch(ctx, "APEX-882", "101", "IN", "2026-12-03", "09:00", 5.0, "face_gps"); err != nil {
		t.Fatal(err)
	}
	d, tm, pt, err = st.GetWorkerRecentPunch(ctx, "APEX-882", "101", "2026-12-03", "2026-12-02")
	if err != nil || d != "2026-12-03" || tm != "09:00" || pt != "IN" {
		t.Fatalf("expected latest same-day punch, got %s %s %s err=%v", d, tm, pt, err)
	}

	// Same date and same minute tie-breaker picks most recently recorded punch
	if _, err := st.RecordPunch(ctx, "APEX-882", "101", "OUT", "2026-12-03", "09:00", 5.0, "face_gps"); err != nil {
		t.Fatal(err)
	}
	d, tm, pt, err = st.GetWorkerRecentPunch(ctx, "APEX-882", "101", "2026-12-03", "2026-12-02")
	if err != nil || d != "2026-12-03" || tm != "09:00" || pt != "OUT" {
		t.Fatalf("expected most recent tie-break OUT punch, got %s %s %s err=%v", d, tm, pt, err)
	}

	// Older dates outside today/yesterday ignored
	d, tm, pt, err = st.GetWorkerRecentPunch(ctx, "APEX-882", "101", "2026-12-05", "2026-12-04")
	if err != nil || d != "" || tm != "" || pt != "" {
		t.Fatalf("expected empty outside window, got %s %s %s err=%v", d, tm, pt, err)
	}
}

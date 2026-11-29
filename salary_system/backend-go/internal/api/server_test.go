package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	salarysystem "haaziri/salary_system"
	"haaziri/salary_system/backend-go/internal/store"
	"haaziri/salary_system/backend-go/internal/supabase"
)

func newTestHandler(t *testing.T) http.Handler {
	t.Helper()
	tmp := t.TempDir()
	st := store.NewJSONFallbackStore(filepath.Join(tmp, "workspaces.json"))
	srv := NewServer(ServerConfig{
		BaseDir: filepath.Join("..", "..", ".."),
	}, st, supabase.NewClient("", "", ""))
	return srv.Handler()
}

func TestEndToEndGoAPI(t *testing.T) {
	h := newTestHandler(t)

	// 1. Health check
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"runtime":"go"`) {
		t.Fatalf("health check failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Create workspace + add worker with PIN
	createReq := httptest.NewRequest(http.MethodPost, "/api/workspaces", strings.NewReader(`{"company_name":"Bharat Gears","company_subtext":"Pune"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, createReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("create workspace failed: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Workspace struct {
			CompanyID string `json:"company_id"`
		} `json:"workspace"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	code := created.Workspace.CompanyID

	// Add worker with PIN 4321
	workerReq := httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers", strings.NewReader(`{"worker_id":"201","name":"Vikram Singh","daily_wage":800,"pin":"4321"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, workerReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("add worker failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3b. Public worker workspace endpoint hides wages/rules and exposes has_pin
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/worker/workspace/"+code, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"has_pin":true`) || strings.Contains(rec.Body.String(), `"daily_wage"`) {
		t.Fatalf("unexpected public worker workspace payload: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Punch with wrong PIN should fail 401
	form := url.Values{
		"company_code": {code},
		"worker_id":    {"201"},
		"punch_type":   {"IN"},
		"latitude":     {"28.5355"},
		"longitude":    {"77.2732"},
		"pin":          {"9999"},
	}
	punchBad := httptest.NewRequest(http.MethodPost, "/api/worker/punch", strings.NewReader(form.Encode()))
	punchBad.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, punchBad)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad PIN, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Punch outside geofence with right PIN should fail 400
	form.Set("pin", "4321")
	form.Set("latitude", "28.5500")
	punchOutGeo := httptest.NewRequest(http.MethodPost, "/api/worker/punch", strings.NewReader(form.Encode()))
	punchOutGeo.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, punchOutGeo)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "OUTSIDE_GEOFENCE") {
		t.Fatalf("expected OUTSIDE_GEOFENCE, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Punch inside geofence with right PIN should succeed
	form.Set("latitude", "28.5355")
	punchOK := httptest.NewRequest(http.MethodPost, "/api/worker/punch", strings.NewReader(form.Encode()))
	punchOK.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, punchOK)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"success":true`) {
		t.Fatalf("expected punch success, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. QR SVG generation
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/workspaces/"+code+"/qr.svg", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<svg") {
		t.Fatalf("expected valid SVG QR, got %d", rec.Code)
	}

	// 7. Calculate batch + Generate PDF
	calcReq := httptest.NewRequest(http.MethodPost, "/api/calculate-batch", strings.NewReader(`{"company_code":"APEX-882","year":2026,"month":10}`))
	calcReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, calcReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Ramesh Kumar") {
		t.Fatalf("calculate-batch failed: %d %s", rec.Code, rec.Body.String())
	}

	pdfReq := httptest.NewRequest(http.MethodPost, "/api/generate-pdf", strings.NewReader(`{"company_code":"APEX-882","year":2026,"month":10}`))
	pdfReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, pdfReq)
	if rec.Code != http.StatusOK || !bytes.HasPrefix(rec.Body.Bytes(), []byte("%PDF-")) {
		t.Fatalf("generate-pdf failed: %d len=%d", rec.Code, rec.Body.Len())
	}
}

func TestAuthRequiredBlocksAnonymousDashboard(t *testing.T) {
	tmp := t.TempDir()
	st := store.NewJSONFallbackStore(filepath.Join(tmp, "workspaces.json"))
	srv := NewServer(ServerConfig{
		BaseDir:      filepath.Join("..", "..", ".."),
		AuthRequired: true,
	}, st, supabase.NewClient("", "", ""))
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/workspaces", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when AuthRequired=true, got %d", rec.Code)
	}

	// Public worker screen still loads without owner login
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/worker/workspace/APEX-882", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected public worker workspace 200, got %d", rec.Code)
	}
}

func TestEmbeddedFSModeForVercel(t *testing.T) {
	st := store.NewJSONFallbackStore("")
	srv := NewServer(ServerConfig{
		BaseDir:    "",
		EmbeddedFS: salarysystem.EmbeddedFS,
	}, st, supabase.NewClient("", "", ""))
	h := srv.Handler()

	for _, path := range []string{"/", "/dashboard", "/worker", "/vendor/lucide.min.js", "/assets/company_logo.png"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("embedded GET %s failed: status=%d len=%d", path, rec.Code, rec.Body.Len())
		}
	}
}

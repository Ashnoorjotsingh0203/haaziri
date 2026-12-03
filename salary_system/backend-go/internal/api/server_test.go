package api

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	salarysystem "haaziri/salary_system"
	"haaziri/salary_system/backend-go/internal/models"
	"haaziri/salary_system/backend-go/internal/notifier"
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

	// 8. Static face-scanner vendor script & service worker CDN model cache configuration
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/vendor/face-scanner.js", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "HaaziriFace") {
		t.Fatalf("GET /vendor/face-scanner.js failed: %d", rec.Code)
	}

	// Test suite must NOT be served or embedded under /vendor/
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/vendor/face-scanner.test.mjs", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /vendor/face-scanner.test.mjs should return 404, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sw.js", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "haaziri-face-models-v1") {
		t.Fatalf("GET /sw.js missing haaziri-face-models-v1: %d", rec.Code)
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

	// Owner notification endpoints require owner auth when AuthRequired=true
	for _, ep := range []struct{ method, path string }{
		{http.MethodGet, "/api/workspaces/APEX-882/notifications"},
		{http.MethodPost, "/api/workspaces/APEX-882/notifications/read"},
		{http.MethodPost, "/api/workspaces/APEX-882/notifications/test"},
		{http.MethodPost, "/api/workspaces/APEX-882/push-subscriptions"},
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(ep.method, ep.path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on %s %s when AuthRequired=true, got %d", ep.method, ep.path, rec.Code)
		}
	}
}

func TestEmbeddedFSModeForVercel(t *testing.T) {
	st := store.NewJSONFallbackStore("")
	srv := NewServer(ServerConfig{
		BaseDir:    "",
		EmbeddedFS: salarysystem.EmbeddedFS,
	}, st, supabase.NewClient("", "", ""))
	h := srv.Handler()

	for _, path := range []string{
		"/",
		"/dashboard",
		"/worker",
		"/setup",
		"/haaziri.css",
		"/sw.js",
		"/manifest.webmanifest",
		"/vendor/lucide.min.js",
		"/vendor/face-scanner.js",
		"/assets/company_logo.png",
		"/assets/favicon.svg",
		"/assets/favicon-32x32.png",
		"/assets/favicon-16x16.png",
		"/assets/apple-touch-icon.png",
		"/assets/favicon.ico",
		"/favicon.ico",
		"/favicon.svg",
		"/apple-touch-icon.png",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("embedded GET %s failed: status=%d len=%d", path, rec.Code, rec.Body.Len())
		}
		if strings.HasSuffix(path, ".svg") && !strings.Contains(rec.Header().Get("Content-Type"), "image/svg+xml") {
			t.Fatalf("embedded GET %s expected image/svg+xml, got %q", path, rec.Header().Get("Content-Type"))
		}
		if strings.HasSuffix(path, ".ico") && !strings.Contains(rec.Header().Get("Content-Type"), "image/x-icon") {
			t.Fatalf("embedded GET %s expected image/x-icon, got %q", path, rec.Header().Get("Content-Type"))
		}
		if path == "/sw.js" && !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
			t.Fatalf("embedded GET /sw.js expected javascript Content-Type, got %q", rec.Header().Get("Content-Type"))
		}
		if path == "/haaziri.css" && !strings.Contains(rec.Header().Get("Content-Type"), "text/css") {
			t.Fatalf("embedded GET /haaziri.css expected text/css Content-Type, got %q", rec.Header().Get("Content-Type"))
		}
		if path == "/" || path == "/dashboard" || path == "/worker" || path == "/setup" {
			if !strings.Contains(rec.Body.String(), "/assets/favicon.svg") {
				t.Fatalf("expected favicon link in %s", path)
			}
		}
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/vendor/face-scanner.test.mjs", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("embedded GET /vendor/face-scanner.test.mjs should return 404, got %d", rec.Code)
	}
}

func TestOwnerPunchNotificationsEndToEnd(t *testing.T) {
	var mu sync.Mutex
	pushCount := 0
	var tgMessages []string
	var webhookPayloads []map[string]any

	pushSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pushCount++
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	defer pushSrv.Close()

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		if txt, ok := body["text"].(string); ok {
			tgMessages = append(tgMessages, txt)
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer tgSrv.Close()

	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		webhookPayloads = append(webhookPayloads, body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer hookSrv.Close()

	tmp := t.TempDir()
	st := store.NewJSONFallbackStore(filepath.Join(tmp, "workspaces.json"))
	srv := NewServer(ServerConfig{
		BaseDir: filepath.Join("..", "..", ".."),
	}, st, supabase.NewClient("", "", ""))
	svc := notifier.NewService()
	svc.TelegramAPIBase = tgSrv.URL
	srv.SetNotifier(svc)
	h := srv.Handler()

	// 1. Create workspace and add a worker
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces", strings.NewReader(`{"company_name":"Shakti Forgings","company_subtext":"Faridabad"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("create workspace failed: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Workspace struct {
			CompanyID string `json:"company_id"`
		} `json:"workspace"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	code := created.Workspace.CompanyID

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers", strings.NewReader(`{"worker_id":"301","name":"Mahesh Sharma","daily_wage":750}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("add worker failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Configure Telegram + Webhook + Browser push, and verify token is masked in API response
	rulesBody, _ := json.Marshal(map[string]any{
		"notifications": map[string]any{
			"enabled":              true,
			"notify_on_in":         true,
			"notify_on_out":        true,
			"sound_enabled":        true,
			"voice_enabled":        true,
			"browser_push_enabled": true,
			"telegram_enabled":     true,
			"telegram_bot_token":   "123456:TEST-SECRET-TOKEN",
			"telegram_chat_id":     "987654",
			"webhook_enabled":      true,
			"webhook_url":          hookSrv.URL,
		},
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/workspaces/"+code+"/rules", bytes.NewReader(rulesBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("update rules failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "TEST-SECRET-TOKEN") {
		t.Fatalf("telegram bot token must be masked in API response, got: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"has_telegram_token":true`) {
		t.Fatalf("expected has_telegram_token:true, got: %s", rec.Body.String())
	}

	// Verify saving unrelated rules with blank telegram_bot_token preserves the existing secret token
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/workspaces/"+code+"/rules", strings.NewReader(`{"notifications":{"telegram_bot_token":""}}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"has_telegram_token":true`) {
		t.Fatalf("expected existing telegram token to be preserved, got: %s", rec.Body.String())
	}

	// Verify public worker endpoint never exposes notification config/webhooks
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/worker/workspace/"+code, nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), hookSrv.URL) || strings.Contains(rec.Body.String(), "telegram") {
		t.Fatalf("public worker workspace leaked notification settings: %s", rec.Body.String())
	}

	// 3. Register a Web Push subscription
	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSec := make([]byte, 16)
	_, _ = io.ReadFull(rand.Reader, authSec)
	subPayload, _ := json.Marshal(map[string]any{
		"endpoint": pushSrv.URL,
		"keys": map[string]string{
			"p256dh": base64.RawURLEncoding.EncodeToString(uaPriv.PublicKey().Bytes()),
			"auth":   base64.RawURLEncoding.EncodeToString(authSec),
		},
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/push-subscriptions", bytes.NewReader(subPayload)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"subscription_count":1`) {
		t.Fatalf("save push subscription failed: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Punch IN and Punch OUT -> verify owner receives alerts across all channels
	for _, pt := range []string{"IN", "OUT"} {
		form := url.Values{
			"company_code": {code},
			"worker_id":    {"301"},
			"punch_type":   {pt},
			"latitude":     {"28.5355"},
			"longitude":    {"77.2732"},
		}
		req := httptest.NewRequest(http.MethodPost, "/api/worker/punch", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"notification_sent":true`) {
			t.Fatalf("punch %s failed: %d %s", pt, rec.Code, rec.Body.String())
		}
	}

	mu.Lock()
	gotPush := pushCount
	gotTG := len(tgMessages)
	gotHooks := len(webhookPayloads)
	mu.Unlock()
	if gotPush != 2 || gotTG != 2 || gotHooks != 2 {
		t.Fatalf("expected 2 deliveries per channel, got push=%d tg=%d webhook=%d", gotPush, gotTG, gotHooks)
	}

	// 5. Disable notify_on_out -> next Punch OUT should NOT trigger notification
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/workspaces/"+code+"/rules", strings.NewReader(`{"notifications":{"notify_on_out":false}}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("disable notify_on_out failed: %d", rec.Code)
	}
	formOut := url.Values{
		"company_code": {code},
		"worker_id":    {"301"},
		"punch_type":   {"OUT"},
		"latitude":     {"28.5355"},
		"longitude":    {"77.2732"},
	}
	reqOut := httptest.NewRequest(http.MethodPost, "/api/worker/punch", strings.NewReader(formOut.Encode()))
	reqOut.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqOut)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"notification_sent":false`) {
		t.Fatalf("expected notification_sent:false when notify_on_out=false, got: %d %s", rec.Code, rec.Body.String())
	}

	// 6. List notifications & test mark-read
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/workspaces/"+code+"/notifications", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list notifications failed: %d %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Notifications []struct {
			ID        string `json:"id"`
			PunchType string `json:"punch_type"`
			IsRead    bool   `json:"is_read"`
		} `json:"notifications"`
		UnreadCount    int    `json:"unread_count"`
		VAPIDPublicKey string `json:"vapid_public_key"`
		SubCount       int    `json:"push_subscription_count"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if len(listResp.Notifications) != 2 || listResp.UnreadCount != 2 || listResp.VAPIDPublicKey == "" || listResp.SubCount != 1 {
		t.Fatalf("unexpected notification list response: %+v", listResp)
	}

	// Mark single notification read
	readOne, _ := json.Marshal(map[string]any{"ids": []string{listResp.Notifications[0].ID}})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/notifications/read", bytes.NewReader(readOne)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"unread_count":1`) {
		t.Fatalf("mark one read failed: %d %s", rec.Code, rec.Body.String())
	}

	// Mark all read
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/notifications/read", strings.NewReader(`{}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"unread_count":0`) {
		t.Fatalf("mark all read failed: %d %s", rec.Code, rec.Body.String())
	}

	// 7. Trigger test notification endpoint
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/notifications/test", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"web_push_sent":1`) || !strings.Contains(rec.Body.String(), `"telegram_sent":true`) {
		t.Fatalf("test notification endpoint failed: %d %s", rec.Code, rec.Body.String())
	}

	// 8. Delete push subscription
	delBody, _ := json.Marshal(map[string]string{"endpoint": pushSrv.URL})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/workspaces/"+code+"/push-subscriptions", bytes.NewReader(delBody)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"subscription_count":0`) {
		t.Fatalf("delete push subscription failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSignedInUserDoesNotSeeSampleData(t *testing.T) {
	mockSB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/v1/user" {
			auth := r.Header.Get("Authorization")
			switch auth {
			case "Bearer token-user-1":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"11111111-1111-1111-1111-111111111111","email":"owner1@example.com"}`))
				return
			case "Bearer token-user-2":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"22222222-2222-2222-2222-222222222222","email":"owner2@example.com"}`))
				return
			default:
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockSB.Close()

	tmp := t.TempDir()
	st := store.NewJSONFallbackStore(filepath.Join(tmp, "workspaces.json"))
	srv := NewServer(ServerConfig{
		BaseDir: filepath.Join("..", "..", ".."),
	}, st, supabase.NewClient(mockSB.URL, "anon-key", ""))
	h := srv.Handler()

	// 1. Newly signed-in user sees 0 workspaces (APEX-882 is excluded)
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	req.Header.Set("Authorization", "Bearer token-user-1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for signed-in list, got %d: %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Workspaces []map[string]any `json:"workspaces"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Workspaces) != 0 {
		t.Fatalf("expected 0 workspaces for brand-new signed-in user, got %+v", listResp.Workspaces)
	}

	// 2. Signed-in user cannot load sample workspace APEX-882 or calculate sample punches
	req = httptest.NewRequest(http.MethodGet, "/api/workspaces/APEX-882", nil)
	req.Header.Set("Authorization", "Bearer token-user-1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 accessing APEX-882 while signed in, got %d: %s", rec.Code, rec.Body.String())
	}

	calcReq := httptest.NewRequest(http.MethodPost, "/api/calculate-batch", strings.NewReader(`{"company_code":"APEX-882","year":2026,"month":10}`))
	calcReq.Header.Set("Authorization", "Bearer token-user-1")
	calcReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, calcReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 calculating APEX-882 while signed in, got %d: %s", rec.Code, rec.Body.String())
	}

	// Empty company_code while signed in does not fall back to APEX-882
	calcEmptyReq := httptest.NewRequest(http.MethodPost, "/api/calculate-batch", strings.NewReader(`{"year":2026,"month":10}`))
	calcEmptyReq.Header.Set("Authorization", "Bearer token-user-1")
	calcEmptyReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, calcEmptyReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when company_code is empty while signed in, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Signed-in user creates their own workspace — no Worker One, no 500 deductions, no Ramesh fallback
	createReq := httptest.NewRequest(http.MethodPost, "/api/workspaces", strings.NewReader(`{"company_name":"Shakti Metals","company_subtext":"Pune"}`))
	createReq.Header.Set("Authorization", "Bearer token-user-1")
	createReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, createReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("create workspace failed: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Workspace struct {
			CompanyID    string `json:"company_id"`
			Workers      []any  `json:"workers"`
			SalaryConfig struct {
				BaseRate   float64 `json:"base_rate"`
				Deductions float64 `json:"deductions"`
			} `json:"salary_config"`
			Rules struct {
				MarkedHolidays []string `json:"marked_holidays"`
			} `json:"rules"`
		} `json:"workspace"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if len(created.Workspace.Workers) != 0 {
		t.Fatalf("expected 0 sample workers in newly created workspace, got %+v", created.Workspace.Workers)
	}
	if created.Workspace.SalaryConfig.Deductions != 0 || created.Workspace.SalaryConfig.BaseRate != 0 {
		t.Fatalf("expected 0 default base_rate/deductions for new workspace, got %+v", created.Workspace.SalaryConfig)
	}
	if len(created.Workspace.Rules.MarkedHolidays) != 0 {
		t.Fatalf("expected 0 sample marked holidays for new workspace, got %+v", created.Workspace.Rules.MarkedHolidays)
	}

	// Listing workspaces returns only the user's own workspace
	req = httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	req.Header.Set("Authorization", "Bearer token-user-1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), created.Workspace.CompanyID) || strings.Contains(rec.Body.String(), "APEX-882") {
		t.Fatalf("unexpected workspaces list for signed-in owner: %s", rec.Body.String())
	}

	// Calculating on empty workspace returns empty employees (no Ramesh Kumar fallback)
	calcOwn := httptest.NewRequest(http.MethodPost, "/api/calculate-batch", strings.NewReader(`{"company_code":"`+created.Workspace.CompanyID+`","year":2026,"month":11}`))
	calcOwn.Header.Set("Authorization", "Bearer token-user-1")
	calcOwn.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, calcOwn)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "Ramesh Kumar") || !strings.Contains(rec.Body.String(), `"employees":[]`) {
		t.Fatalf("expected empty employees for new workspace, got %d %s", rec.Code, rec.Body.String())
	}

	// PDF export on empty workspace returns 400 cleanly instead of empty PDF
	pdfEmpty := httptest.NewRequest(http.MethodPost, "/api/generate-pdf", strings.NewReader(`{"company_code":"`+created.Workspace.CompanyID+`","year":2026,"month":11}`))
	pdfEmpty.Header.Set("Authorization", "Bearer token-user-1")
	pdfEmpty.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, pdfEmpty)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for PDF export with 0 attendance records, got %d", rec.Code)
	}

	// Second user still sees 0 workspaces (multi-tenant isolation)
	req2 := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	req2.Header.Set("Authorization", "Bearer token-user-2")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req2)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"workspaces":[]`) {
		t.Fatalf("expected empty workspaces for user 2, got %d %s", rec.Code, rec.Body.String())
	}

	// Anonymous guest mode (when AuthRequired=false) still sees APEX-882 demo and NOT private owner workspace
	reqGuest := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqGuest)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "APEX-882") || strings.Contains(rec.Body.String(), created.Workspace.CompanyID) {
		t.Fatalf("expected only APEX-882 in anonymous guest mode, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestDashboardHTMLHasNoHardcodedSampleMarkup(t *testing.T) {
	st := store.NewJSONFallbackStore("")
	srv := NewServer(ServerConfig{
		BaseDir:    "",
		EmbeddedFS: salarysystem.EmbeddedFS,
	}, st, supabase.NewClient("", "", ""))
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /dashboard failed: %d", rec.Code)
	}
	html := rec.Body.String()
	// Split before <script> so static HTML markup itself is verified free of hardcoded sample data
	markupOnly, _, found := strings.Cut(html, "<script>")
	if !found {
		t.Fatalf("expected <script> tag in dashboard.html")
	}
	for _, forbidden := range []string{
		"Apex Precision Engineering Works Ltd.",
		"Plot No. 42, Okhla",
		"Ramesh Kumar",
		"₹4,200.00",
		"₹5,712.50",
		"23:00",
		"APEX-882",
	} {
		if strings.Contains(markupOnly, forbidden) {
			t.Fatalf("dashboard static HTML markup still contains sample data %q", forbidden)
		}
	}
	if !strings.Contains(markupOnly, `id="no-workspace-banner"`) {
		t.Fatalf("expected onboarding banner in dashboard.html")
	}
}

func TestWorkerCannotAccessOwnerConsoleOrPastAttendance(t *testing.T) {
	mockSB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/v1/user" && r.Header.Get("Authorization") == "Bearer owner-token" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"11111111-1111-1111-1111-111111111111","email":"owner@example.com"}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer mockSB.Close()

	tmp := t.TempDir()
	st := store.NewJSONFallbackStore(filepath.Join(tmp, "workspaces.json"))
	srv := NewServer(ServerConfig{
		BaseDir:    filepath.Join("..", "..", ".."),
		EmbeddedFS: salarysystem.EmbeddedFS,
	}, st, supabase.NewClient(mockSB.URL, "anon-key", ""))
	h := srv.Handler()

	// 1. Worker HTML (both disk and embedded) must NOT expose Owner console link or dashboard.html
	for _, cfg := range []ServerConfig{
		{BaseDir: filepath.Join("..", "..", "..")},
		{BaseDir: "", EmbeddedFS: salarysystem.EmbeddedFS},
	} {
		wSrv := NewServer(cfg, store.NewJSONFallbackStore(""), supabase.NewClient("", "", ""))
		rec := httptest.NewRecorder()
		wSrv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/worker", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /worker failed: %d", rec.Code)
		}
		body := rec.Body.String()
		for _, forbidden := range []string{
			"dashboard.html",
			"link-owner-back",
			"txt-owner-back",
			"Owner console",
			"मालिक डैशबोर्ड",
		} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("worker.html must not contain owner console access %q", forbidden)
			}
		}
		if !strings.Contains(body, `id="txt-worker-privacy"`) {
			t.Fatalf("worker.html missing past-attendance privacy notice")
		}
	}

	// 2. Owner creates a company, adds a worker, and worker records a punch
	createReq := httptest.NewRequest(http.MethodPost, "/api/workspaces", strings.NewReader(`{"company_name":"Kiran Steels","company_subtext":"Noida"}`))
	createReq.Header.Set("Authorization", "Bearer owner-token")
	createReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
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

	wReq := httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers", strings.NewReader(`{"worker_id":"501","name":"Anil Yadav","daily_wage":720}`))
	wReq.Header.Set("Authorization", "Bearer owner-token")
	wReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, wReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("add worker failed: %d %s", rec.Code, rec.Body.String())
	}

	form := url.Values{
		"company_code": {code},
		"worker_id":    {"501"},
		"punch_type":   {"IN"},
		"latitude":     {"28.5355"},
		"longitude":    {"77.2732"},
	}
	punchReq := httptest.NewRequest(http.MethodPost, "/api/worker/punch", strings.NewReader(form.Encode()))
	punchReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, punchReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("worker punch failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Public worker workspace endpoint must never expose live_punches or past attendance
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/worker/workspace/"+code, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/worker/workspace/%s failed: %d", code, rec.Code)
	}
	if strings.Contains(rec.Body.String(), "live_punches") || strings.Contains(rec.Body.String(), "recorded_at") {
		t.Fatalf("worker workspace endpoint leaked past punches: %s", rec.Body.String())
	}

	// 4. Worker attendance/history/punches endpoints are explicitly forbidden
	for _, path := range []string{
		"/api/worker/attendance",
		"/api/worker/attendance/" + code,
		"/api/worker/history",
		"/api/worker/history/501",
		"/api/worker/punches",
		"/api/worker/punches/" + code,
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden on %s, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	// 5. Unauthenticated worker cannot query owner endpoints for past punches or sheets, while owner can
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/workspaces/" + code, ""},
		{http.MethodPost, "/api/calculate-batch", `{"company_code":"` + code + `","year":2026,"month":11}`},
		{http.MethodPost, "/api/generate-pdf", `{"company_code":"` + code + `","year":2026,"month":11}`},
	} {
		anonReq := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		if tc.body != "" {
			anonReq.Header.Set("Content-Type", "application/json")
		}
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, anonReq)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for anonymous %s %s, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}

		ownReq := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		ownReq.Header.Set("Authorization", "Bearer owner-token")
		if tc.body != "" {
			ownReq.Header.Set("Content-Type", "application/json")
		}
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, ownReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for owner %s %s, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestDeletePunchesAndWorkspace(t *testing.T) {
	h := newTestHandler(t)

	// Create workspace
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces", strings.NewReader(`{"company_name":"Test Corp"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("create failed: %s", rec.Body.String())
	}
	var created struct {
		Workspace struct {
			CompanyID string `json:"company_id"`
		} `json:"workspace"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	code := created.Workspace.CompanyID

	// Add worker
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers", strings.NewReader(`{"worker_id":"101","name":"Worker 101"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("add worker failed: %s", rec.Body.String())
	}

	// Record punch
	form := url.Values{
		"company_code": {code},
		"worker_id":    {"101"},
		"punch_type":   {"IN"},
		"latitude":     {"28.5355"},
		"longitude":    {"77.2732"},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/worker/punch", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("punch failed: %s", rec.Body.String())
	}

	// Delete punches
	delPunchesReq := httptest.NewRequest(http.MethodDelete, "/api/workspaces/"+code+"/punches", strings.NewReader(`{"ids":[]}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, delPunchesReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete punches failed: %s", rec.Body.String())
	}

	// Delete workspace
	delWsReq := httptest.NewRequest(http.MethodDelete, "/api/workspaces/"+code, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, delWsReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete workspace failed: %s", rec.Body.String())
	}

	// Verify workspace is gone
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/workspaces/"+code, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", rec.Code)
	}
}

func TestWorkerPayTypesAndMonthlySalary(t *testing.T) {
	st := store.NewJSONFallbackStore("")
	srv := NewServer(ServerConfig{
		BaseDir:    "",
		EmbeddedFS: salarysystem.EmbeddedFS,
	}, st, supabase.NewClient("", "", ""))
	h := srv.Handler()

	// 1. Create company
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces", strings.NewReader(`{"company_name":"Pay Test Co"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("create workspace failed: %s", rec.Body.String())
	}
	var created struct {
		Workspace struct {
			CompanyID string `json:"company_id"`
		} `json:"workspace"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	code := created.Workspace.CompanyID

	// 2. Add Worker 1: Monthly + OT (Normal)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers", strings.NewReader(`{
		"worker_id":"101",
		"name":"Worker One",
		"monthly_salary":26000,
		"pay_type":"monthly_ot"
	}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("add worker 1 failed: %s", rec.Body.String())
	}

	// 3. Add Worker 2: Monthly attendance only (No OT)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers", strings.NewReader(`{
		"worker_id":"102",
		"name":"Worker Two",
		"monthly_salary":26000,
		"pay_type":"monthly_no_ot"
	}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("add worker 2 failed: %s", rec.Body.String())
	}

	// 4. Add Worker 3: Hourly basis
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers", strings.NewReader(`{
		"worker_id":"103",
		"name":"Worker Three",
		"monthly_salary":100,
		"pay_type":"hourly"
	}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("add worker 3 failed: %s", rec.Body.String())
	}

	// 5. Query workspace and verify workers have correct pay type and monthly salary
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/workspaces/"+code, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("get workspace failed: %s", rec.Body.String())
	}
	var wsResp struct {
		Workspace struct {
			Workers []models.WorkerProfile `json:"workers"`
		} `json:"workspace"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &wsResp)
	if len(wsResp.Workspace.Workers) != 3 {
		t.Fatalf("expected 3 workers, got %d", len(wsResp.Workspace.Workers))
	}
	w1 := wsResp.Workspace.Workers[0]
	if w1.MonthlySalary != 26000 || w1.PayType != "monthly_ot" {
		t.Fatalf("worker 1 unexpected: %+v", w1)
	}
	w2 := wsResp.Workspace.Workers[1]
	if w2.MonthlySalary != 26000 || w2.PayType != "monthly_no_ot" {
		t.Fatalf("worker 2 unexpected: %+v", w2)
	}
	w3 := wsResp.Workspace.Workers[2]
	if w3.MonthlySalary != 100 || w3.PayType != "hourly" {
		t.Fatalf("worker 3 unexpected: %+v", w3)
	}

	// 6. Calculate batch with raw punches for all 3 workers (08:30 to 19:00 -> 8h net + 2h OT)
	rawPunches := "Worker One\n2026-10-01 08:30 19:00\n\nWorker Two\n2026-10-01 08:30 19:00\n\nWorker Three\n2026-10-01 08:30 19:00"
	calcReq := httptest.NewRequest(http.MethodPost, "/api/calculate-batch", strings.NewReader(fmt.Sprintf(`{
		"company_code": %q,
		"year": 2026,
		"month": 10,
		"raw_punch_text": %q
	}`, code, rawPunches)))
	calcReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, calcReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("calculate batch failed: %s", rec.Body.String())
	}
	var calcOut struct {
		Employees []struct {
			EmployeeName string              `json:"employee_name"`
			Salary       models.SalaryResult `json:"salary"`
		} `json:"employees"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &calcOut)
	if len(calcOut.Employees) != 3 {
		t.Fatalf("expected 3 employee calculations, got %d", len(calcOut.Employees))
	}

	// Worker One (Monthly + OT): basePay = 26000/26 * 1 = 1000, OT pay > 0
	sal1 := calcOut.Employees[0].Salary
	if sal1.WageType != "monthly_ot" || sal1.BasePay != 1000.0 || sal1.OTPay <= 0 {
		t.Fatalf("unexpected salary for Worker One: %+v", sal1)
	}

	// Worker Two (Monthly No OT): basePay = 1000, OT pay must be 0
	sal2 := calcOut.Employees[1].Salary
	if sal2.WageType != "monthly_no_ot" || sal2.BasePay != 1000.0 || sal2.OTPay != 0.0 || sal2.GrossSalary != 1000.0 {
		t.Fatalf("unexpected salary for Worker Two (should have zero OT): %+v", sal2)
	}

	// Worker Three (Hourly): basePay = 1 day * 8h * 100 = 800, OT pay > 0
	sal3 := calcOut.Employees[2].Salary
	if sal3.WageType != "hourly" || sal3.BasePay != 800.0 || sal3.OTPay <= 0 {
		t.Fatalf("unexpected salary for Worker Three: %+v", sal3)
	}
}

func TestGPSDistanceAccuracyAndValidation(t *testing.T) {
	h := newTestHandler(t)

	// 1. Geodesic accuracy checks (WGS-84)
	if d := geodesicMeters(28.5355, 77.2732, 28.5355, 77.2732); d != 0 {
		t.Fatalf("expected 0m for identical points, got %.1f", d)
	}
	// ~10 km north along meridian at 28.5355N (0.09 deg lat) -> ~9974.6m (WGS-84 vs ~10007.5m spherical)
	dNorth := geodesicMeters(28.5355, 77.2732, 28.6255, 77.2732)
	if math.Abs(dNorth-9974.6) > 2.0 {
		t.Fatalf("unexpected WGS-84 distance along meridian: got %.1fm", dNorth)
	}
	// Known long-distance check: Okhla Delhi (28.5355, 77.2732) -> Pune (18.5204, 73.8567) = 1162571.2m (WGS-84)
	dLong := geodesicMeters(28.5355, 77.2732, 18.5204, 73.8567)
	if math.Abs(dLong-1162571.2) > 1.0 {
		t.Fatalf("unexpected WGS-84 long-range distance Delhi->Pune: got %.1fm", dLong)
	}
	// Antimeridian wrap check (-179.999 to +179.999 at equator is ~222.6m)
	dWrap := geodesicMeters(0.0, -179.999, 0.0, 179.999)
	if math.Abs(dWrap-222.6) > 1.0 {
		t.Fatalf("unexpected antimeridian distance: got %.1fm", dWrap)
	}

	// 2. Create workspace & worker
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces", strings.NewReader(`{"company_name":"Geo Precision Co","company_subtext":"Delhi"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("create workspace failed: %s", rec.Body.String())
	}
	var created struct {
		Workspace struct {
			CompanyID string `json:"company_id"`
		} `json:"workspace"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	code := created.Workspace.CompanyID

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers", strings.NewReader(`{"worker_id":"101","name":"Raju","daily_wage":700}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("add worker failed: %s", rec.Body.String())
	}

	// 3. Reject invalid geofence updates (NaN/null, out-of-range, (0,0), bad radius)
	for _, badBody := range []string{
		`{"geofence":{"latitude":null,"longitude":77.2732}}`,
		`{"geofence":{"latitude":95.0,"longitude":77.2732}}`,
		`{"geofence":{"latitude":28.5,"longitude":185.0}}`,
		`{"geofence":{"latitude":0,"longitude":0}}`,
		`{"geofence":{"radius_meters":2}}`,
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/workspaces/"+code+"/rules", strings.NewReader(badBody)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid geofence payload %s, got %d: %s", badBody, rec.Code, rec.Body.String())
		}
	}

	// Valid fractional radius should round cleanly & high-precision 6-decimal coords should persist
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/workspaces/"+code+"/rules", strings.NewReader(`{"geofence":{"enabled":true,"latitude":28.535512,"longitude":77.273245,"radius_meters":150.0}}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "28.535512") {
		t.Fatalf("expected valid geofence update to persist 6-decimal coords, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Missing GPS while geofence enabled must fail with GPS_REQUIRED (NOT fall back to 28.5355, 77.2732!)
	missingForm := url.Values{
		"company_code": {code},
		"worker_id":    {"101"},
		"punch_type":   {"IN"},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/worker/punch", strings.NewReader(missingForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "GPS_REQUIRED") {
		t.Fatalf("expected GPS_REQUIRED when coordinates missing, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. NaN / Inf / partial / out-of-range coordinates must fail with INVALID_COORDINATES
	for _, badVals := range []url.Values{
		{"company_code": {code}, "worker_id": {"101"}, "latitude": {"NaN"}, "longitude": {"77.273245"}},
		{"company_code": {code}, "worker_id": {"101"}, "latitude": {"91.5"}, "longitude": {"77.273245"}},
		{"company_code": {code}, "worker_id": {"101"}, "latitude": {"28.535512"}},
	} {
		badReq := httptest.NewRequest(http.MethodPost, "/api/worker/punch", strings.NewReader(badVals.Encode()))
		badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, badReq)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_COORDINATES") {
			t.Fatalf("expected INVALID_COORDINATES for %v, got %d: %s", badVals, rec.Code, rec.Body.String())
		}
	}

	// 6. Sub-meter boundary check: ~150.4m north of (28.535512, 77.273245) should fail and report fractional distance (not "150m away, limit 150m")
	boundaryLat := 28.535512 + (150.4 / 110828.0) // ~150.4m at 28.5N
	bForm := url.Values{
		"company_code": {code},
		"worker_id":    {"101"},
		"punch_type":   {"IN"},
		"latitude":     {fmt.Sprintf("%.7f", boundaryLat)},
		"longitude":    {"77.273245"},
	}
	bReq := httptest.NewRequest(http.MethodPost, "/api/worker/punch", strings.NewReader(bForm.Encode()))
	bReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, bReq)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "OUTSIDE_GEOFENCE") {
		t.Fatalf("expected OUTSIDE_GEOFENCE at 150.4m, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "(150m away, limit 150m)") {
		t.Fatalf("speech_en should show exact fractional distance instead of confusing '150m away, limit 150m': %s", rec.Body.String())
	}

	// 7. Geofence disabled without GPS records -1 (GPS unavailable) and notification avoids "-1m" / "0m"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/workspaces/"+code+"/rules", strings.NewReader(`{"geofence":{"enabled":false}}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("disable geofence failed: %d %s", rec.Code, rec.Body.String())
	}
	noGeoReq := httptest.NewRequest(http.MethodPost, "/api/worker/punch", strings.NewReader(missingForm.Encode()))
	noGeoReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, noGeoReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"distance_meters":-1`) || !strings.Contains(rec.Body.String(), `"gps_available":false`) {
		t.Fatalf("expected distance_meters:-1 and gps_available:false when geofence off and GPS missing, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/workspaces/"+code+"/notifications", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "-1m") || !strings.Contains(rec.Body.String(), "GPS unavailable") {
		t.Fatalf("unexpected notification distance message when GPS unavailable: %s", rec.Body.String())
	}
}

func TestWorkerVoiceLookupAndPinUI(t *testing.T) {
	for _, cfg := range []ServerConfig{
		{BaseDir: filepath.Join("..", "..", "..")},
		{BaseDir: "", EmbeddedFS: salarysystem.EmbeddedFS},
	} {
		srv := NewServer(cfg, store.NewJSONFallbackStore(""), supabase.NewClient("", "", ""))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/worker", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /worker failed: %d", rec.Code)
		}
		body := rec.Body.String()
		for _, required := range []string{
			`id="btn-voice-search"`,
			`id="btn-clear-search"`,
			`id="voice-search-status"`,
			`id="btn-voice-pin"`,
			`id="btn-toggle-pin"`,
			`id="pin-voice-status"`,
			`src="/worker_voice.js"`,
			`startVoiceLookup()`,
			`startVoicePin()`,
			`rec.onerror`,
		} {
			if !strings.Contains(body, required) {
				t.Fatalf("worker.html missing required voice lookup/PIN feature %q", required)
			}
		}

		jsRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, "/worker_voice.js", nil))
		if jsRec.Code != http.StatusOK {
			t.Fatalf("GET /worker_voice.js failed: %d", jsRec.Code)
		}
		jsBody := jsRec.Body.String()
		for _, required := range []string{
			`parseSpokenPin`,
			`devanagariToLatin`,
			`rankWorkers`,
			`isClearWinner`,
			`resolveVisibleSelection`,
		} {
			if !strings.Contains(jsBody, required) {
				t.Fatalf("worker_voice.js missing required function %q", required)
			}
		}
	}
}

func TestWorkerVoiceTranscribeAPI(t *testing.T) {
	t.Setenv("GROQ_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("VOICE_API_KEY", "")
	t.Setenv("VOICE_API_PROVIDER", "")

	st := store.NewJSONFallbackStore("")
	ws, err := st.CreateWorkspace(t.Context(), "Voice Factory", "Okhla", "", "")
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if _, err := st.UpsertWorker(t.Context(), ws.CompanyID, store.WorkerInput{
		WorkerID:  "101",
		Name:      "Gyandeep Sharma",
		HindiName: "ज्ञानदीप शर्मा",
	}); err != nil {
		t.Fatalf("upsert worker: %v", err)
	}

	srv := NewServer(ServerConfig{BaseDir: filepath.Join("..", "..", "..")}, st, supabase.NewClient("", "", ""))
	h := srv.Handler()

	// 1. Workspace endpoint reports voice_stt_enabled: false when no key is set
	wsRec := httptest.NewRecorder()
	h.ServeHTTP(wsRec, httptest.NewRequest(http.MethodGet, "/api/worker/workspace/"+ws.CompanyID, nil))
	if wsRec.Code != http.StatusOK || !strings.Contains(wsRec.Body.String(), `"voice_stt_enabled":false`) {
		t.Fatalf("expected voice_stt_enabled:false, got %d: %s", wsRec.Code, wsRec.Body.String())
	}

	// 2. Without API key, transcribe returns 503 VOICE_API_NOT_CONFIGURED
	noKeyBody, noKeyCT := buildMultipartAudioRequest(t, ws.CompanyID, "name", "hi", []byte("RIFFmockaudio"))
	noKeyReq := httptest.NewRequest(http.MethodPost, "/api/worker/voice-transcribe", noKeyBody)
	noKeyReq.Header.Set("Content-Type", noKeyCT)
	noKeyRec := httptest.NewRecorder()
	h.ServeHTTP(noKeyRec, noKeyReq)
	if noKeyRec.Code != http.StatusServiceUnavailable || !strings.Contains(noKeyRec.Body.String(), "VOICE_API_NOT_CONFIGURED") {
		t.Fatalf("expected 503 VOICE_API_NOT_CONFIGURED, got %d: %s", noKeyRec.Code, noKeyRec.Body.String())
	}

	// 3. Mock Groq Whisper endpoint works with GROQ_API_KEY
	var groqSawAuth, groqSawPrompt bool
	mockGroq := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer test-groq-key" {
			groqSawAuth = true
		}
		_ = r.ParseMultipartForm(4 << 20)
		if strings.Contains(r.FormValue("prompt"), "Gyandeep Sharma") {
			groqSawPrompt = true
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"ज्ञानदीप शर्मा"}`))
	}))
	defer mockGroq.Close()

	t.Setenv("GROQ_API_KEY", "test-groq-key")
	t.Setenv("GROQ_BASE_URL", mockGroq.URL)

	wsRec = httptest.NewRecorder()
	h.ServeHTTP(wsRec, httptest.NewRequest(http.MethodGet, "/api/worker/workspace/"+ws.CompanyID, nil))
	if wsRec.Code != http.StatusOK || !strings.Contains(wsRec.Body.String(), `"voice_stt_enabled":true`) {
		t.Fatalf("expected voice_stt_enabled:true with GROQ_API_KEY, got %d: %s", wsRec.Code, wsRec.Body.String())
	}

	groqBody, groqCT := buildMultipartAudioRequest(t, ws.CompanyID, "name", "hi", []byte("RIFFmockaudio"))
	groqReq := httptest.NewRequest(http.MethodPost, "/api/worker/voice-transcribe", groqBody)
	groqReq.Header.Set("Content-Type", groqCT)
	groqRec := httptest.NewRecorder()
	h.ServeHTTP(groqRec, groqReq)
	if groqRec.Code != http.StatusOK || !strings.Contains(groqRec.Body.String(), `"transcript":"ज्ञानदीप शर्मा"`) || !groqSawAuth || !groqSawPrompt {
		t.Fatalf("Groq transcribe failed: code=%d body=%s auth=%v prompt=%v", groqRec.Code, groqRec.Body.String(), groqSawAuth, groqSawPrompt)
	}

	// 4. Mock Gemini Interactions endpoint works with GEMINI_API_KEY
	var geminiSawKey, geminiSawModel bool
	mockGemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") == "test-gemini-key" {
			geminiSawKey = true
		}
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "gemini-3.5-flash-lite") {
			geminiSawModel = true
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"1234"}]}]}`))
	}))
	defer mockGemini.Close()

	t.Setenv("GROQ_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "test-gemini-key")
	t.Setenv("GEMINI_BASE_URL", mockGemini.URL)

	gemBody, gemCT := buildMultipartAudioRequest(t, ws.CompanyID, "pin", "en", []byte("RIFFmockaudio"))
	gemReq := httptest.NewRequest(http.MethodPost, "/api/worker/voice-transcribe", gemBody)
	gemReq.Header.Set("Content-Type", gemCT)
	gemRec := httptest.NewRecorder()
	h.ServeHTTP(gemRec, gemReq)
	if gemRec.Code != http.StatusOK || !strings.Contains(gemRec.Body.String(), `"transcript":"1234"`) || !geminiSawKey || !geminiSawModel {
		t.Fatalf("Gemini transcribe failed: code=%d body=%s key=%v model=%v", gemRec.Code, gemRec.Body.String(), geminiSawKey, geminiSawModel)
	}

	// 5. Missing/empty audio returns 400
	emptyBody, emptyCT := buildMultipartAudioRequest(t, ws.CompanyID, "name", "hi", nil)
	emptyReq := httptest.NewRequest(http.MethodPost, "/api/worker/voice-transcribe", emptyBody)
	emptyReq.Header.Set("Content-Type", emptyCT)
	emptyRec := httptest.NewRecorder()
	h.ServeHTTP(emptyRec, emptyReq)
	if emptyRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty audio, got %d: %s", emptyRec.Code, emptyRec.Body.String())
	}

	// 6. Rate limiter protects API quota against bursts
	rl := newVoiceRateLimiter()
	now := time.Now()
	for i := 0; i < voiceRateLimitMax; i++ {
		if !rl.allow("10.0.0.1", now) {
			t.Fatalf("rate limiter unexpectedly rejected request %d", i)
		}
	}
	if rl.allow("10.0.0.1", now) {
		t.Fatalf("rate limiter should reject request beyond %d/min", voiceRateLimitMax)
	}
}

func buildMultipartAudioRequest(t *testing.T, companyCode, mode, lang string, audio []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("company_code", companyCode)
	_ = mw.WriteField("mode", mode)
	_ = mw.WriteField("lang", lang)
	if audio != nil {
		fw, err := mw.CreateFormFile("audio", "speech.webm")
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		_, _ = fw.Write(audio)
	}
	_ = mw.Close()
	return &buf, mw.FormDataContentType()
}

func unitBasis(dim, idx int) []float64 {
	v := make([]float64, dim)
	v[idx] = 1.0
	return v
}

func TestFaceEnrollmentAndIdentifyAPI(t *testing.T) {
	t.Setenv("FACE_MATCH_THRESHOLD", "")
	t.Setenv("FACE_MATCH_MARGIN", "")

	h := newTestHandler(t)

	// 1. Create workspace (DefaultShifts includes overnight shift 7p-3:30a) and add workers 101 (no PIN) & 102 (PIN 5678)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces", strings.NewReader(`{"company_name":"Face Precision Works","company_subtext":"Okhla"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("create workspace failed: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Workspace struct {
			CompanyID string                   `json:"company_id"`
			Shifts    []models.ShiftDefinition `json:"shifts"`
		} `json:"workspace"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	code := created.Workspace.CompanyID

	for _, body := range []string{
		`{"worker_id":"101","name":"Ramesh Kumar","hindi_name":"रमेश कुमार","daily_wage":700}`,
		`{"worker_id":"102","name":"Suresh Verma","hindi_name":"सुरेश वर्मा","daily_wage":750,"pin":"5678"}`,
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers", strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("add worker failed: %d %s", rec.Code, rec.Body.String())
		}
	}

	// Verify 0 enrolled faces returns NO_ENROLLED_FACES on identify-face
	embZeroMatch, _ := json.Marshal(map[string]any{
		"company_code": code,
		"embedding":    unitBasis(128, 0),
	})
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/worker/identify-face", bytes.NewReader(embZeroMatch))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"matched":false`) || !strings.Contains(rec.Body.String(), `"NO_ENROLLED_FACES"`) {
		t.Fatalf("expected 200 NO_ENROLLED_FACES before enrollment, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Enroll 101 without backup_pin -> 400 BACKUP_PIN_REQUIRED
	noPinPayload, _ := json.Marshal(map[string]any{
		"embedding":  unitBasis(128, 0),
		"face_thumb": "data:image/jpeg;base64,/9j/4AAQ",
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers/101/face", bytes.NewReader(noPinPayload)))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "BACKUP_PIN_REQUIRED") {
		t.Fatalf("expected 400 BACKUP_PIN_REQUIRED, got %d: %s", rec.Code, rec.Body.String())
	}

	// Invalid backup_pin -> 400 INVALID_BACKUP_PIN
	badPinPayload, _ := json.Marshal(map[string]any{
		"embedding":  unitBasis(128, 0),
		"face_thumb": "data:image/jpeg;base64,/9j/4AAQ",
		"backup_pin": "12",
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers/101/face", bytes.NewReader(badPinPayload)))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_BACKUP_PIN") {
		t.Fatalf("expected 400 INVALID_BACKUP_PIN, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Invalid face payloads (non-JPEG thumb, oversized thumb, zero embedding, malformed JSON) -> 400
	oversizedThumb := "data:image/jpeg;base64," + strings.Repeat("A", 33*1024)
	for _, badBody := range [][]byte{
		func() []byte {
			b, _ := json.Marshal(map[string]any{"embedding": unitBasis(128, 0), "face_thumb": "data:image/png;base64,abc", "backup_pin": "1234"})
			return b
		}(),
		func() []byte {
			b, _ := json.Marshal(map[string]any{"embedding": unitBasis(128, 0), "face_thumb": oversizedThumb, "backup_pin": "1234"})
			return b
		}(),
		func() []byte {
			b, _ := json.Marshal(map[string]any{"embedding": make([]float64, 128), "face_thumb": "data:image/jpeg;base64,/9j/4AAQ", "backup_pin": "1234"})
			return b
		}(),
		func() []byte {
			nullElemEmb := make([]*float64, 128)
			one := 1.0
			nullElemEmb[0] = &one
			b, _ := json.Marshal(map[string]any{"embedding": nullElemEmb, "face_thumb": "data:image/jpeg;base64,/9j/4AAQ", "backup_pin": "1234"})
			return b
		}(),
		[]byte(`{not-json`),
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers/101/face", bytes.NewReader(badBody)))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_FACE_PAYLOAD") {
			t.Fatalf("expected 400 INVALID_FACE_PAYLOAD, got %d: %s", rec.Code, rec.Body.String())
		}
	}

	// Unknown worker -> 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers/999/face", bytes.NewReader(noPinPayload)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown worker, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Enroll 101 with backup_pin "1234" and 102 without backup_pin (already has PIN "5678")
	enroll101, _ := json.Marshal(map[string]any{
		"embedding":  unitBasis(128, 0),
		"face_thumb": "data:image/jpeg;base64,/9j/4AAQ",
		"backup_pin": "1234",
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers/101/face", bytes.NewReader(enroll101)))
	if rec.Code != http.StatusOK {
		t.Fatalf("enroll 101 failed: %d %s", rec.Code, rec.Body.String())
	}
	var enrollResp struct {
		Worker    models.WorkerProfile `json:"worker"`
		FaceThumb string               `json:"face_thumb"`
		Workspace struct {
			Workers []models.WorkerProfile `json:"workers"`
		} `json:"workspace"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &enrollResp); err != nil {
		t.Fatal(err)
	}
	if !enrollResp.Worker.HasFace || !enrollResp.Worker.HasPIN || enrollResp.FaceThumb != "data:image/jpeg;base64,/9j/4AAQ" {
		t.Fatalf("unexpected enroll 101 response: %+v", enrollResp)
	}

	enroll102, _ := json.Marshal(map[string]any{
		"embedding": unitBasis(128, 1),
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers/102/face", bytes.NewReader(enroll102)))
	if rec.Code != http.StatusOK {
		t.Fatalf("enroll 102 failed: %d %s", rec.Code, rec.Body.String())
	}

	// 5. Public worker workspace lists has_face & enrolled_face_count without leaking embeddings or face_thumb
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/worker/workspace/"+code, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/worker/workspace failed: %d %s", rec.Code, rec.Body.String())
	}
	pubBody := rec.Body.String()
	if !strings.Contains(pubBody, `"has_face":true`) || !strings.Contains(pubBody, `"enrolled_face_count":2`) {
		t.Fatalf("expected has_face:true and enrolled_face_count:2, got: %s", pubBody)
	}
	if strings.Contains(pubBody, "face_embedding") || strings.Contains(pubBody, "face_thumb") || strings.Contains(pubBody, "/9j/4AAQ") {
		t.Fatalf("public worker workspace leaked biometric data: %s", pubBody)
	}

	// 6. Identify-face invalid payloads / unknown workspace
	nullElemIdentifyEmb := make([]*float64, 128)
	oneVal := 1.0
	nullElemIdentifyEmb[0] = &oneVal
	nullElemIdentifyBody, _ := json.Marshal(map[string]any{"company_code": code, "embedding": nullElemIdentifyEmb})
	for _, badIdentify := range []string{
		`{"company_code":"","embedding":[1,0]}`,
		fmt.Sprintf(`{"company_code":%q,"embedding":[0,0,0]}`, code),
		string(nullElemIdentifyBody),
		`{bad-json`,
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/worker/identify-face", strings.NewReader(badIdentify)))
		if rec.Code != http.StatusBadRequest || (badIdentify == string(nullElemIdentifyBody) && !strings.Contains(rec.Body.String(), "INVALID_FACE_PAYLOAD")) {
			t.Fatalf("expected 400 for bad identify payload %s, got %d: %s", badIdentify, rec.Code, rec.Body.String())
		}
	}
	unknownWSReq, _ := json.Marshal(map[string]any{"company_code": "NOPE-999", "embedding": unitBasis(128, 0)})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/worker/identify-face", bytes.NewReader(unknownWSReq)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown workspace on identify-face, got %d: %s", rec.Code, rec.Body.String())
	}

	// 7. Identify-face matches 101, rejects ambiguous & unknown vectors
	qMatch := make([]float64, 128)
	qMatch[0], qMatch[1] = 0.95, 0.2
	matchBody, _ := json.Marshal(map[string]any{"company_code": code, "embedding": qMatch})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/worker/identify-face", bytes.NewReader(matchBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("identify-face match failed: %d %s", rec.Code, rec.Body.String())
	}
	var idResp struct {
		Matched            bool   `json:"matched"`
		Reason             string `json:"reason"`
		WorkerID           string `json:"worker_id"`
		Name               string `json:"name"`
		HindiName          string `json:"hindi_name"`
		FaceThumb          string `json:"face_thumb"`
		SuggestedPunchType string `json:"suggested_punch_type"`
		HasPIN             bool   `json:"has_pin"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &idResp); err != nil {
		t.Fatal(err)
	}
	if !idResp.Matched || idResp.WorkerID != "101" || idResp.SuggestedPunchType != "IN" || idResp.FaceThumb != "data:image/jpeg;base64,/9j/4AAQ" || !idResp.HasPIN {
		t.Fatalf("unexpected identify-face match response: %+v", idResp)
	}
	if strings.Contains(rec.Body.String(), `"score"`) || strings.Contains(rec.Body.String(), "face_embedding") {
		t.Fatalf("identify-face response leaked score or embedding: %s", rec.Body.String())
	}

	// After recording an IN punch today for 101, identify-face suggests OUT without leaking timestamps
	form := url.Values{
		"company_code": {code},
		"worker_id":    {"101"},
		"punch_type":   {"IN"},
		"latitude":     {"28.5355"},
		"longitude":    {"77.2732"},
		"pin":          {"1234"},
	}
	pReq := httptest.NewRequest(http.MethodPost, "/api/worker/punch", strings.NewReader(form.Encode()))
	pReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, pReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("punch IN failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/worker/identify-face", bytes.NewReader(matchBody)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"suggested_punch_type":"OUT"`) {
		t.Fatalf("expected suggested_punch_type OUT after IN punch, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "recorded_at") || strings.Contains(rec.Body.String(), "date_str") || strings.Contains(rec.Body.String(), "time_str") {
		t.Fatalf("identify-face leaked punch timestamp: %s", rec.Body.String())
	}

	// Ambiguous query -> AMBIGUOUS_MATCH
	qAmb := make([]float64, 128)
	qAmb[0], qAmb[1] = 0.72, 0.69
	ambBody, _ := json.Marshal(map[string]any{"company_code": code, "embedding": qAmb})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/worker/identify-face", bytes.NewReader(ambBody)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"matched":false`) || !strings.Contains(rec.Body.String(), `"AMBIGUOUS_MATCH"`) {
		t.Fatalf("expected AMBIGUOUS_MATCH, got %d: %s", rec.Code, rec.Body.String())
	}

	// Unknown face vector -> NO_MATCH
	noMatchBody, _ := json.Marshal(map[string]any{"company_code": code, "embedding": unitBasis(128, 2)})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/worker/identify-face", bytes.NewReader(noMatchBody)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"matched":false`) || !strings.Contains(rec.Body.String(), `"NO_MATCH"`) {
		t.Fatalf("expected NO_MATCH, got %d: %s", rec.Code, rec.Body.String())
	}

	// 8. Pure helper suggestPunchDirection overnight lookback assertions
	ist := time.FixedZone("IST", 5*3600+30*60)
	now0545 := time.Date(2026, 12, 3, 5, 45, 0, 0, ist)
	now0830 := time.Date(2026, 12, 3, 8, 30, 0, 0, ist)
	todayStr := "2026-12-03"
	yesterdayStr := "2026-12-02"
	shifts := created.Workspace.Shifts

	if got := suggestPunchDirection(now0830, shifts, todayStr, "08:00", "IN"); got != "OUT" {
		t.Fatalf("same-day IN should suggest OUT, got %s", got)
	}
	if got := suggestPunchDirection(now0830, shifts, todayStr, "17:00", "OUT"); got != "IN" {
		t.Fatalf("same-day OUT should suggest IN, got %s", got)
	}
	if got := suggestPunchDirection(now0545, shifts, yesterdayStr, "20:00", "IN"); got != "OUT" {
		t.Fatalf("yesterday 20:00 IN at 05:45 (overnight) should suggest OUT, got %s", got)
	}
	if got := suggestPunchDirection(now0830, shifts, yesterdayStr, "08:30", "IN"); got != "IN" {
		t.Fatalf("yesterday 08:30 IN at 08:30 (forgotten day-shift exit) should suggest IN, got %s", got)
	}
	if got := suggestPunchDirection(now0545, shifts, yesterdayStr, "20:00", "OUT"); got != "IN" {
		t.Fatalf("yesterday 20:00 OUT at 05:45 should suggest IN, got %s", got)
	}

	// 9. DELETE clears 102 face and decrements enrolled_face_count to 1; unknown worker returns 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/workspaces/"+code+"/workers/999/face", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting unknown worker face, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/workspaces/"+code+"/workers/102/face", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE face failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/worker/workspace/"+code, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enrolled_face_count":1`) {
		t.Fatalf("expected enrolled_face_count:1 after DELETE, got %d: %s", rec.Code, rec.Body.String())
	}

	// Clearing 101 as well returns NO_ENROLLED_FACES on identify-face
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/workspaces/"+code+"/workers/101/face", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE face 101 failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/worker/identify-face", bytes.NewReader(matchBody)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"NO_ENROLLED_FACES"`) {
		t.Fatalf("expected NO_ENROLLED_FACES after clearing all faces, got %d: %s", rec.Code, rec.Body.String())
	}

	// 10. AuthRequired=true rejects unauthenticated face enrollment/deletion with 401 and cross-owner with 403
	mockSB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/v1/user" {
			switch r.Header.Get("Authorization") {
			case "Bearer owner-1":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"11111111-1111-1111-1111-111111111111","email":"o1@example.com"}`))
				return
			case "Bearer owner-2":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"22222222-2222-2222-2222-222222222222","email":"o2@example.com"}`))
				return
			}
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer mockSB.Close()

	authSrv := NewServer(ServerConfig{
		BaseDir:      filepath.Join("..", "..", ".."),
		AuthRequired: true,
	}, store.NewJSONFallbackStore(""), supabase.NewClient(mockSB.URL, "anon-key", ""))
	authH := authSrv.Handler()
	for _, ep := range []struct{ method, path string }{
		{http.MethodPost, "/api/workspaces/APEX-882/workers/101/face"},
		{http.MethodDelete, "/api/workspaces/APEX-882/workers/101/face"},
	} {
		rec = httptest.NewRecorder()
		authH.ServeHTTP(rec, httptest.NewRequest(ep.method, ep.path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on %s %s when AuthRequired=true, got %d: %s", ep.method, ep.path, rec.Code, rec.Body.String())
		}
	}

	// Owner 1 creates a private workspace and adds worker; Owner 2 gets 403 on face enrollment/deletion
	cReq := httptest.NewRequest(http.MethodPost, "/api/workspaces", strings.NewReader(`{"company_name":"Owner1 Co"}`))
	cReq.Header.Set("Authorization", "Bearer owner-1")
	rec = httptest.NewRecorder()
	authH.ServeHTTP(rec, cReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner-1 create workspace failed: %d %s", rec.Code, rec.Body.String())
	}
	var o1Created struct {
		Workspace struct {
			CompanyID string `json:"company_id"`
		} `json:"workspace"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &o1Created)
	o1Code := o1Created.Workspace.CompanyID

	wReq := httptest.NewRequest(http.MethodPost, "/api/workspaces/"+o1Code+"/workers", strings.NewReader(`{"worker_id":"101","name":"Worker A"}`))
	wReq.Header.Set("Authorization", "Bearer owner-1")
	rec = httptest.NewRecorder()
	authH.ServeHTTP(rec, wReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner-1 add worker failed: %d %s", rec.Code, rec.Body.String())
	}

	for _, ep := range []struct{ method, path string }{
		{http.MethodPost, "/api/workspaces/" + o1Code + "/workers/101/face"},
		{http.MethodDelete, "/api/workspaces/" + o1Code + "/workers/101/face"},
	} {
		req := httptest.NewRequest(ep.method, ep.path, bytes.NewReader(enroll101))
		req.Header.Set("Authorization", "Bearer owner-2")
		rec = httptest.NewRecorder()
		authH.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for cross-owner %s %s, got %d: %s", ep.method, ep.path, rec.Code, rec.Body.String())
		}
	}
}

func TestWorkerPunchFaceSecurity(t *testing.T) {
	t.Setenv("FACE_MATCH_THRESHOLD", "")
	t.Setenv("FACE_MATCH_MARGIN", "")

	h := newTestHandler(t)

	// 1. Create workspace, add face-enrolled worker 101 (with backup_pin "1234") and unenrolled worker 103
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces", strings.NewReader(`{"company_name":"Face Punch Gate","company_subtext":"Okhla"}`)))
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

	for _, body := range []string{
		`{"worker_id":"101","name":"Ramesh Kumar","hindi_name":"रमेश कुमार","daily_wage":700}`,
		`{"worker_id":"102","name":"Suresh Verma","hindi_name":"सुरेश वर्मा","daily_wage":750,"pin":"5678"}`,
		`{"worker_id":"103","name":"Mohan Das","hindi_name":"मोहन दास","daily_wage":650}`,
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers", strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("add worker failed: %d %s", rec.Code, rec.Body.String())
		}
	}

	enroll101, _ := json.Marshal(map[string]any{
		"embedding":  unitBasis(128, 0),
		"face_thumb": "data:image/jpeg;base64,/9j/4AAQ",
		"backup_pin": "1234",
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers/101/face", bytes.NewReader(enroll101)))
	if rec.Code != http.StatusOK {
		t.Fatalf("enroll 101 failed: %d %s", rec.Code, rec.Body.String())
	}

	enroll102, _ := json.Marshal(map[string]any{
		"embedding": unitBasis(128, 1),
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers/102/face", bytes.NewReader(enroll102)))
	if rec.Code != http.StatusOK {
		t.Fatalf("enroll 102 failed: %d %s", rec.Code, rec.Body.String())
	}

	postFormPunch := func(vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/worker/punch", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	postMultipartPunch := func(fields map[string]string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/worker/punch", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	postJSONPunch := func(rawBody []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/worker/punch", bytes.NewReader(rawBody))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}

	// 2. Direct API bypass (no face_embedding and no/blank pin) on face-enrolled worker 101 -> 401 FACE_REQUIRED
	for _, blankPIN := range []string{"", "   "} {
		form := url.Values{
			"company_code": {code},
			"worker_id":    {"101"},
			"punch_type":   {"IN"},
			"latitude":     {"28.5355"},
			"longitude":    {"77.2732"},
		}
		if blankPIN != "" {
			form.Set("pin", blankPIN)
		}
		rec = postFormPunch(form)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"error":"FACE_REQUIRED"`) {
			t.Fatalf("expected 401 FACE_REQUIRED for pin=%q, got %d: %s", blankPIN, rec.Code, rec.Body.String())
		}
	}
	nullEmbJSON, _ := json.Marshal(map[string]any{
		"company_code":   code,
		"worker_id":      "101",
		"punch_type":     "IN",
		"latitude":       28.5355,
		"longitude":      77.2732,
		"face_embedding": nil,
	})
	rec = postJSONPunch(nullEmbJSON)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"error":"FACE_REQUIRED"`) {
		t.Fatalf("expected 401 FACE_REQUIRED for JSON null face_embedding without PIN, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Wrong pin (no face_embedding) on 101 -> 401 INVALID_PIN
	rec = postFormPunch(url.Values{
		"company_code": {code},
		"worker_id":    {"101"},
		"punch_type":   {"IN"},
		"latitude":     {"28.5355"},
		"longitude":    {"77.2732"},
		"pin":          {"9999"},
	})
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"error":"INVALID_PIN"`) {
		t.Fatalf("expected 401 INVALID_PIN, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Mismatched face_embedding (unitBasis(128, 1)) on 101 -> 401 INVALID_FACE
	wrongEmbBytes, _ := json.Marshal(unitBasis(128, 1))
	rec = postFormPunch(url.Values{
		"company_code":   {code},
		"worker_id":      {"101"},
		"punch_type":     {"IN"},
		"latitude":       {"28.5355"},
		"longitude":      {"77.2732"},
		"face_embedding": {string(wrongEmbBytes)},
	})
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"error":"INVALID_FACE"`) {
		t.Fatalf("expected 401 INVALID_FACE for mismatched form face_embedding, got %d: %s", rec.Code, rec.Body.String())
	}

	// Valid face_embedding supplied for unenrolled worker 103 must also return 401 INVALID_FACE
	validEmb := make([]float64, 128)
	validEmb[0], validEmb[1] = 0.95, 0.2
	unenrolledJSON, _ := json.Marshal(map[string]any{
		"company_code":   code,
		"worker_id":      "103",
		"punch_type":     "IN",
		"latitude":       28.5355,
		"longitude":      77.2732,
		"face_embedding": validEmb,
	})
	rec = postJSONPunch(unenrolledJSON)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"error":"INVALID_FACE"`) {
		t.Fatalf("expected 401 INVALID_FACE for unenrolled worker with face_embedding, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Malformed / wrong-dimension / NaN / zero-vector face_embedding -> 400 INVALID_FACE_PAYLOAD
	zeroEmbBytes, _ := json.Marshal(make([]float64, 128))
	for _, badFormEmb := range []string{
		"not-json",
		"[]",
		"[1,0,0]",
		"[NaN]",
		"null",
		string(zeroEmbBytes),
	} {
		rec = postFormPunch(url.Values{
			"company_code":   {code},
			"worker_id":      {"101"},
			"punch_type":     {"IN"},
			"latitude":       {"28.5355"},
			"longitude":      {"77.2732"},
			"face_embedding": {badFormEmb},
		})
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"INVALID_FACE_PAYLOAD"`) {
			t.Fatalf("expected 400 INVALID_FACE_PAYLOAD for form face_embedding=%s, got %d: %s", badFormEmb, rec.Code, rec.Body.String())
		}
	}
	for _, badJSONEmb := range []any{
		"not-json",
		[]float64{},
		[]float64{1, 0, 0},
		make([]float64, 128),
		func() []*float64 {
			v := make([]*float64, 128)
			one := 1.0
			v[0] = &one
			return v
		}(),
	} {
		payload, _ := json.Marshal(map[string]any{
			"company_code":   code,
			"worker_id":      "101",
			"punch_type":     "IN",
			"latitude":       28.5355,
			"longitude":      77.2732,
			"face_embedding": badJSONEmb,
		})
		rec = postJSONPunch(payload)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"INVALID_FACE_PAYLOAD"`) {
			t.Fatalf("expected 400 INVALID_FACE_PAYLOAD for JSON face_embedding=%v, got %d: %s", badJSONEmb, rec.Code, rec.Body.String())
		}
	}
	rec = postJSONPunch([]byte(`{bad-json`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed top-level JSON, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. Valid face_embedding inside geofence on 101 (multipart FormData + application/json) -> 200, source == "face_gps"
	validEmbBytes, _ := json.Marshal(validEmb)
	rec = postMultipartPunch(map[string]string{
		"company_code":   code,
		"worker_id":      "101",
		"punch_type":     "IN",
		"latitude":       "28.5355",
		"longitude":      "77.2732",
		"face_embedding": string(validEmbBytes),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("valid multipart face punch failed: %d %s", rec.Code, rec.Body.String())
	}
	var punchResp struct {
		Success bool             `json:"success"`
		Record  models.LivePunch `json:"record"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &punchResp); err != nil {
		t.Fatal(err)
	}
	if !punchResp.Success || punchResp.Record.Source != "face_gps" {
		t.Fatalf("expected success=true and record.source=face_gps for multipart face punch, got %+v", punchResp)
	}

	jsonFacePunch, _ := json.Marshal(map[string]any{
		"company_code":   code,
		"worker_id":      "101",
		"punch_type":     "OUT",
		"latitude":       "28.5355",
		"longitude":      "77.2732",
		"face_embedding": validEmb,
	})
	rec = postJSONPunch(jsonFacePunch)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid JSON face punch failed: %d %s", rec.Code, rec.Body.String())
	}
	punchResp = struct {
		Success bool             `json:"success"`
		Record  models.LivePunch `json:"record"`
	}{}
	if err := json.Unmarshal(rec.Body.Bytes(), &punchResp); err != nil {
		t.Fatal(err)
	}
	if !punchResp.Success || punchResp.Record.Source != "face_gps" {
		t.Fatalf("expected success=true and record.source=face_gps for JSON face punch, got %+v", punchResp)
	}

	// Valid face_embedding outside geofence still fails 400 OUTSIDE_GEOFENCE
	outsideJSON, _ := json.Marshal(map[string]any{
		"company_code":   code,
		"worker_id":      "101",
		"punch_type":     "IN",
		"latitude":       28.5500,
		"longitude":      77.2732,
		"face_embedding": validEmb,
	})
	rec = postJSONPunch(outsideJSON)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "OUTSIDE_GEOFENCE") {
		t.Fatalf("expected 400 OUTSIDE_GEOFENCE for outside face punch, got %d: %s", rec.Code, rec.Body.String())
	}

	// 7. Valid backup pin "1234" (without face_embedding) inside geofence on 101 -> 200, source == "qr_gps"
	rec = postFormPunch(url.Values{
		"company_code": {code},
		"worker_id":    {"101"},
		"punch_type":   {"IN"},
		"latitude":     {"28.5355"},
		"longitude":    {"77.2732"},
		"pin":          {"1234"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("valid backup pin punch failed: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &punchResp); err != nil {
		t.Fatal(err)
	}
	if !punchResp.Success || punchResp.Record.Source != "qr_gps" {
		t.Fatalf("expected success=true and record.source=qr_gps for backup PIN punch, got %+v", punchResp)
	}

	// 8. Unenrolled worker 103 (no face, no PIN) still punches cleanly without PIN/face -> 200, source == "qr_gps"
	rec = postFormPunch(url.Values{
		"company_code": {code},
		"worker_id":    {"103"},
		"punch_type":   {"IN"},
		"latitude":     {"28.5355"},
		"longitude":    {"77.2732"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("unenrolled worker 103 punch failed: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &punchResp); err != nil {
		t.Fatal(err)
	}
	if !punchResp.Success || punchResp.Record.Source != "qr_gps" {
		t.Fatalf("expected success=true and record.source=qr_gps for unenrolled worker 103, got %+v", punchResp)
	}

	// 9. With geofence disabled and no GPS coordinates, face punch records "face_no_gps" and QR punch records "qr_no_gps"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/workspaces/"+code+"/rules", strings.NewReader(`{"geofence":{"enabled":false}}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("disable geofence failed: %d %s", rec.Code, rec.Body.String())
	}
	noGpsFaceJSON, _ := json.Marshal(map[string]any{
		"company_code":   code,
		"worker_id":      "101",
		"punch_type":     "OUT",
		"face_embedding": validEmb,
	})
	rec = postJSONPunch(noGpsFaceJSON)
	if rec.Code != http.StatusOK {
		t.Fatalf("face_no_gps punch failed: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &punchResp); err != nil {
		t.Fatal(err)
	}
	if !punchResp.Success || punchResp.Record.Source != "face_no_gps" {
		t.Fatalf("expected record.source=face_no_gps, got %+v", punchResp)
	}

	rec = postFormPunch(url.Values{
		"company_code": {code},
		"worker_id":    {"103"},
		"punch_type":   {"OUT"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("qr_no_gps punch failed: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &punchResp); err != nil {
		t.Fatal(err)
	}
	if !punchResp.Success || punchResp.Record.Source != "qr_no_gps" {
		t.Fatalf("expected record.source=qr_no_gps, got %+v", punchResp)
	}
}

func TestDeleteWorker(t *testing.T) {
	h := newTestHandler(t)

	// Create workspace
	createReq := httptest.NewRequest(http.MethodPost, "/api/workspaces", strings.NewReader(`{"company_name":"Test Co","company_subtext":"Delhi"}`))
	rec := httptest.NewRecorder()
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

	// Add two workers
	for _, body := range []string{
		`{"worker_id":"101","name":"Ramesh","daily_wage":700,"pin":"1234"}`,
		`{"worker_id":"102","name":"Suresh","daily_wage":750}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/workspaces/"+code+"/workers", strings.NewReader(body))
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("add worker failed: %d %s", rec.Code, rec.Body.String())
		}
	}

	// Delete worker 101
	delReq := httptest.NewRequest(http.MethodDelete, "/api/workspaces/"+code+"/workers/101", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, delReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete worker failed: %d %s", rec.Code, rec.Body.String())
	}
	var delResp struct {
		Deleted   string `json:"deleted"`
		Workspace struct {
			Workers []models.WorkerProfile `json:"workers"`
		} `json:"workspace"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &delResp); err != nil {
		t.Fatal(err)
	}
	if delResp.Deleted != "101" {
		t.Fatalf("expected deleted=101, got %q", delResp.Deleted)
	}
	if len(delResp.Workspace.Workers) != 1 || delResp.Workspace.Workers[0].WorkerID != "102" {
		t.Fatalf("expected only worker 102 remaining, got %+v", delResp.Workspace.Workers)
	}

	// Deleting again should return 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/workspaces/"+code+"/workers/101", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on deleting missing worker, got %d: %s", rec.Code, rec.Body.String())
	}

	// Deleting from unknown workspace should return 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/workspaces/NOPE-999/workers/102", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on unknown workspace, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAuthRefreshAndGoogleOAuth(t *testing.T) {
	// 1. Unconfigured Supabase should return 503 for refresh and google OAuth
	unconfigured := newTestHandler(t)
	rec := httptest.NewRecorder()
	unconfigured.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/refresh", strings.NewReader(`{"refresh_token":"rt-1"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when supabase unconfigured on refresh, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	unconfigured.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/auth/google", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when supabase unconfigured on google OAuth, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Configured Supabase mock
	sbMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/v1/token" && r.URL.Query().Get("grant_type") == "refresh_token" {
			var payload map[string]string
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload["refresh_token"] == "valid-rt" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"access_token":"new-at","refresh_token":"new-rt","user":{"id":"u1","email":"owner@haaziri.in"}}`))
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Invalid Refresh Token"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer sbMock.Close()

	tmp := t.TempDir()
	st := store.NewJSONFallbackStore(filepath.Join(tmp, "workspaces.json"))
	srv := NewServer(ServerConfig{
		BaseDir: filepath.Join("..", "..", ".."),
	}, st, supabase.NewClient(sbMock.URL, "anon-key", ""))
	h := srv.Handler()

	// Empty refresh_token -> 400
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/refresh", strings.NewReader(`{"refresh_token":"  "}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty refresh_token, got %d: %s", rec.Code, rec.Body.String())
	}

	// Valid refresh_token -> 200
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/refresh", strings.NewReader(`{"refresh_token":"valid-rt"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid refresh_token, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"access_token":"new-at"`) || !strings.Contains(rec.Body.String(), `"refresh_token":"new-rt"`) {
		t.Fatalf("unexpected refresh response: %s", rec.Body.String())
	}

	// Invalid refresh_token -> 401
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/refresh", strings.NewReader(`{"refresh_token":"bad-rt"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for invalid refresh_token, got %d: %s", rec.Code, rec.Body.String())
	}

	// Google OAuth redirect with X-Forwarded-Proto
	req := httptest.NewRequest(http.MethodGet, "/api/auth/google", nil)
	req.Host = "haaziri.example.com"
	req.Header.Set("X-Forwarded-Proto", "https")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302 from /api/auth/google, got %d: %s", rec.Code, rec.Body.String())
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Path != "/auth/v1/authorize" || loc.Query().Get("provider") != "google" {
		t.Fatalf("unexpected authorize location: %s", loc.String())
	}
	if loc.Query().Get("redirect_to") != "https://haaziri.example.com/dashboard.html" {
		t.Fatalf("unexpected redirect_to: %q", loc.Query().Get("redirect_to"))
	}

	// Open-redirect protection: external redirect_to must be ignored
	reqEvil := httptest.NewRequest(http.MethodGet, "/api/auth/google?redirect_to=https://evil.com/phish", nil)
	reqEvil.Host = "haaziri.example.com"
	reqEvil.Header.Set("X-Forwarded-Proto", "https")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqEvil)
	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", rec.Code)
	}
	locEvil, _ := url.Parse(rec.Header().Get("Location"))
	if locEvil.Query().Get("redirect_to") != "https://haaziri.example.com/dashboard.html" {
		t.Fatalf("open redirect not blocked: %q", locEvil.Query().Get("redirect_to"))
	}
}

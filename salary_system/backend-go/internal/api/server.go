package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"haaziri/salary_system/backend-go/internal/calculator"
	"haaziri/salary_system/backend-go/internal/faceutil"
	"haaziri/salary_system/backend-go/internal/models"
	"haaziri/salary_system/backend-go/internal/notifier"
	"haaziri/salary_system/backend-go/internal/parser"
	"haaziri/salary_system/backend-go/internal/pdfgen"
	"haaziri/salary_system/backend-go/internal/qr"
	"haaziri/salary_system/backend-go/internal/store"
	"haaziri/salary_system/backend-go/internal/supabase"
)

// ServerConfig configures paths, auth enforcement, and Supabase integration.
type ServerConfig struct {
	BaseDir      string // Root of salary_system/ (contains static/, assets/, output/)
	EnvFilePath  string // Path to backend-go/.env
	AuthRequired bool
	EmbeddedFS   fs.FS
}

// Server serves the Haaziri frontend and Go JSON/PDF APIs.
type Server struct {
	cfg          ServerConfig
	mu           sync.RWMutex
	store        store.Store
	supabase     *supabase.Client
	notifier     *notifier.Service
	vapidKeys    *models.VAPIDKeys
	voiceLimiter *voiceRateLimiter
}

// NewServer constructs an HTTP server handler wrapping Store and Supabase client.
func NewServer(cfg ServerConfig, st store.Store, sb *supabase.Client) *Server {
	return &Server{
		cfg:          cfg,
		store:        st,
		supabase:     sb,
		notifier:     notifier.NewService(),
		voiceLimiter: newVoiceRateLimiter(),
	}
}

// SetNotifier overrides the notification delivery service (useful in tests).
func (s *Server) SetNotifier(n *notifier.Service) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n != nil {
		s.notifier = n
	}
}

func (s *Server) getNotifier() *notifier.Service {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.notifier
}

func (s *Server) getStore() store.Store {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.store
}

func (s *Server) setStore(st store.Store, sb *supabase.Client) {
	s.mu.Lock()
	old := s.store
	s.store = st
	s.vapidKeys = nil
	if sb != nil {
		s.supabase = sb
	}
	s.mu.Unlock()
	if old != nil && old != st {
		old.Close()
	}
}

func (s *Server) getSupabase() *supabase.Client {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.supabase
}

// Handler returns the root http.Handler with CORS and all routes registered.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Static HTML pages
	mux.HandleFunc("GET /", s.handleLanding)
	mux.HandleFunc("GET /landing.html", s.handleLanding)
	mux.HandleFunc("GET /dashboard", s.handleDashboard)
	mux.HandleFunc("GET /dashboard.html", s.handleDashboard)
	mux.HandleFunc("GET /index.html", s.handleDashboard)
	mux.HandleFunc("GET /worker", s.handleWorker)
	mux.HandleFunc("GET /worker.html", s.handleWorker)
	mux.HandleFunc("GET /worker_voice.js", s.handleWorkerVoiceJS)
	mux.HandleFunc("GET /haaziri.css", s.handleStylesheet)

	// Local setup helper & health check
	mux.HandleFunc("GET /setup", s.handleSetupPage)
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/setup/status", s.handleSetupStatus)
	mux.HandleFunc("POST /api/setup/connect", s.handleSetupConnect)

	// Static assets & vendor scripts (disk first, embedded FS fallback for Vercel)
	mux.Handle("GET /vendor/", s.vendorHandler())
	mux.HandleFunc("GET /assets/{filename}", s.handleAsset)
	mux.HandleFunc("GET /favicon.ico", s.handleRootAsset("favicon.ico"))
	mux.HandleFunc("GET /favicon.svg", s.handleRootAsset("favicon.svg"))
	mux.HandleFunc("GET /apple-touch-icon.png", s.handleRootAsset("apple-touch-icon.png"))
	mux.HandleFunc("GET /sw.js", s.handleServiceWorker)
	mux.HandleFunc("GET /manifest.webmanifest", s.handleManifest)

	// Auth APIs (Supabase Auth)
	mux.HandleFunc("GET /api/auth/config", s.handleAuthConfig)
	mux.HandleFunc("POST /api/auth/signup", s.handleAuthSignUp)
	mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/refresh", s.handleAuthRefresh)
	mux.HandleFunc("GET /api/auth/google", s.handleAuthGoogle)
	mux.HandleFunc("GET /api/auth/me", s.handleAuthMe)

	// Multi-Tenant Workspace APIs
	mux.HandleFunc("GET /api/workspaces", s.handleListWorkspaces)
	mux.HandleFunc("POST /api/workspaces", s.handleCreateWorkspace)
	mux.HandleFunc("GET /api/workspaces/{code}", s.handleGetWorkspace)
	mux.HandleFunc("DELETE /api/workspaces/{code}", s.handleDeleteWorkspace)
	mux.HandleFunc("DELETE /api/workspaces/{code}/punches", s.handleDeletePunches)
	mux.HandleFunc("PUT /api/workspaces/{code}/rules", s.handleUpdateRules)
	mux.HandleFunc("POST /api/workspaces/{code}/workers", s.handleAddWorker)
	mux.HandleFunc("DELETE /api/workspaces/{code}/workers/{workerId}", s.handleDeleteWorker)
	mux.HandleFunc("POST /api/workspaces/{code}/workers/{workerId}/face", s.handleEnrollWorkerFace)
	mux.HandleFunc("DELETE /api/workspaces/{code}/workers/{workerId}/face", s.handleClearWorkerFace)
	mux.HandleFunc("GET /api/workspaces/{code}/qr.svg", s.handleWorkspaceQR)
	mux.HandleFunc("POST /api/upload-logo", s.handleUploadLogo)

	// Owner Notification & Web Push APIs
	mux.HandleFunc("GET /api/workspaces/{code}/notifications", s.handleListNotifications)
	mux.HandleFunc("POST /api/workspaces/{code}/notifications/read", s.handleMarkNotificationsRead)
	mux.HandleFunc("POST /api/workspaces/{code}/notifications/test", s.handleTestNotification)
	mux.HandleFunc("POST /api/workspaces/{code}/push-subscriptions", s.handleSavePushSubscription)
	mux.HandleFunc("DELETE /api/workspaces/{code}/push-subscriptions", s.handleDeletePushSubscription)

	// Worker Punch & Attendance Batch APIs
	mux.HandleFunc("GET /api/worker/workspace/{code}", s.handleGetWorkerWorkspace)
	mux.HandleFunc("POST /api/worker/identify-face", s.handleWorkerIdentifyFace)
	mux.HandleFunc("POST /api/worker/voice-transcribe", s.handleWorkerVoiceTranscribe)
	mux.HandleFunc("POST /api/worker/punch", s.handleWorkerPunch)
	mux.HandleFunc("GET /api/worker/attendance", s.handleWorkerHistoryForbidden)
	mux.HandleFunc("GET /api/worker/attendance/{rest...}", s.handleWorkerHistoryForbidden)
	mux.HandleFunc("GET /api/worker/history", s.handleWorkerHistoryForbidden)
	mux.HandleFunc("GET /api/worker/history/{rest...}", s.handleWorkerHistoryForbidden)
	mux.HandleFunc("GET /api/worker/punches", s.handleWorkerHistoryForbidden)
	mux.HandleFunc("GET /api/worker/punches/{rest...}", s.handleWorkerHistoryForbidden)
	mux.HandleFunc("POST /api/parse-upload", s.handleParseUpload)
	mux.HandleFunc("POST /api/calculate-batch", s.handleCalculateBatch)
	mux.HandleFunc("POST /api/generate-pdf", s.handleGeneratePDF)

	return corsMiddleware(mux)
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func istNow() time.Time {
	if loc, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return time.Now().In(loc)
	}
	return time.Now().In(time.FixedZone("IST", 5*3600+30*60))
}

func (s *Server) vendorHandler() http.Handler {
	if s.cfg.BaseDir != "" {
		dir := filepath.Join(s.cfg.BaseDir, "static", "vendor")
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return http.StripPrefix("/vendor/", http.FileServer(http.Dir(dir)))
		}
	}
	if s.cfg.EmbeddedFS != nil {
		if sub, err := fs.Sub(s.cfg.EmbeddedFS, "static/vendor"); err == nil {
			return http.StripPrefix("/vendor/", http.FileServer(http.FS(sub)))
		}
	}
	return http.NotFoundHandler()
}

func (s *Server) readStaticFile(filename string) ([]byte, error) {
	if s.cfg.BaseDir != "" {
		p := filepath.Join(s.cfg.BaseDir, "static", filename)
		if data, err := os.ReadFile(p); err == nil {
			return data, nil
		}
	}
	if s.cfg.EmbeddedFS != nil {
		return fs.ReadFile(s.cfg.EmbeddedFS, "static/"+filename)
	}
	return nil, os.ErrNotExist
}

func (s *Server) serveHTML(w http.ResponseWriter, filename string) {
	data, err := s.readStaticFile(filename)
	if err != nil {
		http.Error(w, filename+" not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *Server) handleServiceWorker(w http.ResponseWriter, r *http.Request) {
	data, err := s.readStaticFile("sw.js")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Service-Worker-Allowed", "/")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request) {
	data, err := s.readStaticFile("manifest.webmanifest")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *Server) handleLanding(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/landing.html" {
		http.NotFound(w, r)
		return
	}
	s.serveHTML(w, "landing.html")
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	s.serveHTML(w, "dashboard.html")
}

func (s *Server) handleWorker(w http.ResponseWriter, r *http.Request) {
	s.serveHTML(w, "worker.html")
}

func (s *Server) handleStylesheet(w http.ResponseWriter, r *http.Request) {
	data, err := s.readStaticFile("haaziri.css")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *Server) handleSetupPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(setupHTML))
}

func contentTypeForAsset(name string, data []byte) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".svg":
		return "image/svg+xml; charset=utf-8"
	case ".ico":
		return "image/x-icon"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	}
	if ct := mime.TypeByExtension(filepath.Ext(name)); ct != "" {
		return ct
	}
	if len(data) > 0 {
		return http.DetectContentType(data)
	}
	return ""
}

func (s *Server) serveAssetFile(w http.ResponseWriter, r *http.Request, name string, allowSupabase bool) {
	if s.cfg.BaseDir != "" {
		localPath := filepath.Join(s.cfg.BaseDir, "assets", name)
		if _, err := os.Stat(localPath); err == nil {
			if ct := contentTypeForAsset(name, nil); ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			http.ServeFile(w, r, localPath)
			return
		}
	}
	if s.cfg.EmbeddedFS != nil {
		if data, err := fs.ReadFile(s.cfg.EmbeddedFS, "assets/"+name); err == nil {
			w.Header().Set("Content-Type", contentTypeForAsset(name, data))
			_, _ = w.Write(data)
			return
		}
	}
	if allowSupabase {
		sb := s.getSupabase()
		if sb != nil && sb.BaseURL != "" {
			http.Redirect(w, r, sb.PublicLogoURL(name), http.StatusFound)
			return
		}
	}
	http.NotFound(w, r)
}

func (s *Server) handleRootAsset(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.serveAssetFile(w, r, name, false)
	}
}

func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.PathValue("filename"))
	if name == "" || name == "." || name == ".." {
		http.NotFound(w, r)
		return
	}
	s.serveAssetFile(w, r, name, true)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	sb := s.getSupabase()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":              "ok",
		"runtime":             "go",
		"database_mode":       st.Mode(),
		"supabase_configured": sb != nil && sb.IsConfigured(),
		"storage_configured":  sb != nil && sb.HasSecretKey(),
	})
}

func isLoopbackRequest(r *http.Request) bool {
	host := strings.ToLower(r.Host)
	return strings.HasPrefix(host, "127.0.0.1") || strings.HasPrefix(host, "localhost")
}

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	sb := s.getSupabase()
	sbURL := ""
	if sb != nil {
		sbURL = sb.BaseURL
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"database_connected": st.Mode() == "supabase_postgres",
		"supabase_url":       sbURL,
		"storage_ready":      sb != nil && sb.HasSecretKey(),
	})
}

func (s *Server) handleSetupConnect(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Setup endpoint is only available on localhost."})
		return
	}
	var body struct {
		SupabaseURL string `json:"supabase_url"`
		DatabaseURL string `json:"database_url"`
		SecretKey   string `json:"secret_key"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON payload."})
		return
	}
	dbURL := strings.TrimSpace(body.DatabaseURL)
	if dbURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "DATABASE_URL is required."})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	pgStore, err := store.NewPostgresStore(ctx, dbURL)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("Connection failed: %v", err)})
		return
	}

	curSB := s.getSupabase()
	sbURL := strings.TrimSpace(body.SupabaseURL)
	anonKey := ""
	secretKey := strings.TrimSpace(body.SecretKey)
	if curSB != nil {
		if sbURL == "" {
			sbURL = curSB.BaseURL
		}
		anonKey = curSB.AnonKey
		if secretKey == "" {
			secretKey = curSB.SecretKey
		}
	}
	newSB := supabase.NewClient(sbURL, anonKey, secretKey)
	s.setStore(pgStore, newSB)

	if s.cfg.EnvFilePath != "" {
		envContent := fmt.Sprintf(
			"PORT=%s\nDATABASE_URL=%s\nSUPABASE_URL=%s\nSUPABASE_ANON_KEY=%s\nSUPABASE_SECRET_KEY=%s\nAUTH_REQUIRED=%t\n",
			"8000", dbURL, sbURL, anonKey, secretKey, s.cfg.AuthRequired,
		)
		_ = os.WriteFile(s.cfg.EnvFilePath, []byte(envContent), 0o600)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success":       true,
		"database_mode": pgStore.Mode(),
	})
}

// ----------------------------------------------------------------------
// Auth Handlers (Supabase Auth)
// ----------------------------------------------------------------------

func (s *Server) currentUser(r *http.Request) (*supabase.AuthUser, error) {
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
		return nil, fmt.Errorf("missing bearer token")
	}
	token := strings.TrimSpace(authHdr[7:])
	sb := s.getSupabase()
	if sb == nil || !sb.IsConfigured() {
		return nil, fmt.Errorf("supabase auth not configured")
	}
	return sb.GetUser(r.Context(), token)
}

func (s *Server) requireOwnerIfEnabled(w http.ResponseWriter, r *http.Request) (*supabase.AuthUser, bool) {
	u, err := s.currentUser(r)
	if s.cfg.AuthRequired && err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Owner authentication required."})
		return nil, false
	}
	return u, true
}

func (s *Server) handleAuthConfig(w http.ResponseWriter, r *http.Request) {
	sb := s.getSupabase()
	writeJSON(w, http.StatusOK, map[string]any{
		"auth_required":       s.cfg.AuthRequired,
		"supabase_configured": sb != nil && sb.IsConfigured(),
	})
}

func (s *Server) loadAuthorizedWorkspace(w http.ResponseWriter, r *http.Request, code string) (*models.Workspace, *supabase.AuthUser, bool) {
	user, authErr := s.currentUser(r)
	if s.cfg.AuthRequired && (authErr != nil || user == nil) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Owner authentication required."})
		return nil, nil, false
	}

	ws, err := s.getStore().GetWorkspace(r.Context(), code)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": fmt.Sprintf("Workspace '%s' not found.", code)})
		return nil, nil, false
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return nil, nil, false
	}

	if ws.OwnerID != "" {
		if authErr != nil || user == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Please sign in to access this private company workspace."})
			return nil, nil, false
		}
		if user.ID != ws.OwnerID {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "You do not have access to this workspace."})
			return nil, nil, false
		}
	} else if user != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Sample workspace is not available for signed-in accounts. Please create or select your own company workspace."})
		return nil, nil, false
	}
	return ws, user, true
}

func (s *Server) handleAuthSignUp(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON"})
		return
	}
	sb := s.getSupabase()
	if sb == nil || !sb.IsConfigured() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Supabase is not configured."})
		return
	}
	resp, err := sb.SignUp(r.Context(), body.Email, body.Password)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON"})
		return
	}
	sb := s.getSupabase()
	if sb == nil || !sb.IsConfigured() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Supabase is not configured."})
		return
	}
	resp, err := sb.SignIn(r.Context(), body.Email, body.Password)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	u, err := s.currentUser(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

func (s *Server) handleAuthRefresh(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON"})
		return
	}
	sb := s.getSupabase()
	if sb == nil || !sb.IsConfigured() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Supabase is not configured."})
		return
	}
	if strings.TrimSpace(body.RefreshToken) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "refresh_token is required."})
		return
	}
	resp, err := sb.RefreshSession(r.Context(), body.RefreshToken)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAuthGoogle(w http.ResponseWriter, r *http.Request) {
	sb := s.getSupabase()
	if sb == nil || !sb.IsConfigured() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Supabase is not configured."})
		return
	}
	scheme := "http"
	if proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))); proto == "https" || proto == "http" {
		scheme = proto
	} else if r.TLS != nil {
		scheme = "https"
	}
	targetPath := "/dashboard.html"
	if next := strings.TrimSpace(r.URL.Query().Get("redirect_to")); strings.HasPrefix(next, "/") && !strings.HasPrefix(next, "//") {
		targetPath = next
	}
	redirectTo := fmt.Sprintf("%s://%s%s", scheme, r.Host, targetPath)
	authURL, err := sb.GoogleAuthURL(redirectTo)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": err.Error()})
		return
	}
	http.Redirect(w, r, authURL, http.StatusFound)
}

// ----------------------------------------------------------------------
// Workspace Handlers
// ----------------------------------------------------------------------

func (s *Server) handleListWorkspaces(w http.ResponseWriter, r *http.Request) {
	user, authErr := s.currentUser(r)
	if s.cfg.AuthRequired && (authErr != nil || user == nil) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Owner authentication required."})
		return
	}
	ownerID := ""
	if user != nil {
		ownerID = user.ID
	}
	list, err := s.getStore().ListWorkspacesSummary(r.Context(), ownerID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspaces": list})
}

func (s *Server) handleCreateWorkspace(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireOwnerIfEnabled(w, r)
	if !ok {
		return
	}
	var payload struct {
		CompanyName    string `json:"company_name"`
		CompanySubtext string `json:"company_subtext"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body."})
		return
	}
	name := strings.TrimSpace(payload.CompanyName)
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Company name is required."})
		return
	}
	ownerID, ownerEmail := "", ""
	if user != nil {
		ownerID = user.ID
		ownerEmail = user.Email
	}
	ws, err := s.getStore().CreateWorkspace(r.Context(), name, payload.CompanySubtext, ownerID, ownerEmail)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspace": sanitizeWorkspace(ws)})
}

func (s *Server) handleGetWorkspace(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	ws, _, ok := s.loadAuthorizedWorkspace(w, r, code)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspace": sanitizeWorkspace(ws)})
}

func (s *Server) handleDeleteWorkspace(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	ws, _, ok := s.loadAuthorizedWorkspace(w, r, code)
	if !ok {
		return
	}
	st := s.getStore()
	if err := st.DeleteWorkspace(r.Context(), ws.CompanyID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": fmt.Sprintf("Workspace '%s' deleted successfully.", ws.CompanyID),
	})
}

func (s *Server) handleDeletePunches(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	ws, _, ok := s.loadAuthorizedWorkspace(w, r, code)
	if !ok {
		return
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body)
	}
	st := s.getStore()
	count, err := st.DeletePunches(r.Context(), ws.CompanyID, body.IDs)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":       true,
		"deleted_count": count,
		"message":       fmt.Sprintf("%d punch record(s) removed.", count),
	})
}

func (s *Server) handleGetWorkerWorkspace(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	ws, err := s.getStore().GetWorkspace(r.Context(), code)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": fmt.Sprintf("Workspace '%s' not found.", code)})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	publicWorkers := make([]map[string]any, 0, len(ws.Workers))
	enrolledFaceCount := 0
	for _, wk := range ws.Workers {
		if wk.HasFace {
			enrolledFaceCount++
		}
		publicWorkers = append(publicWorkers, map[string]any{
			"worker_id":  wk.WorkerID,
			"name":       wk.Name,
			"hindi_name": wk.HindiName,
			"has_pin":    wk.HasPIN,
			"has_face":   wk.HasFace,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace": map[string]any{
			"company_id":          ws.CompanyID,
			"company_name":        ws.CompanyName,
			"geofence":            ws.Geofence,
			"workers":             publicWorkers,
			"enrolled_face_count": enrolledFaceCount,
			"voice_stt_enabled":   voiceSTTProviderConfigured(),
		},
	})
}

func validateGeofencePatch(patch map[string]any) error {
	if len(patch) == 0 {
		return nil
	}
	if v, exists := patch["enabled"]; exists {
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("geofence.enabled must be a boolean")
		}
	}
	var hasLat, hasLng bool
	var latVal, lngVal float64
	if v, exists := patch["latitude"]; exists {
		f, ok := v.(float64)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f < -90 || f > 90 {
			return fmt.Errorf("geofence.latitude must be a valid number between -90 and 90")
		}
		hasLat = true
		latVal = f
	}
	if v, exists := patch["longitude"]; exists {
		f, ok := v.(float64)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f < -180 || f > 180 {
			return fmt.Errorf("geofence.longitude must be a valid number between -180 and 180")
		}
		hasLng = true
		lngVal = f
	}
	if hasLat && hasLng && latVal == 0 && lngVal == 0 {
		return fmt.Errorf("factory coordinates cannot be (0, 0)")
	}
	if v, exists := patch["radius_meters"]; exists {
		f, ok := v.(float64)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f < 10 || f > 50000 {
			return fmt.Errorf("geofence.radius_meters must be between 10 and 50000 meters")
		}
		patch["radius_meters"] = int(math.Round(f))
	}
	return nil
}

func (s *Server) handleUpdateRules(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if _, _, ok := s.loadAuthorizedWorkspace(w, r, code); !ok {
		return
	}
	var payload store.UpdateWorkspacePayload
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON payload."})
		return
	}
	if err := validateGeofencePatch(payload.Geofence); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	ws, err := s.getStore().UpdateWorkspaceConfig(r.Context(), code, payload)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": fmt.Sprintf("Workspace '%s' not found.", code)})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspace": sanitizeWorkspace(ws)})
}

func (s *Server) handleAddWorker(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if _, _, ok := s.loadAuthorizedWorkspace(w, r, code); !ok {
		return
	}
	var input store.WorkerInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON payload."})
		return
	}
	if strings.TrimSpace(input.WorkerID) == "" || strings.TrimSpace(input.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Worker ID and name are required."})
		return
	}
	worker, err := s.getStore().UpsertWorker(r.Context(), code, input)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": fmt.Sprintf("Workspace '%s' not found.", code)})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	ws, _ := s.getStore().GetWorkspace(r.Context(), code)
	writeJSON(w, http.StatusOK, map[string]any{"worker": worker, "workspace": sanitizeWorkspace(ws)})
}

func (s *Server) reloadSanitizedWorkspace(ctx context.Context, st store.Store, code string, fallback *models.Workspace) *models.Workspace {
	updatedWS, err := st.GetWorkspace(ctx, code)
	if err != nil || updatedWS == nil {
		updatedWS = fallback
	}
	return sanitizeWorkspace(updatedWS)
}

func (s *Server) handleEnrollWorkerFace(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	workerID := r.PathValue("workerId")
	ws, _, ok := s.loadAuthorizedWorkspace(w, r, code)
	if !ok {
		return
	}
	if r.Body == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "INVALID_FACE_PAYLOAD",
			"message": "Request body is required.",
		})
		return
	}
	var body struct {
		Embedding []*float64 `json:"embedding"`
		FaceThumb string     `json:"face_thumb"`
		BackupPIN string     `json:"backup_pin"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "INVALID_FACE_PAYLOAD",
			"message": "Invalid JSON payload.",
		})
		return
	}
	emb, err := parseEmbeddingSlice(body.Embedding)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "INVALID_FACE_PAYLOAD",
			"message": err.Error(),
		})
		return
	}

	st := s.getStore()
	updatedProfile, err := st.SetWorkerFace(r.Context(), ws.CompanyID, workerID, emb, body.FaceThumb, body.BackupPIN)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeJSON(w, http.StatusNotFound, map[string]any{
				"error":   "NOT_FOUND",
				"message": fmt.Sprintf("Worker '%s' not found.", workerID),
			})
		case errors.Is(err, store.ErrBackupPINRequired):
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error":   "BACKUP_PIN_REQUIRED",
				"message": "A 4-6 digit backup PIN is required for workers without an existing PIN.",
			})
		case errors.Is(err, store.ErrInvalidBackupPIN):
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error":   "INVALID_BACKUP_PIN",
				"message": "Backup PIN must be 4 to 6 numeric digits.",
			})
		case errors.Is(err, store.ErrInvalidFacePayload):
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error":   "INVALID_FACE_PAYLOAD",
				"message": err.Error(),
			})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"worker":     updatedProfile,
		"face_thumb": updatedProfile.FaceThumb,
		"workspace":  s.reloadSanitizedWorkspace(r.Context(), st, ws.CompanyID, ws),
	})
}

func (s *Server) handleClearWorkerFace(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	workerID := r.PathValue("workerId")
	ws, _, ok := s.loadAuthorizedWorkspace(w, r, code)
	if !ok {
		return
	}

	st := s.getStore()
	updatedProfile, err := st.ClearWorkerFace(r.Context(), ws.CompanyID, workerID)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "NOT_FOUND",
			"message": fmt.Sprintf("Worker '%s' not found.", workerID),
		})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"worker":    updatedProfile,
		"workspace": s.reloadSanitizedWorkspace(r.Context(), st, ws.CompanyID, ws),
	})
}

func (s *Server) handleDeleteWorker(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	workerID := strings.TrimSpace(r.PathValue("workerId"))
	if _, _, ok := s.loadAuthorizedWorkspace(w, r, code); !ok {
		return
	}
	if workerID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Worker ID is required."})
		return
	}
	err := s.getStore().DeleteWorker(r.Context(), code, workerID)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": fmt.Sprintf("Worker '%s' not found.", workerID)})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	ws, _ := s.getStore().GetWorkspace(r.Context(), code)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": workerID, "workspace": sanitizeWorkspace(ws)})
}

func (s *Server) handleWorkspaceQR(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	ws, err := s.getStore().GetWorkspace(r.Context(), code)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "Workspace not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	targetURL := fmt.Sprintf("%s://%s/worker?code=%s", scheme, r.Host, ws.CompanyID)
	svg, err := qr.GenerateSVG(targetURL)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	_, _ = w.Write(svg)
}

func sanitizeCompanyCode(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(raw) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "COMPANY"
	}
	return b.String()
}

func (s *Server) handleUploadLogo(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid multipart form"})
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "File is required"})
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, 10<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Failed to read file"})
		return
	}

	ext := strings.ToLower(filepath.Ext(hdr.Filename))
	if ext == "" {
		ext = ".png"
	}
	rawCode := strings.TrimSpace(r.FormValue("company_code"))
	if rawCode == "" {
		if u, err := s.currentUser(r); (err == nil && u != nil) || s.cfg.AuthRequired {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Company workspace code is required."})
			return
		}
		rawCode = "APEX-882"
	}
	code := sanitizeCompanyCode(rawCode)
	if _, _, ok := s.loadAuthorizedWorkspace(w, r, code); !ok {
		return
	}
	destFilename := fmt.Sprintf("logo_%s%s", code, ext)

	var publicURL string
	sb := s.getSupabase()
	if sb != nil && sb.HasSecretKey() {
		ct := http.DetectContentType(data)
		if u, err := sb.UploadLogo(r.Context(), destFilename, data, ct); err == nil {
			publicURL = u
		}
	}

	// Save locally as well for fast local preview
	assetsDir := filepath.Join(s.cfg.BaseDir, "assets")
	_ = os.MkdirAll(assetsDir, 0o755)
	_ = os.WriteFile(filepath.Join(assetsDir, destFilename), data, 0o644)

	if publicURL == "" {
		publicURL = fmt.Sprintf("/assets/%s?t=%d", destFilename, time.Now().Unix())
	}

	_, _ = s.getStore().UpdateWorkspaceConfig(r.Context(), code, store.UpdateWorkspacePayload{
		LogoFilename: &destFilename,
		LogoURL:      &publicURL,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"success":  true,
		"filename": destFilename,
		"url":      publicURL,
	})
}

// ----------------------------------------------------------------------
// Worker Self-Punch Portal Endpoint (Geofence + Optional PIN + Postgres)
// ----------------------------------------------------------------------

func haversineMeters(lat1, lng1, lat2, lng2 float64) float64 {
	const rEarth = 6371000.0
	phi1 := lat1 * math.Pi / 180.0
	phi2 := lat2 * math.Pi / 180.0
	dPhi := (lat2 - lat1) * math.Pi / 180.0
	dLam := (lng2 - lng1) * math.Pi / 180.0
	a := math.Sin(dPhi/2)*math.Sin(dPhi/2) + math.Cos(phi1)*math.Cos(phi2)*math.Sin(dLam/2)*math.Sin(dLam/2)
	if a < 0 {
		a = 0
	} else if a > 1 {
		a = 1
	}
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
	return math.Round(rEarth*c*10) / 10
}

// geodesicMeters computes the WGS-84 ellipsoidal distance in meters using Vincenty's inverse formula,
// falling back to spherical haversine only for near-antipodal non-convergence.
func geodesicMeters(lat1, lng1, lat2, lng2 float64) float64 {
	if lat1 == lat2 && lng1 == lng2 {
		return 0
	}
	const (
		a = 6378137.0
		f = 1.0 / 298.257223563
		b = (1.0 - f) * a
	)
	phi1 := lat1 * math.Pi / 180.0
	phi2 := lat2 * math.Pi / 180.0
	L := (lng2 - lng1) * math.Pi / 180.0
	for L > math.Pi {
		L -= 2 * math.Pi
	}
	for L < -math.Pi {
		L += 2 * math.Pi
	}

	u1 := math.Atan((1.0 - f) * math.Tan(phi1))
	u2 := math.Atan((1.0 - f) * math.Tan(phi2))
	sinU1, cosU1 := math.Sin(u1), math.Cos(u1)
	sinU2, cosU2 := math.Sin(u2), math.Cos(u2)

	lambda := L
	var sinLambda, cosLambda, sinSigma, cosSigma, sigma, sinAlpha, cosSqAlpha, cos2SigmaM float64
	converged := false
	for i := 0; i < 200; i++ {
		sinLambda = math.Sin(lambda)
		cosLambda = math.Cos(lambda)
		t1 := cosU2 * sinLambda
		t2 := cosU1*sinU2 - sinU1*cosU2*cosLambda
		sinSigma = math.Sqrt(t1*t1 + t2*t2)
		if sinSigma == 0 {
			return 0
		}
		cosSigma = sinU1*sinU2 + cosU1*cosU2*cosLambda
		sigma = math.Atan2(sinSigma, cosSigma)
		sinAlpha = cosU1 * cosU2 * sinLambda / sinSigma
		cosSqAlpha = 1.0 - sinAlpha*sinAlpha
		if cosSqAlpha != 0 {
			cos2SigmaM = cosSigma - 2.0*sinU1*sinU2/cosSqAlpha
		} else {
			cos2SigmaM = 0
		}
		cCoeff := (f / 16.0) * cosSqAlpha * (4.0 + f*(4.0-3.0*cosSqAlpha))
		prevLambda := lambda
		lambda = L + (1.0-cCoeff)*f*sinAlpha*(sigma+cCoeff*sinSigma*(cos2SigmaM+cCoeff*cosSigma*(-1.0+2.0*cos2SigmaM*cos2SigmaM)))
		if math.Abs(lambda-prevLambda) <= 1e-12 {
			converged = true
			break
		}
	}
	if !converged {
		return haversineMeters(lat1, lng1, lat2, lng2)
	}
	uSq := cosSqAlpha * (a*a - b*b) / (b * b)
	bigA := 1.0 + (uSq/16384.0)*(4096.0+uSq*(-768.0+uSq*(320.0-175.0*uSq)))
	bigB := (uSq / 1024.0) * (256.0 + uSq*(-128.0+uSq*(74.0-47.0*uSq)))
	deltaSigma := bigB * sinSigma * (cos2SigmaM + (bigB/4.0)*(cosSigma*(-1.0+2.0*cos2SigmaM*cos2SigmaM)-(bigB/6.0)*cos2SigmaM*(-3.0+4.0*sinSigma*sinSigma)*(-3.0+4.0*cos2SigmaM*cos2SigmaM)))
	meters := b * bigA * (sigma - deltaSigma)
	return math.Round(meters*10.0) / 10.0
}

func parseCoordinateFormValue(raw string, minVal, maxVal float64) (val float64, provided bool, valid bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false, false
	}
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < minVal || v > maxVal {
		return 0, true, false
	}
	return v, true, true
}

func formatDistanceLabel(distMeters float64, hindi bool) string {
	if distMeters < 0 || math.IsNaN(distMeters) {
		if hindi {
			return "जीपीएस अनुपलब्ध"
		}
		return "GPS unavailable"
	}
	if distMeters >= 1000 {
		km := distMeters / 1000.0
		if hindi {
			return fmt.Sprintf("%.2f किमी", km)
		}
		return fmt.Sprintf("%.2f km", km)
	}
	rounded := math.Round(distMeters*10.0) / 10.0
	if math.Abs(rounded-math.Round(rounded)) < 0.05 {
		if hindi {
			return fmt.Sprintf("%d मीटर", int(math.Round(rounded)))
		}
		return fmt.Sprintf("%dm", int(math.Round(rounded)))
	}
	if hindi {
		return fmt.Sprintf("%.1f मीटर", rounded)
	}
	return fmt.Sprintf("%.1fm", rounded)
}

func (s *Server) handleWorkerHistoryForbidden(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusForbidden, map[string]any{
		"error":   "FORBIDDEN",
		"message": "Workers cannot view past attendance. Only the owner can view attendance records.",
	})
}

func suggestPunchDirection(now time.Time, _ []models.ShiftDefinition, lastDate, lastTime, lastType string) string {
	todayStr := now.Format("2006-01-02")
	yesterdayStr := now.AddDate(0, 0, -1).Format("2006-01-02")
	nowTime := now.Format("15:04")
	lastTypeUpper := strings.ToUpper(strings.TrimSpace(lastType))
	lt := strings.TrimSpace(lastTime)
	if len(lt) == 4 && lt[1] == ':' {
		lt = "0" + lt
	}

	if lastDate == todayStr {
		if lastTypeUpper == "IN" {
			return "OUT"
		}
		return "IN"
	}
	if lastDate == yesterdayStr && lastTypeUpper == "IN" && nowTime < "12:00" && lt >= "16:00" {
		return "OUT"
	}
	return "IN"
}

func (s *Server) handleWorkerIdentifyFace(w http.ResponseWriter, r *http.Request) {
	if r.Body == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "INVALID_FACE_PAYLOAD",
			"message": "Request body is required.",
		})
		return
	}
	var body struct {
		CompanyCode string     `json:"company_code"`
		Embedding   []*float64 `json:"embedding"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "INVALID_FACE_PAYLOAD",
			"message": "Invalid JSON payload.",
		})
		return
	}

	code := strings.TrimSpace(body.CompanyCode)
	if code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "COMPANY_CODE_REQUIRED",
			"message": "Company workspace code is required.",
		})
		return
	}

	emb, err := parseEmbeddingSlice(body.Embedding)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "INVALID_FACE_PAYLOAD",
			"message": err.Error(),
		})
		return
	}
	normEmb, err := faceutil.NormalizeEmbedding(emb)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "INVALID_FACE_PAYLOAD",
			"message": err.Error(),
		})
		return
	}

	st := s.getStore()
	records, err := st.GetWorkerFaceRecords(r.Context(), code)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "NOT_FOUND",
			"message": fmt.Sprintf("Workspace '%s' not found.", code),
		})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	threshold, margin := faceutil.MatchThresholdsFromEnv()
	outcome := faceutil.MatchCandidates(normEmb, records, threshold, margin)
	if !outcome.Matched || outcome.Record == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"matched": false,
			"reason":  outcome.Reason,
		})
		return
	}

	rec := outcome.Record
	now := istNow()
	todayStr := now.Format("2006-01-02")
	yesterdayStr := now.AddDate(0, 0, -1).Format("2006-01-02")
	lastDate, lastTime, lastType, err := st.GetWorkerRecentPunch(r.Context(), code, rec.WorkerID, todayStr, yesterdayStr)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	suggested := suggestPunchDirection(now, nil, lastDate, lastTime, lastType)

	writeJSON(w, http.StatusOK, map[string]any{
		"matched":              true,
		"worker_id":            rec.WorkerID,
		"name":                 rec.Name,
		"hindi_name":           rec.HindiName,
		"face_thumb":           rec.FaceThumb,
		"suggested_punch_type": suggested,
		"has_pin":              rec.HasPIN,
	})
}

type parsedWorkerPunchInput struct {
	companyCode      string
	workerID         string
	punchType        string
	pin              string
	lat              float64
	lng              float64
	hasCoords        bool
	hasFaceEmbedding bool
	normEmbedding    []float64
}

func parseCoordinateJSONValue(raw json.RawMessage, minVal, maxVal float64) (val float64, provided bool, valid bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, false, false
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, true, false
		}
		return parseCoordinateFormValue(s, minVal, maxVal)
	}
	var v float64
	if err := json.Unmarshal(raw, &v); err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < minVal || v > maxVal {
		return 0, true, false
	}
	return v, true, true
}

func parseEmbeddingSlice(ptrs []*float64) ([]float64, error) {
	if ptrs == nil {
		return nil, errors.New("face embedding cannot be null")
	}
	emb := make([]float64, len(ptrs))
	for i, p := range ptrs {
		if p == nil {
			return nil, fmt.Errorf("face embedding element %d cannot be null", i)
		}
		emb[i] = *p
	}
	return emb, nil
}

func parseAndNormalizeFaceEmbedding(raw []byte) ([]float64, error) {
	var ptrs []*float64
	if err := json.Unmarshal(raw, &ptrs); err != nil {
		return nil, err
	}
	emb, err := parseEmbeddingSlice(ptrs)
	if err != nil {
		return nil, err
	}
	return faceutil.NormalizeEmbedding(emb)
}

func parseWorkerPunchInput(w http.ResponseWriter, r *http.Request) (parsedWorkerPunchInput, bool) {
	var out parsedWorkerPunchInput
	var (
		latProvided, latValid bool
		lngProvided, lngValid bool
		faceRaw               []byte
		faceSupplied          bool
	)

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "application/json") {
		if r.Body == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"success":   false,
				"error":     "INVALID_JSON",
				"speech_hi": "अमान्य अनुरोध डेटा प्राप्त हुआ। कृपया पुनः प्रयास करें।",
				"speech_en": "Invalid request payload received. Please try again.",
			})
			return out, false
		}
		var body struct {
			CompanyCode   string          `json:"company_code"`
			WorkerID      string          `json:"worker_id"`
			PunchType     string          `json:"punch_type"`
			PIN           string          `json:"pin"`
			Latitude      json.RawMessage `json:"latitude"`
			Longitude     json.RawMessage `json:"longitude"`
			FaceEmbedding json.RawMessage `json:"face_embedding"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"success":   false,
				"error":     "INVALID_JSON",
				"speech_hi": "अमान्य अनुरोध डेटा प्राप्त हुआ। कृपया पुनः प्रयास करें।",
				"speech_en": "Invalid JSON payload received. Please try again.",
			})
			return out, false
		}
		out.companyCode = strings.TrimSpace(body.CompanyCode)
		out.workerID = strings.TrimSpace(body.WorkerID)
		out.punchType = strings.ToUpper(strings.TrimSpace(body.PunchType))
		out.pin = body.PIN
		out.lat, latProvided, latValid = parseCoordinateJSONValue(body.Latitude, -90, 90)
		out.lng, lngProvided, lngValid = parseCoordinateJSONValue(body.Longitude, -180, 180)

		trimmedFace := strings.TrimSpace(string(body.FaceEmbedding))
		if trimmedFace != "" && trimmedFace != "null" {
			faceSupplied = true
			faceRaw = []byte(trimmedFace)
		}
	} else {
		_ = r.ParseMultipartForm(2 << 20)
		_ = r.ParseForm()
		out.companyCode = strings.TrimSpace(r.FormValue("company_code"))
		out.workerID = strings.TrimSpace(r.FormValue("worker_id"))
		out.punchType = strings.ToUpper(strings.TrimSpace(r.FormValue("punch_type")))
		out.pin = r.FormValue("pin")
		out.lat, latProvided, latValid = parseCoordinateFormValue(r.FormValue("latitude"), -90, 90)
		out.lng, lngProvided, lngValid = parseCoordinateFormValue(r.FormValue("longitude"), -180, 180)

		if rawFaceStr := strings.TrimSpace(r.FormValue("face_embedding")); rawFaceStr != "" {
			faceSupplied = true
			faceRaw = []byte(rawFaceStr)
		}
	}

	if out.companyCode == "" {
		out.companyCode = "APEX-882"
	}
	if out.workerID == "" {
		out.workerID = "101"
	}
	if out.punchType != "OUT" {
		out.punchType = "IN"
	}

	if (latProvided != lngProvided) || (latProvided && !latValid) || (lngProvided && !lngValid) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"success":   false,
			"error":     "INVALID_COORDINATES",
			"speech_hi": "अमान्य जीपीएस निर्देशांक प्राप्त हुए। कृपया लोकेशन ताज़ा करें और पुनः प्रयास करें।",
			"speech_en": "Invalid GPS coordinates received. Please refresh location and try again.",
		})
		return out, false
	}
	out.hasCoords = latProvided && lngProvided

	if faceSupplied {
		normEmb, err := parseAndNormalizeFaceEmbedding(faceRaw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"success":   false,
				"error":     "INVALID_FACE_PAYLOAD",
				"speech_hi": "अमान्य चेहरा डेटा प्राप्त हुआ। कृपया कैमरा स्कैन पुनः करें।",
				"speech_en": "Invalid face scan payload received. Please try scanning again.",
			})
			return out, false
		}
		out.hasFaceEmbedding = true
		out.normEmbedding = normEmb
	}

	return out, true
}

func verifyWorkerPunchAuth(ctx context.Context, w http.ResponseWriter, st store.Store, ws *models.Workspace, in parsedWorkerPunchInput) (usedFaceAuth bool, ok bool) {
	var worker *models.WorkerProfile
	for i := range ws.Workers {
		if ws.Workers[i].WorkerID == in.workerID {
			worker = &ws.Workers[i]
			break
		}
	}

	if in.hasFaceEmbedding {
		records, err := st.GetWorkerFaceRecords(ctx, ws.CompanyID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
			return false, false
		}
		var enrolledEmb []float64
		for _, rec := range records {
			if rec.WorkerID == in.workerID && len(rec.FaceEmbedding) > 0 {
				enrolledEmb = rec.FaceEmbedding
				break
			}
		}
		threshold, _ := faceutil.MatchThresholdsFromEnv()
		matchedFace := false
		if len(enrolledEmb) > 0 {
			if score, err := faceutil.CosineSimilarity(in.normEmbedding, enrolledEmb); err == nil && score >= threshold {
				matchedFace = true
			}
		}
		if !matchedFace {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"success":   false,
				"error":     "INVALID_FACE",
				"speech_hi": "चेहरे का मिलान नहीं हो सका। कृपया कैमरे के सामने स्पष्ट देखें या बैकअप पिन का उपयोग करें।",
				"speech_en": "Face verification failed. Please look clearly at the camera or use your backup PIN.",
			})
			return false, false
		}
		return true, true
	}

	if worker != nil && worker.HasFace && (strings.TrimSpace(in.pin) == "" || !worker.HasPIN) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"success":   false,
			"error":     "FACE_REQUIRED",
			"speech_hi": "इस कर्मचारी के लिए फेस स्कैन या बैकअप पिन आवश्यक है।",
			"speech_en": "Face scan or backup PIN is required for this worker.",
		})
		return false, false
	}

	okPIN, err := st.VerifyWorkerPIN(ctx, ws.CompanyID, in.workerID, in.pin)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return false, false
	}
	if !okPIN {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"success":   false,
			"error":     "INVALID_PIN",
			"speech_hi": "गलत पिन दर्ज किया गया है। कृपया सही पिन डालें।",
			"speech_en": "Incorrect worker PIN. Please try again.",
		})
		return false, false
	}
	return false, true
}

func (s *Server) handleWorkerPunch(w http.ResponseWriter, r *http.Request) {
	in, ok := parseWorkerPunchInput(w, r)
	if !ok {
		return
	}

	st := s.getStore()
	ws, err := st.GetWorkspace(r.Context(), in.companyCode)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"success":   false,
			"error":     "WORKSPACE_NOT_FOUND",
			"speech_hi": "क्षमा करें, यह कंपनी कोड मान्य नहीं है।",
			"speech_en": "Company workspace code not found.",
		})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}

	usedFaceAuth, ok := verifyWorkerPunchAuth(r.Context(), w, st, ws, in)
	if !ok {
		return
	}

	if ws.Geofence.Enabled && !in.hasCoords {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"success":   false,
			"error":     "GPS_REQUIRED",
			"speech_hi": "हाज़िरी लगाने के लिए लाइव जीपीएस स्थान आवश्यक है। कृपया लोकेशन चालू करें।",
			"speech_en": "Live GPS coordinates are required to punch in or out.",
		})
		return
	}

	distMeters := -1.0
	punchSource := "qr_no_gps"
	if in.hasCoords {
		distMeters = geodesicMeters(ws.Geofence.Latitude, ws.Geofence.Longitude, in.lat, in.lng)
		if usedFaceAuth {
			punchSource = "face_gps"
		} else {
			punchSource = "qr_gps"
		}
	} else if usedFaceAuth {
		punchSource = "face_no_gps"
	}
	maxRadius := float64(ws.Geofence.RadiusMeters)
	if ws.Geofence.Enabled && distMeters > maxRadius {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"success":         false,
			"error":           "OUTSIDE_GEOFENCE",
			"distance_meters": distMeters,
			"max_radius":      maxRadius,
			"speech_hi":       fmt.Sprintf("चेतावनी! आप कारखाने से %s बाहर हैं (सीमा %d मीटर)। हाजिरी दर्ज नहीं की जा सकती।", formatDistanceLabel(distMeters, true), int(maxRadius)),
			"speech_en":       fmt.Sprintf("Outside factory boundary (%s away, limit %dm). Move closer and try again.", formatDistanceLabel(distMeters, false), int(maxRadius)),
		})
		return
	}

	now := istNow()
	dateStr := now.Format("2006-01-02")
	timeStr := now.Format("15:04")

	rec, err := st.RecordPunch(r.Context(), ws.CompanyID, in.workerID, in.punchType, dateStr, timeStr, distMeters, punchSource)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}

	actionHi := "आगमन"
	actionEn := "Punch in"
	if in.punchType == "OUT" {
		actionHi = "प्रस्थान"
		actionEn = "Punch out"
	}

	notifSent := s.notifyOwnerOnPunch(r.Context(), ws, rec)

	writeJSON(w, http.StatusOK, map[string]any{
		"success":           true,
		"record":            rec,
		"worker_id":         in.workerID,
		"worker_name_hi":    rec.WorkerHindi,
		"worker_name_en":    rec.WorkerName,
		"punch_type":        in.punchType,
		"time":              timeStr,
		"distance_meters":   distMeters,
		"gps_available":     in.hasCoords,
		"notification_sent": notifSent,
		"speech_hi":         fmt.Sprintf("नमस्ते %s जी! आपकी %s दर्ज हो गई है। समय: %s।", rec.WorkerHindi, actionHi, timeStr),
		"speech_en":         fmt.Sprintf("%s, %s recorded at %s.", rec.WorkerName, actionEn, timeStr),
	})
}

// ----------------------------------------------------------------------
// Owner Notifications & Web Push Handlers
// ----------------------------------------------------------------------

func maskToken(tok string) string {
	t := strings.TrimSpace(tok)
	if t == "" {
		return ""
	}
	if len(t) <= 8 {
		return "••••••••"
	}
	return t[:4] + "••••" + t[len(t)-4:]
}

func sanitizeWorkspace(ws *models.Workspace) *models.Workspace {
	if ws == nil {
		return nil
	}
	cp := *ws
	if tok := strings.TrimSpace(cp.Notifications.TelegramBotToken); tok != "" {
		cp.Notifications.HasTelegramToken = true
		cp.Notifications.TelegramTokenMask = maskToken(tok)
		cp.Notifications.TelegramBotToken = ""
	}
	return &cp
}

func (s *Server) getVAPIDKeys(ctx context.Context) (models.VAPIDKeys, error) {
	pub := strings.TrimSpace(os.Getenv("VAPID_PUBLIC_KEY"))
	priv := strings.TrimSpace(os.Getenv("VAPID_PRIVATE_KEY"))
	subj := strings.TrimSpace(os.Getenv("VAPID_SUBJECT"))
	if subj == "" {
		subj = "mailto:alerts@haaziri.app"
	}
	if pub != "" && priv != "" {
		return models.VAPIDKeys{
			PublicKey:  pub,
			PrivateKey: priv,
			Subject:    subj,
		}, nil
	}

	s.mu.RLock()
	cached := s.vapidKeys
	s.mu.RUnlock()
	if cached != nil && cached.PublicKey != "" && cached.PrivateKey != "" {
		return *cached, nil
	}

	keys, err := s.getStore().GetOrCreateVAPIDKeys(ctx, notifier.GenerateVAPIDKeys)
	if err != nil {
		return models.VAPIDKeys{}, err
	}
	s.mu.Lock()
	s.vapidKeys = &keys
	s.mu.Unlock()
	return keys, nil
}

func (s *Server) notifyOwnerOnPunch(ctx context.Context, ws *models.Workspace, rec *models.LivePunch) bool {
	if ws == nil || rec == nil || !ws.Notifications.Enabled {
		return false
	}
	if rec.PunchType == "IN" && !ws.Notifications.NotifyOnIn {
		return false
	}
	if rec.PunchType == "OUT" && !ws.Notifications.NotifyOnOut {
		return false
	}

	actionLabel := "Punch In"
	if rec.PunchType == "OUT" {
		actionLabel = "Punch Out"
	}
	distDesc := "GPS unavailable"
	if rec.DistanceMeters >= 0 {
		distDesc = formatDistanceLabel(rec.DistanceMeters, false) + " from gate"
	}
	n := models.OwnerNotification{
		CompanyID:      ws.CompanyID,
		PunchID:        rec.ID,
		WorkerID:       rec.WorkerID,
		WorkerName:     rec.WorkerName,
		WorkerHindi:    rec.WorkerHindi,
		PunchType:      rec.PunchType,
		DateStr:        rec.DateStr,
		TimeStr:        rec.TimeStr,
		DistanceMeters: rec.DistanceMeters,
		Title:          fmt.Sprintf("%s — %s", actionLabel, rec.WorkerName),
		Message:        fmt.Sprintf("%s (ID %s) punched %s at %s IST • %s (%s)", rec.WorkerName, rec.WorkerID, rec.PunchType, rec.TimeStr, ws.CompanyName, distDesc),
	}

	saved, err := s.getStore().CreateNotification(ctx, n)
	if err != nil {
		log.Printf("notification save error (%s): %v", ws.CompanyID, err)
		return false
	}

	var keys models.VAPIDKeys
	if ws.Notifications.BrowserPushEnabled {
		if k, err := s.getVAPIDKeys(ctx); err == nil {
			keys = k
		} else {
			log.Printf("vapid key load error: %v", err)
		}
	}

	rep := s.getNotifier().DispatchAll(ctx, s.getStore(), ws, *saved, keys)
	for _, e := range rep.Errors {
		log.Printf("notification dispatch warning (%s): %s", ws.CompanyID, e)
	}
	return true
}

func (s *Server) handleListNotifications(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	ws, _, ok := s.loadAuthorizedWorkspace(w, r, code)
	if !ok {
		return
	}
	limit := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 100 {
			limit = parsed
		}
	}

	st := s.getStore()
	items, unread, err := st.ListNotifications(r.Context(), ws.CompanyID, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	subs, _ := st.ListPushSubscriptions(r.Context(), ws.CompanyID)
	vapidPub := ""
	if keys, err := s.getVAPIDKeys(r.Context()); err == nil {
		vapidPub = keys.PublicKey
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"notifications":           items,
		"unread_count":            unread,
		"vapid_public_key":        vapidPub,
		"push_subscription_count": len(subs),
	})
}

func (s *Server) handleMarkNotificationsRead(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	ws, _, ok := s.loadAuthorizedWorkspace(w, r, code)
	if !ok {
		return
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body)
	}
	unread, err := s.getStore().MarkNotificationsRead(r.Context(), ws.CompanyID, body.IDs)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":      true,
		"unread_count": unread,
	})
}

func (s *Server) handleSavePushSubscription(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	ws, _, ok := s.loadAuthorizedWorkspace(w, r, code)
	if !ok {
		return
	}
	var body struct {
		Endpoint  string `json:"endpoint"`
		P256DH    string `json:"p256dh"`
		Auth      string `json:"auth"`
		UserAgent string `json:"user_agent"`
		Keys      struct {
			P256DH string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON payload."})
		return
	}
	p256dh := strings.TrimSpace(body.Keys.P256DH)
	if p256dh == "" {
		p256dh = strings.TrimSpace(body.P256DH)
	}
	auth := strings.TrimSpace(body.Keys.Auth)
	if auth == "" {
		auth = strings.TrimSpace(body.Auth)
	}
	endpoint := strings.TrimSpace(body.Endpoint)
	if endpoint == "" || (!strings.HasPrefix(endpoint, "https://") && !strings.HasPrefix(endpoint, "http://")) || p256dh == "" || auth == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Valid push subscription endpoint and keys are required."})
		return
	}
	ua := strings.TrimSpace(body.UserAgent)
	if ua == "" {
		ua = r.UserAgent()
	}

	st := s.getStore()
	if err := st.UpsertPushSubscription(r.Context(), models.PushSubscription{
		CompanyID: ws.CompanyID,
		Endpoint:  endpoint,
		P256DH:    p256dh,
		Auth:      auth,
		UserAgent: ua,
	}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	subs, _ := st.ListPushSubscriptions(r.Context(), ws.CompanyID)
	writeJSON(w, http.StatusOK, map[string]any{
		"success":            true,
		"subscription_count": len(subs),
	})
}

func (s *Server) handleDeletePushSubscription(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	ws, _, ok := s.loadAuthorizedWorkspace(w, r, code)
	if !ok {
		return
	}
	endpoint := strings.TrimSpace(r.URL.Query().Get("endpoint"))
	if endpoint == "" && r.Body != nil {
		var body struct {
			Endpoint string `json:"endpoint"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body)
		endpoint = strings.TrimSpace(body.Endpoint)
	}
	if endpoint == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Endpoint is required."})
		return
	}
	st := s.getStore()
	if err := st.DeletePushSubscription(r.Context(), ws.CompanyID, endpoint); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	subs, _ := st.ListPushSubscriptions(r.Context(), ws.CompanyID)
	writeJSON(w, http.StatusOK, map[string]any{
		"success":            true,
		"subscription_count": len(subs),
	})
}

func (s *Server) handleTestNotification(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	ws, _, ok := s.loadAuthorizedWorkspace(w, r, code)
	if !ok {
		return
	}
	now := istNow()
	n := models.OwnerNotification{
		CompanyID:      ws.CompanyID,
		WorkerID:       "TEST",
		WorkerName:     "Test Alert",
		WorkerHindi:    "परीक्षण सूचना",
		PunchType:      "TEST",
		DateStr:        now.Format("2006-01-02"),
		TimeStr:        now.Format("15:04"),
		DistanceMeters: 0,
		Title:          fmt.Sprintf("Test Punch Alert — %s", ws.CompanyName),
		Message:        fmt.Sprintf("Owner notifications are active for %s (tested at %s IST).", ws.CompanyName, now.Format("15:04")),
	}
	st := s.getStore()
	saved, err := st.CreateNotification(r.Context(), n)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	var keys models.VAPIDKeys
	if ws.Notifications.BrowserPushEnabled {
		keys, _ = s.getVAPIDKeys(r.Context())
	}
	rep := s.getNotifier().DispatchAll(r.Context(), st, ws, *saved, keys)
	writeJSON(w, http.StatusOK, map[string]any{
		"success":      true,
		"notification": saved,
		"delivery":     rep,
	})
}

// ----------------------------------------------------------------------
// Upload Parsing & Monthly Batch Calculation / PDF Endpoints
// ----------------------------------------------------------------------

func (s *Server) handleParseUpload(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireOwnerIfEnabled(w, r); !ok {
		return
	}
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid upload request"})
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "No file provided"})
		return
	}
	defer file.Close()

	content, err := io.ReadAll(io.LimitReader(file, 16<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Could not read file"})
		return
	}

	var extracted string
	if strings.HasSuffix(strings.ToLower(hdr.Filename), ".pdf") {
		extracted, err = parser.ExtractTextFromPDF(content)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("Could not read PDF file: %v", err)})
			return
		}
	} else {
		extracted = string(content)
	}

	groups := parser.ParseMultiEmployee(extracted)
	empsOut := make([]map[string]any, 0, len(groups))
	for _, g := range groups {
		empsOut = append(empsOut, map[string]any{
			"name":        g.Name,
			"punch_count": len(g.Punches),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"filename":       hdr.Filename,
		"extracted_text": extracted,
		"employee_count": len(groups),
		"employees":      empsOut,
	})
}

type calcPayload struct {
	CompanyCode  string               `json:"company_code"`
	Year         int                  `json:"year"`
	Month        int                  `json:"month"`
	RawPunchText string               `json:"raw_punch_text"`
	SalaryConfig *models.SalaryConfig `json:"salary_config"`
}

func demoPunchesForMonth(year, month int) []calculator.EmployeePunchGroup {
	ym := fmt.Sprintf("%04d-%02d", year, month)
	p1 := []models.PunchEntry{
		{DateStr: ym + "-01", EntryTimeStr: "08:15", ExitTimeStr: "17:00"},
		{DateStr: ym + "-02", EntryTimeStr: "08:30", ExitTimeStr: "17:00"},
		{DateStr: ym + "-03", EntryTimeStr: "08:38", ExitTimeStr: "17:00"},
		{DateStr: ym + "-04", EntryTimeStr: "09:00", ExitTimeStr: "15:30"},
		{DateStr: ym + "-05", EntryTimeStr: "08:30", ExitTimeStr: "14:00"},
		{DateStr: ym + "-06", EntryTimeStr: "08:45", ExitTimeStr: "17:45"},
		{DateStr: ym + "-07", EntryTimeStr: "08:30", ExitTimeStr: "—"},
		{DateStr: ym + "-08", EntryTimeStr: "08:30", ExitTimeStr: "13:00"},
		{DateStr: ym + "-08", EntryTimeStr: "13:20", ExitTimeStr: "17:30"},
		{DateStr: ym + "-09", EntryTimeStr: "08:30", ExitTimeStr: "17:00"},
		{DateStr: ym + "-09", EntryTimeStr: "19:00", ExitTimeStr: "22:30"},
		{DateStr: ym + "-20", EntryTimeStr: "08:30", ExitTimeStr: "17:30"},
	}
	p2 := []models.PunchEntry{
		{DateStr: ym + "-01", EntryTimeStr: "20:00", ExitTimeStr: "05:30", IsNextDayExit: true},
		{DateStr: ym + "-02", EntryTimeStr: "20:00", ExitTimeStr: "06:00", IsNextDayExit: true},
		{DateStr: ym + "-03", EntryTimeStr: "20:00", ExitTimeStr: "05:30", IsNextDayExit: true},
		{DateStr: ym + "-05", EntryTimeStr: "06:00", ExitTimeStr: "14:00"},
		{DateStr: ym + "-06", EntryTimeStr: "06:00", ExitTimeStr: "14:30"},
		{DateStr: ym + "-11", EntryTimeStr: "08:30", ExitTimeStr: "17:00"},
		{DateStr: ym + "-15", EntryTimeStr: "08:30", ExitTimeStr: "16:30"},
		{DateStr: ym + "-20", EntryTimeStr: "09:00", ExitTimeStr: "18:00"},
		{DateStr: ym + "-25", EntryTimeStr: "08:30", ExitTimeStr: "17:00"},
		{DateStr: ym + "-28", EntryTimeStr: "08:30", ExitTimeStr: "20:00"},
	}
	return []calculator.EmployeePunchGroup{
		{EmployeeName: "Ramesh Kumar", Punches: p1},
		{EmployeeName: "Suresh Verma", Punches: p2},
	}
}

func (s *Server) prepareCalculation(w http.ResponseWriter, r *http.Request, payload calcPayload) (*models.Workspace, models.CompanyRules, []models.MonthlyAttendanceSheet, []models.SalaryResult, string, bool) {
	code := strings.ToUpper(strings.TrimSpace(payload.CompanyCode))
	if code == "" {
		if u, err := s.currentUser(r); (err == nil && u != nil) || s.cfg.AuthRequired {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Company workspace code is required."})
			return nil, models.CompanyRules{}, nil, nil, "", false
		}
		code = "APEX-882"
	}
	st := s.getStore()
	ws, _, ok := s.loadAuthorizedWorkspace(w, r, code)
	if !ok {
		return nil, models.CompanyRules{}, nil, nil, "", false
	}
	ctx := r.Context()

	year := payload.Year
	if year <= 0 {
		year = istNow().Year()
	}
	month := payload.Month
	if month < 1 || month > 12 {
		month = int(istNow().Month())
	}

	rules := models.CompanyRules{
		CompanyID:   ws.CompanyID,
		CompanyName: ws.CompanyName,
		CompanySub:  ws.CompanySubtext,
		Geofence:    ws.Geofence,
		Shifts:      ws.Shifts,
		Rules:       ws.Rules,
	}

	salCfg := ws.SalaryConfig
	hasOverride := false
	if payload.SalaryConfig != nil {
		hasOverride = true
		if payload.SalaryConfig.WageType != "" {
			salCfg.WageType = payload.SalaryConfig.WageType
		}
		if payload.SalaryConfig.BaseRate > 0 {
			salCfg.BaseRate = payload.SalaryConfig.BaseRate
		}
		if payload.SalaryConfig.StandardMonthlyDays > 0 {
			salCfg.StandardMonthlyDays = payload.SalaryConfig.StandardMonthlyDays
		}
		if payload.SalaryConfig.StandardHoursPerDay > 0 {
			salCfg.StandardHoursPerDay = payload.SalaryConfig.StandardHoursPerDay
		}
		if payload.SalaryConfig.OTMultiplier > 0 {
			salCfg.OTMultiplier = payload.SalaryConfig.OTMultiplier
		}
		salCfg.Deductions = payload.SalaryConfig.Deductions
	}
	if salCfg.CurrencySymbol == "" {
		salCfg.CurrencySymbol = "₹"
	}

	calc := calculator.New(rules)
	var groups []calculator.EmployeePunchGroup
	source := "empty"

	rawText := strings.TrimSpace(payload.RawPunchText)
	if rawText != "" {
		parsed := parser.ParseMultiEmployee(rawText)
		groups = make([]calculator.EmployeePunchGroup, 0, len(parsed))
		for _, g := range parsed {
			groups = append(groups, calculator.EmployeePunchGroup{
				EmployeeName: g.Name,
				Punches:      g.Punches,
			})
		}
		source = "uploaded_or_pasted"
	} else {
		// Check real live punches stored in Supabase for this workspace + month!
		livePunches, err := st.GetPunchesForMonth(ctx, ws.CompanyID, year, month)
		if err == nil && len(livePunches) > 0 {
			groups = calculator.BuildMonthlyPunchesFromLive(livePunches, ws.Workers, year, month)
			source = "live_supabase_punches"
		}
		if len(groups) == 0 {
			if ws.CompanyID == "APEX-882" && ws.OwnerID == "" {
				groups = demoPunchesForMonth(year, month)
				source = "demo"
			} else if len(ws.Workers) > 0 {
				for _, wk := range ws.Workers {
					groups = append(groups, calculator.EmployeePunchGroup{EmployeeName: wk.Name})
				}
				source = "workspace_workers"
			}
		}
	}

	sheets := make([]models.MonthlyAttendanceSheet, 0, len(groups))
	salaries := make([]models.SalaryResult, 0, len(groups))
	for _, g := range groups {
		sheet := calc.ProcessMonth(g.EmployeeName, year, month, g.Punches)
		empSal := salCfg

		// Worker-specific salary configuration override
		var matchedWorker *models.WorkerProfile
		for i := range ws.Workers {
			if strings.EqualFold(ws.Workers[i].Name, g.EmployeeName) || strings.EqualFold(ws.Workers[i].WorkerID, g.EmployeeName) {
				matchedWorker = &ws.Workers[i]
				break
			}
		}

		if matchedWorker != nil {
			if matchedWorker.PayType != "" {
				empSal.WageType = matchedWorker.PayType
			}
			if !hasOverride || payload.SalaryConfig == nil || payload.SalaryConfig.BaseRate <= 0 {
				if matchedWorker.MonthlySalary > 0 {
					empSal.BaseRate = matchedWorker.MonthlySalary
				} else if matchedWorker.DailyWage > 0 {
					if empSal.WageType == "hourly" {
						empSal.BaseRate = matchedWorker.DailyWage / 8.0
					} else if empSal.WageType == "daily" {
						empSal.BaseRate = matchedWorker.DailyWage
					} else {
						empSal.BaseRate = matchedWorker.DailyWage * 26.0
					}
				}
			}
		}

		sal := calc.CalculateSalary(sheet, empSal)
		sheets = append(sheets, sheet)
		salaries = append(salaries, sal)
	}

	return ws, rules, sheets, salaries, source, true
}

func (s *Server) handleCalculateBatch(w http.ResponseWriter, r *http.Request) {
	var payload calcPayload
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON payload"})
		return
	}
	ws, _, sheets, salaries, source, ok := s.prepareCalculation(w, r, payload)
	if !ok {
		return
	}

	employeesOut := make([]map[string]any, 0, len(sheets))
	for i := range sheets {
		sh := sheets[i]
		sal := salaries[i]
		employeesOut = append(employeesOut, map[string]any{
			"employee_name":        sh.EmployeeName,
			"month_year":           sh.MonthYearLabel,
			"total_present_days":   sh.TotalPresentDays,
			"regular_working_days": sh.RegularWorkingDays,
			"total_ot_display":     sh.TotalOTDisplay,
			"total_ot_minutes":     sh.TotalOTMinutes,
			"salary":               sal,
			"rows":                 sh.Rows,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"company_id":   ws.CompanyID,
		"company_name": ws.CompanyName,
		"source":       source,
		"employees":    employeesOut,
	})
}

func (s *Server) resolveLogoBytes(ctx context.Context, ws *models.Workspace) ([]byte, string) {
	if ws.LogoFilename != "" {
		base := filepath.Base(ws.LogoFilename)
		if s.cfg.BaseDir != "" {
			localCandidate := filepath.Join(s.cfg.BaseDir, "assets", base)
			if data, err := os.ReadFile(localCandidate); err == nil {
				return data, filepath.Ext(localCandidate)
			}
		}
		if s.cfg.EmbeddedFS != nil {
			if data, err := fs.ReadFile(s.cfg.EmbeddedFS, "assets/"+base); err == nil {
				return data, filepath.Ext(base)
			}
		}
	}
	sb := s.getSupabase()
	if sb != nil && ws.LogoURL != "" && strings.HasPrefix(ws.LogoURL, "http") {
		if data, err := sb.DownloadBytes(ctx, ws.LogoURL); err == nil {
			return data, filepath.Ext(ws.LogoFilename)
		}
	}
	return nil, ""
}

func (s *Server) handleGeneratePDF(w http.ResponseWriter, r *http.Request) {
	var payload calcPayload
	ct := r.Header.Get("Content-Type")
	if strings.Contains(ct, "application/json") {
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&payload); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON payload"})
			return
		}
	} else {
		_ = r.ParseForm()
		payload.CompanyCode = r.FormValue("company_code")
		payload.RawPunchText = r.FormValue("raw_punch_text")
		if y, err := strconv.Atoi(r.FormValue("year")); err == nil {
			payload.Year = y
		}
		if m, err := strconv.Atoi(r.FormValue("month")); err == nil {
			payload.Month = m
		}
	}

	ws, rules, sheets, salaries, _, ok := s.prepareCalculation(w, r, payload)
	if !ok {
		return
	}
	if len(sheets) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "No attendance records or workers found for this period."})
		return
	}

	logoBytes, logoExt := s.resolveLogoBytes(r.Context(), ws)
	pdfBytes, err := pdfgen.GenerateAttendancePDF(pdfgen.PDFInput{
		Sheets:         sheets,
		SalaryResults:  salaries,
		CompanyName:    ws.CompanyName,
		CompanySubtext: ws.CompanySubtext,
		LogoBytes:      logoBytes,
		LogoExt:        logoExt,
		Rules:          rules,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	year := payload.Year
	if year <= 0 {
		year = istNow().Year()
	}
	month := payload.Month
	if month < 1 || month > 12 {
		month = int(istNow().Month())
	}
	safeName := strings.ReplaceAll(strings.ReplaceAll(ws.CompanyName, " ", "_"), ".", "")
	if len(safeName) > 25 {
		safeName = safeName[:25]
	}

	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s_Attendance_%d_%d.pdf"`, safeName, month, year))
	_, _ = w.Write(pdfBytes)
}

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"haaziri/salary_system/backend-go/internal/calculator"
	"haaziri/salary_system/backend-go/internal/models"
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
	cfg      ServerConfig
	mu       sync.RWMutex
	store    store.Store
	supabase *supabase.Client
}

// NewServer constructs an HTTP server handler wrapping Store and Supabase client.
func NewServer(cfg ServerConfig, st store.Store, sb *supabase.Client) *Server {
	return &Server{
		cfg:      cfg,
		store:    st,
		supabase: sb,
	}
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

	// Local setup helper & health check
	mux.HandleFunc("GET /setup", s.handleSetupPage)
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/setup/status", s.handleSetupStatus)
	mux.HandleFunc("POST /api/setup/connect", s.handleSetupConnect)

	// Static assets & vendor scripts (disk first, embedded FS fallback for Vercel)
	mux.Handle("GET /vendor/", s.vendorHandler())
	mux.HandleFunc("GET /assets/{filename}", s.handleAsset)

	// Auth APIs (Supabase Auth)
	mux.HandleFunc("GET /api/auth/config", s.handleAuthConfig)
	mux.HandleFunc("POST /api/auth/signup", s.handleAuthSignUp)
	mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("GET /api/auth/me", s.handleAuthMe)

	// Multi-Tenant Workspace APIs
	mux.HandleFunc("GET /api/workspaces", s.handleListWorkspaces)
	mux.HandleFunc("POST /api/workspaces", s.handleCreateWorkspace)
	mux.HandleFunc("GET /api/workspaces/{code}", s.handleGetWorkspace)
	mux.HandleFunc("PUT /api/workspaces/{code}/rules", s.handleUpdateRules)
	mux.HandleFunc("POST /api/workspaces/{code}/workers", s.handleAddWorker)
	mux.HandleFunc("GET /api/workspaces/{code}/qr.svg", s.handleWorkspaceQR)
	mux.HandleFunc("POST /api/upload-logo", s.handleUploadLogo)

	// Worker Punch & Attendance Batch APIs
	mux.HandleFunc("GET /api/worker/workspace/{code}", s.handleGetWorkerWorkspace)
	mux.HandleFunc("POST /api/worker/punch", s.handleWorkerPunch)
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

func (s *Server) serveHTML(w http.ResponseWriter, filename string) {
	var data []byte
	var err error
	if s.cfg.BaseDir != "" {
		p := filepath.Join(s.cfg.BaseDir, "static", filename)
		data, err = os.ReadFile(p)
	} else {
		err = os.ErrNotExist
	}
	if err != nil && s.cfg.EmbeddedFS != nil {
		data, err = fs.ReadFile(s.cfg.EmbeddedFS, "static/"+filename)
	}
	if err != nil {
		http.Error(w, filename+" not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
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

func (s *Server) handleSetupPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(setupHTML))
}

func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.PathValue("filename"))
	if name == "" || name == "." || name == ".." {
		http.NotFound(w, r)
		return
	}
	if s.cfg.BaseDir != "" {
		localPath := filepath.Join(s.cfg.BaseDir, "assets", name)
		if _, err := os.Stat(localPath); err == nil {
			http.ServeFile(w, r, localPath)
			return
		}
	}
	if s.cfg.EmbeddedFS != nil {
		if data, err := fs.ReadFile(s.cfg.EmbeddedFS, "assets/"+name); err == nil {
			w.Header().Set("Content-Type", http.DetectContentType(data))
			_, _ = w.Write(data)
			return
		}
	}
	sb := s.getSupabase()
	if sb != nil && sb.BaseURL != "" {
		http.Redirect(w, r, sb.PublicLogoURL(name), http.StatusFound)
		return
	}
	http.NotFound(w, r)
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
	writeJSON(w, http.StatusOK, map[string]any{"workspace": ws})
}

func (s *Server) handleGetWorkspace(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	ws, _, ok := s.loadAuthorizedWorkspace(w, r, code)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspace": ws})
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
	for _, wk := range ws.Workers {
		publicWorkers = append(publicWorkers, map[string]any{
			"worker_id":  wk.WorkerID,
			"name":       wk.Name,
			"hindi_name": wk.HindiName,
			"has_pin":    wk.HasPIN,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace": map[string]any{
			"company_id":   ws.CompanyID,
			"company_name": ws.CompanyName,
			"geofence":     ws.Geofence,
			"workers":      publicWorkers,
		},
	})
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
	ws, err := s.getStore().UpdateWorkspaceConfig(r.Context(), code, payload)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": fmt.Sprintf("Workspace '%s' not found.", code)})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspace": ws})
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
	writeJSON(w, http.StatusOK, map[string]any{"worker": worker, "workspace": ws})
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
	code := sanitizeCompanyCode(r.FormValue("company_code"))
	if code == "COMPANY" && r.FormValue("company_code") == "" {
		code = "APEX-882"
	}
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
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
	return math.Round(rEarth*c*10) / 10
}

func (s *Server) handleWorkerPunch(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseMultipartForm(2 << 20)
	_ = r.ParseForm()

	code := r.FormValue("company_code")
	if code == "" {
		code = "APEX-882"
	}
	workerID := r.FormValue("worker_id")
	if workerID == "" {
		workerID = "101"
	}
	punchType := strings.ToUpper(r.FormValue("punch_type"))
	if punchType != "OUT" {
		punchType = "IN"
	}
	pin := r.FormValue("pin")

	lat := 28.5355
	if v, err := strconv.ParseFloat(r.FormValue("latitude"), 64); err == nil {
		lat = v
	}
	lng := 77.2732
	if v, err := strconv.ParseFloat(r.FormValue("longitude"), 64); err == nil {
		lng = v
	}

	st := s.getStore()
	ws, err := st.GetWorkspace(r.Context(), code)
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

	// Verify optional 4-digit worker PIN if configured for this worker
	okPIN, err := st.VerifyWorkerPIN(r.Context(), ws.CompanyID, workerID, pin)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}
	if !okPIN {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"success":   false,
			"error":     "INVALID_PIN",
			"speech_hi": "गलत पिन दर्ज किया गया है। कृपया सही पिन डालें।",
			"speech_en": "Incorrect worker PIN. Please try again.",
		})
		return
	}

	distMeters := haversineMeters(ws.Geofence.Latitude, ws.Geofence.Longitude, lat, lng)
	maxRadius := float64(ws.Geofence.RadiusMeters)
	if ws.Geofence.Enabled && distMeters > maxRadius {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"success":         false,
			"error":           "OUTSIDE_GEOFENCE",
			"distance_meters": distMeters,
			"max_radius":      maxRadius,
			"speech_hi":       fmt.Sprintf("चेतावनी! आप कारखाने से %d मीटर बाहर हैं। हाजिरी दर्ज नहीं की जा सकती।", int(distMeters)),
			"speech_en":       fmt.Sprintf("Outside factory boundary (%dm away, limit %dm). Move closer and try again.", int(distMeters), int(maxRadius)),
		})
		return
	}

	now := istNow()
	dateStr := now.Format("2006-01-02")
	timeStr := now.Format("15:04")

	rec, err := st.RecordPunch(r.Context(), ws.CompanyID, workerID, punchType, dateStr, timeStr, distMeters, "qr_gps")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}

	actionHi := "आगमन"
	actionEn := "Punch in"
	if punchType == "OUT" {
		actionHi = "प्रस्थान"
		actionEn = "Punch out"
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success":         true,
		"record":          rec,
		"worker_id":       workerID,
		"worker_name_hi":  rec.WorkerHindi,
		"worker_name_en":  rec.WorkerName,
		"punch_type":      punchType,
		"time":            timeStr,
		"distance_meters": distMeters,
		"speech_hi":       fmt.Sprintf("नमस्ते %s जी! आपकी %s दर्ज हो गई है। समय: %s।", rec.WorkerHindi, actionHi, timeStr),
		"speech_en":       fmt.Sprintf("%s, %s recorded at %s.", rec.WorkerName, actionEn, timeStr),
	})
}

// ----------------------------------------------------------------------
// Upload Parsing & Monthly Batch Calculation / PDF Endpoints
// ----------------------------------------------------------------------

func (s *Server) handleParseUpload(w http.ResponseWriter, r *http.Request) {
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
		year = 2026
	}
	month := payload.Month
	if month < 1 || month > 12 {
		month = 10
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
	source := "demo"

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
			if ws.CompanyID == "APEX-882" || len(ws.Workers) == 0 {
				groups = demoPunchesForMonth(year, month)
				source = "demo"
			} else {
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
		if !hasOverride && empSal.WageType == "daily" {
			for _, wk := range ws.Workers {
				if strings.EqualFold(wk.Name, g.EmployeeName) {
					empSal.BaseRate = wk.DailyWage
					break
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
	if ws.LogoFilename != "" && s.cfg.BaseDir != "" {
		localCandidate := filepath.Join(s.cfg.BaseDir, "assets", filepath.Base(ws.LogoFilename))
		if data, err := os.ReadFile(localCandidate); err == nil {
			return data, filepath.Ext(localCandidate)
		}
	}
	sb := s.getSupabase()
	if sb != nil && ws.LogoURL != "" && strings.HasPrefix(ws.LogoURL, "http") {
		if data, err := sb.DownloadBytes(ctx, ws.LogoURL); err == nil {
			return data, filepath.Ext(ws.LogoFilename)
		}
	}
	if s.cfg.BaseDir != "" {
		defaultLogo := filepath.Join(s.cfg.BaseDir, "assets", "company_logo.png")
		if data, err := os.ReadFile(defaultLogo); err == nil {
			return data, ".png"
		}
	}
	if s.cfg.EmbeddedFS != nil {
		if data, err := fs.ReadFile(s.cfg.EmbeddedFS, "assets/company_logo.png"); err == nil {
			return data, ".png"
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
		year = 2026
	}
	month := payload.Month
	if month <= 0 {
		month = 10
	}
	safeName := strings.ReplaceAll(strings.ReplaceAll(ws.CompanyName, " ", "_"), ".", "")
	if len(safeName) > 25 {
		safeName = safeName[:25]
	}

	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s_Attendance_%d_%d.pdf"`, safeName, month, year))
	_, _ = w.Write(pdfBytes)
}

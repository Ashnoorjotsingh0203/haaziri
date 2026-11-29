package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"haaziri/salary_system/backend-go/internal/calculator"
	"haaziri/salary_system/backend-go/internal/models"
)

// ErrNotFound is returned when a workspace or entity does not exist.
var ErrNotFound = errors.New("not found")

// UpdateWorkspacePayload carries partial workspace configuration updates.
type UpdateWorkspacePayload struct {
	CompanyName    *string                   `json:"company_name,omitempty"`
	CompanySubtext *string                   `json:"company_subtext,omitempty"`
	LogoFilename   *string                   `json:"logo_filename,omitempty"`
	LogoURL        *string                   `json:"logo_url,omitempty"`
	Rules          map[string]any            `json:"rules,omitempty"`
	SalaryConfig   map[string]any            `json:"salary_config,omitempty"`
	Geofence       map[string]any            `json:"geofence,omitempty"`
	Shifts         *[]models.ShiftDefinition `json:"shifts,omitempty"`
}

// WorkerInput represents incoming worker creation or update fields.
type WorkerInput struct {
	WorkerID  string  `json:"worker_id"`
	Name      string  `json:"name"`
	HindiName string  `json:"hindi_name"`
	Role      string  `json:"role"`
	DailyWage float64 `json:"daily_wage"`
	PIN       string  `json:"pin,omitempty"`
}

// Store defines persistence operations implemented by PostgresStore and JSONFallbackStore.
type Store interface {
	Mode() string
	EnsureSchema(ctx context.Context) error
	ListWorkspacesSummary(ctx context.Context, ownerID string) ([]models.WorkspaceSummary, error)
	GetWorkspace(ctx context.Context, code string) (*models.Workspace, error)
	CreateWorkspace(ctx context.Context, name, subtext, ownerID, ownerEmail string) (*models.Workspace, error)
	UpdateWorkspaceConfig(ctx context.Context, code string, payload UpdateWorkspacePayload) (*models.Workspace, error)
	UpsertWorker(ctx context.Context, code string, input WorkerInput) (*models.WorkerProfile, error)
	VerifyWorkerPIN(ctx context.Context, code, workerID, pin string) (bool, error)
	RecordPunch(ctx context.Context, code, workerID, punchType, dateStr, timeStr string, distMeters float64, source string) (*models.LivePunch, error)
	GetPunchesForMonth(ctx context.Context, code string, year, month int) ([]models.LivePunch, error)
	Close()
}

func hashWorkerPIN(companyID, workerID, pin string) string {
	p := strings.TrimSpace(pin)
	if p == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.ToUpper(companyID) + ":" + strings.TrimSpace(workerID) + ":" + p))
	return hex.EncodeToString(sum[:])
}

func verifyHashedPIN(companyID, workerID, pin, storedHash string) bool {
	if storedHash == "" {
		return true
	}
	candidate := hashWorkerPIN(companyID, workerID, pin)
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(storedHash)) == 1
}

func normalizeShifts(shifts []models.ShiftDefinition, breakMins int) []models.ShiftDefinition {
	out := make([]models.ShiftDefinition, 0, len(shifts))
	for _, s := range shifts {
		name := strings.TrimSpace(s.Name)
		if name == "" {
			continue
		}
		st := strings.TrimSpace(s.StartTime)
		if st == "" {
			st = "09:00"
		}
		et := strings.TrimSpace(s.EndTime)
		if et == "" {
			et = "18:00"
		}
		isOv := s.IsOvernight || et <= st
		clockH, netH := calculator.CalcShiftHours(st, et, isOv, breakMins)
		out = append(out, models.ShiftDefinition{
			Name:        name,
			StartTime:   st,
			EndTime:     et,
			ClockHours:  clockH,
			NetHours:    netH,
			IsOvernight: isOv,
		})
	}
	return out
}

func generateCompanyCode(companyName string, exists func(string) bool) string {
	var letters []rune
	for _, r := range strings.ToUpper(companyName) {
		if r >= 'A' && r <= 'Z' {
			letters = append(letters, r)
			if len(letters) == 4 {
				break
			}
		}
	}
	prefix := string(letters)
	if prefix == "" {
		prefix = "COMP"
	}
	for {
		n, err := rand.Int(rand.Reader, big.NewInt(900))
		num := 100
		if err == nil {
			num = 100 + int(n.Int64())
		}
		code := fmt.Sprintf("%s-%03d", prefix, num)
		if !exists(code) {
			return code
		}
	}
}

func mergeJSONMap[T any](current T, patch map[string]any) T {
	if len(patch) == 0 {
		return current
	}
	raw, err := json.Marshal(current)
	if err != nil {
		return current
	}
	var merged map[string]any
	if err := json.Unmarshal(raw, &merged); err != nil {
		return current
	}
	for k, v := range patch {
		merged[k] = v
	}
	outBytes, err := json.Marshal(merged)
	if err != nil {
		return current
	}
	var updated T
	if err := json.Unmarshal(outBytes, &updated); err != nil {
		return current
	}
	return updated
}

// ----------------------------------------------------------------------
// PostgresStore (Supabase PostgreSQL via pgxpool)
// ----------------------------------------------------------------------

// PostgresStore persists all workspaces, shifts, workers, and punches in Supabase Postgres.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore creates a pooled connection to Supabase PostgreSQL.
func NewPostgresStore(ctx context.Context, databaseURL string) (*PostgresStore, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("invalid DATABASE_URL: %w", err)
	}
	// Simple protocol avoids prepared-statement conflicts with Supabase Transaction Pooler (port 6543).
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	if os.Getenv("VERCEL") != "" {
		cfg.MaxConns = 3
		cfg.MinConns = 0
		cfg.MaxConnIdleTime = 30 * time.Second
	} else {
		cfg.MaxConns = 10
		cfg.MinConns = 1
	}
	cfg.MaxConnLifetime = 30 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	pingCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres ping failed: %w", err)
	}
	s := &PostgresStore{pool: pool}
	if err := s.EnsureSchema(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

func (s *PostgresStore) Mode() string {
	return "supabase_postgres"
}

func (s *PostgresStore) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
}

// EnsureSchema idempotently creates tables, indexes, RLS, and seeds APEX-882 if empty.
func (s *PostgresStore) EnsureSchema(ctx context.Context) error {
	var existing *string
	if err := s.pool.QueryRow(ctx, `SELECT to_regclass('public.workspaces')::text`).Scan(&existing); err == nil && existing != nil {
		return nil
	}
	ddl := `
	CREATE TABLE IF NOT EXISTS public.workspaces (
		company_id TEXT PRIMARY KEY,
		owner_id UUID NULL,
		owner_email TEXT,
		company_name TEXT NOT NULL,
		company_subtext TEXT NOT NULL DEFAULT '',
		logo_filename TEXT,
		logo_url TEXT,
		rules JSONB NOT NULL DEFAULT '{"food_break_minutes":30,"grace_period_minutes":10,"standard_net_hours":8.0,"negative_ot_enabled":true,"late_entry_shifts_end":true,"early_entry_counts_ot":false,"sunday_is_full_ot":true,"marked_holidays":["2026-10-02","2026-10-20"],"double_shift_merge_threshold_mins":30}'::jsonb,
		salary_config JSONB NOT NULL DEFAULT '{"wage_type":"daily","base_rate":700.0,"standard_monthly_days":26,"standard_hours_per_day":8.0,"ot_multiplier":1.0,"deductions":500.0}'::jsonb,
		geofence JSONB NOT NULL DEFAULT '{"enabled":true,"latitude":28.5355,"longitude":77.2732,"radius_meters":150}'::jsonb,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);
	CREATE INDEX IF NOT EXISTS idx_workspaces_owner_id ON public.workspaces (owner_id);

	CREATE TABLE IF NOT EXISTS public.shifts (
		id BIGSERIAL PRIMARY KEY,
		company_id TEXT NOT NULL REFERENCES public.workspaces(company_id) ON DELETE CASCADE,
		sort_order INTEGER NOT NULL DEFAULT 0,
		name TEXT NOT NULL,
		start_time TEXT NOT NULL,
		end_time TEXT NOT NULL,
		clock_hours DOUBLE PRECISION NOT NULL,
		net_hours DOUBLE PRECISION NOT NULL,
		is_overnight BOOLEAN NOT NULL DEFAULT FALSE,
		UNIQUE (company_id, name)
	);

	CREATE TABLE IF NOT EXISTS public.workers (
		id BIGSERIAL PRIMARY KEY,
		company_id TEXT NOT NULL REFERENCES public.workspaces(company_id) ON DELETE CASCADE,
		worker_id TEXT NOT NULL,
		name TEXT NOT NULL,
		hindi_name TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL DEFAULT 'Staff',
		daily_wage DOUBLE PRECISION NOT NULL DEFAULT 700.0,
		pin_hash TEXT,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		UNIQUE (company_id, worker_id)
	);

	CREATE TABLE IF NOT EXISTS public.punches (
		id TEXT PRIMARY KEY,
		company_id TEXT NOT NULL REFERENCES public.workspaces(company_id) ON DELETE CASCADE,
		worker_id TEXT NOT NULL,
		worker_name TEXT NOT NULL,
		worker_hindi TEXT NOT NULL DEFAULT '',
		punch_type TEXT NOT NULL CHECK (punch_type IN ('IN', 'OUT')),
		date_str TEXT NOT NULL,
		time_str TEXT NOT NULL,
		distance_meters DOUBLE PRECISION NOT NULL DEFAULT 0,
		source TEXT NOT NULL DEFAULT 'qr_gps',
		recorded_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);
	CREATE INDEX IF NOT EXISTS idx_punches_company_date ON public.punches (company_id, date_str DESC, recorded_at DESC);
	CREATE INDEX IF NOT EXISTS idx_punches_company_worker_date ON public.punches (company_id, worker_id, date_str);

	ALTER TABLE public.workspaces ENABLE ROW LEVEL SECURITY;
	ALTER TABLE public.shifts ENABLE ROW LEVEL SECURITY;
	ALTER TABLE public.workers ENABLE ROW LEVEL SECURITY;
	ALTER TABLE public.punches ENABLE ROW LEVEL SECURITY;

	INSERT INTO public.workspaces (company_id, company_name, company_subtext, logo_filename)
	VALUES ('APEX-882', 'Apex Precision Engineering Works Ltd.', 'Plot No. 42, Okhla Industrial Area Phase-III, New Delhi - 110020', 'company_logo.png')
	ON CONFLICT (company_id) DO NOTHING;

	INSERT INTO public.shifts (company_id, sort_order, name, start_time, end_time, clock_hours, net_hours, is_overnight) VALUES
		('APEX-882', 1, '6a-2p',       '06:00', '14:00', 8.0, 7.5, false),
		('APEX-882', 2, '8:30a-5p',    '08:30', '17:00', 8.5, 8.0, false),
		('APEX-882', 3, '9a-6p',       '09:00', '18:00', 9.0, 8.5, false),
		('APEX-882', 4, '7p-3:30a',    '19:00', '03:30', 8.5, 8.0, true),
		('APEX-882', 5, '7:30p-4:30a', '19:30', '04:30', 9.0, 8.5, true),
		('APEX-882', 6, '8p-5:30a',    '20:00', '05:30', 9.5, 9.0, true)
	ON CONFLICT (company_id, name) DO NOTHING;

	INSERT INTO public.workers (company_id, worker_id, name, hindi_name, role, daily_wage) VALUES
		('APEX-882', '101', 'Ramesh Kumar', 'रमेश कुमार', 'Lathe Operator',    700.0),
		('APEX-882', '102', 'Suresh Verma', 'सुरेश वर्मा', 'Press Technician',  750.0),
		('APEX-882', '103', 'Anita Devi',   'अनीता देवी',  'Quality Inspector', 680.0)
	ON CONFLICT (company_id, worker_id) DO NOTHING;
	`
	_, err := s.pool.Exec(ctx, ddl)
	return err
}

func (s *PostgresStore) ListWorkspacesSummary(ctx context.Context, ownerID string) ([]models.WorkspaceSummary, error) {
	q := `
		SELECT w.company_id, w.company_name,
			(SELECT COUNT(*) FROM public.workers wk WHERE wk.company_id = w.company_id) AS worker_count,
			(SELECT COUNT(*) FROM public.shifts sh WHERE sh.company_id = w.company_id) AS shift_count
		FROM public.workspaces w
		WHERE w.owner_id IS NULL OR w.owner_id = NULLIF($1, '')::uuid
		ORDER BY w.created_at ASC, w.company_id ASC
	`
	rows, err := s.pool.Query(ctx, q, strings.TrimSpace(ownerID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]models.WorkspaceSummary, 0)
	for rows.Next() {
		var item models.WorkspaceSummary
		if err := rows.Scan(&item.CompanyID, &item.CompanyName, &item.WorkerCount, &item.ShiftCount); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetWorkspace(ctx context.Context, code string) (*models.Workspace, error) {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	if normCode == "" {
		return nil, ErrNotFound
	}

	var ws models.Workspace
	var ownerID, ownerEmail, logoFilename, logoURL *string
	var rulesRaw, salaryRaw, geoRaw []byte

	err := s.pool.QueryRow(ctx, `
		SELECT company_id, owner_id::text, owner_email, company_name, company_subtext,
		       logo_filename, logo_url, rules, salary_config, geofence
		FROM public.workspaces
		WHERE company_id = $1
	`, normCode).Scan(
		&ws.CompanyID, &ownerID, &ownerEmail, &ws.CompanyName, &ws.CompanySubtext,
		&logoFilename, &logoURL, &rulesRaw, &salaryRaw, &geoRaw,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	if ownerID != nil {
		ws.OwnerID = *ownerID
	}
	if ownerEmail != nil {
		ws.OwnerEmail = *ownerEmail
	}
	if logoFilename != nil {
		ws.LogoFilename = *logoFilename
	}
	if logoURL != nil {
		ws.LogoURL = *logoURL
	}

	ws.Rules = models.DefaultRulesConfig()
	_ = json.Unmarshal(rulesRaw, &ws.Rules)
	ws.SalaryConfig = models.DefaultSalaryConfig()
	_ = json.Unmarshal(salaryRaw, &ws.SalaryConfig)
	ws.Geofence = models.DefaultGeoFence()
	_ = json.Unmarshal(geoRaw, &ws.Geofence)

	// Load shifts
	shiftRows, err := s.pool.Query(ctx, `
		SELECT name, start_time, end_time, clock_hours, net_hours, is_overnight
		FROM public.shifts WHERE company_id = $1 ORDER BY sort_order ASC, id ASC
	`, normCode)
	if err != nil {
		return nil, err
	}
	defer shiftRows.Close()
	ws.Shifts = make([]models.ShiftDefinition, 0)
	for shiftRows.Next() {
		var sh models.ShiftDefinition
		if err := shiftRows.Scan(&sh.Name, &sh.StartTime, &sh.EndTime, &sh.ClockHours, &sh.NetHours, &sh.IsOvernight); err != nil {
			return nil, err
		}
		ws.Shifts = append(ws.Shifts, sh)
	}

	// Load workers
	workerRows, err := s.pool.Query(ctx, `
		SELECT worker_id, name, hindi_name, role, daily_wage, (pin_hash IS NOT NULL AND pin_hash <> '') AS has_pin
		FROM public.workers WHERE company_id = $1 ORDER BY id ASC
	`, normCode)
	if err != nil {
		return nil, err
	}
	defer workerRows.Close()
	ws.Workers = make([]models.WorkerProfile, 0)
	for workerRows.Next() {
		var wk models.WorkerProfile
		if err := workerRows.Scan(&wk.WorkerID, &wk.Name, &wk.HindiName, &wk.Role, &wk.DailyWage, &wk.HasPIN); err != nil {
			return nil, err
		}
		ws.Workers = append(ws.Workers, wk)
	}

	// Load recent live punches
	punchRows, err := s.pool.Query(ctx, `
		SELECT id, date_str, worker_id, worker_name, worker_hindi, punch_type, time_str, distance_meters, source, recorded_at
		FROM public.punches
		WHERE company_id = $1
		ORDER BY recorded_at DESC
		LIMIT 100
	`, normCode)
	if err != nil {
		return nil, err
	}
	defer punchRows.Close()
	ws.LivePunches = make([]models.LivePunch, 0)
	for punchRows.Next() {
		var p models.LivePunch
		var recAt time.Time
		if err := punchRows.Scan(&p.ID, &p.DateStr, &p.WorkerID, &p.WorkerName, &p.WorkerHindi, &p.PunchType, &p.TimeStr, &p.DistanceMeters, &p.Source, &recAt); err != nil {
			return nil, err
		}
		p.RecordedAt = recAt.Format("2006-01-02T15:04:05")
		ws.LivePunches = append(ws.LivePunches, p)
	}

	return &ws, nil
}

func (s *PostgresStore) CreateWorkspace(ctx context.Context, name, subtext, ownerID, ownerEmail string) (*models.Workspace, error) {
	code := generateCompanyCode(name, func(candidate string) bool {
		var exists bool
		_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.workspaces WHERE company_id=$1)`, candidate).Scan(&exists)
		return exists
	})

	sub := strings.TrimSpace(subtext)
	if sub == "" {
		sub = "Registered Workplace"
	}
	rulesBytes, _ := json.Marshal(models.DefaultRulesConfig())
	salBytes, _ := json.Marshal(models.DefaultSalaryConfig())
	geoBytes, _ := json.Marshal(models.DefaultGeoFence())

	var ownerIDPtr, ownerEmailPtr *string
	if strings.TrimSpace(ownerID) != "" {
		v := strings.TrimSpace(ownerID)
		ownerIDPtr = &v
	}
	if strings.TrimSpace(ownerEmail) != "" {
		v := strings.TrimSpace(ownerEmail)
		ownerEmailPtr = &v
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	_, err = tx.Exec(ctx, `
		INSERT INTO public.workspaces (company_id, owner_id, owner_email, company_name, company_subtext, rules, salary_config, geofence)
		VALUES ($1, $2::uuid, $3, $4, $5, $6::jsonb, $7::jsonb, $8::jsonb)
	`, code, ownerIDPtr, ownerEmailPtr, strings.TrimSpace(name), sub, string(rulesBytes), string(salBytes), string(geoBytes))
	if err != nil {
		return nil, err
	}

	for idx, sh := range models.DefaultShifts() {
		_, err = tx.Exec(ctx, `
			INSERT INTO public.shifts (company_id, sort_order, name, start_time, end_time, clock_hours, net_hours, is_overnight)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		`, code, idx+1, sh.Name, sh.StartTime, sh.EndTime, sh.ClockHours, sh.NetHours, sh.IsOvernight)
		if err != nil {
			return nil, err
		}
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO public.workers (company_id, worker_id, name, hindi_name, role, daily_wage)
		VALUES ($1, '101', 'Worker One', 'कर्मचारी 1', 'Staff', 650.0)
	`, code)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetWorkspace(ctx, code)
}

func (s *PostgresStore) UpdateWorkspaceConfig(ctx context.Context, code string, payload UpdateWorkspacePayload) (*models.Workspace, error) {
	ws, err := s.GetWorkspace(ctx, code)
	if err != nil {
		return nil, err
	}
	if payload.CompanyName != nil && strings.TrimSpace(*payload.CompanyName) != "" {
		ws.CompanyName = strings.TrimSpace(*payload.CompanyName)
	}
	if payload.CompanySubtext != nil {
		ws.CompanySubtext = strings.TrimSpace(*payload.CompanySubtext)
	}
	if payload.LogoFilename != nil {
		ws.LogoFilename = strings.TrimSpace(*payload.LogoFilename)
	}
	if payload.LogoURL != nil {
		ws.LogoURL = strings.TrimSpace(*payload.LogoURL)
	}
	if len(payload.Rules) > 0 {
		ws.Rules = mergeJSONMap(ws.Rules, payload.Rules)
	}
	if len(payload.SalaryConfig) > 0 {
		ws.SalaryConfig = mergeJSONMap(ws.SalaryConfig, payload.SalaryConfig)
	}
	if len(payload.Geofence) > 0 {
		ws.Geofence = mergeJSONMap(ws.Geofence, payload.Geofence)
	}

	rulesBytes, _ := json.Marshal(ws.Rules)
	salBytes, _ := json.Marshal(ws.SalaryConfig)
	geoBytes, _ := json.Marshal(ws.Geofence)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	_, err = tx.Exec(ctx, `
		UPDATE public.workspaces
		SET company_name = $2,
		    company_subtext = $3,
		    logo_filename = NULLIF($4, ''),
		    logo_url = NULLIF($5, ''),
		    rules = $6::jsonb,
		    salary_config = $7::jsonb,
		    geofence = $8::jsonb,
		    updated_at = NOW()
		WHERE company_id = $1
	`, ws.CompanyID, ws.CompanyName, ws.CompanySubtext, ws.LogoFilename, ws.LogoURL, string(rulesBytes), string(salBytes), string(geoBytes))
	if err != nil {
		return nil, err
	}

	if payload.Shifts != nil {
		cleaned := normalizeShifts(*payload.Shifts, ws.Rules.FoodBreakMinutes)
		if len(cleaned) > 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM public.shifts WHERE company_id = $1`, ws.CompanyID); err != nil {
				return nil, err
			}
			for idx, sh := range cleaned {
				if _, err := tx.Exec(ctx, `
					INSERT INTO public.shifts (company_id, sort_order, name, start_time, end_time, clock_hours, net_hours, is_overnight)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
				`, ws.CompanyID, idx+1, sh.Name, sh.StartTime, sh.EndTime, sh.ClockHours, sh.NetHours, sh.IsOvernight); err != nil {
					return nil, err
				}
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetWorkspace(ctx, ws.CompanyID)
}

func (s *PostgresStore) UpsertWorker(ctx context.Context, code string, input WorkerInput) (*models.WorkerProfile, error) {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.workspaces WHERE company_id=$1)`, normCode).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}

	wid := strings.TrimSpace(input.WorkerID)
	name := strings.TrimSpace(input.Name)
	hi := strings.TrimSpace(input.HindiName)
	if hi == "" {
		hi = name
	}
	role := strings.TrimSpace(input.Role)
	if role == "" {
		role = "Staff"
	}
	wage := input.DailyWage
	if wage <= 0 {
		wage = 700.0
	}

	pinHash := hashWorkerPIN(normCode, wid, input.PIN)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO public.workers (company_id, worker_id, name, hindi_name, role, daily_wage, pin_hash)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''))
		ON CONFLICT (company_id, worker_id) DO UPDATE SET
			name = EXCLUDED.name,
			hindi_name = EXCLUDED.hindi_name,
			role = EXCLUDED.role,
			daily_wage = EXCLUDED.daily_wage,
			pin_hash = COALESCE(NULLIF(EXCLUDED.pin_hash, ''), public.workers.pin_hash)
	`, normCode, wid, name, hi, role, wage, pinHash)
	if err != nil {
		return nil, err
	}

	var hasPIN bool
	_ = s.pool.QueryRow(ctx, `SELECT (pin_hash IS NOT NULL AND pin_hash <> '') FROM public.workers WHERE company_id=$1 AND worker_id=$2`, normCode, wid).Scan(&hasPIN)

	return &models.WorkerProfile{
		WorkerID:  wid,
		Name:      name,
		HindiName: hi,
		Role:      role,
		DailyWage: wage,
		HasPIN:    hasPIN,
	}, nil
}

func (s *PostgresStore) VerifyWorkerPIN(ctx context.Context, code, workerID, pin string) (bool, error) {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	var pinHash *string
	err := s.pool.QueryRow(ctx, `
		SELECT pin_hash FROM public.workers WHERE company_id=$1 AND worker_id=$2
	`, normCode, strings.TrimSpace(workerID)).Scan(&pinHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil // Unknown worker fallback uses default behavior
	}
	if err != nil {
		return false, err
	}
	if pinHash == nil || *pinHash == "" {
		return true, nil
	}
	return verifyHashedPIN(normCode, workerID, pin, *pinHash), nil
}

func (s *PostgresStore) RecordPunch(ctx context.Context, code, workerID, punchType, dateStr, timeStr string, distMeters float64, source string) (*models.LivePunch, error) {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	wid := strings.TrimSpace(workerID)

	var wName, wHindi string
	err := s.pool.QueryRow(ctx, `
		SELECT name, hindi_name FROM public.workers WHERE company_id=$1 AND worker_id=$2
	`, normCode, wid).Scan(&wName, &wHindi)
	if errors.Is(err, pgx.ErrNoRows) {
		wName = "Worker " + wid
		wHindi = wName
	} else if err != nil {
		return nil, err
	}

	if source == "" {
		source = "qr_gps"
	}
	now := time.Now()
	rec := models.LivePunch{
		ID:             fmt.Sprintf("P-%d", now.UnixMilli()),
		DateStr:        dateStr,
		WorkerID:       wid,
		WorkerName:     wName,
		WorkerHindi:    wHindi,
		PunchType:      strings.ToUpper(punchType),
		TimeStr:        timeStr,
		DistanceMeters: distMeters,
		Source:         source,
		RecordedAt:     now.Format("2006-01-02T15:04:05"),
	}

	_, err = s.pool.Exec(ctx, `
		INSERT INTO public.punches (id, company_id, worker_id, worker_name, worker_hindi, punch_type, date_str, time_str, distance_meters, source, recorded_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`, rec.ID, normCode, rec.WorkerID, rec.WorkerName, rec.WorkerHindi, rec.PunchType, rec.DateStr, rec.TimeStr, rec.DistanceMeters, rec.Source, now)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func (s *PostgresStore) GetPunchesForMonth(ctx context.Context, code string, year, month int) ([]models.LivePunch, error) {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	prefix := fmt.Sprintf("%04d-%02d-%%", year, month)
	rows, err := s.pool.Query(ctx, `
		SELECT id, date_str, worker_id, worker_name, worker_hindi, punch_type, time_str, distance_meters, source, recorded_at
		FROM public.punches
		WHERE company_id = $1 AND date_str LIKE $2
		ORDER BY date_str ASC, time_str ASC, recorded_at ASC
	`, normCode, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]models.LivePunch, 0)
	for rows.Next() {
		var p models.LivePunch
		var recAt time.Time
		if err := rows.Scan(&p.ID, &p.DateStr, &p.WorkerID, &p.WorkerName, &p.WorkerHindi, &p.PunchType, &p.TimeStr, &p.DistanceMeters, &p.Source, &recAt); err != nil {
			return nil, err
		}
		p.RecordedAt = recAt.Format("2006-01-02T15:04:05")
		out = append(out, p)
	}
	return out, rows.Err()
}

// ----------------------------------------------------------------------
// JSONFallbackStore (used locally before DATABASE_URL is connected)
// ----------------------------------------------------------------------

type jsonRoot struct {
	Workspaces map[string]*models.Workspace `json:"workspaces"`
}

// JSONFallbackStore provides local JSON persistence until Supabase Postgres is configured.
type JSONFallbackStore struct {
	mu       sync.RWMutex
	filePath string
	data     jsonRoot
	pins     map[string]string // company:worker -> sha256
}

// NewJSONFallbackStore loads or seeds a local JSON workspace file.
func NewJSONFallbackStore(filePath string) *JSONFallbackStore {
	s := &JSONFallbackStore{
		filePath: filePath,
		pins:     make(map[string]string),
	}
	s.loadOrSeed()
	return s
}

func (s *JSONFallbackStore) Mode() string { return "local_json_fallback" }
func (s *JSONFallbackStore) Close()       {}
func (s *JSONFallbackStore) EnsureSchema(context.Context) error {
	return nil
}

func (s *JSONFallbackStore) loadOrSeed() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.filePath != "" {
		if raw, err := os.ReadFile(s.filePath); err == nil {
			var root jsonRoot
			if json.Unmarshal(raw, &root) == nil && len(root.Workspaces) > 0 {
				s.data = root
				return
			}
		}
	}

	s.data = jsonRoot{
		Workspaces: map[string]*models.Workspace{
			"APEX-882": {
				CompanyID:      "APEX-882",
				CompanyName:    "Apex Precision Engineering Works Ltd.",
				CompanySubtext: "Plot No. 42, Okhla Industrial Area Phase-III, New Delhi - 110020",
				LogoFilename:   "company_logo.png",
				Shifts:         models.DefaultShifts(),
				Rules:          models.DefaultRulesConfig(),
				SalaryConfig:   models.DefaultSalaryConfig(),
				Geofence:       models.DefaultGeoFence(),
				Workers: []models.WorkerProfile{
					{WorkerID: "101", Name: "Ramesh Kumar", HindiName: "रमेश कुमार", Role: "Lathe Operator", DailyWage: 700},
					{WorkerID: "102", Name: "Suresh Verma", HindiName: "सुरेश वर्मा", Role: "Press Technician", DailyWage: 750},
					{WorkerID: "103", Name: "Anita Devi", HindiName: "अनीता देवी", Role: "Quality Inspector", DailyWage: 680},
				},
				LivePunches: []models.LivePunch{},
			},
		},
	}
	s.saveLocked()
}

func (s *JSONFallbackStore) saveLocked() {
	_ = os.MkdirAll(filepath.Dir(s.filePath), 0o755)
	if raw, err := json.MarshalIndent(s.data, "", "  "); err == nil {
		_ = os.WriteFile(s.filePath, raw, 0o644)
	}
}

func cloneWorkspace(ws *models.Workspace) *models.Workspace {
	raw, _ := json.Marshal(ws)
	var cp models.Workspace
	_ = json.Unmarshal(raw, &cp)
	return &cp
}

func (s *JSONFallbackStore) ListWorkspacesSummary(_ context.Context, ownerID string) ([]models.WorkspaceSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]models.WorkspaceSummary, 0, len(s.data.Workspaces))
	for code, ws := range s.data.Workspaces {
		if ws.OwnerID != "" && ws.OwnerID != strings.TrimSpace(ownerID) {
			continue
		}
		out = append(out, models.WorkspaceSummary{
			CompanyID:   code,
			CompanyName: ws.CompanyName,
			WorkerCount: len(ws.Workers),
			ShiftCount:  len(ws.Shifts),
		})
	}
	return out, nil
}

func (s *JSONFallbackStore) GetWorkspace(_ context.Context, code string) (*models.Workspace, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ws, ok := s.data.Workspaces[strings.ToUpper(strings.TrimSpace(code))]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneWorkspace(ws), nil
}

func (s *JSONFallbackStore) CreateWorkspace(_ context.Context, name, subtext, ownerID, ownerEmail string) (*models.Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	code := generateCompanyCode(name, func(candidate string) bool {
		_, exists := s.data.Workspaces[candidate]
		return exists
	})
	sub := strings.TrimSpace(subtext)
	if sub == "" {
		sub = "Registered Workplace"
	}
	ws := &models.Workspace{
		CompanyID:      code,
		OwnerID:        ownerID,
		OwnerEmail:     ownerEmail,
		CompanyName:    strings.TrimSpace(name),
		CompanySubtext: sub,
		Shifts:         models.DefaultShifts(),
		Rules:          models.DefaultRulesConfig(),
		SalaryConfig:   models.DefaultSalaryConfig(),
		Geofence:       models.DefaultGeoFence(),
		Workers:        []models.WorkerProfile{{WorkerID: "101", Name: "Worker One", HindiName: "कर्मचारी 1", Role: "Staff", DailyWage: 650}},
		LivePunches:    []models.LivePunch{},
	}
	s.data.Workspaces[code] = ws
	s.saveLocked()
	return cloneWorkspace(ws), nil
}

func (s *JSONFallbackStore) UpdateWorkspaceConfig(_ context.Context, code string, payload UpdateWorkspacePayload) (*models.Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws, ok := s.data.Workspaces[strings.ToUpper(strings.TrimSpace(code))]
	if !ok {
		return nil, ErrNotFound
	}
	if payload.CompanyName != nil && strings.TrimSpace(*payload.CompanyName) != "" {
		ws.CompanyName = strings.TrimSpace(*payload.CompanyName)
	}
	if payload.CompanySubtext != nil {
		ws.CompanySubtext = strings.TrimSpace(*payload.CompanySubtext)
	}
	if payload.LogoFilename != nil {
		ws.LogoFilename = strings.TrimSpace(*payload.LogoFilename)
	}
	if payload.LogoURL != nil {
		ws.LogoURL = strings.TrimSpace(*payload.LogoURL)
	}
	if len(payload.Rules) > 0 {
		ws.Rules = mergeJSONMap(ws.Rules, payload.Rules)
	}
	if len(payload.SalaryConfig) > 0 {
		ws.SalaryConfig = mergeJSONMap(ws.SalaryConfig, payload.SalaryConfig)
	}
	if len(payload.Geofence) > 0 {
		ws.Geofence = mergeJSONMap(ws.Geofence, payload.Geofence)
	}
	if payload.Shifts != nil {
		cleaned := normalizeShifts(*payload.Shifts, ws.Rules.FoodBreakMinutes)
		if len(cleaned) > 0 {
			ws.Shifts = cleaned
		}
	}
	s.saveLocked()
	return cloneWorkspace(ws), nil
}

func (s *JSONFallbackStore) UpsertWorker(_ context.Context, code string, input WorkerInput) (*models.WorkerProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws, ok := s.data.Workspaces[strings.ToUpper(strings.TrimSpace(code))]
	if !ok {
		return nil, ErrNotFound
	}
	wid := strings.TrimSpace(input.WorkerID)
	hi := strings.TrimSpace(input.HindiName)
	if hi == "" {
		hi = strings.TrimSpace(input.Name)
	}
	role := strings.TrimSpace(input.Role)
	if role == "" {
		role = "Staff"
	}
	wage := input.DailyWage
	if wage <= 0 {
		wage = 700
	}
	if strings.TrimSpace(input.PIN) != "" {
		s.pins[ws.CompanyID+":"+wid] = hashWorkerPIN(ws.CompanyID, wid, input.PIN)
	}
	w := models.WorkerProfile{
		WorkerID:  wid,
		Name:      strings.TrimSpace(input.Name),
		HindiName: hi,
		Role:      role,
		DailyWage: wage,
		HasPIN:    s.pins[ws.CompanyID+":"+wid] != "",
	}
	replaced := false
	for i := range ws.Workers {
		if ws.Workers[i].WorkerID == wid {
			ws.Workers[i] = w
			replaced = true
			break
		}
	}
	if !replaced {
		ws.Workers = append(ws.Workers, w)
	}
	s.saveLocked()
	return &w, nil
}

func (s *JSONFallbackStore) VerifyWorkerPIN(_ context.Context, code, workerID, pin string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	normCode := strings.ToUpper(strings.TrimSpace(code))
	h := s.pins[normCode+":"+strings.TrimSpace(workerID)]
	if h == "" {
		return true, nil
	}
	return verifyHashedPIN(normCode, workerID, pin, h), nil
}

func (s *JSONFallbackStore) RecordPunch(_ context.Context, code, workerID, punchType, dateStr, timeStr string, distMeters float64, source string) (*models.LivePunch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws, ok := s.data.Workspaces[strings.ToUpper(strings.TrimSpace(code))]
	if !ok {
		return nil, ErrNotFound
	}
	wName := "Worker " + workerID
	wHindi := wName
	for _, w := range ws.Workers {
		if w.WorkerID == workerID {
			wName = w.Name
			wHindi = w.HindiName
			break
		}
	}
	if source == "" {
		source = "qr_gps"
	}
	now := time.Now()
	rec := models.LivePunch{
		ID:             fmt.Sprintf("P-%d", now.UnixMilli()),
		DateStr:        dateStr,
		WorkerID:       workerID,
		WorkerName:     wName,
		WorkerHindi:    wHindi,
		PunchType:      strings.ToUpper(punchType),
		TimeStr:        timeStr,
		DistanceMeters: distMeters,
		Source:         source,
		RecordedAt:     now.Format("2006-01-02T15:04:05"),
	}
	ws.LivePunches = append([]models.LivePunch{rec}, ws.LivePunches...)
	s.saveLocked()
	return &rec, nil
}

func (s *JSONFallbackStore) GetPunchesForMonth(_ context.Context, code string, year, month int) ([]models.LivePunch, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ws, ok := s.data.Workspaces[strings.ToUpper(strings.TrimSpace(code))]
	if !ok {
		return nil, ErrNotFound
	}
	prefix := fmt.Sprintf("%04d-%02d-", year, month)
	var out []models.LivePunch
	for _, p := range ws.LivePunches {
		if strings.HasPrefix(p.DateStr, prefix) {
			out = append(out, p)
		}
	}
	return out, nil
}

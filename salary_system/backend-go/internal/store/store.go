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
	"math"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"haaziri/salary_system/backend-go/internal/calculator"
	"haaziri/salary_system/backend-go/internal/faceutil"
	"haaziri/salary_system/backend-go/internal/models"
)

// ErrNotFound is returned when a workspace or entity does not exist.
var ErrNotFound = errors.New("not found")

// ErrBackupPINRequired is returned when enrolling a worker face without an existing PIN or backup PIN.
var ErrBackupPINRequired = errors.New("backup pin required")

// ErrInvalidBackupPIN is returned when a backup PIN is not 4 to 6 ASCII digits.
var ErrInvalidBackupPIN = errors.New("backup pin must be 4 to 6 digits")

// ErrInvalidFacePayload is returned when an enrolled face embedding or thumbnail fails validation.
var ErrInvalidFacePayload = errors.New("invalid face payload")

var idSeq atomic.Uint64

func nextID(prefix string, now time.Time) string {
	n := idSeq.Add(1)
	return fmt.Sprintf("%s-%d-%d", prefix, now.UnixMilli(), n)
}

// UpdateWorkspacePayload carries partial workspace configuration updates.
type UpdateWorkspacePayload struct {
	CompanyName    *string                   `json:"company_name,omitempty"`
	CompanySubtext *string                   `json:"company_subtext,omitempty"`
	LogoFilename   *string                   `json:"logo_filename,omitempty"`
	LogoURL        *string                   `json:"logo_url,omitempty"`
	Rules          map[string]any            `json:"rules,omitempty"`
	SalaryConfig   map[string]any            `json:"salary_config,omitempty"`
	Geofence       map[string]any            `json:"geofence,omitempty"`
	Notifications  map[string]any            `json:"notifications,omitempty"`
	Shifts         *[]models.ShiftDefinition `json:"shifts,omitempty"`
}

// WorkerInput represents incoming worker creation or update fields.
type WorkerInput struct {
	WorkerID      string  `json:"worker_id"`
	Name          string  `json:"name"`
	HindiName     string  `json:"hindi_name"`
	Role          string  `json:"role"`
	DailyWage     float64 `json:"daily_wage"`
	MonthlySalary float64 `json:"monthly_salary"`
	PayType       string  `json:"pay_type"` // "monthly_ot", "monthly_no_ot", "hourly"
	PIN           string  `json:"pin,omitempty"`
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
	DeleteWorker(ctx context.Context, code, workerID string) error
	VerifyWorkerPIN(ctx context.Context, code, workerID, pin string) (bool, error)
	SetWorkerFace(ctx context.Context, code, workerID string, embedding []float64, thumbDataURL, backupPIN string) (*models.WorkerProfile, error)
	ClearWorkerFace(ctx context.Context, code, workerID string) (*models.WorkerProfile, error)
	GetWorkerFaceRecords(ctx context.Context, code string) ([]models.WorkerFaceRecord, error)
	GetWorkerRecentPunch(ctx context.Context, code, workerID, todayStr, yesterdayStr string) (dateStr, timeStr, punchType string, err error)
	RecordPunch(ctx context.Context, code, workerID, punchType, dateStr, timeStr string, distMeters float64, source string) (*models.LivePunch, error)
	GetPunchesForMonth(ctx context.Context, code string, year, month int) ([]models.LivePunch, error)
	CreateNotification(ctx context.Context, n models.OwnerNotification) (*models.OwnerNotification, error)
	ListNotifications(ctx context.Context, code string, limit int) ([]models.OwnerNotification, int, error)
	MarkNotificationsRead(ctx context.Context, code string, ids []string) (int, error)
	UpsertPushSubscription(ctx context.Context, sub models.PushSubscription) error
	ListPushSubscriptions(ctx context.Context, code string) ([]models.PushSubscription, error)
	DeletePushSubscription(ctx context.Context, code, endpoint string) error
	DeleteWorkspace(ctx context.Context, code string) error
	DeletePunches(ctx context.Context, code string, ids []string) (int64, error)
	GetOrCreateVAPIDKeys(ctx context.Context, gen func() (models.VAPIDKeys, error)) (models.VAPIDKeys, error)
	Close()
}

var (
	_ Store = (*PostgresStore)(nil)
	_ Store = (*JSONFallbackStore)(nil)
)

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

func isValidBackupPIN(pin string) bool {
	if len(pin) < 4 || len(pin) > 6 {
		return false
	}
	for i := 0; i < len(pin); i++ {
		if pin[i] < '0' || pin[i] > '9' {
			return false
		}
	}
	return true
}

func companyWorkerKey(code, workerID string) string {
	return strings.ToUpper(strings.TrimSpace(code)) + ":" + strings.TrimSpace(workerID)
}

func normalizeWorkerProfile(wk *models.WorkerProfile) {
	if wk.PayType == "" {
		wk.PayType = "monthly_ot"
	}
	if wk.MonthlySalary <= 0 && wk.DailyWage > 0 {
		if wk.PayType == "hourly" {
			wk.MonthlySalary = wk.DailyWage
		} else {
			wk.MonthlySalary = math.Round(wk.DailyWage*26.0*100) / 100
		}
	}
}

func validateFaceEnrollmentInput(embedding []float64, thumbDataURL, backupPIN string) ([]float64, string, string, error) {
	normEmb, err := faceutil.NormalizeEmbedding(embedding)
	if err != nil {
		return nil, "", "", fmt.Errorf("%w: %v", ErrInvalidFacePayload, err)
	}
	cleanThumb, err := faceutil.ValidateThumbDataURL(thumbDataURL)
	if err != nil {
		return nil, "", "", fmt.Errorf("%w: %v", ErrInvalidFacePayload, err)
	}
	trimmedPIN := strings.TrimSpace(backupPIN)
	if trimmedPIN != "" && !isValidBackupPIN(trimmedPIN) {
		return nil, "", "", ErrInvalidBackupPIN
	}
	return normEmb, cleanThumb, trimmedPIN, nil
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

func applyNotificationPatch(current models.NotificationConfig, patch map[string]any) models.NotificationConfig {
	if len(patch) == 0 {
		return current
	}
	prevToken := current.TelegramBotToken
	cleaned := make(map[string]any, len(patch))
	clearToken := false
	for k, v := range patch {
		switch k {
		case "has_telegram_token", "telegram_token_mask":
			continue
		case "clear_telegram_token":
			if b, ok := v.(bool); ok && b {
				clearToken = true
			}
		case "telegram_bot_token":
			if s, ok := v.(string); ok {
				trimmed := strings.TrimSpace(s)
				if trimmed != "" {
					cleaned[k] = trimmed
				}
			}
		default:
			cleaned[k] = v
		}
	}
	updated := mergeJSONMap(current, cleaned)
	if clearToken {
		updated.TelegramBotToken = ""
	} else if _, provided := cleaned["telegram_bot_token"]; !provided {
		updated.TelegramBotToken = prevToken
	}
	updated.TelegramChatID = strings.TrimSpace(updated.TelegramChatID)
	updated.WebhookURL = strings.TrimSpace(updated.WebhookURL)
	updated.HasTelegramToken = false
	updated.TelegramTokenMask = ""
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
	workspacesExist := s.pool.QueryRow(ctx, `SELECT to_regclass('public.workspaces')::text`).Scan(&existing) == nil && existing != nil

	ddl := `
	CREATE TABLE IF NOT EXISTS public.workspaces (
		company_id TEXT PRIMARY KEY,
		owner_id UUID NULL,
		owner_email TEXT,
		company_name TEXT NOT NULL,
		company_subtext TEXT NOT NULL DEFAULT '',
		logo_filename TEXT,
		logo_url TEXT,
		rules JSONB NOT NULL DEFAULT '{"food_break_minutes":30,"grace_period_minutes":10,"standard_net_hours":8.0,"negative_ot_enabled":true,"late_entry_shifts_end":true,"early_entry_counts_ot":false,"sunday_is_full_ot":true,"marked_holidays":[],"double_shift_merge_threshold_mins":30}'::jsonb,
		salary_config JSONB NOT NULL DEFAULT '{"wage_type":"daily","base_rate":700.0,"standard_monthly_days":26,"standard_hours_per_day":8.0,"ot_multiplier":1.0,"deductions":0.0}'::jsonb,
		geofence JSONB NOT NULL DEFAULT '{"enabled":true,"latitude":28.5355,"longitude":77.2732,"radius_meters":150}'::jsonb,
		notification_config JSONB NOT NULL DEFAULT '{"enabled":true,"notify_on_in":true,"notify_on_out":true,"sound_enabled":true,"voice_enabled":false,"browser_push_enabled":true,"telegram_enabled":false,"webhook_enabled":false}'::jsonb,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);
	ALTER TABLE public.workspaces ADD COLUMN IF NOT EXISTS notification_config JSONB NOT NULL DEFAULT '{"enabled":true,"notify_on_in":true,"notify_on_out":true,"sound_enabled":true,"voice_enabled":false,"browser_push_enabled":true,"telegram_enabled":false,"webhook_enabled":false}'::jsonb;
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
		monthly_salary DOUBLE PRECISION NOT NULL DEFAULT 0.0,
		pay_type TEXT NOT NULL DEFAULT 'monthly_ot',
		pin_hash TEXT,
		face_embedding JSONB NULL,
		face_thumb TEXT NULL,
		face_enrolled_at TIMESTAMPTZ NULL,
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

	CREATE TABLE IF NOT EXISTS public.owner_notifications (
		id TEXT PRIMARY KEY,
		company_id TEXT NOT NULL REFERENCES public.workspaces(company_id) ON DELETE CASCADE,
		punch_id TEXT NOT NULL DEFAULT '',
		worker_id TEXT NOT NULL,
		worker_name TEXT NOT NULL,
		worker_hindi TEXT NOT NULL DEFAULT '',
		punch_type TEXT NOT NULL CHECK (punch_type IN ('IN', 'OUT', 'TEST')),
		date_str TEXT NOT NULL,
		time_str TEXT NOT NULL,
		distance_meters DOUBLE PRECISION NOT NULL DEFAULT 0,
		title TEXT NOT NULL,
		message TEXT NOT NULL,
		is_read BOOLEAN NOT NULL DEFAULT FALSE,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);
	CREATE INDEX IF NOT EXISTS idx_owner_notifications_company_created ON public.owner_notifications (company_id, created_at DESC);
	CREATE INDEX IF NOT EXISTS idx_owner_notifications_company_unread ON public.owner_notifications (company_id, is_read) WHERE is_read = FALSE;

	CREATE TABLE IF NOT EXISTS public.push_subscriptions (
		id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		company_id TEXT NOT NULL REFERENCES public.workspaces(company_id) ON DELETE CASCADE,
		endpoint TEXT NOT NULL,
		p256dh TEXT NOT NULL,
		auth TEXT NOT NULL,
		user_agent TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		UNIQUE (company_id, endpoint)
	);
	CREATE INDEX IF NOT EXISTS idx_push_subscriptions_company ON public.push_subscriptions (company_id);

	CREATE TABLE IF NOT EXISTS public.app_settings (
		key TEXT PRIMARY KEY,
		value JSONB NOT NULL,
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

	ALTER TABLE public.workspaces ENABLE ROW LEVEL SECURITY;
	ALTER TABLE public.shifts ENABLE ROW LEVEL SECURITY;
	ALTER TABLE public.workers ENABLE ROW LEVEL SECURITY;
	ALTER TABLE public.punches ENABLE ROW LEVEL SECURITY;
	ALTER TABLE public.owner_notifications ENABLE ROW LEVEL SECURITY;
	ALTER TABLE public.push_subscriptions ENABLE ROW LEVEL SECURITY;
	ALTER TABLE public.app_settings ENABLE ROW LEVEL SECURITY;

	ALTER TABLE public.workers ADD COLUMN IF NOT EXISTS monthly_salary DOUBLE PRECISION NOT NULL DEFAULT 0.0;
	ALTER TABLE public.workers ADD COLUMN IF NOT EXISTS pay_type TEXT NOT NULL DEFAULT 'monthly_ot';
	ALTER TABLE public.workers ADD COLUMN IF NOT EXISTS face_embedding JSONB NULL;
	ALTER TABLE public.workers ADD COLUMN IF NOT EXISTS face_thumb TEXT NULL;
	ALTER TABLE public.workers ADD COLUMN IF NOT EXISTS face_enrolled_at TIMESTAMPTZ NULL;
	`
	if _, err := s.pool.Exec(ctx, ddl); err != nil {
		return err
	}
	if workspacesExist {
		return nil
	}

	seedDDL := `
	INSERT INTO public.workspaces (company_id, company_name, company_subtext, logo_filename, rules, salary_config)
	VALUES (
		'APEX-882',
		'Apex Precision Engineering Works Ltd.',
		'Plot No. 42, Okhla Industrial Area Phase-III, New Delhi - 110020',
		'company_logo.png',
		'{"food_break_minutes":30,"grace_period_minutes":10,"standard_net_hours":8.0,"negative_ot_enabled":true,"late_entry_shifts_end":true,"early_entry_counts_ot":false,"sunday_is_full_ot":true,"marked_holidays":["2026-10-02","2026-10-20"],"double_shift_merge_threshold_mins":30}'::jsonb,
		'{"wage_type":"daily","base_rate":700.0,"standard_monthly_days":26,"standard_hours_per_day":8.0,"ot_multiplier":1.0,"deductions":500.0}'::jsonb
	)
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
	_, err := s.pool.Exec(ctx, seedDDL)
	return err
}

func (s *PostgresStore) ListWorkspacesSummary(ctx context.Context, ownerID string) ([]models.WorkspaceSummary, error) {
	trimmedOwner := strings.TrimSpace(ownerID)
	var rows pgx.Rows
	var err error
	if trimmedOwner == "" {
		q := `
			SELECT w.company_id, w.company_name,
				(SELECT COUNT(*) FROM public.workers wk WHERE wk.company_id = w.company_id) AS worker_count,
				(SELECT COUNT(*) FROM public.shifts sh WHERE sh.company_id = w.company_id) AS shift_count
			FROM public.workspaces w
			WHERE w.owner_id IS NULL
			ORDER BY w.created_at ASC, w.company_id ASC
		`
		rows, err = s.pool.Query(ctx, q)
	} else {
		q := `
			SELECT w.company_id, w.company_name,
				(SELECT COUNT(*) FROM public.workers wk WHERE wk.company_id = w.company_id) AS worker_count,
				(SELECT COUNT(*) FROM public.shifts sh WHERE sh.company_id = w.company_id) AS shift_count
			FROM public.workspaces w
			WHERE w.owner_id = $1::uuid
			ORDER BY w.created_at ASC, w.company_id ASC
		`
		rows, err = s.pool.Query(ctx, q, trimmedOwner)
	}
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
	var rulesRaw, salaryRaw, geoRaw, notifRaw []byte

	err := s.pool.QueryRow(ctx, `
		SELECT company_id, owner_id::text, owner_email, company_name, company_subtext,
		       logo_filename, logo_url, rules, salary_config, geofence, notification_config
		FROM public.workspaces
		WHERE company_id = $1
	`, normCode).Scan(
		&ws.CompanyID, &ownerID, &ownerEmail, &ws.CompanyName, &ws.CompanySubtext,
		&logoFilename, &logoURL, &rulesRaw, &salaryRaw, &geoRaw, &notifRaw,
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
	ws.Notifications = models.DefaultNotificationConfig()
	_ = json.Unmarshal(notifRaw, &ws.Notifications)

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
		SELECT worker_id, name, hindi_name, role, daily_wage,
		       COALESCE(monthly_salary, 0.0), COALESCE(pay_type, 'monthly_ot'),
		       (pin_hash IS NOT NULL AND pin_hash <> '') AS has_pin,
		       (face_embedding IS NOT NULL) AS has_face,
		       COALESCE(to_char(face_enrolled_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '') AS face_enrolled_at
		FROM public.workers WHERE company_id = $1 ORDER BY id ASC
	`, normCode)
	if err != nil {
		return nil, err
	}
	defer workerRows.Close()
	ws.Workers = make([]models.WorkerProfile, 0)
	for workerRows.Next() {
		wk, err := scanWorkerProfile(workerRows, false)
		if err != nil {
			return nil, err
		}
		ws.Workers = append(ws.Workers, *wk)
	}
	if err := workerRows.Err(); err != nil {
		return nil, err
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

	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM public.owner_notifications WHERE company_id = $1 AND is_read = FALSE
	`, normCode).Scan(&ws.UnreadNotificationCount)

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
	rulesCfg := models.DefaultRulesConfig()
	rulesCfg.MarkedHolidays = []string{}
	salCfg := models.DefaultSalaryConfig()
	salCfg.BaseRate = 0
	salCfg.Deductions = 0

	rulesBytes, _ := json.Marshal(rulesCfg)
	salBytes, _ := json.Marshal(salCfg)
	geoBytes, _ := json.Marshal(models.DefaultGeoFence())
	notifBytes, _ := json.Marshal(models.DefaultNotificationConfig())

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
		INSERT INTO public.workspaces (company_id, owner_id, owner_email, company_name, company_subtext, rules, salary_config, geofence, notification_config)
		VALUES ($1, $2::uuid, $3, $4, $5, $6::jsonb, $7::jsonb, $8::jsonb, $9::jsonb)
	`, code, ownerIDPtr, ownerEmailPtr, strings.TrimSpace(name), sub, string(rulesBytes), string(salBytes), string(geoBytes), string(notifBytes))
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
	if len(payload.Notifications) > 0 {
		ws.Notifications = applyNotificationPatch(ws.Notifications, payload.Notifications)
	}

	rulesBytes, _ := json.Marshal(ws.Rules)
	salBytes, _ := json.Marshal(ws.SalaryConfig)
	geoBytes, _ := json.Marshal(ws.Geofence)
	notifBytes, _ := json.Marshal(ws.Notifications)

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
		    notification_config = $9::jsonb,
		    updated_at = NOW()
		WHERE company_id = $1
	`, ws.CompanyID, ws.CompanyName, ws.CompanySubtext, ws.LogoFilename, ws.LogoURL, string(rulesBytes), string(salBytes), string(geoBytes), string(notifBytes))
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
	payType := strings.TrimSpace(input.PayType)
	if payType == "" {
		payType = "monthly_ot"
	}
	salary := input.MonthlySalary
	wage := input.DailyWage
	if salary > 0 {
		if wage <= 0 {
			if payType == "hourly" {
				wage = salary * 8.0
			} else {
				wage = math.Round(salary/26.0*100) / 100
			}
		}
	} else if wage > 0 {
		if payType == "hourly" {
			salary = wage
		} else {
			salary = math.Round(wage*26.0*100) / 100
		}
	} else {
		salary = 18200.0
		wage = 700.0
	}

	pinHash := hashWorkerPIN(normCode, wid, input.PIN)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO public.workers (company_id, worker_id, name, hindi_name, role, daily_wage, monthly_salary, pay_type, pin_hash)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, ''))
		ON CONFLICT (company_id, worker_id) DO UPDATE SET
			name = EXCLUDED.name,
			hindi_name = EXCLUDED.hindi_name,
			role = EXCLUDED.role,
			daily_wage = EXCLUDED.daily_wage,
			monthly_salary = EXCLUDED.monthly_salary,
			pay_type = EXCLUDED.pay_type,
			pin_hash = COALESCE(NULLIF(EXCLUDED.pin_hash, ''), public.workers.pin_hash)
	`, normCode, wid, name, hi, role, wage, salary, payType, pinHash)
	if err != nil {
		return nil, err
	}

	var hasPIN, hasFace bool
	var faceEnrolledAt string
	if err := s.pool.QueryRow(ctx, `
		SELECT (pin_hash IS NOT NULL AND pin_hash <> ''),
		       (face_embedding IS NOT NULL),
		       COALESCE(to_char(face_enrolled_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '')
		FROM public.workers WHERE company_id=$1 AND worker_id=$2
	`, normCode, wid).Scan(&hasPIN, &hasFace, &faceEnrolledAt); err != nil {
		return nil, err
	}

	return &models.WorkerProfile{
		WorkerID:       wid,
		Name:           name,
		HindiName:      hi,
		Role:           role,
		DailyWage:      wage,
		MonthlySalary:  salary,
		PayType:        payType,
		HasPIN:         hasPIN,
		HasFace:        hasFace,
		FaceEnrolledAt: faceEnrolledAt,
	}, nil
}

func scanWorkerProfile(row pgx.Row, includeThumb bool) (*models.WorkerProfile, error) {
	var wk models.WorkerProfile
	var err error
	if includeThumb {
		err = row.Scan(
			&wk.WorkerID, &wk.Name, &wk.HindiName, &wk.Role, &wk.DailyWage,
			&wk.MonthlySalary, &wk.PayType, &wk.HasPIN, &wk.HasFace, &wk.FaceEnrolledAt, &wk.FaceThumb,
		)
	} else {
		err = row.Scan(
			&wk.WorkerID, &wk.Name, &wk.HindiName, &wk.Role, &wk.DailyWage,
			&wk.MonthlySalary, &wk.PayType, &wk.HasPIN, &wk.HasFace, &wk.FaceEnrolledAt,
		)
	}
	if err != nil {
		return nil, err
	}
	normalizeWorkerProfile(&wk)
	return &wk, nil
}

func (s *PostgresStore) SetWorkerFace(ctx context.Context, code, workerID string, embedding []float64, thumbDataURL, backupPIN string) (*models.WorkerProfile, error) {
	normEmb, cleanThumb, trimmedPIN, err := validateFaceEnrollmentInput(embedding, thumbDataURL, backupPIN)
	if err != nil {
		return nil, err
	}
	normCode := strings.ToUpper(strings.TrimSpace(code))
	wid := strings.TrimSpace(workerID)
	if normCode == "" || wid == "" {
		return nil, ErrNotFound
	}

	var hasExistingPIN bool
	err = s.pool.QueryRow(ctx, `
		SELECT (pin_hash IS NOT NULL AND pin_hash <> '')
		FROM public.workers
		WHERE company_id = $1 AND worker_id = $2
	`, normCode, wid).Scan(&hasExistingPIN)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !hasExistingPIN && trimmedPIN == "" {
		return nil, ErrBackupPINRequired
	}

	embBytes, err := json.Marshal(normEmb)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidFacePayload, err)
	}
	pinHash := hashWorkerPIN(normCode, wid, trimmedPIN)

	row := s.pool.QueryRow(ctx, `
		UPDATE public.workers
		SET face_embedding = $3::jsonb,
		    face_thumb = NULLIF($4, ''),
		    face_enrolled_at = NOW(),
		    pin_hash = COALESCE(NULLIF($5, ''), pin_hash)
		WHERE company_id = $1 AND worker_id = $2
		RETURNING worker_id, name, hindi_name, role, daily_wage,
		          COALESCE(monthly_salary, 0.0), COALESCE(pay_type, 'monthly_ot'),
		          (pin_hash IS NOT NULL AND pin_hash <> ''),
		          (face_embedding IS NOT NULL),
		          COALESCE(to_char(face_enrolled_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
		          COALESCE(face_thumb, '')
	`, normCode, wid, string(embBytes), cleanThumb, pinHash)
	wk, err := scanWorkerProfile(row, true)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return wk, nil
}

func (s *PostgresStore) ClearWorkerFace(ctx context.Context, code, workerID string) (*models.WorkerProfile, error) {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	wid := strings.TrimSpace(workerID)
	if normCode == "" || wid == "" {
		return nil, ErrNotFound
	}
	row := s.pool.QueryRow(ctx, `
		UPDATE public.workers
		SET face_embedding = NULL,
		    face_thumb = NULL,
		    face_enrolled_at = NULL
		WHERE company_id = $1 AND worker_id = $2
		RETURNING worker_id, name, hindi_name, role, daily_wage,
		          COALESCE(monthly_salary, 0.0), COALESCE(pay_type, 'monthly_ot'),
		          (pin_hash IS NOT NULL AND pin_hash <> ''),
		          (face_embedding IS NOT NULL),
		          COALESCE(to_char(face_enrolled_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '')
	`, normCode, wid)
	wk, err := scanWorkerProfile(row, false)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return wk, nil
}

func (s *PostgresStore) GetWorkerFaceRecords(ctx context.Context, code string) ([]models.WorkerFaceRecord, error) {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	if normCode == "" {
		return nil, ErrNotFound
	}
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.workspaces WHERE company_id=$1)`, normCode).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}

	rows, err := s.pool.Query(ctx, `
		SELECT worker_id, name, hindi_name,
		       (pin_hash IS NOT NULL AND pin_hash <> '') AS has_pin,
		       face_embedding,
		       COALESCE(face_thumb, '')
		FROM public.workers
		WHERE company_id = $1 AND face_embedding IS NOT NULL
		ORDER BY id ASC
	`, normCode)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]models.WorkerFaceRecord, 0)
	for rows.Next() {
		var rec models.WorkerFaceRecord
		var embRaw []byte
		if err := rows.Scan(&rec.WorkerID, &rec.Name, &rec.HindiName, &rec.HasPIN, &embRaw, &rec.FaceThumb); err != nil {
			return nil, err
		}
		if len(embRaw) == 0 {
			continue
		}
		if err := json.Unmarshal(embRaw, &rec.FaceEmbedding); err != nil {
			return nil, err
		}
		if len(rec.FaceEmbedding) == 0 {
			continue
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetWorkerRecentPunch(ctx context.Context, code, workerID, todayStr, yesterdayStr string) (dateStr, timeStr, punchType string, err error) {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	wid := strings.TrimSpace(workerID)
	if normCode == "" || wid == "" {
		return "", "", "", nil
	}
	err = s.pool.QueryRow(ctx, `
		SELECT date_str, time_str, punch_type
		FROM public.punches
		WHERE company_id = $1
		  AND worker_id = $2
		  AND date_str IN ($3, $4)
		ORDER BY date_str DESC, time_str DESC, recorded_at DESC
		LIMIT 1
	`, normCode, wid, todayStr, yesterdayStr).Scan(&dateStr, &timeStr, &punchType)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", nil
	}
	if err != nil {
		return "", "", "", err
	}
	return dateStr, timeStr, punchType, nil
}

func (s *PostgresStore) DeleteWorker(ctx context.Context, code, workerID string) error {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	wid := strings.TrimSpace(workerID)
	tag, err := s.pool.Exec(ctx, `DELETE FROM public.workers WHERE company_id = $1 AND worker_id = $2`, normCode, wid)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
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
		ID:             nextID("P", now),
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

func (s *PostgresStore) CreateNotification(ctx context.Context, n models.OwnerNotification) (*models.OwnerNotification, error) {
	now := time.Now().UTC()
	if n.ID == "" {
		n.ID = nextID("N", now)
	}
	n.CompanyID = strings.ToUpper(strings.TrimSpace(n.CompanyID))
	n.PunchType = strings.ToUpper(strings.TrimSpace(n.PunchType))
	if n.CreatedAt == "" {
		n.CreatedAt = now.Format(time.RFC3339)
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO public.owner_notifications
			(id, company_id, punch_id, worker_id, worker_name, worker_hindi, punch_type, date_str, time_str, distance_meters, title, message, is_read, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`, n.ID, n.CompanyID, n.PunchID, n.WorkerID, n.WorkerName, n.WorkerHindi, n.PunchType, n.DateStr, n.TimeStr, n.DistanceMeters, n.Title, n.Message, n.IsRead, now)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func (s *PostgresStore) ListNotifications(ctx context.Context, code string, limit int) ([]models.OwnerNotification, int, error) {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, company_id, punch_id, worker_id, worker_name, worker_hindi, punch_type, date_str, time_str, distance_meters, title, message, is_read, created_at
		FROM public.owner_notifications
		WHERE company_id = $1
		ORDER BY created_at DESC
		LIMIT $2
	`, normCode, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]models.OwnerNotification, 0)
	for rows.Next() {
		var n models.OwnerNotification
		var createdAt time.Time
		if err := rows.Scan(&n.ID, &n.CompanyID, &n.PunchID, &n.WorkerID, &n.WorkerName, &n.WorkerHindi, &n.PunchType, &n.DateStr, &n.TimeStr, &n.DistanceMeters, &n.Title, &n.Message, &n.IsRead, &createdAt); err != nil {
			return nil, 0, err
		}
		n.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	var unread int
	if err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM public.owner_notifications WHERE company_id = $1 AND is_read = FALSE
	`, normCode).Scan(&unread); err != nil {
		return nil, 0, err
	}
	return out, unread, nil
}

func (s *PostgresStore) MarkNotificationsRead(ctx context.Context, code string, ids []string) (int, error) {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	if len(ids) == 0 {
		if _, err := s.pool.Exec(ctx, `
			UPDATE public.owner_notifications SET is_read = TRUE WHERE company_id = $1 AND is_read = FALSE
		`, normCode); err != nil {
			return 0, err
		}
	} else {
		rawIDs, _ := json.Marshal(ids)
		if _, err := s.pool.Exec(ctx, `
			UPDATE public.owner_notifications
			SET is_read = TRUE
			WHERE company_id = $1
			  AND is_read = FALSE
			  AND id IN (SELECT jsonb_array_elements_text($2::jsonb))
		`, normCode, string(rawIDs)); err != nil {
			return 0, err
		}
	}

	var unread int
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM public.owner_notifications WHERE company_id = $1 AND is_read = FALSE
	`, normCode).Scan(&unread)
	return unread, err
}

func (s *PostgresStore) UpsertPushSubscription(ctx context.Context, sub models.PushSubscription) error {
	normCode := strings.ToUpper(strings.TrimSpace(sub.CompanyID))
	_, err := s.pool.Exec(ctx, `
		INSERT INTO public.push_subscriptions (company_id, endpoint, p256dh, auth, user_agent, updated_at)
		VALUES ($1, $2, $3, $4, $5, NOW())
		ON CONFLICT (company_id, endpoint) DO UPDATE SET
			p256dh = EXCLUDED.p256dh,
			auth = EXCLUDED.auth,
			user_agent = EXCLUDED.user_agent,
			updated_at = NOW()
	`, normCode, strings.TrimSpace(sub.Endpoint), strings.TrimSpace(sub.P256DH), strings.TrimSpace(sub.Auth), strings.TrimSpace(sub.UserAgent))
	return err
}

func (s *PostgresStore) ListPushSubscriptions(ctx context.Context, code string) ([]models.PushSubscription, error) {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, company_id, endpoint, p256dh, auth, user_agent, created_at
		FROM public.push_subscriptions
		WHERE company_id = $1
		ORDER BY updated_at DESC
	`, normCode)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]models.PushSubscription, 0)
	for rows.Next() {
		var sub models.PushSubscription
		var createdAt time.Time
		if err := rows.Scan(&sub.ID, &sub.CompanyID, &sub.Endpoint, &sub.P256DH, &sub.Auth, &sub.UserAgent, &createdAt); err != nil {
			return nil, err
		}
		sub.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		out = append(out, sub)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeletePushSubscription(ctx context.Context, code, endpoint string) error {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	_, err := s.pool.Exec(ctx, `
		DELETE FROM public.push_subscriptions WHERE company_id = $1 AND endpoint = $2
	`, normCode, strings.TrimSpace(endpoint))
	return err
}

func (s *PostgresStore) DeleteWorkspace(ctx context.Context, code string) error {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	tag, err := s.pool.Exec(ctx, `DELETE FROM public.workspaces WHERE company_id = $1`, normCode)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) DeletePunches(ctx context.Context, code string, ids []string) (int64, error) {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	if len(ids) == 0 {
		tag, err := s.pool.Exec(ctx, `DELETE FROM public.punches WHERE company_id = $1`, normCode)
		if err != nil {
			return 0, err
		}
		return tag.RowsAffected(), nil
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM public.punches WHERE company_id = $1 AND id = ANY($2)`, normCode, ids)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s *PostgresStore) GetOrCreateVAPIDKeys(ctx context.Context, gen func() (models.VAPIDKeys, error)) (models.VAPIDKeys, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT value FROM public.app_settings WHERE key = 'vapid_keys'`).Scan(&raw)
	if err == nil {
		var keys models.VAPIDKeys
		if json.Unmarshal(raw, &keys) == nil && keys.PublicKey != "" && keys.PrivateKey != "" {
			return keys, nil
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return models.VAPIDKeys{}, err
	}

	generated, err := gen()
	if err != nil {
		return models.VAPIDKeys{}, err
	}
	valBytes, _ := json.Marshal(generated)
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO public.app_settings (key, value, updated_at)
		VALUES ('vapid_keys', $1::jsonb, NOW())
		ON CONFLICT (key) DO NOTHING
	`, string(valBytes)); err != nil {
		return models.VAPIDKeys{}, err
	}

	if err := s.pool.QueryRow(ctx, `SELECT value FROM public.app_settings WHERE key = 'vapid_keys'`).Scan(&raw); err == nil {
		var stored models.VAPIDKeys
		if json.Unmarshal(raw, &stored) == nil && stored.PublicKey != "" && stored.PrivateKey != "" {
			return stored, nil
		}
	}
	return generated, nil
}

// ----------------------------------------------------------------------
// JSONFallbackStore (used locally before DATABASE_URL is connected)
// ----------------------------------------------------------------------

type jsonRoot struct {
	Workspaces        map[string]*models.Workspace          `json:"workspaces"`
	Notifications     map[string][]models.OwnerNotification `json:"notifications,omitempty"`
	PushSubscriptions map[string][]models.PushSubscription  `json:"push_subscriptions,omitempty"`
	VAPIDKeys         *models.VAPIDKeys                     `json:"vapid_keys,omitempty"`
	Pins              map[string]string                     `json:"pins,omitempty"`
	FaceEmbeddings    map[string][]float64                  `json:"face_embeddings,omitempty"`
	FaceThumbs        map[string]string                     `json:"face_thumbs,omitempty"`
	FaceEnrolledAt    map[string]string                     `json:"face_enrolled_at,omitempty"`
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

func ensureJSONMaps(root *jsonRoot) {
	if root.Notifications == nil {
		root.Notifications = make(map[string][]models.OwnerNotification)
	}
	if root.PushSubscriptions == nil {
		root.PushSubscriptions = make(map[string][]models.PushSubscription)
	}
	if root.Pins == nil {
		root.Pins = make(map[string]string)
	}
	if root.FaceEmbeddings == nil {
		root.FaceEmbeddings = make(map[string][]float64)
	}
	if root.FaceThumbs == nil {
		root.FaceThumbs = make(map[string]string)
	}
	if root.FaceEnrolledAt == nil {
		root.FaceEnrolledAt = make(map[string]string)
	}
}

func (s *JSONFallbackStore) loadOrSeed() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.filePath != "" {
		if raw, err := os.ReadFile(s.filePath); err == nil {
			var root jsonRoot
			if json.Unmarshal(raw, &root) == nil && len(root.Workspaces) > 0 {
				var rawRoot struct {
					Workspaces map[string]map[string]json.RawMessage `json:"workspaces"`
				}
				_ = json.Unmarshal(raw, &rawRoot)
				for code, ws := range root.Workspaces {
					if wsFields, ok := rawRoot.Workspaces[code]; ok {
						if _, hasNotif := wsFields["notifications"]; !hasNotif {
							ws.Notifications = models.DefaultNotificationConfig()
						}
					}
				}
				ensureJSONMaps(&root)
				s.pins = make(map[string]string, len(root.Pins))
				for k, v := range root.Pins {
					if v != "" {
						s.pins[k] = v
					}
				}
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
				Notifications:  models.DefaultNotificationConfig(),
				Workers: []models.WorkerProfile{
					{WorkerID: "101", Name: "Ramesh Kumar", HindiName: "रमेश कुमार", Role: "Lathe Operator", DailyWage: 700, MonthlySalary: 18200, PayType: "monthly_ot"},
					{WorkerID: "102", Name: "Suresh Verma", HindiName: "सुरेश वर्मा", Role: "Press Technician", DailyWage: 750, MonthlySalary: 19500, PayType: "monthly_ot"},
					{WorkerID: "103", Name: "Anita Devi", HindiName: "अनीता देवी", Role: "Quality Inspector", DailyWage: 680, MonthlySalary: 17680, PayType: "monthly_ot"},
				},
				LivePunches: []models.LivePunch{},
			},
		},
	}
	ensureJSONMaps(&s.data)
	s.saveLocked()
}

func (s *JSONFallbackStore) saveLocked() {
	s.data.Pins = s.pins
	if s.filePath == "" {
		return
	}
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
	trimmedOwner := strings.TrimSpace(ownerID)
	out := make([]models.WorkspaceSummary, 0, len(s.data.Workspaces))
	for code, ws := range s.data.Workspaces {
		if trimmedOwner == "" {
			if ws.OwnerID != "" {
				continue
			}
		} else if ws.OwnerID != trimmedOwner {
			continue
		}
		out = append(out, models.WorkspaceSummary{
			CompanyID:   code,
			CompanyName: ws.CompanyName,
			WorkerCount: len(ws.Workers),
			ShiftCount:  len(ws.Shifts),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CompanyID < out[j].CompanyID
	})
	return out, nil
}

func (s *JSONFallbackStore) GetWorkspace(_ context.Context, code string) (*models.Workspace, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	normCode := strings.ToUpper(strings.TrimSpace(code))
	ws, ok := s.data.Workspaces[normCode]
	if !ok {
		return nil, ErrNotFound
	}
	cp := cloneWorkspace(ws)
	unread := 0
	for _, n := range s.data.Notifications[normCode] {
		if !n.IsRead {
			unread++
		}
	}
	cp.UnreadNotificationCount = unread
	return cp, nil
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
	rulesCfg := models.DefaultRulesConfig()
	rulesCfg.MarkedHolidays = []string{}
	salCfg := models.DefaultSalaryConfig()
	salCfg.BaseRate = 0
	salCfg.Deductions = 0

	ws := &models.Workspace{
		CompanyID:      code,
		OwnerID:        ownerID,
		OwnerEmail:     ownerEmail,
		CompanyName:    strings.TrimSpace(name),
		CompanySubtext: sub,
		Shifts:         models.DefaultShifts(),
		Rules:          rulesCfg,
		SalaryConfig:   salCfg,
		Geofence:       models.DefaultGeoFence(),
		Notifications:  models.DefaultNotificationConfig(),
		Workers:        []models.WorkerProfile{},
		LivePunches:    []models.LivePunch{},
	}
	s.data.Workspaces[code] = ws
	s.saveLocked()
	return cloneWorkspace(ws), nil
}

func (s *JSONFallbackStore) UpdateWorkspaceConfig(_ context.Context, code string, payload UpdateWorkspacePayload) (*models.Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	normCode := strings.ToUpper(strings.TrimSpace(code))
	ws, ok := s.data.Workspaces[normCode]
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
	if len(payload.Notifications) > 0 {
		ws.Notifications = applyNotificationPatch(ws.Notifications, payload.Notifications)
	}
	if payload.Shifts != nil {
		cleaned := normalizeShifts(*payload.Shifts, ws.Rules.FoodBreakMinutes)
		if len(cleaned) > 0 {
			ws.Shifts = cleaned
		}
	}
	s.saveLocked()
	cp := cloneWorkspace(ws)
	unread := 0
	for _, n := range s.data.Notifications[normCode] {
		if !n.IsRead {
			unread++
		}
	}
	cp.UnreadNotificationCount = unread
	return cp, nil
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
	payType := strings.TrimSpace(input.PayType)
	if payType == "" {
		payType = "monthly_ot"
	}
	salary := input.MonthlySalary
	wage := input.DailyWage
	if salary > 0 {
		if wage <= 0 {
			if payType == "hourly" {
				wage = salary * 8.0
			} else {
				wage = math.Round(salary/26.0*100) / 100
			}
		}
	} else if wage > 0 {
		if payType == "hourly" {
			salary = wage
		} else {
			salary = math.Round(wage*26.0*100) / 100
		}
	} else {
		salary = 18200.0
		wage = 700.0
	}
	key := companyWorkerKey(ws.CompanyID, wid)
	if strings.TrimSpace(input.PIN) != "" {
		s.pins[key] = hashWorkerPIN(ws.CompanyID, wid, input.PIN)
	}
	hasFace := len(s.data.FaceEmbeddings[key]) > 0
	faceEnrolledAt := s.data.FaceEnrolledAt[key]
	existingIdx := -1
	for i := range ws.Workers {
		if ws.Workers[i].WorkerID == wid {
			existingIdx = i
			if !hasFace && ws.Workers[i].HasFace {
				hasFace = true
			}
			if faceEnrolledAt == "" && ws.Workers[i].FaceEnrolledAt != "" {
				faceEnrolledAt = ws.Workers[i].FaceEnrolledAt
			}
			break
		}
	}
	w := models.WorkerProfile{
		WorkerID:       wid,
		Name:           strings.TrimSpace(input.Name),
		HindiName:      hi,
		Role:           role,
		DailyWage:      wage,
		MonthlySalary:  salary,
		PayType:        payType,
		HasPIN:         s.pins[key] != "",
		HasFace:        hasFace,
		FaceEnrolledAt: faceEnrolledAt,
	}
	if existingIdx >= 0 {
		ws.Workers[existingIdx] = w
	} else {
		ws.Workers = append(ws.Workers, w)
	}
	s.saveLocked()
	return &w, nil
}

func deletePrefixedKeys[V any](m map[string]V, prefix string) {
	for k := range m {
		if strings.HasPrefix(k, prefix) {
			delete(m, k)
		}
	}
}

func (s *JSONFallbackStore) findWorkerLocked(code, workerID string) (*models.Workspace, int, string, string, error) {
	normCode := strings.ToUpper(strings.TrimSpace(code))
	wid := strings.TrimSpace(workerID)
	ws, ok := s.data.Workspaces[normCode]
	if !ok || wid == "" {
		return nil, -1, "", "", ErrNotFound
	}
	for i := range ws.Workers {
		if ws.Workers[i].WorkerID == wid {
			return ws, i, normCode, wid, nil
		}
	}
	return nil, -1, "", "", ErrNotFound
}

func (s *JSONFallbackStore) SetWorkerFace(_ context.Context, code, workerID string, embedding []float64, thumbDataURL, backupPIN string) (*models.WorkerProfile, error) {
	normEmb, cleanThumb, trimmedPIN, err := validateFaceEnrollmentInput(embedding, thumbDataURL, backupPIN)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ws, idx, normCode, wid, err := s.findWorkerLocked(code, workerID)
	if err != nil {
		return nil, err
	}

	key := companyWorkerKey(normCode, wid)
	if s.pins[key] == "" && trimmedPIN == "" {
		return nil, ErrBackupPINRequired
	}
	if trimmedPIN != "" {
		s.pins[key] = hashWorkerPIN(normCode, wid, trimmedPIN)
	}

	ensureJSONMaps(&s.data)
	enrolledAt := time.Now().UTC().Format(time.RFC3339)
	s.data.FaceEmbeddings[key] = normEmb
	if cleanThumb != "" {
		s.data.FaceThumbs[key] = cleanThumb
	} else {
		delete(s.data.FaceThumbs, key)
	}
	s.data.FaceEnrolledAt[key] = enrolledAt

	ws.Workers[idx].HasPIN = s.pins[key] != ""
	ws.Workers[idx].HasFace = true
	ws.Workers[idx].FaceEnrolledAt = enrolledAt
	s.saveLocked()

	out := ws.Workers[idx]
	out.FaceThumb = cleanThumb
	return &out, nil
}

func (s *JSONFallbackStore) ClearWorkerFace(_ context.Context, code, workerID string) (*models.WorkerProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ws, idx, normCode, wid, err := s.findWorkerLocked(code, workerID)
	if err != nil {
		return nil, err
	}

	key := companyWorkerKey(normCode, wid)
	delete(s.data.FaceEmbeddings, key)
	delete(s.data.FaceThumbs, key)
	delete(s.data.FaceEnrolledAt, key)

	ws.Workers[idx].HasPIN = s.pins[key] != ""
	ws.Workers[idx].HasFace = false
	ws.Workers[idx].FaceEnrolledAt = ""
	ws.Workers[idx].FaceThumb = ""
	s.saveLocked()

	out := ws.Workers[idx]
	return &out, nil
}

func (s *JSONFallbackStore) GetWorkerFaceRecords(_ context.Context, code string) ([]models.WorkerFaceRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	normCode := strings.ToUpper(strings.TrimSpace(code))
	ws, ok := s.data.Workspaces[normCode]
	if !ok {
		return nil, ErrNotFound
	}

	out := make([]models.WorkerFaceRecord, 0)
	for _, wk := range ws.Workers {
		key := companyWorkerKey(normCode, wk.WorkerID)
		emb := s.data.FaceEmbeddings[key]
		if len(emb) == 0 {
			continue
		}
		embCopy := make([]float64, len(emb))
		copy(embCopy, emb)
		out = append(out, models.WorkerFaceRecord{
			WorkerID:      wk.WorkerID,
			Name:          wk.Name,
			HindiName:     wk.HindiName,
			HasPIN:        s.pins[key] != "",
			FaceEmbedding: embCopy,
			FaceThumb:     s.data.FaceThumbs[key],
		})
	}
	return out, nil
}

func isMoreRecentPunch(candidate, current models.LivePunch) bool {
	if candidate.DateStr != current.DateStr {
		return candidate.DateStr > current.DateStr
	}
	if candidate.TimeStr != current.TimeStr {
		return candidate.TimeStr > current.TimeStr
	}
	return candidate.RecordedAt > current.RecordedAt
}

func (s *JSONFallbackStore) GetWorkerRecentPunch(_ context.Context, code, workerID, todayStr, yesterdayStr string) (dateStr, timeStr, punchType string, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	normCode := strings.ToUpper(strings.TrimSpace(code))
	wid := strings.TrimSpace(workerID)
	ws, ok := s.data.Workspaces[normCode]
	if !ok || wid == "" {
		return "", "", "", nil
	}

	var best models.LivePunch
	found := false
	for _, p := range ws.LivePunches {
		if p.WorkerID != wid {
			continue
		}
		if p.DateStr != todayStr && p.DateStr != yesterdayStr {
			continue
		}
		if !found || isMoreRecentPunch(p, best) {
			best = p
			found = true
		}
	}
	if !found {
		return "", "", "", nil
	}
	return best.DateStr, best.TimeStr, best.PunchType, nil
}

func (s *JSONFallbackStore) DeleteWorker(_ context.Context, code, workerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	normCode := strings.ToUpper(strings.TrimSpace(code))
	ws, ok := s.data.Workspaces[normCode]
	if !ok {
		return ErrNotFound
	}
	wid := strings.TrimSpace(workerID)
	kept := make([]models.WorkerProfile, 0, len(ws.Workers))
	found := false
	for _, w := range ws.Workers {
		if w.WorkerID == wid {
			found = true
			continue
		}
		kept = append(kept, w)
	}
	if !found {
		return ErrNotFound
	}
	ws.Workers = kept
	s.data.Workspaces[normCode] = ws
	key := companyWorkerKey(normCode, wid)
	delete(s.pins, key)
	delete(s.data.FaceEmbeddings, key)
	delete(s.data.FaceThumbs, key)
	delete(s.data.FaceEnrolledAt, key)
	s.saveLocked()
	return nil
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
		ID:             nextID("P", now),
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

func (s *JSONFallbackStore) CreateNotification(_ context.Context, n models.OwnerNotification) (*models.OwnerNotification, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	normCode := strings.ToUpper(strings.TrimSpace(n.CompanyID))
	if _, ok := s.data.Workspaces[normCode]; !ok {
		return nil, ErrNotFound
	}
	now := time.Now().UTC()
	if n.ID == "" {
		n.ID = nextID("N", now)
	}
	n.CompanyID = normCode
	n.PunchType = strings.ToUpper(strings.TrimSpace(n.PunchType))
	if n.CreatedAt == "" {
		n.CreatedAt = now.Format(time.RFC3339)
	}
	if s.data.Notifications == nil {
		s.data.Notifications = make(map[string][]models.OwnerNotification)
	}
	list := append([]models.OwnerNotification{n}, s.data.Notifications[normCode]...)
	if len(list) > 200 {
		list = list[:200]
	}
	s.data.Notifications[normCode] = list
	s.saveLocked()
	return &n, nil
}

func (s *JSONFallbackStore) ListNotifications(_ context.Context, code string, limit int) ([]models.OwnerNotification, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	normCode := strings.ToUpper(strings.TrimSpace(code))
	if _, ok := s.data.Workspaces[normCode]; !ok {
		return nil, 0, ErrNotFound
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	list := s.data.Notifications[normCode]
	unread := 0
	for _, n := range list {
		if !n.IsRead {
			unread++
		}
	}
	nOut := len(list)
	if nOut > limit {
		nOut = limit
	}
	out := make([]models.OwnerNotification, nOut)
	copy(out, list[:nOut])
	return out, unread, nil
}

func (s *JSONFallbackStore) MarkNotificationsRead(_ context.Context, code string, ids []string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	normCode := strings.ToUpper(strings.TrimSpace(code))
	if _, ok := s.data.Workspaces[normCode]; !ok {
		return 0, ErrNotFound
	}
	idSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
	}
	list := s.data.Notifications[normCode]
	unread := 0
	for i := range list {
		if len(idSet) == 0 {
			list[i].IsRead = true
		} else if _, ok := idSet[list[i].ID]; ok {
			list[i].IsRead = true
		}
		if !list[i].IsRead {
			unread++
		}
	}
	s.data.Notifications[normCode] = list
	s.saveLocked()
	return unread, nil
}

func (s *JSONFallbackStore) UpsertPushSubscription(_ context.Context, sub models.PushSubscription) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	normCode := strings.ToUpper(strings.TrimSpace(sub.CompanyID))
	if _, ok := s.data.Workspaces[normCode]; !ok {
		return ErrNotFound
	}
	if s.data.PushSubscriptions == nil {
		s.data.PushSubscriptions = make(map[string][]models.PushSubscription)
	}
	sub.CompanyID = normCode
	sub.Endpoint = strings.TrimSpace(sub.Endpoint)
	sub.P256DH = strings.TrimSpace(sub.P256DH)
	sub.Auth = strings.TrimSpace(sub.Auth)
	sub.UserAgent = strings.TrimSpace(sub.UserAgent)
	if sub.CreatedAt == "" {
		sub.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	list := s.data.PushSubscriptions[normCode]
	replaced := false
	for i := range list {
		if list[i].Endpoint == sub.Endpoint {
			sub.ID = list[i].ID
			list[i] = sub
			replaced = true
			break
		}
	}
	if !replaced {
		sub.ID = nextID("SUB", time.Now())
		list = append(list, sub)
	}
	s.data.PushSubscriptions[normCode] = list
	s.saveLocked()
	return nil
}

func (s *JSONFallbackStore) ListPushSubscriptions(_ context.Context, code string) ([]models.PushSubscription, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	normCode := strings.ToUpper(strings.TrimSpace(code))
	list := s.data.PushSubscriptions[normCode]
	out := make([]models.PushSubscription, len(list))
	copy(out, list)
	return out, nil
}

func (s *JSONFallbackStore) DeletePushSubscription(_ context.Context, code, endpoint string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	normCode := strings.ToUpper(strings.TrimSpace(code))
	target := strings.TrimSpace(endpoint)
	list := s.data.PushSubscriptions[normCode]
	filtered := make([]models.PushSubscription, 0, len(list))
	for _, sub := range list {
		if sub.Endpoint != target {
			filtered = append(filtered, sub)
		}
	}
	s.data.PushSubscriptions[normCode] = filtered
	s.saveLocked()
	return nil
}

func (s *JSONFallbackStore) DeleteWorkspace(_ context.Context, code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	normCode := strings.ToUpper(strings.TrimSpace(code))
	if _, ok := s.data.Workspaces[normCode]; !ok {
		return ErrNotFound
	}
	delete(s.data.Workspaces, normCode)
	delete(s.data.Notifications, normCode)
	delete(s.data.PushSubscriptions, normCode)
	prefix := normCode + ":"
	deletePrefixedKeys(s.pins, prefix)
	deletePrefixedKeys(s.data.FaceEmbeddings, prefix)
	deletePrefixedKeys(s.data.FaceThumbs, prefix)
	deletePrefixedKeys(s.data.FaceEnrolledAt, prefix)
	s.saveLocked()
	return nil
}

func (s *JSONFallbackStore) DeletePunches(_ context.Context, code string, ids []string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	normCode := strings.ToUpper(strings.TrimSpace(code))
	ws, ok := s.data.Workspaces[normCode]
	if !ok {
		return 0, ErrNotFound
	}
	if len(ids) == 0 {
		deleted := int64(len(ws.LivePunches))
		ws.LivePunches = []models.LivePunch{}
		s.data.Workspaces[normCode] = ws
		s.saveLocked()
		return deleted, nil
	}
	idSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
	}
	var kept []models.LivePunch
	var deleted int64
	for _, p := range ws.LivePunches {
		if _, found := idSet[p.ID]; found {
			deleted++
		} else {
			kept = append(kept, p)
		}
	}
	ws.LivePunches = kept
	s.data.Workspaces[normCode] = ws
	s.saveLocked()
	return deleted, nil
}

func (s *JSONFallbackStore) GetOrCreateVAPIDKeys(_ context.Context, gen func() (models.VAPIDKeys, error)) (models.VAPIDKeys, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.VAPIDKeys != nil && s.data.VAPIDKeys.PublicKey != "" && s.data.VAPIDKeys.PrivateKey != "" {
		return *s.data.VAPIDKeys, nil
	}
	keys, err := gen()
	if err != nil {
		return models.VAPIDKeys{}, err
	}
	s.data.VAPIDKeys = &keys
	s.saveLocked()
	return keys, nil
}

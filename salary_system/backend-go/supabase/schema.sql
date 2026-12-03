-- =====================================================================
-- Haaziri (Attendance & Payroll Platform) - Supabase PostgreSQL Schema
-- Run this once inside Supabase Dashboard -> SQL Editor -> New Query
-- =====================================================================

-- 1. Workspaces (Companies / Factories)
CREATE TABLE IF NOT EXISTS public.workspaces (
    company_id TEXT PRIMARY KEY,
    owner_id UUID REFERENCES auth.users(id) ON DELETE SET NULL,
    owner_email TEXT,
    company_name TEXT NOT NULL,
    company_subtext TEXT NOT NULL DEFAULT '',
    logo_filename TEXT,
    logo_url TEXT,
    rules JSONB NOT NULL DEFAULT '{
        "food_break_minutes": 30,
        "grace_period_minutes": 10,
        "standard_net_hours": 8.0,
        "negative_ot_enabled": true,
        "late_entry_shifts_end": true,
        "early_entry_counts_ot": false,
        "sunday_is_full_ot": true,
        "marked_holidays": [],
        "double_shift_merge_threshold_mins": 30
    }'::jsonb,
    salary_config JSONB NOT NULL DEFAULT '{
        "wage_type": "daily",
        "base_rate": 0.0,
        "standard_monthly_days": 26,
        "standard_hours_per_day": 8.0,
        "ot_multiplier": 1.0,
        "deductions": 0.0
    }'::jsonb,
    geofence JSONB NOT NULL DEFAULT '{
        "enabled": true,
        "latitude": 28.5355,
        "longitude": 77.2732,
        "radius_meters": 150
    }'::jsonb,
    notification_config JSONB NOT NULL DEFAULT '{
        "enabled": true,
        "notify_on_in": true,
        "notify_on_out": true,
        "sound_enabled": true,
        "voice_enabled": false,
        "browser_push_enabled": true,
        "telegram_enabled": false,
        "webhook_enabled": false
    }'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE public.workspaces
    ADD COLUMN IF NOT EXISTS notification_config JSONB NOT NULL DEFAULT '{
        "enabled": true,
        "notify_on_in": true,
        "notify_on_out": true,
        "sound_enabled": true,
        "voice_enabled": false,
        "browser_push_enabled": true,
        "telegram_enabled": false,
        "webhook_enabled": false
    }'::jsonb;

CREATE INDEX IF NOT EXISTS idx_workspaces_owner_id
    ON public.workspaces (owner_id);

-- 2. Shifts per Workspace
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

-- 3. Workers per Workspace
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

ALTER TABLE public.workers
    ADD COLUMN IF NOT EXISTS face_embedding JSONB NULL,
    ADD COLUMN IF NOT EXISTS face_thumb TEXT NULL,
    ADD COLUMN IF NOT EXISTS face_enrolled_at TIMESTAMPTZ NULL;

-- 4. Attendance Punches (Live QR/GPS punches + Manual/Imported logs)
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

CREATE INDEX IF NOT EXISTS idx_punches_company_date
    ON public.punches (company_id, date_str DESC, recorded_at DESC);

CREATE INDEX IF NOT EXISTS idx_punches_company_worker_date
    ON public.punches (company_id, worker_id, date_str);

-- 5. Owner Punch Notifications (Persistent Inbox & Unread State)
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

CREATE INDEX IF NOT EXISTS idx_owner_notifications_company_created
    ON public.owner_notifications (company_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_owner_notifications_company_unread
    ON public.owner_notifications (company_id, is_read)
    WHERE is_read = FALSE;

-- 6. Browser Web Push Subscriptions per Company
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

CREATE INDEX IF NOT EXISTS idx_push_subscriptions_company
    ON public.push_subscriptions (company_id);

-- 7. Internal App Settings (e.g., auto-generated VAPID keypair for Web Push)
CREATE TABLE IF NOT EXISTS public.app_settings (
    key TEXT PRIMARY KEY,
    value JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 8. Lock tables with Row Level Security (only Go backend / postgres role accesses them)
ALTER TABLE public.workspaces ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.shifts ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.workers ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.punches ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.owner_notifications ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.push_subscriptions ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.app_settings ENABLE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE public.owner_notifications FROM anon, authenticated;
REVOKE ALL ON TABLE public.push_subscriptions FROM anon, authenticated;
REVOKE ALL ON TABLE public.app_settings FROM anon, authenticated;

-- 6. Create public storage bucket for Company Logos
DO $$
BEGIN
    INSERT INTO storage.buckets (id, name, public)
    VALUES ('company-logos', 'company-logos', true)
    ON CONFLICT (id) DO NOTHING;
EXCEPTION
    WHEN undefined_table OR insufficient_privilege THEN NULL;
END $$;

-- 7. Seed Default Demo Workspace (APEX-882)
INSERT INTO public.workspaces (
    company_id, company_name, company_subtext, logo_filename, rules, salary_config
) VALUES (
    'APEX-882',
    'Apex Precision Engineering Works Ltd.',
    'Plot No. 42, Okhla Industrial Area Phase-III, New Delhi - 110020',
    'company_logo.png',
    '{"food_break_minutes":30,"grace_period_minutes":10,"standard_net_hours":8.0,"negative_ot_enabled":true,"late_entry_shifts_end":true,"early_entry_counts_ot":false,"sunday_is_full_ot":true,"marked_holidays":["2026-10-02","2026-10-20"],"double_shift_merge_threshold_mins":30}'::jsonb,
    '{"wage_type":"daily","base_rate":700.0,"standard_monthly_days":26,"standard_hours_per_day":8.0,"ot_multiplier":1.0,"deductions":500.0}'::jsonb
) ON CONFLICT (company_id) DO NOTHING;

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

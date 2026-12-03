# Haaziri Face-Scanner Attendance Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a free, browser-based face scanner with live eye-blink verification to Haaziri so illiterate employees can punch in and out on personal or shared phones without reading names or typing PINs, while preserving strict server-side verification, GPS geofencing, and backup PIN fallback.

**Architecture:** The phone browser runs MIT-licensed `@vladmandic/human@3.3.6` (cached locally by `sw.js`) to verify a live blink and extract a normalized face embedding vector (~2–4 KB JSON). The Go backend stores enrolled embeddings and optional 96×96 JPEG thumbnails in Supabase PostgreSQL (and local JSON fallback), performs cosine-similarity matching on `POST /api/worker/identify-face`, and enforces face-or-backup-PIN verification inside `POST /api/worker/punch`.

**Tech Stack:** Go 1.25 (`net/http`, `pgx/v5`), Supabase PostgreSQL, Vercel Go serverless runtime, vanilla HTML/CSS/JS, `@vladmandic/human@3.3.6` (CDN + Service Worker cache), Node.js (`node:test`) for JS helper tests.

**Spec:** [docs/superpowers/specs/2026-12-03-face-scanner-punch-design.md](../specs/2026-12-03-face-scanner-punch-design.md)

## Global Constraints

- Zero ongoing cost (₹0 / $0): no paid cloud vision APIs or external ML servers; browser AI via MIT `@vladmandic/human@3.3.6`, matching via pure Go math.
- Keep compiled Go binary lean for Vercel 250 MB bundle limit and 4.5 MB request payload limit: never embed ML weights in `salary_system/assets.go` (`embed.FS`); load JS/models from pinned jsDelivr CDN URLs and cache in `salary_system/static/sw.js`.
- No public biometric leakage: `GET /api/worker/workspace/{code}` exposes `has_face` and `enrolled_face_count` only, never `face_embedding` or `face_thumb`.
- No client-only trust: `POST /api/worker/punch` never trusts a boolean flag and always verifies the submitted `face_embedding` or backup `pin` on the Go server.
- Strict backup PIN policy: every face-enrolled worker must have a 4–6 digit backup PIN (`BACKUP_PIN_REQUIRED` if missing during enrollment); once `has_face` is true, Name-only punching without `face_embedding` or valid `pin` is rejected (`401 FACE_REQUIRED` / `401 INVALID_PIN`).
- Dual persistence parity: every schema/worker change must work identically in `PostgresStore` (with idempotent `EnsureSchema` + `schema.sql`) and `JSONFallbackStore` (`data/workspaces.json`).
- Shared-phone safety & privacy: never bind a device to one worker; reset worker selection/embedding cleanly after each punch; never expose past punch timestamps to the worker screen.

## Review Focus

- **Malformed / poisoned biometric payloads (`NaN`, `Inf`, zero vector, dimension mismatch, oversized `> 32 KB` or non-JPEG `face_thumb`):** Must return `400` cleanly without panicking, storing invalid vectors, or dividing by zero in cosine math (pinned in Task 1 and Task 3).
- **Direct API punch bypass on `POST /api/worker/punch` for face-enrolled workers:** Omitting both `face_embedding` and `pin`, sending an empty/wrong `pin`, or sending a mismatched/wrong-dimension `face_embedding` must return `401 FACE_REQUIRED` / `401 INVALID_PIN` / `401 INVALID_FACE` without recording a punch (pinned in Task 4).
- **Ambiguous lookalike faces & overnight shift boundary at `POST /api/worker/identify-face`:** Two enrolled workers scoring within `FACE_MATCH_MARGIN` (`0.05`) must return `AMBIGUOUS_MATCH`; before `12:00` noon, an unpaired evening `IN` from yesterday (`>= 16:00` or workspace with overnight shifts) suggests `"OUT"`, whereas a forgotten morning `IN` from yesterday (`08:30`) suggests `"IN"` (pinned in Task 3).
- **Static photo spoofing, gate crowding, or incomplete blinks in browser liveness:** Continuous open eyes without a blink transition (`open -> closed -> open`), eyes that close and never reopen, or multiple faces side-by-side in frame must never complete liveness or capture an embedding (pinned in Task 5).
- **Shared-phone bleed-over & missing-PIN edge cases in UI helpers:** Completing or cancelling a punch must clear `selectedWorkerId`, `verifiedFaceEmbedding`, and PIN state before the next worker scans; `has_face && !has_pin` in fallback UI must block submission with guidance rather than hitting `401`, and dashboard enrollment without an existing PIN must require a 4–6 digit backup PIN (pinned in Task 6 and Task 7).

---

### File Structure

| File | Responsibility |
|---|---|
| `salary_system/backend-go/internal/faceutil/faceutil.go` | Pure Go embedding validation, L2 normalization, cosine similarity, match ranking/margin logic, thumbnail validation, env threshold config |
| `salary_system/backend-go/internal/faceutil/faceutil_test.go` | Unit tests for normalization, cosine math, invalid vector rejection, threshold & ambiguity margin |
| `salary_system/backend-go/internal/models/models.go` | `WorkerProfile` (`HasFace`, `FaceEnrolledAt`, `FaceThumb` JSON-hidden) and `WorkerFaceRecord` |
| `salary_system/backend-go/supabase/schema.sql` | `face_embedding`, `face_thumb`, `face_enrolled_at` columns on `public.workers` |
| `salary_system/backend-go/internal/store/store.go` | `Store` face & recent-punch methods on `PostgresStore` (`EnsureSchema`, queries) and `JSONFallbackStore` |
| `salary_system/backend-go/internal/store/store_face_test.go` | Store-level persistence tests for `JSONFallbackStore` (face enrollment, atomic backup PIN, clear, recent punch, restart persistence) |
| `salary_system/backend-go/internal/api/server.go` | Enrollment (`POST`/`DELETE .../face`), `POST /api/worker/identify-face`, `has_face`/`enrolled_face_count` in workspace endpoint, strict face/PIN verification in `handleWorkerPunch` |
| `salary_system/backend-go/internal/api/server_test.go` | End-to-end HTTP tests for enrollment, identification, ambiguity, overnight suggestion, strict punch auth, and privacy |
| `salary_system/static/vendor/face-scanner.js` | Shared browser AI wrapper (`@vladmandic/human@3.3.6` loader, face quality gating, blink state machine, embedding averaging, 96×96 JPEG cropper, shared-phone/fallback state helpers) |
| `salary_system/static/vendor/face-scanner.test.mjs` | Node `node:test` unit suite for blink liveness, static-photo rejection, multi-face guard, embedding averaging, and UI state reset/fallback guards |
| `salary_system/static/sw.js` | Service Worker `fetch` Cache-First caching (`haaziri-face-models-v1`) for pinned `@vladmandic/human@3.3.6` script/models |
| `salary_system/static/dashboard.html` | Worker table Face status badge + Face Enrollment modal (camera capture, photo upload, 96×96 preview, backup PIN field, remove face) |
| `salary_system/static/worker.html` | Service worker registration, default Face Scanner screen with live blink prompt, Confirmation Card (thumb + bilingual voice + pre-selected IN/OUT), shared-phone reset, strict Name + PIN fallback |

---

### Task 1: Face Matching Package (`faceutil`), Go Models, and SQL Schema

**Files:**
- Create: `salary_system/backend-go/internal/faceutil/faceutil.go`
- Create: `salary_system/backend-go/internal/faceutil/faceutil_test.go`
- Modify: `salary_system/backend-go/internal/models/models.go:74-86`
- Modify: `salary_system/backend-go/supabase/schema.sql:83-98`

**Interfaces:**
- Consumes: `models.WorkerFaceRecord` (added in this task)
- Produces:
  - `models.WorkerProfile` fields `HasFace bool`, `FaceEnrolledAt string`, `FaceThumb string` (`json:"-"`)
  - `models.WorkerFaceRecord` struct (`WorkerID`, `Name`, `HindiName`, `HasPIN`, `FaceEmbedding []float64`, `FaceThumb string`)
  - `faceutil.NormalizeEmbedding(raw []float64) ([]float64, error)`
  - `faceutil.CosineSimilarity(a, b []float64) (float64, error)`
  - `faceutil.ValidateThumbDataURL(raw string) (string, error)`
  - `faceutil.MatchThresholdsFromEnv() (threshold, margin float64)` (defaults `0.58`, `0.05`, overridden by `FACE_MATCH_THRESHOLD` / `FACE_MATCH_MARGIN`)
  - `faceutil.MatchCandidates(query []float64, records []models.WorkerFaceRecord, threshold, margin float64) MatchOutcome` (`Matched bool`, `Reason string`, `Record *models.WorkerFaceRecord`, `Score float64`)

- [ ] **Step 1: Add `models` face fields and write failing `faceutil` tests**

Add `HasFace`, `FaceEnrolledAt`, `FaceThumb` (`json:"-"`) to `WorkerProfile` and `WorkerFaceRecord` in `salary_system/backend-go/internal/models/models.go`, then create `salary_system/backend-go/internal/faceutil/faceutil_test.go`:

```go
package faceutil

import (
	"math"
	"strings"
	"testing"

	"haaziri/salary_system/backend-go/internal/models"
)

func unitBasis(dim, idx int) []float64 {
	v := make([]float64, dim)
	v[idx] = 1.0
	return v
}

func TestNormalizeAndValidation(t *testing.T) {
	if _, err := NormalizeEmbedding(make([]float64, 64)); err == nil {
		t.Fatal("expected error for dimension < 128")
	}
	if _, err := NormalizeEmbedding(make([]float64, 2049)); err == nil {
		t.Fatal("expected error for dimension > 2048")
	}
	if _, err := NormalizeEmbedding(make([]float64, 128)); err == nil {
		t.Fatal("expected error for zero vector")
	}
	bad := unitBasis(128, 0)
	bad[1] = math.NaN()
	if _, err := NormalizeEmbedding(bad); err == nil {
		t.Fatal("expected error for NaN")
	}
	bad[1] = math.Inf(1)
	if _, err := NormalizeEmbedding(bad); err == nil {
		t.Fatal("expected error for Inf")
	}

	raw := make([]float64, 128)
	raw[0] = 3
	raw[1] = 4
	norm, err := NormalizeEmbedding(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if math.Abs(norm[0]-0.6) > 1e-9 || math.Abs(norm[1]-0.8) > 1e-9 {
		t.Fatalf("unexpected normalized values: %v %v", norm[0], norm[1])
	}
}

func TestValidateThumbDataURL(t *testing.T) {
	if got, err := ValidateThumbDataURL(""); err != nil || got != "" {
		t.Fatalf("empty thumb should pass, got %q err=%v", got, err)
	}
	if _, err := ValidateThumbDataURL("data:image/png;base64,AAAA"); err == nil {
		t.Fatal("expected non-JPEG thumb rejection")
	}
	oversized := "data:image/jpeg;base64," + strings.Repeat("A", 33*1024)
	if _, err := ValidateThumbDataURL(oversized); err == nil {
		t.Fatal("expected >32KB thumb rejection")
	}
	ok := "data:image/jpeg;base64,/9j/4AAQ"
	if got, err := ValidateThumbDataURL(ok); err != nil || got != ok {
		t.Fatalf("valid JPEG thumb failed: %q %v", got, err)
	}
}

func TestMatchCandidates(t *testing.T) {
	w1 := unitBasis(128, 0)
	w2 := unitBasis(128, 1)
	records := []models.WorkerFaceRecord{
		{WorkerID: "101", Name: "Ramesh", FaceEmbedding: w1},
		{WorkerID: "102", Name: "Suresh", FaceEmbedding: w2},
	}

	// Empty enrolled list
	if res := MatchCandidates(w1, nil, 0.58, 0.05); res.Matched || res.Reason != "NO_ENROLLED_FACES" {
		t.Fatalf("expected NO_ENROLLED_FACES, got %+v", res)
	}

	// Strong clear match
	q := make([]float64, 128)
	q[0], q[1] = 0.95, 0.2
	if res := MatchCandidates(q, records, 0.58, 0.05); !res.Matched || res.Record.WorkerID != "101" {
		t.Fatalf("expected worker 101 match, got %+v", res)
	}

	// Ambiguous match (within 0.05 margin)
	amb := make([]float64, 128)
	amb[0], amb[1] = 0.72, 0.69
	if res := MatchCandidates(amb, records, 0.58, 0.05); res.Matched || res.Reason != "AMBIGUOUS_MATCH" {
		t.Fatalf("expected AMBIGUOUS_MATCH, got %+v", res)
	}

	// Below threshold
	qLow := unitBasis(128, 2)
	if res := MatchCandidates(qLow, records, 0.58, 0.05); res.Matched || res.Reason != "NO_MATCH" {
		t.Fatalf("expected NO_MATCH, got %+v", res)
	}

	// Dimension mismatch skipped safely
	if res := MatchCandidates(unitBasis(512, 0), records, 0.58, 0.05); res.Matched || res.Reason != "NO_MATCH" {
		t.Fatalf("expected NO_MATCH on dim mismatch, got %+v", res)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./salary_system/backend-go/internal/faceutil/...`
Expected: FAIL (`package haaziri/salary_system/backend-go/internal/faceutil` / undefined symbols).

- [ ] **Step 3: Implement `faceutil.go` and update `schema.sql`**

Create `salary_system/backend-go/internal/faceutil/faceutil.go` implementing:
- `NormalizeEmbedding`: checks `128 <= len(raw) <= 2048`, rejects `NaN`/`Inf`, computes L2 norm, rejects norm `<= 1e-9`, returns unit slice.
- `CosineSimilarity`: normalizes/rejects mismatched lengths or non-finite/zero inputs, computes dot product of unit vectors clamped to `[-1, 1]`.
- `ValidateThumbDataURL`: trims string; empty returns `""`; otherwise requires prefix `"data:image/jpeg;base64,"` and `len <= 32*1024`.
- `MatchThresholdsFromEnv`: parses `FACE_MATCH_THRESHOLD` (default `0.58`, bounded `(0, 1)`) and `FACE_MATCH_MARGIN` (default `0.05`, bounded `[0, 0.5)`).
- `MatchCandidates`: skips empty embeddings, returns `NO_ENROLLED_FACES` if zero valid enrolled records exist; otherwise scores all matching-dimension records, tracks `best` and `secondBest`, and enforces `bestScore >= threshold` and (when `validDimCount >= 2`) `(bestScore - secondBestScore) >= margin`.

Update `salary_system/backend-go/supabase/schema.sql` inside `public.workers` (and idempotent `ALTER TABLE public.workers ADD COLUMN IF NOT EXISTS ...` block) to add `face_embedding JSONB NULL`, `face_thumb TEXT NULL`, and `face_enrolled_at TIMESTAMPTZ NULL`.

- [ ] **Step 4: Run tests to verify pass**

Run: `go test -v ./salary_system/backend-go/internal/faceutil/... && go test ./salary_system/backend-go/...`
Expected: PASS across `faceutil` and existing packages.

- [ ] **Step 5: Commit**

```bash
git add docs/superpowers/specs/2026-12-03-face-scanner-punch-design.md docs/superpowers/plans/2026-12-03-face-scanner-punch.md salary_system/backend-go/internal/models/models.go salary_system/backend-go/internal/faceutil/ salary_system/backend-go/supabase/schema.sql
git commit -m "feat: add faceutil matching math, worker face models, and schema columns"
```

---

### Task 2: Store Layer Face Persistence (`PostgresStore` & `JSONFallbackStore`)

**Files:**
- Modify: `salary_system/backend-go/internal/store/store.go:64-86,318-333,543-570,1111-1172,1347-1413`
- Create: `salary_system/backend-go/internal/store/store_face_test.go`

**Interfaces:**
- Consumes: `models.WorkerProfile`, `models.WorkerFaceRecord`, `faceutil.NormalizeEmbedding`, `faceutil.ValidateThumbDataURL`
- Produces on `store.Store`:
  - `SetWorkerFace(ctx context.Context, code, workerID string, embedding []float64, thumbDataURL, backupPIN string) (*models.WorkerProfile, error)`
  - `ClearWorkerFace(ctx context.Context, code, workerID string) (*models.WorkerProfile, error)`
  - `GetWorkerFaceRecords(ctx context.Context, code string) ([]models.WorkerFaceRecord, error)`
  - `GetWorkerRecentPunch(ctx context.Context, code, workerID, todayStr, yesterdayStr string) (dateStr, timeStr, punchType string, err error)`
  - Sentinel error `ErrBackupPINRequired = errors.New("backup pin required")` and `ErrInvalidBackupPIN = errors.New("backup pin must be 4 to 6 digits")`

- [ ] **Step 1: Write failing store tests**

Create `salary_system/backend-go/internal/store/store_face_test.go`:

```go
package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func sampleVec(idx int) []float64 {
	v := make([]float64, 128)
	v[idx] = 1.0
	return v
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

	// Enroll with valid 4-digit backup PIN
	wk, err := st.SetWorkerFace(ctx, "APEX-882", "101", sampleVec(0), "data:image/jpeg;base64,/9j/", "4321")
	if err != nil {
		t.Fatalf("SetWorkerFace failed: %v", err)
	}
	if !wk.HasFace || !wk.HasPIN || wk.FaceEnrolledAt == "" {
		t.Fatalf("expected HasFace=true, HasPIN=true, FaceEnrolledAt set, got %+v", wk)
	}

	// Subsequent re-enrollment without backupPIN preserves existing PIN
	if _, err := st.SetWorkerFace(ctx, "APEX-882", "101", sampleVec(1), "", ""); err != nil {
		t.Fatalf("re-enroll failed when PIN already exists: %v", err)
	}

	// Reload from disk to verify persistence across restarts (including PIN hash and face vector)
	st2 := NewJSONFallbackStore(fp)
	okPIN, err := st2.VerifyWorkerPIN(ctx, "APEX-882", "101", "4321")
	if err != nil || !okPIN {
		t.Fatalf("expected persisted backup PIN to verify after reload, ok=%v err=%v", okPIN, err)
	}
	recs, err := st2.GetWorkerFaceRecords(ctx, "APEX-882")
	if err != nil || len(recs) != 1 || recs[0].FaceEmbedding[1] != 1.0 {
		t.Fatalf("expected persisted face vector after reload, got %+v err=%v", recs, err)
	}

	// Workspace public clone must never contain face embeddings in JSON
	ws, err := st2.GetWorkspace(ctx, "APEX-882")
	if err != nil || !ws.Workers[0].HasFace {
		t.Fatalf("expected worker HasFace=true in GetWorkspace, got %+v err=%v", ws, err)
	}

	// Clear face preserves PIN and removes face
	cleared, err := st2.ClearWorkerFace(ctx, "APEX-882", "101")
	if err != nil || cleared.HasFace || !cleared.HasPIN {
		t.Fatalf("expected HasFace=false and HasPIN=true after clear, got %+v err=%v", cleared, err)
	}

	// Re-enroll and verify UpsertWorker (e.g. wage edit) preserves face enrollment
	if _, err := st2.SetWorkerFace(ctx, "APEX-882", "101", sampleVec(2), "data:image/jpeg;base64,/9j/", ""); err != nil {
		t.Fatal(err)
	}
	edited, err := st2.UpsertWorker(ctx, "APEX-882", WorkerInput{WorkerID: "101", Name: "Ramesh Kumar", DailyWage: 800})
	if err != nil || !edited.HasFace || !edited.HasPIN {
		t.Fatalf("expected UpsertWorker to preserve HasFace and HasPIN, got %+v err=%v", edited, err)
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
	// Older dates outside today/yesterday ignored
	d, tm, pt, err = st.GetWorkerRecentPunch(ctx, "APEX-882", "101", "2026-12-05", "2026-12-04")
	if err != nil || d != "" || tm != "" || pt != "" {
		t.Fatalf("expected empty outside window, got %s %s %s err=%v", d, tm, pt, err)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./salary_system/backend-go/internal/store/...`
Expected: FAIL (`undefined: ErrBackupPINRequired`, `SetWorkerFace`, `ClearWorkerFace`, `GetWorkerFaceRecords`, `GetWorkerRecentPunch`).

- [ ] **Step 3: Implement `Store` methods in `PostgresStore` and `JSONFallbackStore`**

In `salary_system/backend-go/internal/store/store.go`:
1. Add `ErrBackupPINRequired` and `ErrInvalidBackupPIN`; add `isValidBackupPIN(pin string) bool` requiring 4–6 ASCII digits (`'0'..'9'`).
2. Add the four methods to `Store` interface.
3. Update `PostgresStore.EnsureSchema`: add `ALTER TABLE public.workers ADD COLUMN IF NOT EXISTS face_embedding JSONB NULL, ADD COLUMN IF NOT EXISTS face_thumb TEXT NULL, ADD COLUMN IF NOT EXISTS face_enrolled_at TIMESTAMPTZ NULL;`.
4. Update `PostgresStore.GetWorkspace` worker query to also select `(face_embedding IS NOT NULL) AS has_face` and `COALESCE(to_char(face_enrolled_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '')`.
5. Implement `PostgresStore.SetWorkerFace` (normalizes embedding via `faceutil.NormalizeEmbedding`, validates thumb via `faceutil.ValidateThumbDataURL`, checks existing `pin_hash` vs `backupPIN`, runs `UPDATE public.workers SET face_embedding=$3::jsonb, face_thumb=NULLIF($4,''), face_enrolled_at=NOW(), pin_hash=COALESCE(NULLIF($5,''), pin_hash) ...`, setting `FaceThumb` on the returned in-memory `WorkerProfile`), `ClearWorkerFace`, `GetWorkerFaceRecords` (unmarshals `face_embedding` JSONB, scans `face_thumb`), and `GetWorkerRecentPunch` (`WHERE company_id=$1 AND worker_id=$2 AND date_str IN ($3, $4) ORDER BY date_str DESC, time_str DESC, recorded_at DESC LIMIT 1`). Also update `PostgresStore.UpsertWorker` to scan/preserve `HasFace` and `FaceEnrolledAt`.
6. Update `JSONFallbackStore`: add `Pins map[string]string`, `FaceEmbeddings map[string][]float64`, `FaceThumbs map[string]string`, `FaceEnrolledAt map[string]string` to `jsonRoot` (restoring `s.pins` from `root.Pins` on `loadOrSeed` and keeping `s.data.Pins = s.pins` in sync on `saveLocked` so backup PINs persist cleanly), and implement `SetWorkerFace`, `ClearWorkerFace`, `GetWorkerFaceRecords`, `GetWorkerRecentPunch`, plus preserving `HasFace`/`FaceEnrolledAt`/`HasPIN` in `UpsertWorker`.

- [ ] **Step 4: Run tests to verify pass**

Run: `go test -v ./salary_system/backend-go/internal/store/... && go test ./salary_system/backend-go/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add salary_system/backend-go/internal/store/store.go salary_system/backend-go/internal/store/store_face_test.go
git commit -m "feat: persist worker face embeddings and backup PINs in Postgres and JSON stores"
```

---

### Task 3: Owner Enrollment APIs & Worker Face Identification API

**Files:**
- Modify: `salary_system/backend-go/internal/api/server.go:135-166,665-694,761-786,1167-1179`
- Modify: `salary_system/backend-go/internal/api/server_test.go`

**Interfaces:**
- Consumes: `store.Store` (`SetWorkerFace`, `ClearWorkerFace`, `GetWorkerFaceRecords`, `GetWorkerRecentPunch`, `ErrBackupPINRequired`, `ErrInvalidBackupPIN`), `faceutil.MatchThresholdsFromEnv`, `faceutil.MatchCandidates`, `faceutil.NormalizeEmbedding`
- Produces HTTP endpoints:
  - `POST /api/workspaces/{code}/workers/{workerId}/face` -> `200 { "worker": WorkerProfile, "face_thumb": string, "workspace": Workspace }` | `400 BACKUP_PIN_REQUIRED` / `INVALID_BACKUP_PIN` / `INVALID_FACE_PAYLOAD` | `401`/`403`/`404`
  - `DELETE /api/workspaces/{code}/workers/{workerId}/face` -> `200 { "worker": WorkerProfile, "workspace": Workspace }`
  - `POST /api/worker/identify-face` -> `200 { "matched": bool, "reason"?: string, "worker_id"?: string, "name"?: string, "hindi_name"?: string, "face_thumb"?: string, "suggested_punch_type"?: "IN"|"OUT", "has_pin"?: bool }` | `400` on invalid payload | `404` on unknown workspace
  - `GET /api/worker/workspace/{code}` updated: each worker includes `"has_face"`, and `"workspace"` includes `"enrolled_face_count"` (still omits `face_embedding` and `face_thumb`).

- [ ] **Step 1: Write failing API tests in `server_test.go`**

Append `TestFaceEnrollmentAndIdentifyAPI(t *testing.T)` in `salary_system/backend-go/internal/api/server_test.go`:
- Create workspace with overnight shift (`7p-3:30a`) + add worker `101` (no PIN) and `102` (PIN `"5678"`).
- Verify `POST /api/workspaces/{code}/workers/101/face` without `backup_pin` fails `400` with `BACKUP_PIN_REQUIRED`.
- Verify oversized/non-JPEG `face_thumb` or invalid `embedding` (`[0,0,...]`) fails `400`.
- Enroll worker `101` with `unitBasis(128, 0)` + `"data:image/jpeg;base64,/9j/4AAQ"` + `backup_pin: "1234"`; enroll worker `102` with `unitBasis(128, 1)` (no `backup_pin` needed since `has_pin: true`).
- Assert `GET /api/worker/workspace/{code}` includes `"has_face":true` and `"enrolled_face_count":2`, and does NOT contain `face_embedding` or `/9j/4AAQ`.
- Assert `POST /api/worker/identify-face`:
  - Matches `101` with query `[0.95, 0.2, ...]` -> `matched: true`, `suggested_punch_type: "IN"`, `face_thumb` present, `has_pin: true`.
  - Ambiguous query `[0.72, 0.69, ...]` -> `matched: false`, `reason: "AMBIGUOUS_MATCH"`.
  - Unknown vector `unitBasis(128, 2)` -> `matched: false`, `reason: "NO_MATCH"`.
- Assert `suggestNextPunchType` overnight lookback helper (direct unit assertions on pure helper `suggestPunchDirection(nowIST, shifts, lastDate, lastTime, lastType)`):
  - Same-day `IN` -> `"OUT"`, same-day `OUT` -> `"IN"`.
  - Yesterday `20:00` `IN` when `nowIST` is `05:45` (overnight shift present) -> `"OUT"`.
  - Yesterday `08:30` `IN` when `nowIST` is `08:30` (forgotten day-shift exit) -> `"IN"`.
- Assert `DELETE /api/workspaces/{code}/workers/102/face` decrements `enrolled_face_count` to `1`.
- Assert when `AUTH_REQUIRED=true`, unauthenticated `POST .../workers/101/face` returns `401`.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -run TestFaceEnrollmentAndIdentifyAPI ./salary_system/backend-go/internal/api/...`
Expected: FAIL (`404 page not found` / `undefined: suggestPunchDirection`).

- [ ] **Step 3: Implement enrollment, public count, and `identify-face` handlers in `server.go`**

In `salary_system/backend-go/internal/api/server.go`:
1. Register routes in `Handler()`:
   - `mux.HandleFunc("POST /api/workspaces/{code}/workers/{workerId}/face", s.handleEnrollWorkerFace)`
   - `mux.HandleFunc("DELETE /api/workspaces/{code}/workers/{workerId}/face", s.handleClearWorkerFace)`
   - `mux.HandleFunc("POST /api/worker/identify-face", s.handleWorkerIdentifyFace)`
2. Update `handleGetWorkerWorkspace` to emit `"has_face": wk.HasFace` per worker and `"enrolled_face_count": faceCount` on `workspace`.
3. Implement `handleEnrollWorkerFace` (checks `loadAuthorizedWorkspace`, decodes `{embedding, face_thumb, backup_pin}`, calls `st.SetWorkerFace`, maps `ErrNotFound`/`ErrBackupPINRequired`/`ErrInvalidBackupPIN` and validation errors to clean JSON error codes, returns `{worker, face_thumb, workspace: sanitizeWorkspace(ws)}`).
4. Implement `handleClearWorkerFace` (checks `loadAuthorizedWorkspace`, calls `st.ClearWorkerFace`, returns `{worker, workspace: sanitizeWorkspace(ws)}`).
5. Implement pure helper `suggestPunchDirection(now time.Time, shifts []models.ShiftDefinition, lastDate, lastTime, lastType string) string` and `handleWorkerIdentifyFace` (decodes `{company_code, embedding}`, validates embedding via `faceutil.NormalizeEmbedding`, calls `GetWorkerFaceRecords` + `MatchThresholdsFromEnv` + `MatchCandidates`, calls `GetWorkerRecentPunch` only when matched, returns matched payload without match scores or punch timestamps).

- [ ] **Step 4: Run tests to verify pass**

Run: `go test -v -run TestFaceEnrollmentAndIdentifyAPI ./salary_system/backend-go/internal/api/... && go test ./salary_system/backend-go/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add salary_system/backend-go/internal/api/server.go salary_system/backend-go/internal/api/server_test.go
git commit -m "feat: add face enrollment and worker face identification endpoints"
```

---

### Task 4: Strict Face & Backup-PIN Enforcement in `handleWorkerPunch`

**Files:**
- Modify: `salary_system/backend-go/internal/api/server.go:1025-1151`
- Modify: `salary_system/backend-go/internal/api/server_test.go`

**Interfaces:**
- Consumes: `faceutil.NormalizeEmbedding`, `faceutil.CosineSimilarity`, `faceutil.MatchThresholdsFromEnv`, `store.Store.GetWorkerFaceRecords`
- Produces: updated `POST /api/worker/punch` supporting optional `face_embedding` (form field JSON array or JSON body field) alongside `pin`, enforcing strict face-or-PIN verification for `has_face` workers and recording `source` as `"face_gps"` / `"face_no_gps"` when face-authenticated.

- [ ] **Step 1: Write failing punch-enforcement tests in `server_test.go`**

Append `TestWorkerPunchFaceSecurity(t *testing.T)` in `salary_system/backend-go/internal/api/server_test.go`:
- Create workspace, add worker `101` and enroll face `unitBasis(128, 0)` with `backup_pin: "1234"`; add unenrolled worker `103` (no face, no PIN).
- **Direct API bypass (no `face_embedding` and no `pin`) on face-enrolled worker `101`:** returns `401` with `"error":"FACE_REQUIRED"`.
- **Wrong `pin` (no `face_embedding`) on `101`:** returns `401` with `"error":"INVALID_PIN"`.
- **Mismatched `face_embedding` (`unitBasis(128, 1)`) on `101`:** returns `401` with `"error":"INVALID_FACE"`.
- **Malformed/wrong-dimension `face_embedding` on `101`:** returns `400` `"INVALID_FACE_PAYLOAD"`.
- **Valid `face_embedding` (`[0.95, 0.2, ...]`) inside geofence on `101`:** returns `200`, `"success":true`, and stored punch `record.source == "face_gps"`.
- **Valid backup `pin: "1234"` (without `face_embedding`) inside geofence on `101`:** returns `200`, `"success":true`, and `record.source == "qr_gps"`.
- **Unenrolled worker `103` (no face, no PIN):** existing punch without PIN/face still returns `200` (`"qr_gps"`).

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -run TestWorkerPunchFaceSecurity ./salary_system/backend-go/internal/api/...`
Expected: FAIL (currently records punch or misses `FACE_REQUIRED` / `INVALID_FACE` / `face_gps`).

- [ ] **Step 3: Update `handleWorkerPunch` in `server.go`**

In `salary_system/backend-go/internal/api/server.go`:
- Support reading fields from either `application/json` (if `Content-Type` starts with `application/json`) or existing `multipart/form-data` / `application/x-www-form-urlencoded` (reading `face_embedding` as JSON `[]float64` string when passed via `FormData`).
- Look up worker profile in `ws.Workers` + face record from `st.GetWorkerFaceRecords(ctx, ws.CompanyID)` for `workerID`:
  - **If `face_embedding` is present:** validate & normalize via `faceutil.NormalizeEmbedding` (`400 INVALID_FACE_PAYLOAD` if malformed); require that worker has an enrolled embedding and `CosineSimilarity(normQuery, enrolled) >= threshold` (`401 INVALID_FACE` with Hindi/English speech otherwise); mark `usedFaceAuth = true`.
  - **Else (`face_embedding` omitted):**
    - If `worker.HasFace`: if `strings.TrimSpace(pin) == ""` or `!worker.HasPIN` return `401 FACE_REQUIRED` (Hindi/English speech); else call `st.VerifyWorkerPIN` and on false return `401 INVALID_PIN`.
    - Else (`!worker.HasFace`): preserve existing `st.VerifyWorkerPIN` check.
- After geofence validation, set `punchSource` to `"face_gps"` / `"face_no_gps"` when `usedFaceAuth` is true, else `"qr_gps"` / `"qr_no_gps"`.

- [ ] **Step 4: Run full Go test suite to verify pass**

Run: `go test -v -run TestWorkerPunchFaceSecurity ./salary_system/backend-go/internal/api/... && go test ./salary_system/backend-go/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add salary_system/backend-go/internal/api/server.go salary_system/backend-go/internal/api/server_test.go
git commit -m "feat: enforce server-side face or backup PIN verification on worker punches"
```

---

### Task 5: Shared Browser Face-Scanner Module & Service Worker Caching

**Files:**
- Create: `salary_system/static/vendor/face-scanner.js`
- Create: `salary_system/static/vendor/face-scanner.test.mjs`
- Modify: `salary_system/static/sw.js:1-15`
- Modify: `salary_system/backend-go/internal/api/server_test.go` (verify `/vendor/face-scanner.js` and `/sw.js` static routes)

**Interfaces:**
- Produces global `window.HaaziriFace` (and ESM/CJS-compatible exports for Node unit testing):
  - `HUMAN_CDN_BASE = 'https://cdn.jsdelivr.net/npm/@vladmandic/human@3.3.6'`
  - `createHumanInstance()` -> lazy singleton `@vladmandic/human` configured with `modelBasePath: HUMAN_CDN_BASE + '/models/'`, `face.enabled: true`, `face.detector: { rotation: true, maxDetected: 3 }`, `face.mesh: { enabled: true }`, `face.iris: { enabled: true }`, `face.description: { enabled: true }`, all non-face modules (`body`, `hand`, `object`, `emotion`) disabled
  - `evaluateFaceFrame(result, frameWidth, frameHeight)` -> `{ status: 'no_face'|'multiple_faces'|'poor_quality'|'ready', face, boxRatio }` (requires `boxScore >= 0.75` and primary face width `>= 0.22 * frameWidth`; rejects `multiple_faces` if a second face has `boxScore >= 0.65` and width `>= 0.14 * frameWidth`)
  - `hasEyeBlinkGesture(face, gestures)` -> `bool` (checks `"blink left eye"` / `"blink right eye"` in `gestures`, or eye openness metric drop when exposed)
  - `createBlinkTracker(windowMs = 6000)` -> `{ step(evalResult, gestures, nowMs) }` returning `{ state: 'searching'|'wait_blink'|'blinking'|'verified'|'warning', reason?, embedding? }` enforcing `open_eyes -> closed/blink -> open_eyes` on a continuously tracked face before yielding `verified` + averaged embedding of up to 2 aligned open-eye frames
  - `averageEmbeddings(vectors)` -> normalized element-wise mean `number[]`
  - `cropFaceThumbDataURL(sourceEl, faceBox, size = 96, quality = 0.78)` -> `data:image/jpeg;base64,...` (padded square crop around `[x, y, w, h]`)
  - `buildInitialScannerState(enrolledFaceCount)` and `resetSharedPhoneState(state)` -> clean state transitions for Task 7

- [ ] **Step 1: Write failing JS unit tests (`face-scanner.test.mjs`) and Go static-route assertion**

Create `salary_system/static/vendor/face-scanner.test.mjs` using `node:test` + `node:assert/strict`:
- **Static-photo rejection:** 20 consecutive frames with `ready` face and zero blink gestures stay in `wait_blink` (never reach `verified`).
- **Incomplete blink rejection (eyes close and never reopen):** `ready` (open) -> `blink left eye` -> stays `blinking` until window expires (never `verified`).
- **Valid live blink sequence:** `ready` (open, `t=100`, emb `[1,0,...]`) -> `blink left eye` (`t=500`) -> `ready` (open, `t=900`, emb `[0.9,0.1,...]`) -> transitions to `verified` and averages embeddings cleanly.
- **Multi-face gate crowding guard:** `evaluateFaceFrame` with two large clear faces returns `multiple_faces`, and `createBlinkTracker.step` resets blink progress back to `searching` so a bystander cannot complete someone else's blink.
- **Face quality guard:** Small distant face (`boxRatio < 0.22`) or low `boxScore` returns `poor_quality`.
- **Shared-phone state reset & fallback guard:** `resetSharedPhoneState` clears `selectedWorkerId`, `verifiedFaceEmbedding`, `pinValue`, and returns `mode: 'face'` when `enrolledFaceCount > 0`.

Add a check in `salary_system/backend-go/internal/api/server_test.go` (`TestEndToEndGoAPI`) verifying `GET /vendor/face-scanner.js` returns `200` and `GET /sw.js` includes `haaziri-face-models-v1`.

- [ ] **Step 2: Run tests to verify failure**

Run: `node --test salary_system/static/vendor/face-scanner.test.mjs`
Expected: FAIL (`ERR_MODULE_NOT_FOUND` for `face-scanner.js`).

- [ ] **Step 3: Implement `face-scanner.js` and Service Worker CDN caching in `sw.js`**

- Create `salary_system/static/vendor/face-scanner.js` (UMD-style export attaching to `globalThis.HaaziriFace` and exporting for ESM/Node imports) with all functions listed in `Interfaces`.
- Update `salary_system/static/sw.js`:
  - Define `const FACE_CACHE_NAME = 'haaziri-face-models-v1';` and `const HUMAN_CDN_PREFIX = 'https://cdn.jsdelivr.net/npm/@vladmandic/human@3.3.6/';`.
  - Add `self.addEventListener('fetch', ...)` that intercepts `GET` requests matching `HUMAN_CDN_PREFIX` with Cache-First lookup (storing successful `200`/CORS responses into `FACE_CACHE_NAME`), leaving all app/API requests untouched.

- [ ] **Step 4: Run JS and Go tests to verify pass**

Run: `node --test salary_system/static/vendor/face-scanner.test.mjs && go test ./salary_system/backend-go/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add salary_system/static/vendor/face-scanner.js salary_system/static/vendor/face-scanner.test.mjs salary_system/static/sw.js salary_system/backend-go/internal/api/server_test.go
git commit -m "feat: add shared face-scanner JS module with blink liveness and SW model caching"
```

---

### Task 6: Owner Dashboard Face Enrollment UI (`dashboard.html`)

**Files:**
- Modify: `salary_system/static/dashboard.html` (worker table headers & `renderWorkersAndPunches`, Face Enrollment modal HTML/CSS/JS, bilingual `COPY` dictionary)
- Modify: `salary_system/static/vendor/face-scanner.js` & `face-scanner.test.mjs` (pure validation helper `validateEnrollmentDraft({ hasExistingPin, backupPin, hasEmbedding })`)

**Interfaces:**
- Consumes: `window.HaaziriFace`, `POST /api/workspaces/{code}/workers/{workerId}/face`, `DELETE /api/workspaces/{code}/workers/{workerId}/face`
- Produces: `validateEnrollmentDraft` (rejects missing embedding, requires 4–6 digit `backupPin` when `!hasExistingPin`, allows empty `backupPin` when `hasExistingPin` is true) and full enrollment UI in `dashboard.html`.

- [ ] **Step 1: Add failing enrollment validation test to `face-scanner.test.mjs`**

Test `validateEnrollmentDraft`:
- Missing embedding -> `{ ok: false, errorKey: 'NO_FACE_CAPTURED' }`.
- `!hasExistingPin` and empty `backupPin` -> `{ ok: false, errorKey: 'BACKUP_PIN_REQUIRED' }`.
- Non-empty invalid `backupPin` (`"12"` or `"abcd"`) -> `{ ok: false, errorKey: 'INVALID_BACKUP_PIN' }`.
- `hasExistingPin: true` and empty `backupPin` -> `{ ok: true }`.
- `!hasExistingPin` and `backupPin: "4321"` -> `{ ok: true }`.

- [ ] **Step 2: Run test to verify it fails**

Run: `node --test salary_system/static/vendor/face-scanner.test.mjs`
Expected: FAIL (`validateEnrollmentDraft` not defined).

- [ ] **Step 3: Implement `validateEnrollmentDraft` and Dashboard Face Enrollment UI**

1. Add `validateEnrollmentDraft` to `salary_system/static/vendor/face-scanner.js`.
2. In `salary_system/static/dashboard.html`:
   - Load `<script src="vendor/face-scanner.js"></script>`.
   - In the Workers table (`#workers-tbody` and header row), add a **Face** badge column (`चेहरा सेट / Face ready` vs `सेट नहीं / No face`) and a `"चेहरा पंजीकृत / Enroll Face"` (or `"अपडेट / Update Face"`) button per row alongside `Edit / PIN`.
   - Add the **Face Enrollment Modal** (`#face-enroll-modal`):
     - Displays worker ID, name, existing/captured 96×96 thumbnail preview, and **Remove Face** button (`DELETE /api/workspaces/{code}/workers/{wid}/face`) when `w.has_face` is true.
     - Two capture modes:
       1. **Live Camera (`Start Camera` / `Capture Face`):** opens `<video>` (`facingMode: 'user'`), draws oval alignment guide, disables Capture until `HaaziriFace.evaluateFaceFrame(...)` reports `status === 'ready'`, then extracts embedding + 96×96 thumbnail via `cropFaceThumbDataURL` and stops camera stream.
       2. **Upload Photo (`<input type="file" accept="image/*">`):** loads selected image onto an offscreen canvas/image, runs `human.detect`, rejects 0 faces or >1 faces with bilingual error toast, otherwise extracts embedding + 96×96 thumbnail.
     - **Backup 4-digit PIN field:** dynamically marked required if `!w.has_pin` (with clear bilingual label) or optional (`"leave blank to keep existing PIN"`) if `w.has_pin`.
     - Validates via `HaaziriFace.validateEnrollmentDraft`, submits `POST /api/workspaces/{code}/workers/{wid}/face`, updates `workspaceData`, re-renders worker rows, and cleans up camera tracks on modal close.
   - Add complete Hindi (`hi`) and English (`en`) strings in `dashboard.html` `COPY`.

- [ ] **Step 4: Run JS & Go tests to verify pass**

Run: `node --test salary_system/static/vendor/face-scanner.test.mjs && go test ./salary_system/backend-go/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add salary_system/static/vendor/face-scanner.js salary_system/static/vendor/face-scanner.test.mjs salary_system/static/dashboard.html
git commit -m "feat: add owner face enrollment UI with camera capture, photo upload, and backup PIN"
```

---

### Task 7: Worker Gate Face Scanner, Blink Liveness, & Shared-Phone Punch Flow (`worker.html`)

**Files:**
- Modify: `salary_system/static/worker.html`
- Modify: `salary_system/static/vendor/face-scanner.js` & `face-scanner.test.mjs` (pure UI decision helpers `resolveFallbackWorkerRule({ hasFace, hasPin })` and `shouldDefaultToFaceScanner(workspace)`)

**Interfaces:**
- Consumes: `window.HaaziriFace`, `/sw.js`, `GET /api/worker/workspace/{code}`, `POST /api/worker/identify-face`, `POST /api/worker/punch`
- Produces: complete face-scanner gate experience in `worker.html` with live blink prompt, matched confirmation card, pre-selected IN/OUT, shared-phone reset, and strict Name + PIN fallback.

- [ ] **Step 1: Add failing worker-mode & fallback-guard unit tests to `face-scanner.test.mjs`**

Test:
- `shouldDefaultToFaceScanner({ enrolled_face_count: 2 }) === true`, `{ enrolled_face_count: 0 } === false`.
- `resolveFallbackWorkerRule({ has_face: true, has_pin: true })` -> `{ allowSubmit: true, requirePin: true, blockReason: '' }`.
- `resolveFallbackWorkerRule({ has_face: true, has_pin: false })` -> `{ allowSubmit: false, requirePin: true, blockReason: 'FACE_OR_OWNER_PIN_REQUIRED' }`.
- `resolveFallbackWorkerRule({ has_face: false, has_pin: false })` -> `{ allowSubmit: true, requirePin: false, blockReason: '' }`.

- [ ] **Step 2: Run test to verify it fails**

Run: `node --test salary_system/static/vendor/face-scanner.test.mjs`
Expected: FAIL (`shouldDefaultToFaceScanner` / `resolveFallbackWorkerRule` not defined).

- [ ] **Step 3: Implement helpers and Worker Gate Face Scanner in `worker.html`**

1. Add `shouldDefaultToFaceScanner` and `resolveFallbackWorkerRule` to `salary_system/static/vendor/face-scanner.js`.
2. In `salary_system/static/worker.html`:
   - Load `<script src="vendor/face-scanner.js"></script>` and register `/sw.js` (`navigator.serviceWorker.register('/sw.js', { scope: '/' })`) silently without push subscription.
   - Add two clean containers inside `.ticket-body` (matching Modern Bahi-Khata daylight styling):
     - **Face Scanner Panel (`#face-scanner-panel`):** shown by default when `enrolled_face_count > 0`, with:
       - Top toggle button: `"नाम / पिन से लगाएं • Use Name / PIN"` (switches cleanly to fallback and stops camera).
       - Oval live `<video>` viewfinder (`facingMode: 'user'`), animated blink indicator, daylight-contrast status prompt (`Loading AI...`, `Center face`, `Blink once!`, `Verifying...`), 8–10 second low-light/no-blink timeout hint (suggesting brighter light / removing glasses), and Retry / Voice replay triggers.
       - **Matched Confirmation Card (`#face-match-card`, hidden until identified):** displays worker's 96×96 thumbnail (or initials), Hindi & English name, spoken welcome + color instruction (`"नमस्ते <name> जी! हाज़िरी लगाने के लिए हरा बटन दबाएं"` / `"छुट्टी के लिए लाल बटन दबाएं"`), `"मैं नहीं हूँ / Scan again"` reset button, and activates the existing Green **IN** / Red **OUT** mode selector + 82px dominant punch button pre-set to `suggested_punch_type`.
     - **Existing Name + PIN Panel (`#manual-punch-panel`):** shown when `enrolled_face_count === 0` or when user switches to fallback; includes a prominent `"चेहरे से हाज़िरी • Scan Face"` button when `enrolled_face_count > 0`. Uses `resolveFallbackWorkerRule(selectedW)`: always shows PIN + `Speak PIN` for `has_face === true`, and shows a clear bilingual warning if `has_face && !has_pin` without allowing a guaranteed `401`.
   - In `submitPunch()`:
     - Disable `#btn-dominant-punch` while request is in flight (prevents double-tap duplicate punches).
     - Append `face_embedding` JSON string to `FormData` when `verifiedFaceEmbedding` is set.
     - On `200 success`: show `showResultModal` with `"अगला कर्मचारी / Scan next worker"` close button and 5-second auto-reset countdown (paused if user taps `"फिर से सुनें / Hear confirmation"`), calling `resetSharedPhoneState` + clearing UI + restarting the scanner cleanly when `enrolled_face_count > 0`.
     - On error (`INVALID_FACE`, `FACE_REQUIRED`, `INVALID_PIN`, `OUTSIDE_GEOFENCE`, camera denied, CDN offline): speak bilingual guidance, show clear error modal, and surface Retry Scan / Name + PIN switch.
   - Update `W_COPY` (`hi` and `en`) for all new labels/prompts so switching language updates everything dynamically.

- [ ] **Step 4: Run all automated checks & production build**

Run:
- `node --test salary_system/static/vendor/face-scanner.test.mjs`
- `go test -v ./salary_system/backend-go/...`
- `go build -o /tmp/haaziri-check .` (or Windows temp path `$env:TEMP\haaziri-check.exe` to confirm binary builds cleanly with `embed.FS` and remove the temp binary afterward)

Expected: All JS unit tests pass, all Go tests pass, `go build` succeeds with zero errors.

- [ ] **Step 5: Final Manual / Mobile Browser Verification Checklist & Commit**

Verify locally (over `http://localhost:8000`) or preview HTTPS deployment:
- Enroll 2 workers in `dashboard.html` (one via camera, one via photo upload), confirming backup PIN enforcement.
- Open `worker.html`: confirm static phone-screen photo fails blink check, real blink matches worker + speaks name + pre-selects IN/OUT + submits `face_gps` punch.
- Test shared-phone sequence: Worker 1 punches IN, screen resets, Worker 2 scans immediately on the same phone and punches IN under Worker 2's ID.
- Test fallback Name + backup PIN (and Speak PIN) flow.

```bash
git add salary_system/static/vendor/face-scanner.js salary_system/static/vendor/face-scanner.test.mjs salary_system/static/worker.html
git commit -m "feat: add worker face scanner with blink liveness and shared-phone reset"
```

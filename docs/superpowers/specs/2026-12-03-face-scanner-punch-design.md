# Haaziri Face-Scanner Attendance Design

**Date:** 2026-12-03  
**Status:** Ready for owner approval (builder check complete)  
**Scope:** Project (database schema, Go backend APIs, service worker caching, owner dashboard enrollment UI, worker face-scanner UI, and unit/API tests)

---

## 1. Intent & Why

Many employees using Haaziri cannot read or type reliably. Today's worker gate flow (`salary_system/static/worker.html`) requires finding their name in a list/search box and entering a 4-digit PIN before tapping **Punch In** or **Punch Out**.

Adding a **100% free** face scanner removes the reading and typing barrier:
- A worker opens the gate page on their own phone—or borrows a coworker's phone—looks at the camera, and blinks once to confirm they are physically present.
- Haaziri identifies them automatically, speaks their name aloud in Hindi/English, pre-selects **IN** (green) or **OUT** (red) from today's status, and lets them record attendance with one large color button.

---

## 2. Goals, Non-Goals, and Anti-Goals

### Goals
- **Zero ongoing cost (₹0 / $0):** Run face detection, eye-blink liveness, and face-descriptor extraction directly in the browser using an MIT-licensed open-source JS/WASM model (`@vladmandic/human`), and perform descriptor matching in pure Go math against Supabase Postgres.
- **Illiterate-friendly punch flow:** Zero searching or PIN entry required for enrolled workers; guided by Hindi/English voice prompts (`speechSynthesis`), clear icons, a small face thumbnail on confirmation, and large green/red color buttons.
- **Shared-phone support:** Never bind a phone to a single worker; each camera scan identifies the live face across the workspace's enrolled workers and resets cleanly after a punch so the next coworker can scan on the same phone immediately.
- **Anti-spoofing liveness:** Require a live blink transition (eyes open → blink → eyes open on a tracked face) before accepting a scan, preventing printed or phone-screen photo spoofing.
- **Owner-only enrollment:** Owners enroll or update worker faces in `dashboard.html` via live camera capture or photo upload.
- **Full compatibility:** Keep existing GPS geofencing, owner-only attendance history privacy (`handleWorkerHistoryForbidden`), shift/OT payroll calculation, and secondary **Name + PIN** fallback intact.

### Non-Goals
- Storing full-resolution punch selfies on every attendance punch (only the live numeric descriptor is verified on punch; an optional tiny ~96×96 enrollment thumbnail is saved once per worker).
- Supporting 3D depth sensors, paid liveness SDKs, or external Python/GPU vision servers.
- Changing payroll calculation rules or attendance sheet PDF output.

### Anti-Goals
- **No public biometric leakage:** `GET /api/worker/workspace/{code}` must never return face descriptors or thumbnails for all workers.
- **No Go binary / Vercel bloat:** Do not embed multi-megabyte ML model files inside `salary_system/assets.go` (`//go:embed all:static assets`).
- **No client-only trust:** Never accept a bare `face_verified=true` boolean from the browser; `POST /api/worker/punch` must re-verify the submitted face descriptor on the Go server.
- **No unauthenticated bypass for face-enrolled workers:** Once a worker has an enrolled face, Name + GPS fallback must require a valid backup 4-digit PIN (never allow tapping their name without a PIN or face). Unenrolled workers (`has_face: false`) continue working unchanged.

---

## 3. Constraints & Existing Architecture

- **Backend:** Go 1.25 (`salary_system/backend-go`), deployed on Vercel (`vercel.json`: `"framework": "go"`) and Docker (`CGO_ENABLED=0` in `Dockerfile`). Vercel Go functions have a 250 MB bundle limit and 4.5 MB request payload limit.
- **Storage:** Dual persistence via `store.Store` (`PostgresStore` backed by Supabase PostgreSQL + `JSONFallbackStore` backed by `data/workspaces.json`). Schema updates must be idempotent via `EnsureSchema()` and reflected in `salary_system/backend-go/supabase/schema.sql`.
- **Frontend:** Plain static HTML/CSS/JS (`salary_system/static/worker.html`, `dashboard.html`, `haaziri.css`, `sw.js`) with no npm/Webpack build step.
- **Camera requirement:** `navigator.mediaDevices.getUserMedia` requires HTTPS (Vercel production) or `localhost`.

---

## 4. Approaches Considered & Selected Approach

*(Excluded up front: paid cloud vision APIs violate zero cost; server-side Python/C++ ML breaks pure-Go `CGO_ENABLED=0` Vercel deployment or adds cold-start delays on free external servers.)*

| Approach | How It Works | Trade-off | Decision |
|---|---|---|---|
| **Approach 1: Browser Scan & Blink → Go Server Match** | `@vladmandic/human` in browser extracts face embedding + verifies live blink, then sends ~2–4 KB float vector to Go (`POST /api/worker/identify-face` & `POST /api/worker/punch`) for cosine similarity matching against Supabase. | Needs network round-trip (~0.2–0.5s) to match; keeps all employee face vectors private on the server and prevents client DevTools spoofing. | **Selected** |
| **Approach 2: Browser Downloads All Descriptors & Matches Locally** | `GET /api/worker/workspace/{code}` downloads every worker's face vector to the phone; JS matches locally and posts `worker_id` to `/api/worker/punch`. | Faster offline matching, but exposes every worker's biometric vector to every phone and lets a modified client spoof any `worker_id`. | Rejected |

---

## 5. System Design

### 5.1 AI Library, Model Delivery & Caching (`sw.js`)
- **Library:** `@vladmandic/human` (MIT license), loaded in `worker.html` and `dashboard.html` via pinned CDN URLs (`cdn.jsdelivr.net/npm/@vladmandic/human@.../dist/human.esm.js` or UMD bundle — exact pinned version set at implementation). *(Our call: pinned jsDelivr CDN + Service Worker caching instead of `go:embed` in `assets.go` so the Go binary on Vercel stays lean.)*
- **Enabled Human modules only** (minimizes download size & mobile CPU):
  - `face.enabled: true`
  - `face.detector`: enabled (`maxDetected: 3` to detect multi-face crowding, `rotation: true`)
  - `face.mesh.enabled: true` + `face.iris.enabled: true` (required for accurate alignment and blink tracking)
  - `face.description.enabled: true` (extracts normalized float embedding vector)
  - Disable unused modules (`body`, `hand`, `object`, `gesture` outside face/iris, `emotion`, `age`, `gender`) to reduce model download and RAM usage on budget Android phones.
- **Service Worker caching (`salary_system/static/sw.js`):**
  - Register `/sw.js` in `worker.html` as well as `dashboard.html` (worker registration does **not** subscribe to owner push notifications).
  - Add a `fetch` handler in `sw.js` that applies a **Cache-First** strategy for pinned `@vladmandic/human` script/WASM/model weight URLs in a dedicated cache bucket (`haaziri-face-models-v1`) so phones download the models (~5–7 MB) once and reuse them offline/on weak mobile networks.

### 5.2 Data Model & Persistence (`schema.sql`, `models.go`, `store.go`)

#### PostgreSQL Schema (`schema.sql` + `EnsureSchema` in `store.go`)
Add nullable columns to `public.workers`:
```sql
ALTER TABLE public.workers
  ADD COLUMN IF NOT EXISTS face_embedding JSONB NULL,
  ADD COLUMN IF NOT EXISTS face_thumb TEXT NULL,
  ADD COLUMN IF NOT EXISTS face_enrolled_at TIMESTAMPTZ NULL;
```
- `face_embedding`: JSON array of float64 numbers (e.g., 1024-dim or 512-dim normalized vector from `@vladmandic/human` `faceres`). Using `JSONB` avoids requiring `pgvector` setup by workspace owners and keeps per-worker storage tiny (~6–10 KB).
- `face_thumb`: Optional 96×96 JPEG data URL (~3–5 KB, resized/compressed in browser during enrollment) shown only on the matched confirmation card so illiterate workers visually recognize their own face. *(Our call: store tiny 96×96 data URL in DB rather than introducing a separate private Storage bucket + signed URLs, keeping local JSON mode and Supabase Postgres identical.)*

#### Go Models (`salary_system/backend-go/internal/models/models.go`)
- Extend `WorkerProfile`:
  - `HasFace bool \`json:"has_face,omitempty"\``
  - `FaceEnrolledAt string \`json:"face_enrolled_at,omitempty"\``
  - `FaceThumb string \`json:"-"\`` (kept off `Workspace.Workers` and public `GET /api/worker/workspace/{code}` serialization so worker lists stay small and private; returned only in `POST /api/worker/identify-face` after a successful face match, and in `POST /api/workspaces/{code}/workers/{workerId}/face` for the owner enrollment preview).
- Add internal struct `WorkerFaceRecord`:
  - `WorkerID string`, `Name string`, `HindiName string`, `HasPIN bool`, `FaceEmbedding []float64`, `FaceThumb string`.

#### `store.Store` Interface (`store.go`)
Add methods implemented by both `PostgresStore` and `JSONFallbackStore`:
1. `SetWorkerFace(ctx context.Context, code, workerID string, embedding []float64, thumbDataURL string) (*models.WorkerProfile, error)`
   - Validates workspace & worker exist (`ErrNotFound` otherwise), validates embedding slice (non-empty, length 128–2048, finite values, non-zero norm), stores L2-normalized vector + `face_thumb` + timestamp.
2. `ClearWorkerFace(ctx context.Context, code, workerID string) (*models.WorkerProfile, error)`
   - Nulls/clears `face_embedding`, `face_thumb`, and `face_enrolled_at`.
3. `GetWorkerFaceRecords(ctx context.Context, code string) ([]models.WorkerFaceRecord, error)`
   - Loads enrolled face embeddings for `code` (used only internally on the server by `handleWorkerIdentifyFace` and `handleWorkerPunch`).
4. `GetWorkerRecentPunch(ctx context.Context, code, workerID, todayStr, yesterdayStr string) (dateStr, timeStr, punchType string, err error)`
   - Returns only the latest `(date_str, time_str, punch_type)` across `todayStr` and `yesterdayStr` (sorted by `date_str DESC, time_str DESC, recorded_at DESC`) for `(code, workerID)` so the server can suggest the next punch direction—including morning exits after overnight shifts—without exposing punch history to the worker UI.

In `JSONFallbackStore`:
- Persist `FaceEmbeddings map[string][]float64` and `FaceThumbs map[string]string` (keyed `"COMPANY:WORKER_ID"`) inside `jsonRoot` so local mode survives server restarts, while keeping `WorkerProfile` clean of raw embeddings.

### 5.3 Backend APIs & Matching Logic (`server.go`)

#### Owner Face Enrollment APIs (protected by `loadAuthorizedWorkspace`)
1. `POST /api/workspaces/{code}/workers/{workerId}/face`
   - Request JSON: `{ "embedding": [float64...], "face_thumb": "data:image/jpeg;base64,...", "backup_pin": "1234" }` (`backup_pin` is optional if the worker already has `has_pin: true`, and **required** if the worker does not yet have a PIN).
   - Validates `len(embedding)` (between 128 and 2048, finite numbers, non-zero L2 norm), validates `face_thumb` prefix (`data:image/jpeg;base64,` or empty) and max byte size (<= 32 KB).
   - If the worker has no existing PIN (`!has_pin`) and `backup_pin` is blank (or invalid — must be 4–6 digits when provided), returns `400 BACKUP_PIN_REQUIRED` so every face-enrolled worker has a backup PIN for camera failures.
   - If `backup_pin` is provided, updates `pin_hash` alongside `face_embedding`, `face_thumb`, and `face_enrolled_at` (in PostgresStore & JSONFallbackStore) and returns `{ "worker": updatedProfile, "workspace": sanitizeWorkspace(ws) }`.
2. `DELETE /api/workspaces/{code}/workers/{workerId}/face`
   - Clears enrolled face via `ClearWorkerFace` and returns `{ "worker": updatedProfile, "workspace": sanitizeWorkspace(ws) }`.

#### Worker Identification API (`POST /api/worker/identify-face`)
- Request JSON: `{ "company_code": "APEX-882", "embedding": [float64...] }`
- Server steps:
  1. Look up workspace and all `WorkerFaceRecord` entries (`GetWorkerFaceRecords`).
  2. If zero workers have enrolled faces, return `200` `{ "matched": false, "reason": "NO_ENROLLED_FACES" }`.
  3. Compute **cosine similarity** (dot product of L2-normalized vectors, mapped to `[0, 1]` or raw `[-1, 1]`) against every enrolled worker with matching vector dimension:
     - *(Our call: start with cosine similarity threshold `>= 0.58` and uniqueness margin `(best - secondBest) >= 0.05` when `>= 2` enrolled faces exist, tunable via env vars `FACE_MATCH_THRESHOLD` / `FACE_MATCH_MARGIN` with defaults so field calibration requires no code rewrite.)*
     - Note: `@vladmandic/human` `human.match.similarity()` maps cosine distance to a `0..1` score; Go will implement the exact matching normalization formula (`similarity = (1 + cosine(a, b)) / 2` or standard cosine similarity calibrated to `faceres` — verify exact formula parity against `@vladmandic/human`'s `match.similarity` during implementation and unit test!).
  4. If `bestScore < threshold`: return `200` `{ "matched": false, "reason": "NO_MATCH" }`.
  5. If multiple enrolled faces and `(bestScore - secondBestScore) < margin`: return `200` `{ "matched": false, "reason": "AMBIGUOUS_MATCH" }` so similar-looking workers are asked to rescan (or use Name + PIN fallback) instead of mis-identifying.
  6. Query `GetWorkerRecentPunch(ctx, ws.CompanyID, best.WorkerID, todayStr, yesterdayStr)` (using `istNow()`):
     - *(Our call, matching `calculator.BuildMonthlyPunchesFromLive` overnight exit rules:)*
     - If latest punch is on `todayStr`: `suggested_punch_type = "OUT"` when `punchType == "IN"`, else `"IN"`.
     - Else if latest punch is on `yesterdayStr`, `punchType == "IN"`, `nowTime < "12:00"`, and (`workspaceHasOvernightShift(ws.Shifts)` or `lastTime >= "16:00"`): `suggested_punch_type = "OUT"` (handles morning checkout after an overnight shift without falsely suggesting `"OUT"` to a day-shift worker who forgot to punch out yesterday morning).
     - Otherwise: `suggested_punch_type = "IN"`.
  7. Return `200`:
     ```json
     {
       "matched": true,
       "worker_id": "101",
       "name": "Ramesh Kumar",
       "hindi_name": "रमेश कुमार",
       "face_thumb": "data:image/jpeg;base64,...",
       "suggested_punch_type": "IN",
       "has_pin": false
     }
     ```
     *(No raw embeddings, no match scores needed on screen, and no past timestamps leaked.)*

#### Worker Workspace Public List (`GET /api/worker/workspace/{code}`)
- Keep existing fields (`worker_id`, `name`, `hindi_name`, `has_pin`) and add `has_face: wk.HasFace` (plus workspace-level `enrolled_face_count`). Never include `face_embedding` or `face_thumb`.

#### Updated Punch Endpoint (`POST /api/worker/punch`)
- Accept either `multipart/form-data` (current) or `application/json` (or `face_embedding` JSON-string field inside the existing `FormData` so frontend changes stay minimal!).
- **Authentication rule (strict & tamper-resistant):**
  - Look up worker profile + face record in workspace.
  - **If `face_embedding` is supplied:** verify `embeddingMatch(face_embedding, worker.FaceEmbedding)` passes the same threshold. If invalid/mismatched → `401` `INVALID_FACE` with bilingual speech.
  - **Else (no `face_embedding` supplied):**
    - If `worker.HasFace`: require a non-empty valid backup `pin`. If `pin == ""` or `!worker.HasPIN` → reject with `401 FACE_REQUIRED` (bilingual prompt asking for face scan or backup PIN; prevents unauthenticated Name-only bypass). If `pin` is wrong → `401 INVALID_PIN`.
    - If `!worker.HasFace`: run existing `VerifyWorkerPIN` (preserves existing behavior for unenrolled workers).
- **Geofence & Recording:**
  - Keep existing GPS validation & geofence check untouched.
  - Set `source` to `"face_gps"` (or `"face_no_gps"` when geofence disabled) for face-verified punches, vs `"qr_gps"` / `"qr_no_gps"` for fallback punches.

---

### 5.4 Frontend Flows

#### A. Owner Dashboard Enrollment (`salary_system/static/dashboard.html`)
- In Tab 3 (**Gate / Workers** table, `renderWorkersAndPunches`):
  - Add a **Face** status pill (`चेहरा सेट / Face ready` vs `सेट नहीं / No face`) and an action button `Enroll Face` / `Update Face` on each worker row.
- **Face Enrollment Modal:**
  - Shows worker Name + ID + current thumbnail (if enrolled) + **"Remove Face"** button (`DELETE .../face`).
  - Includes a **4-digit Backup PIN** input right inside the modal:
    - If the worker already has a PIN (`w.has_pin === true`): shown as optional (*"Backup PIN already set — leave blank to keep or enter new PIN to change"*).
    - If the worker does not have a PIN yet (`!w.has_pin`): **required** (*"4-digit Backup PIN (required for camera fallback)"*) before saving enrollment, ensuring no face-enrolled worker can ever be locked out of fallback.
  - Two capture paths:
    1. **Camera Capture:** Live `<video>` preview with oval alignment guide; once `@vladmandic/human` detects **1 clear centered face** with confidence `>= 0.8` (no blink needed since owner is operating), capture button activates (or snaps cleanly), generates embedding + 96×96 JPEG thumbnail, previews the thumbnail, and saves via `POST .../face`.
    2. **Upload Photo:** Owner picks an image from phone gallery/PC; browser runs `human.detect(img)` and rejects if 0 faces or >1 face are found, otherwise extracts embedding + 96×96 thumbnail and saves.

#### B. Worker Gate Screen (`salary_system/static/worker.html`)
1. **Landing / Mode Selection:**
   - If the workspace has `enrolled_face_count > 0` (at least one worker enrolled with face), default `worker.html` into **Face Scanner Mode** with a clear secondary toggle button: `"नाम / पिन से लगाएं • Use Name / PIN"`.
   - If `enrolled_face_count == 0`, default to the existing Name + PIN UI so existing workspaces work unchanged until faces are enrolled.
2. **Face Scanner & Blink Liveness Flow:**
   - Shows a circular/oval live camera viewfinder, daylight-contrast status banner, and speaker prompt.
   - **Step 1 (Model & Camera init):** While models load (first visit only), show a progress indicator and allow switching to Name + PIN fallback anytime.
   - **Step 2 (Find Face):** Once 1 primary face is centered (`boxScore >= 0.75`, face width >= 22% of frame width; warn politely in Hindi/English if >1 face is close in frame or face is too far/dark), store candidate frame tracking state and speak/prompt:
     - *"चेहरा मिल गया — अब एक बार पलक झपकाएं"* / *"Face detected — please blink once"* + animated eye-blink icon.
   - **Step 3 (Live Blink Verification):** Track eye state across consecutive frames within a ~6-second window:
     - Require observed **open eyes → blink (`blink left eye` / `blink right eye` from `human` gestures or eye-openness dip) → open eyes again** on the same tracked face before accepting.
     - Capture the fresh `embedding` from the verified live sequence (optionally averaging 2–3 aligned live frames for higher accuracy — *our call: average 2 consecutive aligned embeddings when available, or use the post-blink frame embedding*).
   - **Step 4 (Server Identification):** Call `POST /api/worker/identify-face`.
     - **If matched:** Stop camera stream cleanly to save battery, show **Confirmation Card**:
       - Worker's 96×96 face thumbnail (or large initials fallback) + English/Hindi name.
       - Voice speaks: `"नमस्ते रमेश जी! हाज़िरी लगाने के लिए हरा बटन दबाएं"` (or `"छुट्टी के लिए लाल बटन दबाएं"` if `suggested_punch_type === 'OUT'`).
       - Pre-select Green **IN** or Red **OUT** in the existing `mode-switch-grid` and highlight the 82px dominant punch button.
       - Include a small `"मैं नहीं हूँ / Scan again"` button in case of a mis-match.
     - **If not matched / ambiguous:** Speak clearly (*"चेहरा मेल नहीं खाया, रोशनी में फिर प्रयास करें या नाम चुनें"* / *"Face not matched. Try better light or use Name & PIN"*), let them tap **Retry Scan** or switch to **Name + PIN**.
3. **Name + PIN Fallback Behavior:**
   - When switching to the secondary **Name / PIN** fallback view, workers with `has_face === true` always see the PIN input + Haaziri's existing **Speak PIN (बोलकर पिन डालें)** button and must enter/speak their backup PIN before punching.
   - If a legacy/edge-case worker somehow has `has_face === true && !has_pin`, display an explicit bilingual message instructing them to use the face scanner or ask the owner to set a backup PIN (rather than letting them tap Punch only to get a `401`).
4. **Punch Submission & Shared-Phone Reset:**
   - Tapping the dominant Punch button runs the existing GPS freshness check (`refreshStaleGpsIfNeeded`) and posts `FormData` (including `face_embedding`) to `POST /api/worker/punch`.
   - Show the existing Stamp Result Modal (`showResultModal`).
   - Add an automatic reset countdown (e.g., 5 seconds, cancellable if listening to voice replay) + clear `"अगला कर्मचारी / Scan next worker"` primary action on close that clears `selectedWorkerId`, `verifiedFaceEmbedding`, PIN input, and returns to a clean scanner screen ready for a coworker borrowing the phone.

---

## 6. Error Handling & Edge Cases

- **Camera permission denied / unsupported browser:** Show clear bilingual prompt explaining how to enable camera permission, and immediately display a prominent button to switch to **Name + PIN** fallback.
- **Dim lighting / sunglasses / mask:** After 8–10 seconds without locking a face or blink, gently suggest moving to brighter light / removing glasses, with a 1-click Retry or Name + PIN switch.
- **Multiple faces in frame (crowded factory gate / shared phone):** Prompt `"एक समय में केवल एक व्यक्ति कैमरे के सामने आएं / One person at a time"` and pause blink check until one primary foreground face dominates.
- **Duplicate/rapid double-taps:** Disable the dominant punch button while `POST /api/worker/punch` is in flight (good hygiene for both face and PIN punches).
- **Offline model load failure:** If CDN fails on very first visit with no cache, show a friendly message and automatically fall back to Name + PIN mode rather than hanging on a blank camera box.

---

## 7. Testing & Verification Plan

1. **Go Unit & API Tests (`salary_system/backend-go/internal/api/server_test.go` & store tests):**
   - Cosine similarity / vector validation edge cases (NaN/Inf rejection, wrong dimensions, zero vectors, threshold boundary, ambiguity margin between two similar vectors).
   - `SetWorkerFace` / `ClearWorkerFace` / `GetWorkerFaceRecords` for `JSONFallbackStore` (and Postgres query tests if integration env present).
   - `POST /api/workspaces/{code}/workers/{wid}/face` auth enforcement (`AUTH_REQUIRED=true`) and payload validation (`face_thumb` max size/type).
   - `POST /api/worker/identify-face`: matched worker, `NO_MATCH`, `AMBIGUOUS_MATCH`, `NO_ENROLLED_FACES`, `suggested_punch_type` toggling between `"IN"` and `"OUT"` based on today's punches, and verification that raw embeddings are never returned on `GET /api/worker/workspace/{code}`.
   - `POST /api/worker/punch`: face verification pass (`source: "face_gps"`), `INVALID_FACE` rejection on mismatched embedding, `FACE_REQUIRED` rejection when a face-only worker omits `face_embedding`, and PIN fallback when `has_pin` is set.
2. **Browser / Mobile Verification:**
   - Verify camera capture + photo upload enrollment in `dashboard.html`.
   - Verify live blink liveness rejects a static printed/phone-screen photo while passing a real blink.
   - Verify two different enrolled workers punching sequentially on the **same phone** (`shared-phone reset`) record separate `IN`/`OUT` punches under their own IDs with GPS geofence enforced.
   - Verify Hindi/English voice prompts and low-light Name + PIN fallback.

---

## 8. Decisions Left to the Builder vs. Owner Calls

### Calls Made by Design Author (reviewable by owner)
1. **CDN + Service Worker (`sw.js`) for `@vladmandic/human` models** instead of bundling weights inside Go's `embed.FS` (keeps Vercel Go binary small and cold starts fast).
2. **Tiny 96×96 JPEG enrollment thumbnail stored in Postgres/JSON** so illiterate workers visually see their own face on the confirmation screen before tapping Green/Red.
3. **Require backup PIN when enrolling a face (if none set yet)** and enforce face-or-PIN on `POST /api/worker/punch` (strict fallback choice confirmed by owner).
4. **Overnight shift lookback (`< 12:00` morning checkout after evening `IN`)** when auto-suggesting `IN` vs `OUT` from `GetWorkerRecentPunch`, matching `calculator.BuildMonthlyPunchesFromLive` without returning historical timestamps.
5. **Configurable similarity threshold & ambiguity margin** (`FACE_MATCH_THRESHOLD`, `FACE_MATCH_MARGIN`) so gate accuracy can be tuned without code changes.

<div align="center">
  <img src="salary_system/assets/favicon.svg" alt="Haaziri logo" width="64" height="64" />
  <h1>Haaziri (हाज़िरी)</h1>
  <p><strong>Self-hostable attendance register &amp; payroll engine with face-scanner check-in, Hindi/English voice lookup, GPS geofencing, and PDF reporting.</strong></p>

  <p>
    <a href="https://github.com/Ashnoorjotsingh0203/haaziri/actions/workflows/ci.yml"><img src="https://github.com/Ashnoorjotsingh0203/haaziri/actions/workflows/ci.yml/badge.svg" alt="CI status" /></a>
    <img src="https://img.shields.io/badge/Go-1.25-00ADD8?logo=go&logoColor=white" alt="Go 1.25" />
    <img src="https://img.shields.io/badge/Database-Supabase%20%7C%20JSON-3ECF8E?logo=supabase&logoColor=white" alt="Supabase or JSON fallback" />
    <img src="https://img.shields.io/badge/Deploy-Docker%20%7C%20Vercel-111827?logo=vercel&logoColor=white" alt="Docker and Vercel ready" />
    <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-F4EFE6.svg" alt="MIT License" /></a>
  </p>

  <p>
    <a href="#screenshots">Screenshots</a> &middot;
    <a href="#features">Features</a> &middot;
    <a href="#architecture">Architecture</a> &middot;
    <a href="#quick-start">Quick Start</a> &middot;
    <a href="#configuration">Configuration</a> &middot;
    <a href="#deployment">Deployment</a> &middot;
    <a href="#api-overview">API</a> &middot;
    <a href="#testing">Testing</a>
  </p>
</div>

---

Haaziri is designed for factories, workshops, and small teams that need reliable attendance tracking and shift-based payroll without recurring hardware or SaaS fees. It pairs a **pure Go backend** with a **dependency-free bilingual (English / Hindi) PWA** so workers can punch in using face scan, voice lookup, or PIN on their own or a shared phone while owners manage shifts, rules, live notifications, and printable A4 attendance registers.

## Screenshots

| Landing Page & Interactive Rule Calculator | Owner Payroll Dashboard (`APEX-882` demo) |
| :---: | :---: |
| ![Haaziri landing page with interactive shift and overtime calculator](docs/screenshots/landing.png) | ![Haaziri owner payroll dashboard showing attendance logs and summary](docs/screenshots/dashboard.png) |

## Features

### Worker Attendance & Biometrics
- **Face scanner with blink liveness:** Runs face detection and eye-blink anti-spoofing in the browser via [`@vladmandic/human`](https://github.com/vladmandic/human) (loaded from CDN and cached by the service worker). Face embeddings are matched **server-side** in pure Go using cosine similarity (`internal/faceutil`).
- **Shared-phone friendly:** Any worker can scan on a coworker's phone or a gate device. The scanner identifies the worker across the workspace, announces their name aloud, pre-selects **IN** / **OUT**, and resets cleanly for the next person.
- **Bilingual voice lookup (Hindi / Hinglish / English):** Uses the browser Web Speech API by default, with an optional server-side STT fallback (`/api/worker/voice-transcribe`) powered by **Groq Whisper** (`whisper-large-v3-turbo`) or **Gemini** (`gemini-3.5-flash-lite`) for noisy shop floors and browsers without Web Speech support.
- **PIN fallback & GPS geofencing:** Workers with an enrolled face can still punch using their backup 4–6 digit PIN; unenrolled workers use name/ID + optional PIN. Configurable latitude/longitude radius prevents off-site punches.
- **Worker privacy lock:** Attendance history endpoints (`/api/worker/attendance`, `/api/worker/history`, `/api/worker/punches`) are intentionally blocked from worker access, and workspace payloads never leak face vectors or thumbnails.

### Payroll, Shifts & Reporting
- **Multi-tenant company workspaces ("classrooms"):** Manage multiple sites/factories with separate rules, workers, shifts, custom logos, and auto-generated QR codes (`/api/workspaces/{code}/qr.svg`).
- **Flexible shift & overtime engine (`internal/calculator`):**
  - Nearest-shift assignment (day and overnight shifts crossing midnight)
  - Configurable food break deduction and grace period
  - Late-entry end-time shifting and optional early-entry OT
  - Positive and negative OT calculation
  - Sunday and marked-holiday full OT
  - Double-shift merging threshold
  - Daily and monthly wage computation with OT multiplier and deductions
- **PDF parsing & A4 register export:** Import attendance logs from uploaded PDFs (`ledongthuc/pdf`) and generate multi-employee A4 portrait attendance & payroll PDF sheets (`go-pdf/fpdf`).

### Owner Dashboard, Auth & Notifications
- **Real-time owner alerts (`internal/notifier`):** Persistent notification inbox with unread state, browser **Web Push** (auto-generated VAPID keys stored in app settings), **Telegram** bot alerts, and custom **webhooks / ntfy**.
- **Supabase Auth with persistent sessions:** Email/password auth, **Continue with Google** OAuth (`/api/auth/google`), and silent token refresh (`/api/auth/refresh`). Set `AUTH_REQUIRED=true` in production to protect owner mutations.
- **Zero-config local fallback:** Runs out of the box with a local JSON store (`salary_system/data/workspaces.json`) when `DATABASE_URL` is not configured, plus a guided setup page at `/setup`.

## Architecture

```mermaid
flowchart LR
  subgraph Client["Browser PWA (Vanilla HTML / CSS / JS)"]
    L["Landing (/)"]
    D["Owner Dashboard (/dashboard)"]
    W["Worker Gate (/worker)<br/>Face + Blink / Voice / PIN / GPS"]
    SW["Service Worker (sw.js)<br/>Caches @vladmandic/human models"]
  end

  subgraph Backend["Go Server (CGO_ENABLED=0)"]
    API["HTTP API & Embedded Static FS<br/>internal/api"]
    CALC["Shift & Payroll Engine<br/>internal/calculator"]
    FACE["Cosine Face Matcher<br/>internal/faceutil"]
    PDF["PDF Parser & Generator<br/>internal/parser & internal/pdfgen"]
    NOTIF["Notification Dispatcher<br/>internal/notifier"]
    STORE["Store Interface<br/>PostgresStore | JSONFallbackStore"]
  end

  subgraph Services["External Services (Optional / Production)"]
    SB["Supabase<br/>Postgres + Auth + Storage"]
    STT["Groq Whisper / Gemini STT"]
    PUSH["Web Push / Telegram / Webhook"]
  end

  Client --> API
  API --> CALC
  API --> FACE
  API --> PDF
  API --> NOTIF
  API --> STORE
  STORE -.->|"DATABASE_URL set"| SB
  API -.->|"GROQ_API_KEY or GEMINI_API_KEY"| STT
  NOTIF -.-> PUSH
```

## Quick Start

### Prerequisites
- **Go 1.25+**
- **Node.js 22+** *(optional, for running JS unit tests)*

### 1. Run Locally (Zero-Config Mode)

```bash
git clone https://github.com/Ashnoorjotsingh0203/haaziri.git
cd haaziri
go run .
```

Open the app in your browser:
- **Landing page:** `http://127.0.0.1:8000/`
- **Owner dashboard:** `http://127.0.0.1:8000/dashboard`
- **Worker gate:** `http://127.0.0.1:8000/worker?code=APEX-882` *(demo workspace included)*
- **Supabase setup helper:** `http://127.0.0.1:8000/setup`

On Windows, you can also double-click `salary_system/start_haaziri_go.bat`.

> **Note:** Browser camera (`getUserMedia`) and microphone APIs work on `http://localhost` / `http://127.0.0.1` and require **HTTPS** in production.

### 2. Connect Supabase (Recommended for Production)

1. Create a project on [Supabase](https://supabase.com/).
2. In the **SQL Editor**, run [`salary_system/backend-go/supabase/schema.sql`](salary_system/backend-go/supabase/schema.sql) (creates tables, RLS policies, the `company-logos` storage bucket, and the sample `APEX-882` workspace).
3. Copy the environment template:

   ```bash
   cp salary_system/backend-go/.env.example salary_system/backend-go/.env
   ```

4. Fill in `DATABASE_URL` (use the **Session Pooler** URI for IPv4 compatibility), `SUPABASE_URL`, `SUPABASE_ANON_KEY`, and `SUPABASE_SECRET_KEY`. Alternatively, start the server and paste them into `http://127.0.0.1:8000/setup`.
5. *(Optional — Google Sign-In)* Enable the **Google** provider under **Authentication → Providers** in Supabase and add your app's `/dashboard` / `/dashboard.html` URLs to **Redirect URLs**.

## Configuration

See [`salary_system/backend-go/.env.example`](salary_system/backend-go/.env.example) for a starter template.

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `PORT` | No | `8000` | HTTP port the server listens on. |
| `HOST` | No | `127.0.0.1` (`0.0.0.0` on cloud/Docker) | Bind address override. |
| `DATABASE_URL` | For Postgres | *(empty → JSON fallback)* | Supabase PostgreSQL connection string (Session Pooler URL recommended). |
| `SUPABASE_URL` | For Auth/Storage | *(empty)* | Supabase project URL (`https://<ref>.supabase.co`). |
| `SUPABASE_ANON_KEY` | For Auth | *(empty)* | Supabase publishable/anon key. |
| `SUPABASE_SECRET_KEY` | For Storage | *(empty)* | Supabase secret / `service_role` key used for logo uploads. |
| `AUTH_REQUIRED` | No | `false` | Set to `true` to enforce owner sign-in on dashboard mutations. |
| `FACE_MATCH_THRESHOLD` | No | `0.58` | Minimum cosine similarity required for a face match. |
| `FACE_MATCH_MARGIN` | No | `0.05` | Minimum score gap required between the top two matches. |
| `VOICE_API_PROVIDER` | No | auto | Preferred STT provider: `groq` or `gemini`. |
| `GROQ_API_KEY` | No | *(empty)* | Optional Groq API key for `whisper-large-v3-turbo` voice transcription. |
| `GEMINI_API_KEY` | No | *(empty)* | Optional Gemini API key for `gemini-3.5-flash-lite` voice transcription. |
| `VOICE_API_KEY` | No | *(empty)* | Generic fallback API key if neither provider-specific key is set. |
| `VAPID_PUBLIC_KEY` | No | auto-generated | Optional Web Push VAPID public key (auto-generated and stored if unset). |
| `VAPID_PRIVATE_KEY` | No | auto-generated | Optional Web Push VAPID private key. |
| `VAPID_SUBJECT` | No | `mailto:alerts@haaziri.app` | Contact URI for Web Push VAPID headers. |

## Deployment

### Docker

The repository includes a multi-stage [`Dockerfile`](Dockerfile) producing a small static Alpine binary configured for `Asia/Kolkata` (`TZ=Asia/Kolkata`).

```bash
docker build -t haaziri .
docker run -p 8000:8000 --env-file salary_system/backend-go/.env haaziri
```

### Vercel

[`vercel.json`](vercel.json) is preconfigured with `"framework": "go"`. Static assets and templates are embedded into the Go binary via [`salary_system/assets.go`](salary_system/assets.go). Import the repository into Vercel, add your environment variables from the table above, and deploy.

## API Overview

| Area | Endpoints |
| --- | --- |
| **Pages & Health** | `GET /`, `GET /dashboard`, `GET /worker`, `GET /setup`, `GET /api/health` |
| **Auth (Supabase)** | `GET /api/auth/config`, `POST /api/auth/signup`, `POST /api/auth/login`, `POST /api/auth/refresh`, `GET /api/auth/google`, `GET /api/auth/me` |
| **Workspaces** | `GET /api/workspaces`, `POST /api/workspaces`, `GET /api/workspaces/{code}`, `DELETE /api/workspaces/{code}`, `PUT /api/workspaces/{code}/rules`, `GET /api/workspaces/{code}/qr.svg`, `POST /api/upload-logo` |
| **Workers & Face Enrollment** | `POST /api/workspaces/{code}/workers`, `DELETE /api/workspaces/{code}/workers/{workerId}`, `POST /api/workspaces/{code}/workers/{workerId}/face`, `DELETE /api/workspaces/{code}/workers/{workerId}/face` |
| **Notifications & Push** | `GET /api/workspaces/{code}/notifications`, `POST /api/workspaces/{code}/notifications/read`, `POST /api/workspaces/{code}/notifications/test`, `POST /api/workspaces/{code}/push-subscriptions`, `DELETE /api/workspaces/{code}/push-subscriptions` |
| **Worker Gate** | `GET /api/worker/workspace/{code}`, `POST /api/worker/identify-face`, `POST /api/worker/voice-transcribe`, `POST /api/worker/punch` |
| **Payroll & PDFs** | `POST /api/parse-upload`, `POST /api/calculate-batch`, `POST /api/generate-pdf`, `DELETE /api/workspaces/{code}/punches` |

## Testing

Run the full automated test suite locally:

```bash
# Go static analysis, tests, and CGO-free build
go vet ./...
go test -race ./...
CGO_ENABLED=0 go build -o /dev/null .

# Frontend unit tests (face scanner & voice lookup)
node --test salary_system/face_scanner.test.mjs salary_system/worker_voice.test.js
```

## Project Structure

```text
haaziri/
├── main.go                          # Entry point (embeds salary_system assets & runs server)
├── Dockerfile                       # Multi-stage static Go + Alpine image
├── vercel.json                      # Vercel Go deployment config
├── Makefile                         # Shortcuts for dev, vet, test, build & Docker
├── CHANGELOG.md                     # Notable changes by date
├── .github/                         # CI workflow, CODEOWNERS, Dependabot, release & templates
├── docs/
│   ├── screenshots/                 # README screenshots (demo APEX-882 workspace)
│   └── superpowers/                 # Design specs & implementation plans
└── salary_system/
    ├── assets.go                    # go:embed directive for static/ and assets/
    ├── assets/                      # Icons, favicons, default company logo
    ├── static/                      # Vanilla HTML/CSS/JS PWA & service worker
    │   └── vendor/                  # face-scanner.js & lucide.min.js
    ├── data/workspaces.json         # Local fallback store with sample APEX-882 workspace
    ├── backend-go/
    │   ├── app/run.go               # Env loading, store selection, HTTP server bootstrap
    │   ├── supabase/schema.sql      # Idempotent PostgreSQL schema, RLS & seed data
    │   ├── .env.example             # Environment variable template
    │   └── internal/
    │       ├── api/                 # HTTP routes, handlers, setup page & voice STT proxy
    │       ├── calculator/          # Shift matching, OT & payroll engine
    │       ├── faceutil/            # Embedding validation & cosine similarity matching
    │       ├── models/              # Shared domain structs
    │       ├── notifier/            # Web Push (VAPID), Telegram & webhook delivery
    │       ├── parser/              # PDF attendance log extractor
    │       ├── pdfgen/              # A4 attendance register PDF renderer
    │       ├── qr/                  # Workspace QR code SVG generator
    │       ├── store/               # PostgresStore & JSONFallbackStore
    │       └── supabase/            # Supabase Auth & Storage REST client
    ├── face_scanner.test.mjs        # Node tests for face-scanner module
    ├── worker_voice.test.js         # Node tests for Hindi/English voice lookup
    ├── app.py & engine/             # Legacy Python FastAPI prototype
    └── test_phase1.py / test_phase2_pdf.py  # Legacy Python verification scripts
```

## Security & Privacy

- **Server-side biometric verification:** Client-submitted `face_verified` flags are never trusted; every face punch re-verifies the embedding on the Go server.
- **No public biometric or history leakage:** Face embeddings, enrollment thumbnails, and worker attendance histories are kept off public worker endpoints.
- **Row Level Security:** Application tables in `schema.sql` enable PostgreSQL RLS.
- See [SECURITY.md](SECURITY.md) for reporting vulnerabilities.

## Legacy Python Prototype

The original FastAPI prototype lives in `salary_system/app.py` and `salary_system/engine/` (`salary_system/start_haaziri.bat`), along with `test_phase1.py` and `test_phase2_pdf.py`. Active development and deployments use the Go backend at the repository root.

## Contributing

Contributions are welcome! Please read [CONTRIBUTING.md](CONTRIBUTING.md) and our [Code of Conduct](CODE_OF_CONDUCT.md) before opening a pull request.

## License

Licensed under the [MIT License](LICENSE) © 2026 Ashnoor Jot Singh Aery.

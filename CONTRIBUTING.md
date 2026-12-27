# Contributing to Haaziri

Thank you for your interest in contributing to **Haaziri**! Bug reports, documentation improvements, tests, and pull requests are all welcome.

## Prerequisites

- **Go 1.25+** (for the primary backend and test suite)
- **Node.js 22+** (for frontend unit tests in `salary_system/*.test.*`)
- **Python 3.10+** *(optional — only needed for the legacy FastAPI prototype in `salary_system/app.py`)*
- **Docker** *(optional — for testing container builds)*

## Local Development Setup

1. Fork and clone the repository:

   ```bash
   git clone https://github.com/Ashnoorjotsingh0203/haaziri.git
   cd haaziri
   ```

2. Run the server in zero-config local fallback mode (no database required):

   ```bash
   go run .
   ```

   This serves the app at `http://127.0.0.1:8000` using `salary_system/data/workspaces.json` for local storage.

3. *(Optional)* To test against Supabase PostgreSQL:

   - Copy `salary_system/backend-go/.env.example` to `salary_system/backend-go/.env` and fill in your credentials, **or** open `http://127.0.0.1:8000/setup` while the server is running.
   - Run `salary_system/backend-go/supabase/schema.sql` in the Supabase SQL Editor (the Go server also runs idempotent schema checks on startup).

## Running Tests & Checks

Before opening a pull request, please make sure all checks pass:

```bash
# Go vet, tests, and static binary build check
go vet ./...
go test -race ./...
CGO_ENABLED=0 go build -o /dev/null .

# Frontend JS unit tests
node --test salary_system/face_scanner.test.mjs salary_system/worker_voice.test.js
```

On Windows PowerShell:

```powershell
go vet ./...
go test ./...
$env:CGO_ENABLED="0"; go build -o NUL .
node --test salary_system/face_scanner.test.mjs salary_system/worker_voice.test.js
```

## Project Conventions

- **Keep the Go backend pure Go (`CGO_ENABLED=0`)** so it continues to build cleanly for Docker (`alpine`) and Vercel serverless deployments.
- **No frontend build step:** static assets under `salary_system/static/` are plain HTML, CSS, and vanilla JavaScript embedded via `salary_system/assets.go`. Avoid adding heavy bundlers or multi-megabyte model binaries inside `salary_system/static/` or `salary_system/assets/`.
- **Dual storage compatibility:** changes to persistence in `salary_system/backend-go/internal/store/` must work in both `PostgresStore` and `JSONFallbackStore`. Update `salary_system/backend-go/supabase/schema.sql` with idempotent SQL (`IF NOT EXISTS`) when adding columns or tables.
- **Privacy & biometric safety:** never expose raw face embeddings or worker attendance history on public worker endpoints, and always verify face matches and backup PINs server-side.
- **Never commit secrets or generated artifacts:** keep `.env`, API keys, real employee data, and generated PDFs out of Git.

## Submitting a Pull Request

1. Create a focused branch from `main` (for example, `feat/shift-export` or `fix/pdf-night-shift`).
2. Follow [Conventional Commits](https://www.conventionalcommits.org/) style for commit messages where practical (`feat:`, `fix:`, `docs:`, `test:`, `chore:`).
3. Add or update unit tests for behavioral changes.
4. Open a pull request using the PR template and describe what changed and how you verified it.

## Reporting Bugs & Requesting Features

Please use the GitHub issue forms for [bug reports](.github/ISSUE_TEMPLATE/bug_report.yml) and [feature requests](.github/ISSUE_TEMPLATE/feature_request.yml). For security issues, follow [SECURITY.md](SECURITY.md) instead of filing a public issue.

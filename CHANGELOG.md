# Changelog

All notable changes to **Haaziri** are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Added
- **Repository documentation & community files:** `README.md`, `LICENSE` (MIT), `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `SECURITY.md`, `CHANGELOG.md`, `.editorconfig`, `Makefile`, `.github/CODEOWNERS`, `.github/dependabot.yml`, `.github/release.yml`, issue forms, PR template, and GitHub Actions CI (`ci.yml`).

### 2026-12-03
- **Added** persistent owner auth sessions with silent refresh (`/api/auth/refresh`) and **Continue with Google** OAuth (`/api/auth/google`).
- **Added** delete-worker option in company classrooms.
- **Added** face-scanner attendance flow (PR #1):
  - `internal/faceutil` cosine similarity matching, embedding validation, and schema columns.
  - Postgres and JSON store persistence for face embeddings and backup 4–6 digit PINs.
  - Owner face enrollment UI with live camera capture, photo upload, and backup PIN.
  - Worker face scanner with eye-blink liveness detection, shared-phone auto-reset, and service worker caching for `@vladmandic/human` models.
  - Server-side enforcement requiring face verification or backup PIN on enrolled worker punches.
- **Added** hybrid server-side voice STT endpoint (`/api/worker/voice-transcribe`) supporting Groq Whisper and Gemini alongside browser Web Speech API.
- **Fixed** Hindi/Hinglish voice search matching, spoken PIN parsing, speech lifecycle handling, and GPS distance accuracy/validation.

### 2026-12-01
- **Changed** frontend visual identity and icons to the **Modern Bahi-Khata** theme.

### 2026-11-30
- **Added** monthly salary calculation, employee pay types, punch management, and live workplace GPS distance display.

### 2026-11-29
- **Added** owner punch in/out notifications across dashboard inbox, browser Web Push (VAPID), Telegram, and webhooks/ntfy.
- **Added** root Go module and embedded static assets (`salary_system/assets.go`) for Vercel serverless deployment.
- **Added** initial Haaziri Go + Supabase attendance and payroll platform.

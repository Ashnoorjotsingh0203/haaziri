# Security Policy

## Supported Versions

Security fixes are applied to the latest state of the `main` branch.

| Version / Branch | Supported |
| --- | --- |
| `main` | Yes |
| Older commits / archived branches | No |

## Reporting a Vulnerability

**Please do not report security vulnerabilities through public GitHub issues.**

If you discover a security vulnerability in Haaziri (for example, an authentication bypass, biometric/face-matching flaw, SSRF/webhook issue, or data exposure), please report it privately using one of these channels:

1. **GitHub Private Vulnerability Reporting** (preferred): open the repository's **Security** tab and click **Report a vulnerability**.
2. If private vulnerability reporting is not enabled on the repository, contact the maintainer directly via GitHub at [@Ashnoorjotsingh0203](https://github.com/Ashnoorjotsingh0203) to arrange a private channel.

When reporting, please include:

- A clear description of the issue and its potential impact.
- Steps to reproduce or a minimal proof of concept.
- The affected endpoint, file, or configuration option.

We will acknowledge reports as promptly as possible, investigate, and coordinate a fix before public disclosure.

## Security & Privacy Architecture Notes

- **Secrets management:** Never commit `.env` files, `DATABASE_URL`, `SUPABASE_SECRET_KEY`, `VAPID_PRIVATE_KEY`, `GROQ_API_KEY`, or `GEMINI_API_KEY`.
- **Biometric & worker privacy:**
  - Face embeddings are matched **server-side** in Go (`internal/faceutil`); public worker workspace payloads must not leak enrolled face vectors or thumbnails.
  - Once a worker has a face enrolled, fallback punches require a backup 4–6 digit PIN.
  - Worker attendance history endpoints (`/api/worker/attendance`, `/api/worker/history`, `/api/worker/punches`) are intentionally blocked from worker access.
- **Database isolation:** `salary_system/backend-go/supabase/schema.sql` enables Row Level Security (RLS) on application tables and revokes access from `anon`/`authenticated` roles on internal notification/settings tables.
- **Production owner authentication:** Set `AUTH_REQUIRED=true` in production deployments so dashboard modifications require a verified Supabase Auth session.

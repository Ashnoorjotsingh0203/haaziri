# Persistent Session & Google Sign-In Design

## Intent & Why
Owners are currently forced to sign in repeatedly because the dashboard only saves Supabase's short-lived `access_token` (~1 hour) and discards `refresh_token`. Once it expires, `initApp()` clears `localStorage` and prompts for login again. Additionally, the owner sign-in modal only supports email/password, whereas a one-tap **Continue with Google** flow (like the reference screenshot) is faster and easier for owners.

## Goals, Non-Goals, Anti-Goals
- **Goals:**
  - Keep owners signed in across page reloads, browser restarts, and token expirations until they explicitly click **Sign out**.
  - Add **Continue with Google** as the primary sign-in option while keeping **email & password** as a secondary fallback.
  - Redesign `#modal-owner-auth` to match the clean hierarchy of the reference screenshot using Haaziri's existing warm paper/navy theme (with English & Hindi copy).
- **Non-Goals:**
  - Changing worker PIN/face-punch authentication (`worker.html`).
  - Adding other OAuth providers (Apple, GitHub) or migrating to `@supabase/supabase-js`.
- **Anti-Goals:**
  - Breaking existing email/password owner accounts.
  - Infinite refresh loops when a refresh token is revoked or invalid.

## Constraints
- No external frontend JS SDK dependencies; keep the vanilla HTML/JS + vendored `lucide.min.js` architecture.
- Go backend continues proxying Supabase Auth REST APIs (`/auth/v1/...`).
- Google OAuth requires the **Google** provider and app redirect URLs to be enabled in the Supabase project's Auth settings.

## Approaches Considered
1. **Approach 1 (Chosen): Go-proxied Auth + `localStorage` Refresh Token**
   - Add `/api/auth/refresh` and `/api/auth/google` to the Go backend and store `refresh_token` alongside `access_token` in `localStorage`.
   - Zero new frontend dependencies, fits existing `Authorization: Bearer` headers and Go tests.
2. **Approach 2 (Rejected): `@supabase/supabase-js` in the browser**
   - Handles OAuth and token refresh client-side, but introduces an external JS SDK into a dependency-free vanilla frontend.

## Design
1. **Backend ([client.go](file:///c:/Users/lenovo/Desktop/personal/salary_system/backend-go/internal/supabase/client.go) & [server.go](file:///c:/Users/lenovo/Desktop/personal/salary_system/backend-go/internal/api/server.go)):**
   - Add `RefreshSession(ctx, refreshToken)` calling Supabase `POST /auth/v1/token?grant_type=refresh_token`.
   - Add `POST /api/auth/refresh` accepting `{"refresh_token": "..."}` and returning `AuthResponse` (`access_token`, `refresh_token`, `user`).
   - Add `GET /api/auth/google` redirecting to `{SUPABASE_URL}/auth/v1/authorize?provider=google&redirect_to={origin}/dashboard.html` (or `/` based on request origin).
   - Add unit tests in [server_test.go](file:///c:/Users/lenovo/Desktop/personal/salary_system/backend-go/internal/api/server_test.go) for refresh success/failure and Google OAuth redirect.
2. **Frontend ([dashboard.html](file:///c:/Users/lenovo/Desktop/personal/salary_system/static/dashboard.html)):**
   - **OAuth callback:** On `initApp()`, read `#access_token` / `#refresh_token` from `window.location.hash` if present, persist both in `localStorage` (`haaziri_token`, `haaziri_refresh_token`), clean the URL hash with `history.replaceState`, and load `/api/auth/me`.
   - **Silent refresh:** Store `refresh_token` on login, signup, and refresh. On `initApp()` or any `401` in `apiFetch()`, deduplicate concurrent refresh calls via a single in-flight promise to `POST /api/auth/refresh`, retry the failed request once with the new token, and only clear tokens / open the auth modal if refresh fails. Clear `haaziri_refresh_token` on explicit sign-out.
   - **Sign-in UI (`#modal-owner-auth`):** Clean card layout matching the reference screenshot in Haaziri's palette: brand header + *"Sign in to Haaziri"*, concise explanation, prominent **"Continue with Google"** button, collapsible **"Use email & password"** section underneath, and a subtle footer note.

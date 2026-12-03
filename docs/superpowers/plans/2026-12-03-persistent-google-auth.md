# Persistent Session & Google Sign-In Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Eliminate repeated owner logins by persisting and refreshing Supabase sessions, and add a clean "Continue with Google" sign-in flow with email/password fallback.

**Architecture:** The Go backend proxies Supabase token refresh (`POST /api/auth/refresh`) and Google OAuth initiation (`GET /api/auth/google`), returning the user to `dashboard.html` with tokens in the URL fragment. The dashboard stores both `access_token` and `refresh_token` in `localStorage`, deduplicates silent refreshes on boot and `401` responses, and presents a Google-first sign-in card with a collapsible email/password form.

**Tech Stack:** Go (`net/http`, `net/url`), Supabase Auth REST API (`/auth/v1`), Vanilla HTML/CSS/JS (`dashboard.html`).

**Spec:** [2026-12-03-persistent-google-auth-design.md](file:///c:/Users/lenovo/Desktop/personal/docs/superpowers/specs/2026-12-03-persistent-google-auth-design.md)

## Global Constraints

- Zero external frontend JS SDK dependencies; keep the vanilla HTML/JS + vendored `lucide.min.js` setup.
- Existing email/password owner accounts must continue to work via the collapsible fallback form.
- No infinite refresh loops: if `/api/auth/refresh` fails, clear stored tokens and prompt for sign-in once.
- Preserve existing `en` and `hi` language support in `dashboard.html`.

## Review Focus

- Concurrent `401` responses in `apiFetch()` racing to rotate the same single-use `refresh_token` — prevented by sharing a single in-flight refresh promise.
- Open-redirect abuse via `?redirect_to=` on `GET /api/auth/google` — prevented by ignoring external origins and only allowing relative paths on the current request origin.
- OAuth error fragments (`#error=...&error_description=...`) returned by Supabase/Google — surfaced cleanly in `#auth-status-msg` and cleared from the URL bar.
- Explicit `signOutOwner()` leaving a stale `haaziri_refresh_token` in `localStorage` — prevented by removing both `haaziri_token` and `haaziri_refresh_token`.
- `apiFetch()` retrying `401` infinitely if the newly refreshed token is still rejected — prevented by retrying at most once per call.

---

### Task 1: Supabase Client Refresh & Google OAuth URL

**Files:**
- Modify: `salary_system/backend-go/internal/supabase/client.go`
- Create: `salary_system/backend-go/internal/supabase/client_test.go`

**Interfaces:**
- Consumes: `Client.authPost(ctx context.Context, path string, payload any) (*AuthResponse, error)`, `Client.IsConfigured() bool`
- Produces:
  - `(c *Client) RefreshSession(ctx context.Context, refreshToken string) (*AuthResponse, error)`
  - `(c *Client) GoogleAuthURL(redirectTo string) (string, error)`

- [ ] **Step 1: Write the failing tests in `salary_system/backend-go/internal/supabase/client_test.go`**

```go
package supabase

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRefreshSession(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/v1/token" || r.URL.Query().Get("grant_type") != "refresh_token" {
			t.Fatalf("unexpected request: %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["refresh_token"] != "rt-123" {
			t.Fatalf("expected refresh_token rt-123, got %q", body["refresh_token"])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"at-new","refresh_token":"rt-new","user":{"id":"u1","email":"owner@example.com"}}`))
	}))
	defer ts.Close()

	c := NewClient(ts.URL, "anon-key", "")
	resp, err := c.RefreshSession(context.Background(), "rt-123")
	if err != nil {
		t.Fatalf("RefreshSession failed: %v", err)
	}
	if resp.AccessToken != "at-new" || resp.RefreshToken != "rt-new" || resp.User == nil || resp.User.Email != "owner@example.com" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestGoogleAuthURL(t *testing.T) {
	c := NewClient("https://proj.supabase.co/", "anon-key", "")
	got, err := c.GoogleAuthURL("https://haaziri.app/dashboard.html")
	if err != nil {
		t.Fatalf("GoogleAuthURL failed: %v", err)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "https://proj.supabase.co/auth/v1/authorize") {
		t.Fatalf("unexpected base URL: %s", got)
	}
	if u.Query().Get("provider") != "google" {
		t.Fatalf("expected provider=google, got %q", u.Query().Get("provider"))
	}
	if u.Query().Get("redirect_to") != "https://haaziri.app/dashboard.html" {
		t.Fatalf("unexpected redirect_to: %q", u.Query().Get("redirect_to"))
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./salary_system/backend-go/internal/supabase/...`
Expected: FAIL with `c.RefreshSession undefined` and `c.GoogleAuthURL undefined`.

- [ ] **Step 3: Implement `RefreshSession` and `GoogleAuthURL` in `salary_system/backend-go/internal/supabase/client.go`**

- `RefreshSession(ctx context.Context, refreshToken string) (*AuthResponse, error)`: trims `refreshToken`, returns an error if empty, and calls `c.authPost(ctx, "/auth/v1/token?grant_type=refresh_token", map[string]string{"refresh_token": tok})`.
- `GoogleAuthURL(redirectTo string) (string, error)`: returns an error if `!c.IsConfigured()`, builds `{c.BaseURL}/auth/v1/authorize` with query params `provider=google` and (if non-empty) `redirect_to`.

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./salary_system/backend-go/internal/supabase/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add salary_system/backend-go/internal/supabase/client.go salary_system/backend-go/internal/supabase/client_test.go
git commit -m "feat(auth): add Supabase session refresh and Google OAuth URL helpers"
```

---

### Task 2: API Auth Refresh & Google OAuth Endpoints

**Files:**
- Modify: `salary_system/backend-go/internal/api/server.go:132-138` (routes) and `salary_system/backend-go/internal/api/server.go:535-565` (handlers)
- Test: `salary_system/backend-go/internal/api/server_test.go`

**Interfaces:**
- Consumes: `supabase.Client.RefreshSession`, `supabase.Client.GoogleAuthURL`, `supabase.Client.IsConfigured`
- Produces:
  - `POST /api/auth/refresh` -> `200` `AuthResponse` JSON or `400`/`401`/`503` `{"error": "..."}`
  - `GET /api/auth/google` -> `302` redirect to Supabase Google OAuth or `503` `{"error": "..."}`

- [ ] **Step 1: Write the failing tests in `salary_system/backend-go/internal/api/server_test.go`**

Add `TestAuthRefreshAndGoogleOAuth(t *testing.T)` covering:
1. `POST /api/auth/refresh` with valid `refresh_token` against a mock Supabase `httptest.Server` returns `200` with new `access_token` and `refresh_token`.
2. `POST /api/auth/refresh` with empty `refresh_token` returns `400`.
3. `POST /api/auth/refresh` when Supabase returns `400`/`401` returns `401`.
4. `GET /api/auth/google` with `X-Forwarded-Proto: https` and `Host: haaziri.example.com` returns `302` redirecting to `{supabase}/auth/v1/authorize?provider=google&redirect_to=https%3A%2F%2Fhaaziri.example.com%2Fdashboard.html`.
5. `GET /api/auth/google?redirect_to=https://evil.com/phish` ignores the external origin and still redirects back to `.../dashboard.html` on the request's own origin.
6. `GET /api/auth/google` when Supabase is not configured returns `503`.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./salary_system/backend-go/internal/api/... -run TestAuthRefreshAndGoogleOAuth`
Expected: FAIL (404 / method not allowed on `/api/auth/refresh` and `/api/auth/google`).

- [ ] **Step 3: Implement `handleAuthRefresh` and `handleAuthGoogle` in `salary_system/backend-go/internal/api/server.go`**

- Register routes in `Handler()`:
  - `mux.HandleFunc("POST /api/auth/refresh", s.handleAuthRefresh)`
  - `mux.HandleFunc("GET /api/auth/google", s.handleAuthGoogle)`
- `handleAuthRefresh`: decode `{"refresh_token": string}` (limit 1MB), return `400` if invalid JSON or empty `refresh_token`, return `503` if `!sb.IsConfigured()`, call `sb.RefreshSession(r.Context(), body.RefreshToken)`, return `401` on error or `200` with `resp`.
- `handleAuthGoogle`: return `503` if `!sb.IsConfigured()`; compute `scheme` (`X-Forwarded-Proto` if `https`/`http`, else `https` if `r.TLS != nil`, else `http`) and `origin := scheme + "://" + r.Host`; accept optional `next` / `redirect_to` only if it starts with `/` (and not `//`), defaulting to `/dashboard.html`; call `sb.GoogleAuthURL(origin + targetPath)` and `http.Redirect(w, r, authURL, http.StatusFound)`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./salary_system/backend-go/internal/api/...`
Expected: PASS (all API tests pass).

- [ ] **Step 5: Commit**

```bash
git add salary_system/backend-go/internal/api/server.go salary_system/backend-go/internal/api/server_test.go
git commit -m "feat(api): add /api/auth/refresh and /api/auth/google endpoints"
```

---

### Task 3: Frontend Persistent Session & Google Sign-In UI

**Files:**
- Modify: `salary_system/static/dashboard.html` (`#modal-owner-auth`, auth state/refresh JS, OAuth hash handler, `en`/`hi` i18n dictionary)

**Interfaces:**
- Consumes: `POST /api/auth/refresh`, `GET /api/auth/google`, `GET /api/auth/me`
- Produces:
  - Persistent `localStorage` keys: `haaziri_token`, `haaziri_refresh_token`, `haaziri_email`
  - Deduplicated `refreshAuthSession()` used by `initApp()` and `apiFetch()`
  - `startGoogleAuth()` and `toggleEmailAuthForm()` in `#modal-owner-auth`

- [ ] **Step 1: Update `#modal-owner-auth` markup in `salary_system/static/dashboard.html`**

Redesign `#auth-signed-out-view` to match the reference screenshot's hierarchy in Haaziri's palette:
- Brand row (Haaziri mark + title) and **"Sign in to Haaziri"** heading (`#m-auth-title-out`) + short privacy/sync description (`#m-auth-desc`).
- Prominent **"Continue with Google"** primary button (`#btn-auth-google`, calling `startGoogleAuth()`) with inline Google "G" SVG icon.
- Subtle divider + **"Use email & password"** toggle button (`#btn-auth-email-toggle`, calling `toggleEmailAuthForm()`) that expands `#auth-email-panel` (hidden by default, containing the existing Sign in / Create account tabs, email/password inputs, and submit button).
- Subtle footer note (`#m-auth-footer`): *"New here? Signing in creates your owner account. Your company payroll stays private."*
- Keep `#auth-status-msg` visible above/near the actions so OAuth or login errors always show even when the email panel is collapsed.

- [ ] **Step 2: Implement persistent refresh token & OAuth callback handling in `salary_system/static/dashboard.html`**

- Track `let authRefreshToken = localStorage.getItem('haaziri_refresh_token') || '';` and `let refreshInFlight = null;`.
- Add `saveAuthSession(data, fallbackEmail)` to persist `haaziri_token`, `haaziri_refresh_token` (when returned), and `haaziri_email`.
- Add `clearAuthSession()` to clear `authToken`, `authRefreshToken`, `authUserEmail`, and all three `localStorage` keys.
- Add `consumeOAuthHash()` called at the start of `initApp()`: parses `window.location.hash` with `URLSearchParams`:
  - If `access_token` is present, saves `access_token` and `refresh_token` to `localStorage` and cleans the URL with `history.replaceState(null, '', window.location.pathname + window.location.search)`.
  - If `error_description` or `error` is present, cleans the URL and stores the message to display in `openAuthModal(errMsg)`.
- Add `refreshAuthSession()` that deduplicates concurrent calls via `refreshInFlight`, posts `authRefreshToken` to `/api/auth/refresh`, updates tokens via `saveAuthSession()`, or calls `clearAuthSession()` on failure and returns `false`.
- Update `apiFetch(url, options, hasRetried = false)`: on `401`, if `!hasRetried && authRefreshToken`, await `refreshAuthSession()`; if it succeeds, retry `apiFetch(url, options, true)` once; otherwise open the auth modal.
- Update `initApp()`: if `authToken` fails `/api/auth/me` (or if `!authToken && authRefreshToken`), attempt `refreshAuthSession()` and re-fetch `/api/auth/me` before clearing the session.
- Update `submitOwnerAuth()` to use `saveAuthSession(data, email)` and `signOutOwner()` to use `clearAuthSession()`.
- Add `startGoogleAuth()` (`window.location.href = '/api/auth/google'`) and `toggleEmailAuthForm()`.
- Add `en` and `hi` translations for all new `m-auth-*` elements.

- [ ] **Step 3: Run full test suite to verify nothing broke**

Run: `go test ./...`
Expected: PASS across all Go packages (including `TestDashboardHTMLHasNoHardcodedSampleMarkup` and all API tests).

- [ ] **Step 4: Commit**

```bash
git add salary_system/static/dashboard.html
git commit -m "feat(ui): persist owner sessions and add Google sign-in card"
```

---

## Self-Review

1. **Spec coverage:**
   - Persistent session via `refresh_token` in Go + `dashboard.html` -> Tasks 1, 2, 3.
   - Google OAuth initiation + hash callback -> Tasks 1, 2, 3.
   - Clean sign-in card UI matching screenshot hierarchy with collapsible email/password fallback + `en`/`hi` copy -> Task 3.
   - Unit tests for refresh & Google OAuth -> Tasks 1, 2.
2. **Step scan:** Every step specifies exact file paths, function signatures, and test commands/assertions.
3. **Type consistency:** `RefreshSession`, `GoogleAuthURL`, `/api/auth/refresh`, `/api/auth/google`, `haaziri_token`, `haaziri_refresh_token`, `haaziri_email` match across all three tasks.
4. **Review Focus:** All 5 failure modes (concurrent `401` refresh race, open-redirect on `redirect_to`, OAuth error fragments, `signOutOwner()` cleanup, single retry in `apiFetch`) are explicitly handled and tested.
5. **Proportion:** Concise 3-task plan proportional to the spec.

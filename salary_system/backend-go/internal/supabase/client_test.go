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

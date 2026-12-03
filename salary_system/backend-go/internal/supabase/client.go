package supabase

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client communicates with Supabase Auth and Storage REST APIs.
type Client struct {
	BaseURL   string
	AnonKey   string
	SecretKey string
	HTTP      *http.Client
}

// AuthUser represents the authenticated Supabase user returned by /auth/v1/user.
type AuthUser struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

// AuthResponse represents a Supabase sign-in or sign-up response.
type AuthResponse struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresIn    int       `json:"expires_in"`
	TokenType    string    `json:"token_type"`
	User         *AuthUser `json:"user"`
	Error        string    `json:"error,omitempty"`
	ErrorDesc    string    `json:"error_description,omitempty"`
	Msg          string    `json:"msg,omitempty"`
}

// NewClient creates a Supabase REST client from environment values.
func NewClient(baseURL, anonKey, secretKey string) *Client {
	return &Client{
		BaseURL:   strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		AnonKey:   strings.TrimSpace(anonKey),
		SecretKey: strings.TrimSpace(secretKey),
		HTTP:      &http.Client{Timeout: 15 * time.Second},
	}
}

// IsConfigured reports whether Supabase URL and at least one API key are set.
func (c *Client) IsConfigured() bool {
	return c.BaseURL != "" && (c.SecretKey != "" || c.AnonKey != "")
}

// HasSecretKey reports whether the server-side secret/service_role key is configured.
func (c *Client) HasSecretKey() bool {
	return c.BaseURL != "" && c.SecretKey != ""
}

// PublicLogoURL returns the public Storage URL for a logo object in company-logos.
func (c *Client) PublicLogoURL(filename string) string {
	escaped := url.PathEscape(filename)
	return fmt.Sprintf("%s/storage/v1/object/public/company-logos/%s", c.BaseURL, escaped)
}

// UploadLogo uploads a company logo to the Supabase Storage "company-logos" bucket.
func (c *Client) UploadLogo(ctx context.Context, filename string, data []byte, contentType string) (string, error) {
	if !c.HasSecretKey() {
		return "", fmt.Errorf("SUPABASE_SECRET_KEY is not configured")
	}
	if contentType == "" {
		contentType = "image/png"
	}

	endpoint := fmt.Sprintf("%s/storage/v1/object/company-logos/%s", c.BaseURL, url.PathEscape(filename))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.SecretKey)
	req.Header.Set("apikey", c.SecretKey)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("x-upsert", "true")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("supabase storage error (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return fmt.Sprintf("%s?t=%d", c.PublicLogoURL(filename), time.Now().Unix()), nil
}

// DownloadBytes downloads an image or file from a public URL.
func (c *Client) DownloadBytes(ctx context.Context, targetURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("download failed (%d)", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 10<<20))
}

// SignUp creates an owner account using Supabase Auth.
func (c *Client) SignUp(ctx context.Context, email, password string) (*AuthResponse, error) {
	return c.authPost(ctx, "/auth/v1/signup", map[string]string{
		"email":    strings.TrimSpace(email),
		"password": password,
	})
}

// SignIn logs in an owner account with email and password via Supabase Auth.
func (c *Client) SignIn(ctx context.Context, email, password string) (*AuthResponse, error) {
	return c.authPost(ctx, "/auth/v1/token?grant_type=password", map[string]string{
		"email":    strings.TrimSpace(email),
		"password": password,
	})
}

// RefreshSession exchanges a Supabase refresh token for a fresh access/refresh token pair.
func (c *Client) RefreshSession(ctx context.Context, refreshToken string) (*AuthResponse, error) {
	tok := strings.TrimSpace(refreshToken)
	if tok == "" {
		return nil, fmt.Errorf("refresh token is required")
	}
	return c.authPost(ctx, "/auth/v1/token?grant_type=refresh_token", map[string]string{
		"refresh_token": tok,
	})
}

// GoogleAuthURL builds the Supabase Google OAuth authorize redirect URL.
func (c *Client) GoogleAuthURL(redirectTo string) (string, error) {
	if !c.IsConfigured() {
		return "", fmt.Errorf("supabase auth is not configured")
	}
	q := url.Values{}
	q.Set("provider", "google")
	if rt := strings.TrimSpace(redirectTo); rt != "" {
		q.Set("redirect_to", rt)
	}
	return fmt.Sprintf("%s/auth/v1/authorize?%s", c.BaseURL, q.Encode()), nil
}

// GetUser validates a Supabase JWT access token and returns the authenticated user.
func (c *Client) GetUser(ctx context.Context, accessToken string) (*AuthUser, error) {
	if !c.IsConfigured() {
		return nil, fmt.Errorf("supabase auth is not configured")
	}
	key := c.AnonKey
	if key == "" {
		key = c.SecretKey
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/auth/v1/user", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("apikey", key)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("unauthorized (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var u AuthUser
	if err := json.Unmarshal(body, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

func (c *Client) authPost(ctx context.Context, path string, payload map[string]string) (*AuthResponse, error) {
	if !c.IsConfigured() {
		return nil, fmt.Errorf("supabase auth is not configured")
	}
	key := c.AnonKey
	if key == "" {
		key = c.SecretKey
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("apikey", key)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	var out AuthResponse
	_ = json.Unmarshal(body, &out)
	if resp.StatusCode >= 300 {
		msg := out.ErrorDesc
		if msg == "" {
			msg = out.Msg
		}
		if msg == "" {
			msg = out.Error
		}
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		return nil, fmt.Errorf("%s", msg)
	}
	return &out, nil
}

package notifier

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"haaziri/salary_system/backend-go/internal/models"
	"haaziri/salary_system/backend-go/internal/store"
)

const defaultVAPIDSubject = "mailto:alerts@haaziri.app"

// DeliveryReport summarizes notification delivery outcomes across configured free channels.
type DeliveryReport struct {
	WebPushSent    int      `json:"web_push_sent"`
	WebPushRemoved int      `json:"web_push_removed"`
	TelegramSent   bool     `json:"telegram_sent"`
	WebhookSent    bool     `json:"webhook_sent"`
	Errors         []string `json:"errors,omitempty"`
}

// Service delivers owner punch notifications via Web Push (VAPID), Telegram, and Webhooks/ntfy.
type Service struct {
	HTTP            *http.Client
	TelegramAPIBase string
}

// NewService creates a notification delivery service with sensible HTTP timeouts.
func NewService() *Service {
	return &Service{
		HTTP: &http.Client{
			Timeout: 3500 * time.Millisecond,
		},
		TelegramAPIBase: "https://api.telegram.org",
	}
}

func (s *Service) httpClient() *http.Client {
	if s != nil && s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 3500 * time.Millisecond}
}

// GenerateVAPIDKeys generates an ECDSA P-256 VAPID keypair encoded as unpadded base64url.
func GenerateVAPIDKeys() (models.VAPIDKeys, error) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return models.VAPIDKeys{}, err
	}
	return models.VAPIDKeys{
		PublicKey:  base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		PrivateKey: base64.RawURLEncoding.EncodeToString(priv.Bytes()),
		Subject:    defaultVAPIDSubject,
	}, nil
}

func decodeFlexibleBase64(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	encodings := []*base64.Encoding{
		base64.RawURLEncoding,
		base64.URLEncoding,
		base64.RawStdEncoding,
		base64.StdEncoding,
	}
	var lastErr error
	for _, enc := range encodings {
		if out, err := enc.DecodeString(trimmed); err == nil {
			return out, nil
		} else {
			lastErr = err
		}
	}
	return nil, lastErr
}

// BuildVAPIDAuthHeader creates a RFC 8292 Authorization header signed with ES256.
func BuildVAPIDAuthHeader(endpoint, subject, pubKeyB64, privKeyB64 string, now time.Time) (string, error) {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid push endpoint URL")
	}
	if strings.TrimSpace(subject) == "" {
		subject = defaultVAPIDSubject
	}

	privBytes, err := decodeFlexibleBase64(privKeyB64)
	if err != nil {
		return "", fmt.Errorf("invalid VAPID private key: %w", err)
	}
	privKey, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), privBytes)
	if err != nil {
		return "", fmt.Errorf("parse VAPID private key: %w", err)
	}

	hdrBytes, _ := json.Marshal(map[string]string{
		"typ": "JWT",
		"alg": "ES256",
	})
	claimsBytes, _ := json.Marshal(map[string]any{
		"aud": u.Scheme + "://" + u.Host,
		"exp": now.Add(12 * time.Hour).Unix(),
		"sub": subject,
	})

	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(claimsBytes)
	digest := sha256.Sum256([]byte(signingInput))

	r, sVal, err := ecdsa.Sign(rand.Reader, privKey, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	sVal.FillBytes(sig[32:])

	jwt := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	return fmt.Sprintf("vapid t=%s, k=%s", jwt, strings.TrimSpace(pubKeyB64)), nil
}

// EncryptWebPushPayload encrypts a payload using RFC 8291 (aes128gcm) for Web Push delivery.
func EncryptWebPushPayload(plaintext []byte, uaPubB64, authB64 string) ([]byte, error) {
	uaPubBytes, err := decodeFlexibleBase64(uaPubB64)
	if err != nil {
		return nil, fmt.Errorf("invalid subscription p256dh key: %w", err)
	}
	uaPub, err := ecdh.P256().NewPublicKey(uaPubBytes)
	if err != nil {
		return nil, fmt.Errorf("invalid P-256 subscription key: %w", err)
	}

	authSecret, err := decodeFlexibleBase64(authB64)
	if err != nil || len(authSecret) != 16 {
		return nil, fmt.Errorf("invalid subscription auth secret")
	}

	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}

	asPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	asPubBytes := asPriv.PublicKey().Bytes()

	sharedSecret, err := asPriv.ECDH(uaPub)
	if err != nil {
		return nil, err
	}

	prkKey, err := hkdf.Extract(sha256.New, sharedSecret, authSecret)
	if err != nil {
		return nil, err
	}
	keyInfo := make([]byte, 0, len("WebPush: info\x00")+len(uaPubBytes)+len(asPubBytes))
	keyInfo = append(keyInfo, "WebPush: info\x00"...)
	keyInfo = append(keyInfo, uaPubBytes...)
	keyInfo = append(keyInfo, asPubBytes...)

	ikm, err := hkdf.Expand(sha256.New, prkKey, string(keyInfo), 32)
	if err != nil {
		return nil, err
	}

	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	record := make([]byte, len(plaintext)+1)
	copy(record, plaintext)
	record[len(plaintext)] = 0x02 // RFC 8188 final record delimiter

	ciphertext := gcm.Seal(nil, nonce, record, nil)

	rs := uint32(4096)
	if uint32(len(ciphertext)) >= rs {
		rs = uint32(len(ciphertext) + 16)
	}

	out := make([]byte, 0, 16+4+1+len(asPubBytes)+len(ciphertext))
	out = append(out, salt...)
	var rsBuf [4]byte
	binary.BigEndian.PutUint32(rsBuf[:], rs)
	out = append(out, rsBuf[:]...)
	out = append(out, byte(len(asPubBytes)))
	out = append(out, asPubBytes...)
	out = append(out, ciphertext...)
	return out, nil
}

// SendWebPush sends an encrypted RFC 8291 Web Push request to a browser push endpoint.
func (s *Service) SendWebPush(ctx context.Context, sub models.PushSubscription, payload []byte, keys models.VAPIDKeys) (int, error) {
	if err := validateOutboundURL(sub.Endpoint); err != nil {
		return 0, err
	}
	body, err := EncryptWebPushPayload(payload, sub.P256DH, sub.Auth)
	if err != nil {
		return 0, err
	}
	authHeader, err := BuildVAPIDAuthHeader(sub.Endpoint, keys.Subject, keys.PublicKey, keys.PrivateKey, time.Now().UTC())
	if err != nil {
		return 0, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("TTL", "86400")
	req.Header.Set("Urgency", "high")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := s.httpClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return resp.StatusCode, fmt.Errorf("push service status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return resp.StatusCode, nil
}

// SendTelegram sends an instant text alert to a Telegram chat via Bot API.
func (s *Service) SendTelegram(ctx context.Context, botToken, chatID, text string) error {
	token := strings.TrimSpace(botToken)
	chat := strings.TrimSpace(chatID)
	if token == "" || chat == "" {
		return fmt.Errorf("telegram bot token and chat ID are required")
	}
	base := strings.TrimRight(strings.TrimSpace(s.TelegramAPIBase), "/")
	if base == "" {
		base = "https://api.telegram.org"
	}

	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", base, url.PathEscape(token))
	raw, _ := json.Marshal(map[string]any{
		"chat_id": chat,
		"text":    text,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("telegram status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

// SendWebhook delivers a punch alert to ntfy.sh, Slack, Discord, or any HTTP webhook endpoint.
func (s *Service) SendWebhook(ctx context.Context, webhookURL string, ws *models.Workspace, n models.OwnerNotification) error {
	target := strings.TrimSpace(webhookURL)
	if err := validateOutboundURL(target); err != nil {
		return err
	}
	u, _ := url.Parse(target)
	host := strings.ToLower(u.Hostname())
	lowerURL := strings.ToLower(target)

	var req *http.Request
	var err error

	switch {
	case host == "ntfy.sh" || strings.HasPrefix(host, "ntfy."):
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(n.Message))
		if err == nil {
			req.Header.Set("Title", n.Title)
			req.Header.Set("Priority", "high")
			if n.PunchType == "OUT" {
				req.Header.Set("Tags", "outbox_tray")
			} else {
				req.Header.Set("Tags", "inbox_tray")
			}
			req.Header.Set("Content-Type", "text/plain; charset=utf-8")
		}
	case strings.Contains(host, "discord.com") || strings.Contains(host, "discordapp.com"):
		body, _ := json.Marshal(map[string]string{
			"content": fmt.Sprintf("**%s**\n%s", n.Title, n.Message),
		})
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
		}
	case strings.Contains(lowerURL, "hooks.slack.com"):
		body, _ := json.Marshal(map[string]string{
			"text": fmt.Sprintf("*%s*\n%s", n.Title, n.Message),
		})
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
		}
	default:
		body, _ := json.Marshal(map[string]any{
			"event":           "worker_punch",
			"id":              n.ID,
			"punch_id":        n.PunchID,
			"company_id":      ws.CompanyID,
			"company_name":    ws.CompanyName,
			"worker_id":       n.WorkerID,
			"worker_name":     n.WorkerName,
			"worker_hindi":    n.WorkerHindi,
			"punch_type":      n.PunchType,
			"date_str":        n.DateStr,
			"time_str":        n.TimeStr,
			"distance_meters": n.DistanceMeters,
			"title":           n.Title,
			"message":         n.Message,
			"created_at":      n.CreatedAt,
		})
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
		}
	}

	if err != nil {
		return err
	}
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("webhook status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func validateOutboundURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("URL must use http or https")
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("URL host is missing")
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLinkLocalUnicast() {
		return fmt.Errorf("link-local metadata addresses are not allowed")
	}
	return nil
}

// DispatchAll concurrently delivers a notification across enabled Web Push, Telegram, and Webhook channels.
func (s *Service) DispatchAll(
	ctx context.Context,
	st store.Store,
	ws *models.Workspace,
	n models.OwnerNotification,
	vapidKeys models.VAPIDKeys,
) DeliveryReport {
	var report DeliveryReport
	var mu sync.Mutex
	var wg sync.WaitGroup

	dispatchCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	cfg := ws.Notifications
	if cfg.BrowserPushEnabled && vapidKeys.PublicKey != "" && vapidKeys.PrivateKey != "" {
		subs, err := st.ListPushSubscriptions(dispatchCtx, ws.CompanyID)
		if err != nil {
			report.Errors = append(report.Errors, "load push subscriptions: "+err.Error())
		} else if len(subs) > 0 {
			pushPayload, _ := json.Marshal(map[string]any{
				"id":              n.ID,
				"punch_id":        n.PunchID,
				"company_code":    ws.CompanyID,
				"company_name":    ws.CompanyName,
				"worker_id":       n.WorkerID,
				"worker_name":     n.WorkerName,
				"worker_hindi":    n.WorkerHindi,
				"punch_type":      n.PunchType,
				"date_str":        n.DateStr,
				"time_str":        n.TimeStr,
				"distance_meters": n.DistanceMeters,
				"title":           n.Title,
				"body":            n.Message,
				"created_at":      n.CreatedAt,
			})
			for _, sub := range subs {
				sub := sub
				wg.Add(1)
				go func() {
					defer wg.Done()
					status, err := s.SendWebPush(dispatchCtx, sub, pushPayload, vapidKeys)
					mu.Lock()
					defer mu.Unlock()
					if err == nil {
						report.WebPushSent++
						return
					}
					if status == http.StatusNotFound || status == http.StatusGone {
						report.WebPushRemoved++
						_ = st.DeletePushSubscription(context.Background(), ws.CompanyID, sub.Endpoint)
						return
					}
					report.Errors = append(report.Errors, "web push: "+err.Error())
				}()
			}
		}
	}

	if cfg.TelegramEnabled && strings.TrimSpace(cfg.TelegramBotToken) != "" && strings.TrimSpace(cfg.TelegramChatID) != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			msg := fmt.Sprintf("%s\n%s", n.Title, n.Message)
			err := s.SendTelegram(dispatchCtx, cfg.TelegramBotToken, cfg.TelegramChatID, msg)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				report.Errors = append(report.Errors, "telegram: "+err.Error())
			} else {
				report.TelegramSent = true
			}
		}()
	}

	if cfg.WebhookEnabled && strings.TrimSpace(cfg.WebhookURL) != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.SendWebhook(dispatchCtx, cfg.WebhookURL, ws, n)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				report.Errors = append(report.Errors, "webhook: "+err.Error())
			} else {
				report.WebhookSent = true
			}
		}()
	}

	wg.Wait()
	return report
}

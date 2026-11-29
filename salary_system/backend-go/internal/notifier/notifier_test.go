package notifier

import (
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
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"haaziri/salary_system/backend-go/internal/models"
	"haaziri/salary_system/backend-go/internal/store"
)

func decryptRFC8291(encrypted []byte, uaPriv *ecdh.PrivateKey, authSecret []byte) ([]byte, error) {
	salt := encrypted[:16]
	rs := binary.BigEndian.Uint32(encrypted[16:20])
	_ = rs
	idLen := int(encrypted[20])
	asPubBytes := encrypted[21 : 21+idLen]
	ciphertext := encrypted[21+idLen:]

	asPub, err := ecdh.P256().NewPublicKey(asPubBytes)
	if err != nil {
		return nil, err
	}
	sharedSecret, err := uaPriv.ECDH(asPub)
	if err != nil {
		return nil, err
	}
	uaPubBytes := uaPriv.PublicKey().Bytes()
	prkKey, err := hkdf.Extract(sha256.New, sharedSecret, authSecret)
	if err != nil {
		return nil, err
	}
	keyInfo := append([]byte("WebPush: info\x00"), uaPubBytes...)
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
	plainWithPad, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, err
	}
	// Strip RFC 8188 0x02 final-record delimiter
	for i := len(plainWithPad) - 1; i >= 0; i-- {
		if plainWithPad[i] == 0x02 {
			return plainWithPad[:i], nil
		}
		if plainWithPad[i] != 0x00 {
			break
		}
	}
	return plainWithPad, nil
}

func TestEncryptWebPushRoundTripAndVAPIDSignature(t *testing.T) {
	keys, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	uaPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	authSecret := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, authSecret); err != nil {
		t.Fatal(err)
	}

	payload := []byte(`{"title":"Punch In","worker_name":"Ramesh Kumar"}`)
	encrypted, err := EncryptWebPushPayload(
		payload,
		base64.RawURLEncoding.EncodeToString(uaPriv.PublicKey().Bytes()),
		base64.RawURLEncoding.EncodeToString(authSecret),
	)
	if err != nil {
		t.Fatal(err)
	}

	decrypted, err := decryptRFC8291(encrypted, uaPriv, authSecret)
	if err != nil {
		t.Fatalf("decryption failed: %v", err)
	}
	if string(decrypted) != string(payload) {
		t.Fatalf("round-trip mismatch: got %q want %q", decrypted, payload)
	}

	authHdr, err := BuildVAPIDAuthHeader("https://fcm.googleapis.com/fcm/send/abc", keys.Subject, keys.PublicKey, keys.PrivateKey, time.Unix(1700000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(authHdr, "vapid t=") {
		t.Fatalf("unexpected VAPID header: %q", authHdr)
	}
	tokenPart := strings.TrimPrefix(strings.Split(authHdr, ", k=")[0], "vapid t=")
	parts := strings.Split(tokenPart, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(parts))
	}
	pubBytes, _ := base64.RawURLEncoding.DecodeString(keys.PublicKey)
	if len(pubBytes) != 65 || pubBytes[0] != 0x04 {
		t.Fatalf("unexpected uncompressed public key len=%d", len(pubBytes))
	}
	ecPub := &ecdsa.PublicKey{
		Curve: elliptic.P256(),
		X:     new(big.Int).SetBytes(pubBytes[1:33]),
		Y:     new(big.Int).SetBytes(pubBytes[33:65]),
	}
	sigBytes, _ := base64.RawURLEncoding.DecodeString(parts[2])
	r := new(big.Int).SetBytes(sigBytes[:32])
	sVal := new(big.Int).SetBytes(sigBytes[32:])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(ecPub, digest[:], r, sVal) {
		t.Fatal("VAPID ES256 signature verification failed")
	}
}

func TestDispatchAllChannelsAndExpiredCleanup(t *testing.T) {
	keys, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSecret := make([]byte, 16)
	_, _ = io.ReadFull(rand.Reader, authSecret)

	var pushGotBody []byte
	var tgText string
	var hookBody map[string]any

	pushOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Encoding") != "aes128gcm" {
			t.Errorf("missing aes128gcm header")
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=") {
			t.Errorf("missing vapid Authorization header")
		}
		pushGotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusCreated)
	}))
	defer pushOK.Close()

	pushGone := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
	}))
	defer pushGone.Close()

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		tgText, _ = body["text"].(string)
		w.WriteHeader(http.StatusOK)
	}))
	defer tgSrv.Close()

	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&hookBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer hookSrv.Close()

	st := store.NewJSONFallbackStore(filepath.Join(t.TempDir(), "ws.json"))
	ctx := context.Background()
	subKey := base64.RawURLEncoding.EncodeToString(uaPriv.PublicKey().Bytes())
	subAuth := base64.RawURLEncoding.EncodeToString(authSecret)

	_ = st.UpsertPushSubscription(ctx, models.PushSubscription{
		CompanyID: "APEX-882",
		Endpoint:  pushOK.URL,
		P256DH:    subKey,
		Auth:      subAuth,
	})
	_ = st.UpsertPushSubscription(ctx, models.PushSubscription{
		CompanyID: "APEX-882",
		Endpoint:  pushGone.URL,
		P256DH:    subKey,
		Auth:      subAuth,
	})

	ws, err := st.GetWorkspace(ctx, "APEX-882")
	if err != nil {
		t.Fatal(err)
	}
	ws.Notifications.BrowserPushEnabled = true
	ws.Notifications.TelegramEnabled = true
	ws.Notifications.TelegramBotToken = "123:ABC"
	ws.Notifications.TelegramChatID = "99999"
	ws.Notifications.WebhookEnabled = true
	ws.Notifications.WebhookURL = hookSrv.URL

	svc := NewService()
	svc.TelegramAPIBase = tgSrv.URL

	notif := models.OwnerNotification{
		ID:             "N-1",
		CompanyID:      "APEX-882",
		PunchID:        "P-1",
		WorkerID:       "101",
		WorkerName:     "Ramesh Kumar",
		WorkerHindi:    "रमेश कुमार",
		PunchType:      "IN",
		DateStr:        "2026-11-29",
		TimeStr:        "09:02",
		DistanceMeters: 12,
		Title:          "Punch In — Ramesh Kumar",
		Message:        "Ramesh Kumar (ID 101) punched IN at 09:02 • Apex Precision Engineering Works Ltd. (12m)",
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
	}

	rep := svc.DispatchAll(ctx, st, ws, notif, keys)
	if rep.WebPushSent != 1 || rep.WebPushRemoved != 1 {
		t.Fatalf("unexpected web push counts: %+v", rep)
	}
	if !rep.TelegramSent || !rep.WebhookSent {
		t.Fatalf("expected telegram and webhook sent: %+v", rep)
	}

	plain, err := decryptRFC8291(pushGotBody, uaPriv, authSecret)
	if err != nil {
		t.Fatalf("failed to decrypt pushed payload: %v", err)
	}
	if !strings.Contains(string(plain), "Ramesh Kumar") {
		t.Fatalf("expected worker name in push payload: %s", plain)
	}
	if !strings.Contains(tgText, "Ramesh Kumar") {
		t.Fatalf("expected worker name in telegram text: %q", tgText)
	}
	if hookBody["worker_name"] != "Ramesh Kumar" {
		t.Fatalf("expected worker_name in webhook JSON: %+v", hookBody)
	}

	remainingSubs, _ := st.ListPushSubscriptions(ctx, "APEX-882")
	if len(remainingSubs) != 1 || remainingSubs[0].Endpoint != pushOK.URL {
		t.Fatalf("expected expired 410 subscription to be deleted, remaining=%+v", remainingSubs)
	}
}

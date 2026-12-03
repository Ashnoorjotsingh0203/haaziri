package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"os"
	"strings"
	"sync"
	"time"

	"haaziri/salary_system/backend-go/internal/models"
	"haaziri/salary_system/backend-go/internal/store"
)

const (
	maxVoiceAudioBytes      = 4 << 20 // 4 MiB cap for short 5-6s gate clips
	defaultGroqBaseURL      = "https://api.groq.com"
	defaultGroqWhisperModel = "whisper-large-v3-turbo"
	defaultGeminiBaseURL    = "https://generativelanguage.googleapis.com"
	defaultGeminiVoiceModel = "gemini-3.5-flash-lite"
	voiceRateLimitMax       = 30
	voiceRateLimitWindow    = time.Minute
)

type voiceSTTConfig struct {
	Provider string
	APIKey   string
	Model    string
	BaseURL  string
}

func (c voiceSTTConfig) configured() bool {
	return c.Provider != "" && c.APIKey != ""
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func resolveVoiceSTTConfig() voiceSTTConfig {
	preferred := strings.ToLower(strings.TrimSpace(os.Getenv("VOICE_API_PROVIDER")))
	groqKey := firstNonEmptyEnv("GROQ_API_KEY")
	geminiKey := firstNonEmptyEnv("GEMINI_API_KEY")
	genericKey := firstNonEmptyEnv("VOICE_API_KEY")

	useGemini := preferred == "gemini" || (preferred == "" && groqKey == "" && geminiKey != "")
	if useGemini {
		key := geminiKey
		if key == "" {
			key = genericKey
		}
		if key == "" {
			return voiceSTTConfig{}
		}
		base := firstNonEmptyEnv("GEMINI_BASE_URL")
		if base == "" {
			base = defaultGeminiBaseURL
		}
		model := firstNonEmptyEnv("GEMINI_VOICE_MODEL")
		if model == "" {
			model = defaultGeminiVoiceModel
		}
		return voiceSTTConfig{
			Provider: "gemini",
			APIKey:   key,
			Model:    model,
			BaseURL:  strings.TrimRight(base, "/"),
		}
	}

	key := groqKey
	if key == "" {
		key = genericKey
	}
	if key == "" {
		return voiceSTTConfig{}
	}
	base := firstNonEmptyEnv("GROQ_BASE_URL")
	if base == "" {
		base = defaultGroqBaseURL
	}
	model := firstNonEmptyEnv("GROQ_WHISPER_MODEL")
	if model == "" {
		model = defaultGroqWhisperModel
	}
	return voiceSTTConfig{
		Provider: "groq",
		APIKey:   key,
		Model:    model,
		BaseURL:  strings.TrimRight(base, "/"),
	}
}

func voiceSTTProviderConfigured() bool {
	return resolveVoiceSTTConfig().configured()
}

type voiceRateLimiter struct {
	mu      sync.Mutex
	buckets map[string][]time.Time
}

func newVoiceRateLimiter() *voiceRateLimiter {
	return &voiceRateLimiter{buckets: make(map[string][]time.Time)}
}

func (l *voiceRateLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-voiceRateLimitWindow)
	if len(l.buckets) > 512 {
		for k, times := range l.buckets {
			if len(times) == 0 || times[len(times)-1].Before(cutoff) {
				delete(l.buckets, k)
			}
		}
	}
	existing := l.buckets[ip]
	kept := existing[:0]
	for _, ts := range existing {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= voiceRateLimitMax {
		l.buckets[ip] = kept
		return false
	}
	l.buckets[ip] = append(kept, now)
	return true
}

func extractClientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if idx := strings.IndexByte(xff, ','); idx >= 0 {
			xff = xff[:idx]
		}
		if ip := strings.TrimSpace(xff); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if r.RemoteAddr != "" {
		return r.RemoteAddr
	}
	return "unknown"
}

func buildWorkerVoicePrompt(workers []models.WorkerProfile, mode, lang string) string {
	if mode == "pin" {
		if lang == "en" {
			return "Spoken 4 to 6 digit attendance PIN. Transcribe only the spoken digits or number words accurately without extra commentary."
		}
		return "यह 4 से 6 अंकों का पिन नंबर है (हिंदी या अंग्रेज़ी अंकों में)। केवल बोले गए अंक या संख्या शब्द सटीक लिखें।"
	}
	var names []string
	for i, wk := range workers {
		if i >= 40 {
			break
		}
		en := strings.TrimSpace(wk.Name)
		hi := strings.TrimSpace(wk.HindiName)
		id := strings.TrimSpace(wk.WorkerID)
		switch {
		case en != "" && hi != "" && hi != en:
			names = append(names, fmt.Sprintf("%s (%s, ID %s)", en, hi, id))
		case en != "":
			names = append(names, fmt.Sprintf("%s (ID %s)", en, id))
		case hi != "":
			names = append(names, fmt.Sprintf("%s (ID %s)", hi, id))
		}
	}
	base := "Factory worker attendance voice lookup in Hindi/Hinglish/English."
	if len(names) > 0 {
		return base + " Worker names and IDs: " + strings.Join(names, "; ")
	}
	return base
}

func cleanAudioMimeType(raw string) string {
	mimeType := strings.TrimSpace(strings.SplitN(raw, ";", 2)[0])
	if mimeType == "" || mimeType == "application/octet-stream" {
		return "audio/webm"
	}
	return mimeType
}

func transcribeWithGroq(ctx context.Context, cfg voiceSTTConfig, audioBytes []byte, filename, mimeType, lang, prompt string) (string, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	if filename == "" {
		filename = "voice.webm"
	}
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, strings.ReplaceAll(filename, `"`, "")))
	hdr.Set("Content-Type", cleanAudioMimeType(mimeType))
	fw, err := mw.CreatePart(hdr)
	if err != nil {
		return "", err
	}
	if _, err := fw.Write(audioBytes); err != nil {
		return "", err
	}

	_ = mw.WriteField("model", cfg.Model)
	_ = mw.WriteField("response_format", "json")
	_ = mw.WriteField("temperature", "0")
	if lang == "hi" || lang == "en" {
		_ = mw.WriteField("language", lang)
	}
	if prompt != "" {
		_ = mw.WriteField("prompt", prompt)
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.BaseURL+"/openai/v1/audio/transcriptions", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	req.Header.Set("Content-Type", mw.FormDataContentType())

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("groq status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}

	var parsed struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return "", err
	}
	return strings.TrimSpace(parsed.Text), nil
}

func transcribeWithGemini(ctx context.Context, cfg voiceSTTConfig, audioBytes []byte, mimeType, lang, prompt string) (string, error) {
	instruction := "Transcribe the exact spoken words from this audio clip verbatim without commentary, quotes, or explanation. Return only the transcript text."
	if prompt != "" {
		instruction += "\nContext: " + prompt
	}

	payload := map[string]any{
		"model": cfg.Model,
		"input": []map[string]any{
			{
				"type": "text",
				"text": instruction,
			},
			{
				"type":      "audio",
				"data":      base64.StdEncoding.EncodeToString(audioBytes),
				"mime_type": cleanAudioMimeType(mimeType),
			},
		},
	}

	rawBody, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.BaseURL+"/v1beta/interactions", bytes.NewReader(rawBody))
	if err != nil {
		return "", err
	}
	req.Header.Set("x-goog-api-key", cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("gemini status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}

	var parsed struct {
		OutputText string `json:"output_text"`
		Outputs    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"outputs"`
		Steps []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return "", err
	}

	var parts []string
	if t := strings.TrimSpace(parsed.OutputText); t != "" {
		parts = append(parts, t)
	}
	for _, out := range parsed.Outputs {
		if out.Type == "" || out.Type == "text" {
			if t := strings.TrimSpace(out.Text); t != "" {
				parts = append(parts, t)
			}
		}
	}
	if len(parts) == 0 {
		for _, step := range parsed.Steps {
			for _, item := range step.Content {
				if item.Type == "" || item.Type == "text" {
					if t := strings.TrimSpace(item.Text); t != "" {
						parts = append(parts, t)
					}
				}
			}
		}
	}

	transcript := strings.TrimSpace(strings.Join(parts, " "))
	transcript = strings.Trim(transcript, "\"'`")
	return strings.TrimSpace(transcript), nil
}

func (s *Server) handleWorkerVoiceJS(w http.ResponseWriter, r *http.Request) {
	data, err := s.readStaticFile("worker_voice.js")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

func (s *Server) handleWorkerVoiceTranscribe(w http.ResponseWriter, r *http.Request) {
	if s.voiceLimiter != nil && !s.voiceLimiter.allow(extractClientIP(r), time.Now()) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"success": false,
			"error":   "RATE_LIMITED",
		})
		return
	}

	cfg := resolveVoiceSTTConfig()
	if !cfg.configured() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"success": false,
			"error":   "VOICE_API_NOT_CONFIGURED",
		})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxVoiceAudioBytes+64*1024)
	if err := r.ParseMultipartForm(maxVoiceAudioBytes); err != nil {
		var maxErr *http.MaxBytesError
		status := http.StatusBadRequest
		code := "INVALID_AUDIO_REQUEST"
		if errors.As(err, &maxErr) {
			status = http.StatusRequestEntityTooLarge
			code = "AUDIO_TOO_LARGE"
		}
		writeJSON(w, status, map[string]any{"success": false, "error": code})
		return
	}

	file, hdr, err := r.FormFile("audio")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"success": false,
			"error":   "AUDIO_REQUIRED",
		})
		return
	}
	defer file.Close()

	audioBytes, err := io.ReadAll(io.LimitReader(file, maxVoiceAudioBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "AUDIO_READ_FAILED"})
		return
	}
	if len(audioBytes) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "AUDIO_REQUIRED"})
		return
	}
	if len(audioBytes) > maxVoiceAudioBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"success": false, "error": "AUDIO_TOO_LARGE"})
		return
	}

	companyCode := strings.TrimSpace(r.FormValue("company_code"))
	mode := strings.ToLower(strings.TrimSpace(r.FormValue("mode")))
	if mode != "pin" {
		mode = "name"
	}
	lang := strings.ToLower(strings.TrimSpace(r.FormValue("lang")))
	if lang != "en" {
		lang = "hi"
	}

	var workerList []models.WorkerProfile
	if companyCode != "" {
		if ws, err := s.getStore().GetWorkspace(r.Context(), companyCode); err == nil && ws != nil {
			workerList = ws.Workers
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			workerList = nil
		}
	}

	prompt := buildWorkerVoicePrompt(workerList, mode, lang)
	mimeType := hdr.Header.Get("Content-Type")

	var transcript string
	switch cfg.Provider {
	case "gemini":
		transcript, err = transcribeWithGemini(r.Context(), cfg, audioBytes, mimeType, lang, prompt)
	default:
		transcript, err = transcribeWithGroq(r.Context(), cfg, audioBytes, hdr.Filename, mimeType, lang, prompt)
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"success": false,
			"error":   "TRANSCRIPTION_FAILED",
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success":    true,
		"transcript": transcript,
		"provider":   cfg.Provider,
	})
}

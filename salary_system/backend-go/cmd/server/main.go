package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joho/godotenv"

	"haaziri/internal/api"
	"haaziri/internal/store"
	"haaziri/internal/supabase"
)

func resolveSalarySystemRoot() string {
	// Support running from backend-go/ or salary_system/ or repo root
	candidates := []string{
		".",
		"..",
		"salary_system",
	}
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(abs, "static", "dashboard.html")); err == nil {
			return abs
		}
	}
	cwd, _ := os.Getwd()
	return cwd
}

func main() {
	baseDir := resolveSalarySystemRoot()
	envPath := filepath.Join(baseDir, "backend-go", ".env")
	if _, err := os.Stat(envPath); err == nil {
		_ = godotenv.Load(envPath)
	} else {
		_ = godotenv.Load(".env")
		envPath = ".env"
	}

	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "8000"
	}
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	sbURL := strings.TrimSpace(os.Getenv("SUPABASE_URL"))
	sbAnon := strings.TrimSpace(os.Getenv("SUPABASE_ANON_KEY"))
	sbSecret := strings.TrimSpace(os.Getenv("SUPABASE_SECRET_KEY"))
	authRequired := strings.EqualFold(strings.TrimSpace(os.Getenv("AUTH_REQUIRED")), "true")

	sbClient := supabase.NewClient(sbURL, sbAnon, sbSecret)

	var st store.Store
	if dbURL != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		pgStore, err := store.NewPostgresStore(ctx, dbURL)
		cancel()
		if err != nil {
			log.Printf("WARNING: Could not connect to Supabase Postgres (%v). Falling back to local JSON store.", err)
			log.Printf("Open http://127.0.0.1:%s/setup to update your DATABASE_URL.", port)
			st = store.NewJSONFallbackStore(filepath.Join(baseDir, "data", "workspaces.json"))
		} else {
			log.Println("Connected to Supabase PostgreSQL successfully!")
			st = pgStore
		}
	} else {
		log.Printf("DATABASE_URL not set yet — running local fallback store. Open http://127.0.0.1:%s/setup to connect Supabase.", port)
		st = store.NewJSONFallbackStore(filepath.Join(baseDir, "data", "workspaces.json"))
	}
	defer st.Close()

	srv := api.NewServer(api.ServerConfig{
		BaseDir:      baseDir,
		EnvFilePath:  envPath,
		AuthRequired: authRequired,
	}, st, sbClient)

	host := "127.0.0.1"
	if os.Getenv("RENDER") != "" || os.Getenv("RAILWAY_ENVIRONMENT") != "" || os.Getenv("FLY_APP_NAME") != "" || os.Getenv("HOST") == "0.0.0.0" {
		host = "0.0.0.0"
	}
	addr := host + ":" + port
	log.Printf("Haaziri Go Server listening at http://%s (mode: %s)", addr, st.Mode())

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server error: %v", err)
	}
}

@echo off
cd /d "%~dp0backend-go"
echo Starting Haaziri Go + Supabase Server...
start "" http://127.0.0.1:8000/setup
go run ./cmd/server
pause

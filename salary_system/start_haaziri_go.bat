@echo off
cd /d "%~dp0.."
echo Starting Haaziri Go + Supabase Server...
start "" http://127.0.0.1:8000/dashboard
go run .
pause

package salarysystem

import "embed"

// EmbeddedFS bundles static HTML/JS and default logo assets for serverless deployments (e.g. Vercel).
//
//go:embed all:static assets
var EmbeddedFS embed.FS

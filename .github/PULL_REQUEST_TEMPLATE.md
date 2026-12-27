## Summary

<!-- Briefly describe what this PR changes and why. -->

## Type of Change

- [ ] Bug fix
- [ ] New feature
- [ ] Documentation / repository hygiene
- [ ] Refactor / performance improvement
- [ ] Tests / CI

## Verification

<!-- List commands run or manual steps verified. -->

- [ ] `go vet ./...`
- [ ] `go test ./...`
- [ ] `CGO_ENABLED=0 go build -o /dev/null .`
- [ ] `node --test salary_system/face_scanner.test.mjs salary_system/worker_voice.test.js`

## Checklist

- [ ] No secrets, `.env` files, or real worker PII are included
- [ ] Database/storage changes keep `PostgresStore`, `JSONFallbackStore`, and `schema.sql` in sync (if applicable)
- [ ] Docs / `.env.example` updated for any new configuration options (if applicable)

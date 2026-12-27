.PHONY: dev test test-go test-js vet build check docker-build

APP_NAME := haaziri-server

dev:
	go run .

vet:
	go vet ./...

test-go:
	go test -race ./...

test-js:
	node --test salary_system/face_scanner.test.mjs salary_system/worker_voice.test.js

test: test-go test-js

build:
	CGO_ENABLED=0 go build -o $(APP_NAME) .

check: vet test
	CGO_ENABLED=0 go build -o /dev/null .

docker-build:
	docker build -t haaziri .

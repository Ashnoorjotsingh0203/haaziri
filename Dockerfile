FROM golang:1.27-alpine AS builder
WORKDIR /app/backend-go
COPY salary_system/backend-go/go.mod salary_system/backend-go/go.sum ./
RUN go mod download
COPY salary_system/backend-go/ ./
RUN CGO_ENABLED=0 GOOS=linux go build -o /haaziri-server ./cmd/server

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /haaziri-server /app/haaziri-server
COPY salary_system/static ./static
COPY salary_system/assets ./assets
ENV HOST=0.0.0.0
ENV PORT=8000
EXPOSE 8000
CMD ["/app/haaziri-server"]

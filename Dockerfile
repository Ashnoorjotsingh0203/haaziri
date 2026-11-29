FROM golang:1.25-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /haaziri-server .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /haaziri-server /app/haaziri-server
COPY salary_system/static ./salary_system/static
COPY salary_system/assets ./salary_system/assets
ENV HOST=0.0.0.0
ENV PORT=8000
ENV TZ=Asia/Kolkata
EXPOSE 8000
CMD ["/app/haaziri-server"]

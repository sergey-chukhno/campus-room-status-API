# syntax=docker/dockerfile:1

# ==============================================================================
# Stage 1 — Static Go Builder
# ==============================================================================
FROM golang:1.26-alpine AS builder

WORKDIR /src

# Download dependencies first so Docker caches this layer when only Go code changes.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w" \
    -o /out/campus-room-status \
    ./cmd/server

# ==============================================================================
# Stage 2 — Minimal Non-Root Runtime Image
# ==============================================================================
FROM alpine:3.21

# ca-certificates: required for Google Workspace HTTPS & outbound HTTPS webhooks.
# tzdata: required for campus IANA timezones (e.g. Europe/Paris).
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 10001 -S appgroup \
    && adduser -u 10001 -S appuser -G appgroup

COPY --from=builder /out/campus-room-status /usr/local/bin/campus-room-status

USER appuser

EXPOSE 8080

HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=5 \
    CMD wget -qO- http://127.0.0.1:8080/api/v1/health >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/usr/local/bin/campus-room-status"]

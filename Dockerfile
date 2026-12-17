# syntax=docker/dockerfile:1

# --- Stage 1: Build static Go binary ---
FROM golang:1.27-alpine AS builder
WORKDIR /src

# Download dependencies first for better Docker layer caching
COPY go.mod ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" -o /out/go-grid-api .

# --- Stage 2: Minimal non-root distroless runtime (~2MB) ---
FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app

COPY --from=builder /out/go-grid-api /app/go-grid-api

ENV PORT=8080 \
    EXPORT_LOCAL_DIR=/tmp/s3 \
    EXPORT_S3_BUCKET=trial-balance-exports

EXPOSE 8080
USER nonroot:nonroot

ENTRYPOINT ["/app/go-grid-api"]

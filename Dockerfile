# Stage 1: Build
FROM golang:1.27-alpine AS builder

ENV GOOS=linux \
    GO111MODULE=on \
    CGO_ENABLED=1

# Install C toolchain required by go-sqlite3
RUN apk add --no-cache gcc musl-dev

WORKDIR /app

# Copy dependency files for caching
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Build the production binary (omitting dev-only schema loader via -tags prod)
RUN go build -tags prod -ldflags="-s -w" -o goforge ./app

# Stage 2: Production Runtime
FROM alpine:3.21 AS runner

RUN apk add --no-cache ca-certificates tzdata

# Create a non-privileged user for security
RUN adduser -D -g '' appuser

WORKDIR /app

COPY --from=builder /app/goforge .
RUN chown appuser:appuser goforge && chmod +x goforge

USER appuser

EXPOSE 3000 50051

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1:3000/health >/dev/null 2>&1 || exit 1

ENTRYPOINT ["./goforge"]
CMD ["serve", "--no-tui"]

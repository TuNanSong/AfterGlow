# syntax=docker/dockerfile:1

ARG VERSION=0.3.4

# Stage 1: Build & test Arch-of-Light Cotton Paper Web Console
FROM --platform=$BUILDPLATFORM node:22-alpine AS frontend-builder
WORKDIR /src/frontend
COPY docs/test-vectors /src/docs/test-vectors
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm test && npm run build

# Stage 2: Build pure-Go static single binary with embedded Web Console & Offline Decryptor
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS backend-builder
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN rm -rf internal/webui/dist
COPY --from=frontend-builder /src/frontend/dist ./internal/webui/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/afterglow ./cmd/afterglow

# Stage 3: Minimal non-root runtime image (Alpine 3.23)
FROM alpine:3.23
ARG VERSION=0.3.4
LABEL org.opencontainers.image.title="AfterGlow" \
      org.opencontainers.image.description="Verifiable, revocable, zero-knowledge personal legacy & safe-checkin console" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.licenses="LicenseRef-MITNC-1.0"

RUN apk add --no-cache ca-certificates tzdata wget \
    && addgroup -g 10001 -S afterglow \
    && adduser -u 10001 -S -G afterglow -h /data afterglow \
    && mkdir -p /data \
    && chown -R afterglow:afterglow /data

COPY --from=backend-builder /out/afterglow /usr/local/bin/afterglow
COPY LICENSE docs/licenses/Go-NOTICES.txt /usr/share/doc/afterglow/

USER afterglow
WORKDIR /data
VOLUME ["/data"]
EXPOSE 8080

ENV AFTERGLOW_ADDR=0.0.0.0:8080 \
    AFTERGLOW_DB_PATH=/data/afterglow.db \
    AFTERGLOW_DEBUG_WORKBENCH=false \
    AFTERGLOW_TRUST_PROXY=false \
    GOMEMLIMIT=768MiB \
    GOGC=50

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/usr/local/bin/afterglow"]

# syntax=docker/dockerfile:1

ARG NUB_VERSION=0.11.4
ARG GO_VERSION=1.27.5
ARG ALPINE_VERSION=3.25

# Stage 1: Build frontend static assets with official Nub image
FROM --platform=$BUILDPLATFORM ghcr.io/nubjs/nub:${NUB_VERSION} AS web-builder

USER root
WORKDIR /app/web
RUN chown -R node:node /app
USER node

COPY --chown=node:node web/package.json web/nub.lock ./
RUN nub ci

ENV NODE_ENV=production
COPY --chown=node:node web/ ./
RUN nub run build

# Stage 2: Build static Go binary with embedded web/dist
FROM --platform=$BUILDPLATFORM docker.io/library/golang:${GO_VERSION}-alpine AS go-builder

WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY cmd ./cmd
COPY internal ./internal
COPY web/assets.go ./web/assets.go
COPY --from=web-builder /app/web/dist ./web/dist

ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/pushrss ./cmd/pushrss

# Stage 3: Base filesystem artifacts from Alpine (CA certs, /data, /tmp)
FROM --platform=$BUILDPLATFORM docker.io/library/alpine:${ALPINE_VERSION} AS alpine

RUN apk add --no-cache ca-certificates \
    && mkdir -p /data /tmp \
    && chmod 1777 /tmp

# Stage 4: Minimal scratch runtime (keeps default user for /data volume compatibility)
FROM scratch AS runtime

ENV SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt \
    HOST=0.0.0.0 \
    PORT=8000 \
    DATABASE_PATH=/data/pushrss.db

COPY --from=alpine /data /data
COPY --from=alpine /tmp /tmp
COPY --from=alpine /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=go-builder /out/pushrss /pushrss

VOLUME ["/data"]
EXPOSE 8000

ENTRYPOINT ["/pushrss"]

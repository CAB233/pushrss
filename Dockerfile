# syntax=docker/dockerfile:1

ARG DENO_VERSION=2.9.8
ARG ALPINE_VERSION=3.23

# Stage 1: Install production dependencies (runs natively on build platform)
FROM --platform=$BUILDPLATFORM docker.io/denoland/deno:${DENO_VERSION} AS deps

WORKDIR /app

ENV DENO_DIR=/deno-dir \
    DENO_NO_UPDATE_CHECK=1

COPY deno.json deno.lock package.json ./
COPY apps/web/deno.json apps/web/deno.json
COPY apps/server/deno.json apps/server/deno.json
COPY packages/core/deno.json packages/core/deno.json
COPY packages/db/deno.json packages/db/deno.json
COPY packages/notifier/deno.json packages/notifier/deno.json
COPY packages/shared/deno.json packages/shared/deno.json
COPY packages/platform/deno/deno.json packages/platform/deno/deno.json
COPY packages/platform/cloudflare/deno.json packages/platform/cloudflare/deno.json

RUN deno ci --prod --skip-types

# Stage 2a: Build frontend static assets (parallel with server-builder, alpine, rootfs)
FROM deps AS web-builder

ENV NODE_ENV=production

COPY packages/shared packages/shared
COPY apps/web apps/web

RUN deno task build:web

# Stage 2b: Bundle Deno server (parallel with web-builder, alpine, rootfs)
FROM deps AS server-builder

COPY apps/server apps/server
COPY packages/core packages/core
COPY packages/db packages/db
COPY packages/notifier packages/notifier
COPY packages/shared packages/shared
COPY packages/platform/deno packages/platform/deno

RUN deno bundle --platform=deno --minify --frozen-lockfile \
       --output=dist/server/main.js packages/platform/deno/main.ts

# Stage 2c: Base filesystem artifacts from Alpine (certs, /tmp, /data, /etc/passwd & group)
FROM docker.io/library/alpine:${ALPINE_VERSION} AS alpine

RUN mkdir /data

# Stage 2d: Extract target-arch Deno runtime, tini, and required glibc/NSS shared libraries
FROM docker.io/denoland/deno:${DENO_VERSION} AS rootfs

RUN mkdir -p /rootfs/bin /rootfs/etc \
    && cp /bin/deno /rootfs/bin/deno \
    && cp /tini /rootfs/tini \
    && ldd /bin/deno /tini \
       | awk '/=> \// {print $3} /^\t\// {print $1}' \
       | sort -u \
       | while read -r lib; do \
           mkdir -p "/rootfs$(dirname "$lib")"; \
           cp -L "$lib" "/rootfs$lib"; \
         done \
    && libdir="$(dirname "$(ldd /bin/deno | awk '/libc\.so\.6/ {print $3}')")" \
    && mkdir -p "/rootfs$libdir" \
    && for nss in libnss_files.so.2 libnss_dns.so.2 libresolv.so.2; do \
         if [ -e "$libdir/$nss" ]; then \
           cp -L "$libdir/$nss" "/rootfs$libdir/$nss"; \
         fi; \
       done \
    && cp /etc/nsswitch.conf /rootfs/etc/nsswitch.conf

# Stage 3: Minimal scratch runtime
FROM scratch AS runtime

ENV PATH=/bin \
    SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt \
    DENO_USE_CGROUPS=1 \
    DENO_DIR=/tmp/deno-dir \
    DENO_NO_UPDATE_CHECK=1 \
    NODE_ENV=production \
    HOST=0.0.0.0 \
    PORT=8000 \
    DATABASE_PATH=/data/pushrss.db \
    PUSHRSS_WEB_DIR=/app/apps/web/dist

WORKDIR /app

COPY --from=alpine /data /data
COPY --from=alpine /tmp /tmp
COPY --from=alpine /etc/passwd /etc/passwd
COPY --from=alpine /etc/group /etc/group
COPY --from=alpine /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=rootfs /rootfs/ /
COPY --from=server-builder /app/dist/server/main.js /app/packages/platform/deno/main.js
COPY --from=server-builder /app/packages/db/migrations /app/packages/db/migrations
COPY --from=web-builder /app/apps/web/dist /app/apps/web/dist
COPY scripts/backup.ts /app/scripts/backup.ts

VOLUME ["/data"]

EXPOSE 8000

ENTRYPOINT ["/tini", "--", "/bin/deno"]
CMD ["run", "--no-config", "--no-lock", "--cached-only", "--allow-net", "--allow-read=/app,/data", "--allow-write=/data", "--allow-env", "packages/platform/deno/main.js"]

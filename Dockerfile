# syntax=docker/dockerfile:1

# 1. Frontend: build the SvelteKit app into static files.
FROM --platform=$BUILDPLATFORM node:24-alpine3.24 AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json web/.npmrc ./
RUN npm ci
COPY web/ ./
RUN npm run build

# 2. Backend: a static binary that embeds the frontend.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine3.24 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY web/embed.go web/
COPY --from=web /src/web/build web/build
ARG TARGETOS TARGETARCH VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/orrby ./cmd/orrby

# 3. The root filesystem: only what Orrby runs on. Alpine's own image also
# carries apk (the package manager), OpenSSL's libraries for it and for
# busybox's HTTPS client (`ssl_client`), about 6 MB that nothing here uses:
# Orrby is a static Go binary with its own TLS, and the health check speaks
# plain HTTP. The packages are installed into a folder with apk's --root and
# --arch on the build machine, with no package script (a script would have to
# run a program of the target architecture), and the user and the data folder
# are made here: the final stage has no RUN, so building the arm64 image on an
# amd64 machine needs no emulation (QEMU), as for the Tools image.
#   musl, busybox, busybox-binsh  the C library (the check needs a shell and
#                                 wget) and its programs
#   ca-certificates-bundle        the certificates for S3 and the other HTTPS
#                                 servers Orrby talks to
#   alpine-baselayout(-data),     /etc/passwd, /tmp, /etc/os-release, ...
#   alpine-release
# lib/apk/db is kept: it lists these packages with their licenses, so a
# scanner (trivy, syft) still reads the image's packages.
FROM --platform=$BUILDPLATFORM alpine:3.24 AS rootfs
ARG TARGETARCH
ARG ALPINE_MIRROR=https://dl-cdn.alpinelinux.org/alpine/v3.24
RUN set -eu; \
    case "$TARGETARCH" in amd64) arch=x86_64;; arm64) arch=aarch64;; *) echo "unsupported architecture $TARGETARCH" >&2; exit 1;; esac; \
    apk add --root /layer --initdb --no-scripts --no-cache --arch "$arch" \
      --keys-dir "/usr/share/apk/keys/$arch" \
      -X "$ALPINE_MIRROR/main" \
      alpine-baselayout alpine-baselayout-data alpine-release busybox busybox-binsh ca-certificates-bundle musl; \
    rm -rf /layer/var/cache /layer/var/log/apk.log; \
    # The applet links come from this stage's busybox, which cannot list the
    # target architecture's: bring it to the same version first, and stop if
    # they still differ (a link would be missing or point at nothing).
    apk add --no-cache --upgrade -X "$ALPINE_MIRROR/main" busybox >/dev/null; \
    version() { awk '/^P:busybox$/ { p = 1 } p && /^V:/ { print substr($0, 3); exit }' "$1"; }; \
    here=$(version /lib/apk/db/installed); there=$(version /layer/lib/apk/db/installed); \
    test -n "$here" && test "$here" = "$there" \
      || { echo "busybox $here here but $there in the image" >&2; exit 1; }; \
    for applet in $(/bin/busybox --list-full); do \
      case "$applet" in bin/busybox) continue;; esac; \
      mkdir -p "/layer/$(dirname "$applet")"; \
      ln -sf /bin/busybox "/layer/$applet"; \
    done; \
    echo 'orrby:x:1000:1000::/home/orrby:/sbin/nologin' >> /layer/etc/passwd; \
    echo 'orrby:x:1000:orrby' >> /layer/etc/group; \
    echo 'orrby:!:20777:0:99999:7:::' >> /layer/etc/shadow; \
    mkdir -p -m 0750 /layer/data; \
    mkdir -p -m 0755 /layer/tools-secret; \
    chown 1000:1000 /layer/data /layer/tools-secret; \
    test -x /layer/bin/busybox && test -L /layer/bin/sh && test -L /layer/usr/bin/wget \
      && test -s /layer/etc/ssl/certs/ca-certificates.crt && test -d /layer/tmp

# 4. Runtime: small image running as a non-root user.
FROM scratch
LABEL org.opencontainers.image.title="Orrby" \
      org.opencontainers.image.description="Lightweight self-hosted cloud" \
      org.opencontainers.image.source="https://github.com/quelquun667/orrby" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
COPY --from=rootfs /layer/ /
# /data holds every user's files, the database and secret.key: 0750, so other
# users of the host cannot list it (checkup data.owner). A named volume takes
# this mode and owner when Docker first creates it; a bind mount keeps the
# host folder's own. Both folders are made in the rootfs stage.
COPY --from=build /out/orrby /usr/local/bin/orrby
# The notices of the third-party material Orrby ships (the list of the most
# used passwords).
COPY NOTICE.md /usr/share/doc/orrby/NOTICE.md
USER orrby:orrby
WORKDIR /data
ENV ORRBY_PORT=8080
# Tells Administration > About to show the Docker Compose steps to update.
ENV ORRBY_INSTALL=docker
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --start-interval=1s --retries=3 \
  CMD wget -qO /dev/null "http://127.0.0.1:${ORRBY_PORT}/healthz" || exit 1
ENTRYPOINT ["/usr/local/bin/orrby"]

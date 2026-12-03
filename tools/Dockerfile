# syntax=docker/dockerfile:1

# The Tools image: ffmpeg for Orrby, in a container of its own. It has no
# /data and no database (see docs/installation.md). Build from the repository
# root:  docker build -f tools/Dockerfile -t orrby-tools:dev .

# 1. The server: a static binary (the standard library only).
FROM --platform=$BUILDPLATFORM golang:1.27-alpine3.24 AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/orrby-tools cmd/orrby-tools
COPY internal/tools internal/tools
COPY internal/logthrottle internal/logthrottle
COPY internal/sysmem internal/sysmem
COPY internal/addons/convert/actions internal/addons/convert/actions
ARG TARGETOS TARGETARCH VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/orrby-tools ./cmd/orrby-tools

# 2. The packages, installed into a folder with apk's --root and --arch on the
# build machine, and with no package script (a script would have to run a
# program of the target architecture): the arm64 image needs no emulation
# (QEMU), as for the Orrby image. The scripts of these packages only make
# links and caches for programs that the image does not use.
FROM --platform=$BUILDPLATFORM alpine:3.24 AS rootfs
ARG TARGETARCH
ARG ALPINE_MIRROR=https://dl-cdn.alpinelinux.org/alpine/v3.24
RUN set -eu; \
    case "$TARGETARCH" in amd64) arch=x86_64;; arm64) arch=aarch64;; *) echo "unsupported architecture $TARGETARCH" >&2; exit 1;; esac; \
    apk add --root /layer --initdb --no-scripts --no-cache --arch "$arch" \
      --keys-dir "/usr/share/apk/keys/$arch" \
      -X "$ALPINE_MIRROR/main" -X "$ALPINE_MIRROR/community" ffmpeg; \
    mkdir -p /layer/usr/share/orrby-tools /layer/tmp; \
    chmod 1777 /layer/tmp; \
    apk list --installed --root /layer | grep -v -E '^busybox' | sort > /layer/usr/share/orrby-tools/packages.txt; \
    for f in $(find /layer -type l); do case "$(readlink "$f")" in *busybox*) rm -f "$f";; esac; done; \
    rm -f /layer/bin/busybox; \
    test ! -e /layer/bin/busybox && test ! -L /layer/bin/sh; \
    rm -rf /layer/lib/apk /layer/var/cache /layer/etc/apk /layer/usr/share/apk; \
    test -x /layer/usr/bin/ffmpeg && test -x /layer/usr/bin/ffprobe
COPY tools/NOTICE /layer/usr/share/orrby-tools/NOTICE
COPY tools/licenses/ /layer/usr/share/orrby-tools/licenses/

# 3. Runtime: the packages and the server, nothing else, as a non-root user.
FROM scratch
LABEL org.opencontainers.image.title="Orrby Tools" \
      org.opencontainers.image.description="ffmpeg for Orrby: video posters and probes, in a container with no access to the data" \
      org.opencontainers.image.source="https://github.com/quelquun667/orrby" \
      org.opencontainers.image.licenses="GPL-3.0-or-later AND AGPL-3.0-only"
COPY --from=rootfs /layer/ /
COPY --from=build /out/orrby-tools /usr/local/bin/orrby-tools
USER 10001:10001
ENV ORRBY_TOOLS_LISTEN=:8081
EXPOSE 8081
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --start-interval=1s --retries=3 \
  CMD ["/usr/local/bin/orrby-tools", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/orrby-tools"]

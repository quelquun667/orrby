#!/usr/bin/env bash
# Integration test of Orrby with the Tools image: a video of a managed space,
# read by the image's ffprobe and ffmpeg through a job token on Orrby's
# internal listener (TestToolsImage in internal/api).
#
#   tools/test-with-orrby.sh <tools image>
#
# It needs Docker and Go. It builds the test binaries of internal/api and
# internal/tools, runs the second inside the image (Orrby's local mode,
# ORRBY_FFMPEG, with the image's ffprobe and ffmpeg), makes a 3.5-second video
# with the image's ffmpeg, starts the image and the first test binary on an
# internal network of their own (as deploy/docker-compose.yml does), and
# removes them, the network and its temporary folder when it ends.
# Last run: 2026-11-20, on the image built from this branch.
set -euo pipefail

image="${1:?usage: tools/test-with-orrby.sh <tools image>}"
id="orrby-tools-it-$$"
work="$(mktemp -d)"
chmod 755 "$work"
user="$(id -u):$(id -g)"

cleanup() {
  docker rm -f "$id-tools" "$id-orrby" >/dev/null 2>&1 || true
  docker network rm "$id" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

CGO_ENABLED=0 go test -c -o "$work/api.test" ./internal/api
CGO_ENABLED=0 go test -c -o "$work/tools.test" ./internal/tools

# Orrby's local mode (ORRBY_FFMPEG) with the image's ffprobe and ffmpeg, its
# limits included: they read the sample video through the job's proxy with
# the credential of their environment, and their arguments, read in /proc,
# hold no token and no credential (TestRealFFmpegReadsThroughTheJobsProxy).
docker run --rm --network none --read-only --tmpfs /tmp:size=16m,noexec,nosuid,nodev \
  --cap-drop ALL --security-opt no-new-privileges:true -v "$work:/work:ro" \
  -e ORRBY_TEST_FFPROBE=/usr/bin/ffprobe -e ORRBY_TEST_FFMPEG=/usr/bin/ffmpeg \
  --entrypoint /work/tools.test "$image" -test.run '^TestRealFFmpegReadsThroughTheJobsProxy$' -test.v -test.count 1

# Video and sound, with the index at the end of the file (as most cameras
# write it): ffprobe needs several Range requests to read it.
docker run --rm --network none --user "$user" -v "$work:/work" --entrypoint /usr/bin/ffmpeg "$image" \
  -v error -f lavfi -i testsrc=duration=3.5:size=320x240:rate=25 -f lavfi -i sine=duration=3.5 \
  -c:v libx264 -pix_fmt yuv420p -c:a aac -shortest /work/clip.mp4

docker network create --internal "$id" >/dev/null
# Orrby's shared secret, as Orrby writes it into the tools-secret volume.
mkdir -p "$work/secret"
secret="$(head -c 32 /dev/urandom | base64 | tr '+/' '-_' | tr -d '=\n')"
printf '%s\n' "$secret" > "$work/secret/secret"
chmod 755 "$work/secret" && chmod 644 "$work/secret/secret"
# The settings of the Compose file, with the test binary in Orrby's place.
docker run -d --init --name "$id-tools" --network "$id" --network-alias orrby-tools \
  -e ORRBY_TOOLS_ALLOW=orrby-test:8090 -v "$work/secret:/tools-secret:ro" \
  --read-only --tmpfs /tmp:size=64m,noexec,nosuid,nodev --memory 512m --memory-swap 512m \
  --pids-limit 128 --cap-drop ALL --security-opt no-new-privileges:true "$image" >/dev/null
for _ in $(seq 30); do
  [ "$(docker inspect "$id-tools" --format '{{.State.Health.Status}}')" = healthy ] && break
  sleep 1
done

docker run --rm --name "$id-orrby" --network "$id" --network-alias orrby-test --user "$user" \
  -v "$work:/work:ro" -e TMPDIR=/tmp \
  -e ORRBY_TEST_TOOLS_URL=http://orrby-tools:8081 -e ORRBY_TEST_TOOLS_SECRET="$secret" \
  -e ORRBY_TEST_TOOLS_LISTEN=orrby-test:8090 \
  -e ORRBY_TEST_TOOLS_VIDEO=/work/clip.mp4 \
  -e ORRBY_TEST_TOOLS_DURATION=3.5 \
  alpine:3.24 /work/api.test -test.run '^TestToolsImage$' -test.v -test.count 1

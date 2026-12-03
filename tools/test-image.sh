#!/usr/bin/env bash
# Integration test of the built Tools image: sample videos, then crafted files.
#
#   tools/test-image.sh <image>
#
# It needs Docker, curl and the image (docker build -f tools/Dockerfile ...).
# It starts containers on a network of their own (the media server, a server
# that stalls, two that redirect, a host that is not allowed, the Tools image
# with the settings of the Compose file),
# and removes them, the network and its temporary folder when it ends.
# Last run: 2026-11-18, on the image built from this branch.
set -euo pipefail

image="${1:?usage: tools/test-image.sh <image>}"
id="orrby-tools-test-$$"
work="$(mktemp -d)"
chmod 755 "$work"
fails=0

cleanup() {
  docker rm -f "$id-tools" "$id-media" "$id-stall" "$id-media-copy" "$id-other" "$id-redir" "$id-redirok" >/dev/null 2>&1 || true
  docker network rm "$id" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

ok() { echo "ok    $*"; }
fail() { echo "FAIL  $*"; fails=$((fails + 1)); }

# ffmpeg and ffprobe of the image, on the files of $work (mounted at /work).
tool() {
  local bin="$1" extra=()
  shift
  [ "$bin" = ffmpeg ] && extra=(-nostdin)
  docker run --rm --network none --read-only --memory 2g --entrypoint "/usr/bin/$bin" \
    -v "$work:/work" "$image" -v error "${extra[@]}" "$@"
}

echo "== the image"
for bin in ffmpeg ffprobe; do
  version="$(docker run --rm --network none --entrypoint "/usr/bin/$bin" "$image" -version)"
  echo "${version%%$'\n'*}"
done

echo "== samples"
mkdir "$work/media"
chmod 777 "$work/media" # the image runs as a user that is not the owner
tool ffmpeg -f lavfi -i testsrc=size=1280x720:rate=25:duration=6 -f lavfi -i sine=duration=6 \
  -c:v libx264 -preset ultrafast -pix_fmt yuv420p -c:a aac -shortest -movflags +faststart /work/media/good.mp4
tool ffmpeg -f lavfi -i testsrc=size=320x240:rate=10:duration=2 -c:v libvpx -b:v 200k /work/media/small.webm
tool ffmpeg -f lavfi -i sine=duration=2 -c:a libmp3lame /work/media/audio.mp3
# A frame larger than the 8192 x 8192 the server accepts.
tool ffmpeg -f lavfi -i color=c=blue:size=9000x9000:rate=1 -frames:v 1 -c:v libx264 -preset ultrafast -crf 51 \
  -pix_fmt yuv420p /work/media/giant.mp4
# Crafted files.
head -c 200000 /dev/urandom >"$work/media/garbage.mp4"
head -c 3000 "$work/media/good.mp4" >"$work/media/truncated.mp4"
printf '#EXTM3U\n#EXT-X-VERSION:3\n#EXTINF:5,\nhttp://other-host:8000/x.ts\n#EXTINF:5,\nfile:///etc/passwd\n#EXT-X-ENDLIST\n' >"$work/media/playlist.m3u8"
printf "ffconcat version 1.0\nfile '/etc/passwd'\n" >"$work/media/script.ffconcat"
ls -l "$work/media"

echo "== containers"
docker network create "$id" >/dev/null
docker run -d --name "$id-media" --network "$id" --network-alias media -v "$work/media:/usr/share/nginx/html:ro" \
  nginx:1.28-alpine sh -c 'sed -i "s/listen  *80;/listen 8000;/" /etc/nginx/conf.d/default.conf && exec nginx -g "daemon off;"' >/dev/null
# A server that answers the headers of a big file, then sends nothing: a
# download that stalls (one connection after the other, as many as asked).
docker run -d --name "$id-stall" --network "$id" --network-alias stall \
  alpine:3.24 nc -ll -p 8000 -e sh -c 'printf "HTTP/1.1 200 OK\r\nContent-Type: video/mp4\r\nContent-Length: 100000000\r\n\r\n"; sleep 600' >/dev/null
# Two servers that answer every request with a redirect: one to a host that is
# not on the allow list ("other", which serves the same files and keeps a log),
# one to an allowed host.
docker run -d --name "$id-other" --network "$id" --network-alias other -v "$work/media:/usr/share/nginx/html:ro" \
  nginx:1.28-alpine sh -c 'sed -i "s/listen  *80;/listen 8000;/" /etc/nginx/conf.d/default.conf && exec nginx -g "daemon off;"' >/dev/null
docker run -d --name "$id-redir" --network "$id" --network-alias redir \
  alpine:3.24 nc -ll -p 8000 -e sh -c 'printf "HTTP/1.1 302 Found\r\nLocation: http://other:8000/good.mp4\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"' >/dev/null
docker run -d --name "$id-redirok" --network "$id" --network-alias redirok \
  alpine:3.24 nc -ll -p 8000 -e sh -c 'printf "HTTP/1.1 302 Found\r\nLocation: http://media:8000/good.mp4\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"' >/dev/null
# Orrby's shared secret, as Orrby writes it into the tools-secret volume.
mkdir -p "$work/secret"
secret="$(head -c 32 /dev/urandom | base64 | tr '+/' '-_' | tr -d '=\n')"
printf '%s\n' "$secret" > "$work/secret/secret"
chmod 755 "$work/secret" && chmod 644 "$work/secret/secret"
# The settings of deploy/docker-compose.yml, with a 6 s deadline so that the
# stalled download ends quickly.
docker run -d --init --name "$id-tools" --network "$id" -p 127.0.0.1::8081 \
  --read-only --tmpfs /tmp:size=64m,noexec,nosuid,nodev --memory 512m --pids-limit 128 --cap-drop ALL \
  --security-opt no-new-privileges -v "$work/secret:/tools-secret:ro" \
  -e ORRBY_TOOLS_ALLOW=media:8000,stall:8000,redir:8000,redirok:8000 -e ORRBY_TOOLS_TIMEOUT_SECONDS=6 \
  "$image" >/dev/null
port="$(docker port "$id-tools" 8081/tcp | sed -n 1p | sed 's/.*://')"
for _ in $(seq 1 30); do
  [ "$(docker inspect "$id-tools" --format '{{.State.Health.Status}}')" = healthy ] && break
  sleep 1
done
[ "$(docker inspect "$id-tools" --format '{{.State.Health.Status}}')" = healthy ] && ok "healthcheck" || fail "healthcheck: $(docker inspect "$id-tools" --format '{{.State.Health.Status}}')"

# call <route> <json> <expected status> <label> [expected code in the body]
# [the Authorization header: the shared secret's by default, none when empty]
call() {
  local route="$1" body="$2" want="$3" label="$4" code="${5:-}" auth="${6-Bearer $secret}" got
  got="$(curl -sS -m 40 -o "$work/out" -w '%{http_code}' -H 'Content-Type: application/json' ${auth:+-H "Authorization: $auth"} -d "$body" "http://127.0.0.1:$port$route")"
  if [ "$got" != "$want" ]; then
    fail "$label: status $got, want $want: $(head -c 200 "$work/out")"
  elif [ -n "$code" ] && ! grep -q "\"error\":\"$code\"" "$work/out"; then
    fail "$label: body without \"$code\": $(head -c 200 "$work/out")"
  else
    ok "$label"
  fi
}

echo "== only Orrby's shared secret opens the API"
call /v1/probe '{"url":"http://media:8000/good.mp4"}' 401 "a job without the secret" unauthorized ""
call /v1/probe '{"url":"http://media:8000/good.mp4"}' 401 "a job with another secret" unauthorized "Bearer x$secret"
[ "$(docker logs "$id-media" 2>&1 | grep -c 'GET /good.mp4')" = 0 ] && ok "nothing was read for a refused job" || fail "a job without the secret read the file"

echo "== samples are read"
call /v1/probe '{"url":"http://media:8000/good.mp4"}' 200 "probe good.mp4"
grep -q '"codec":"h264"' "$work/out" && grep -q '"width":1280' "$work/out" && grep -q '"codec":"aac"' "$work/out" && ok "probe tells the codecs and size" || fail "probe body: $(head -c 300 "$work/out")"
call /v1/probe '{"url":"http://media:8000/small.webm"}' 200 "probe small.webm"
call /v1/probe '{"url":"http://media:8000/audio.mp3"}' 200 "probe audio.mp3"
call /v1/poster '{"url":"http://media:8000/good.mp4"}' 200 "poster good.mp4"
cp "$work/out" "$work/media/poster.jpg"
[ "$(head -c 2 "$work/out" | od -An -tx1 | tr -d ' \n')" = ffd8 ] && ok "the poster is a JPEG" || fail "the poster is not a JPEG"
size="$(tool ffprobe -show_entries stream=width,height -of csv=p=0 /work/media/poster.jpg)"
[ "$size" = "640,360" ] && ok "the poster is 640 wide" || fail "poster size $size"
call /v1/poster '{"url":"http://media:8000/good.mp4","at":1.5,"width":200}' 200 "poster at 1.5 s, 200 wide"
cp "$work/out" "$work/media/poster2.jpg"
size="$(tool ffprobe -show_entries stream=width,height -of csv=p=0 /work/media/poster2.jpg)"
[ "$size" = "200,112" ] && ok "the poster is 200 wide" || fail "poster size $size"
call /v1/poster '{"url":"http://media:8000/small.webm","width":1920}' 200 "poster of a small video"
cp "$work/out" "$work/media/poster3.jpg"
size="$(tool ffprobe -show_entries stream=width,height -of csv=p=0 /work/media/poster3.jpg)"
[ "$size" = "320,240" ] && ok "a small video is not enlarged" || fail "poster size $size"
call /v1/poster '{"url":"http://media:8000/good.mp4","at":999}' 200 "poster past the end falls back to the start"
call /v1/poster '{"url":"http://media:8000/audio.mp3"}' 422 "poster of an audio file" unreadable

echo "== crafted files are refused, the server keeps serving"
call /v1/probe '{"url":"http://media:8000/garbage.mp4"}' 422 "garbage" unreadable
call /v1/poster '{"url":"http://media:8000/garbage.mp4"}' 422 "garbage poster" unreadable
call /v1/poster '{"url":"http://media:8000/truncated.mp4"}' 422 "truncated" unreadable
call /v1/probe '{"url":"http://media:8000/playlist.m3u8"}' 422 "a playlist that names other hosts and files" unreadable
call /v1/poster '{"url":"http://media:8000/script.ffconcat"}' 422 "a concat script that names a local file" unreadable
# Refused for the format, before anything was fetched: the log says so.
sleep 1
[ "$(docker logs "$id-tools" 2>&1 | grep -c 'not on whitelist')" -ge 1 ] && ok "the concat script was refused by the format whitelist" || fail "the format whitelist did not refuse the concat script"
# The source answers 404: the job's file is refused (moved, trashed or changed
# since the token was issued), which Orrby checks and tries again if needed.
call /v1/probe '{"url":"http://media:8000/missing.mp4"}' 409 "a file that does not exist" source_failed
call /v1/poster '{"url":"http://media:8000/giant.mp4"}' 422 "a frame over the pixel limit" too_large
call /v1/probe '{"url":"http://other-host:8000/good.mp4"}' 403 "a host that is not allowed" url_not_allowed
call /v1/probe '{"url":"file:///etc/passwd"}' 403 "a file URL" url_not_allowed
# ffmpeg follows redirects: the host it is sent to must be on the list too.
call /v1/probe '{"url":"http://redir:8000/x.mp4"}' 422 "a redirect to a host that is not allowed" unreadable
call /v1/poster '{"url":"http://redir:8000/x.mp4"}' 422 "a poster behind a redirect to a host that is not allowed" unreadable
[ "$(docker logs "$id-other" 2>&1 | grep -c 'GET /good.mp4')" = 0 ] && ok "the host that is not allowed was never asked" || fail "the host that is not allowed was reached through a redirect"
call /v1/probe '{"url":"http://redirok:8000/x.mp4"}' 200 "a redirect to an allowed host is followed"
start="$(date +%s)"
call /v1/probe '{"url":"http://stall:8000/x.mp4"}' 504 "a download that stalls hits the deadline" timeout
call /v1/poster '{"url":"http://stall:8000/x.mp4"}' 504 "a poster of a download that stalls" timeout
elapsed=$(($(date +%s) - start))
[ "$elapsed" -lt 25 ] && ok "both stopped at the 6 s limit (${elapsed} s)" || fail "the deadline took ${elapsed} s"
call /v1/poster '{"url":"http://media:8000/good.mp4"}' 200 "still serving after the crafted files"
# No ffmpeg left behind by the killed jobs.
left="$(docker top "$id-tools" | grep -c -E '/usr/bin/(ffmpeg|ffprobe)' || true)"
[ "$left" = 0 ] && ok "no ffmpeg or ffprobe process left" || fail "$left ffmpeg or ffprobe processes left"
state="$(docker inspect "$id-tools" --format '{{.State.Status}} {{.RestartCount}} oom={{.State.OOMKilled}}')"
[ "$state" = "running 0 oom=false" ] && ok "the container never stopped ($state)" || fail "container state: $state"

echo "== the image"
docker create --name "$id-media-copy" "$image" >/dev/null
for f in /usr/share/orrby-tools/NOTICE /usr/share/orrby-tools/packages.txt /usr/share/orrby-tools/licenses/GPL-3.0.txt /usr/share/orrby-tools/licenses/AGPL-3.0.txt; do
  docker cp "$id-media-copy:$f" "$work/check" >/dev/null 2>&1 && [ -s "$work/check" ] && ok "$f is in the image" || fail "$f is missing from the image"
done
for f in /bin/busybox /bin/sh /usr/bin/wget /usr/bin/nc; do
  docker cp "$id-media-copy:$f" "$work/check2" >/dev/null 2>&1 && fail "$f is in the image" || ok "$f is not in the image"
done
docker rm -f "$id-media-copy" >/dev/null
docker run --rm --entrypoint /bin/sh "$image" -c true >/dev/null 2>&1 && fail "the image can run a shell" || ok "the image cannot run a shell"

if [ "$fails" -ne 0 ]; then
  echo "$fails check(s) failed"
  docker logs "$id-tools" 2>&1 | tail -20
  exit 1
fi
echo "all checks passed"

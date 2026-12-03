#!/usr/bin/env bash
# Draws the app icons (web/static/icons/*.png) from the Orrby mark: the ring
# and the dot of the sidebar logo (Sidebar.svelte), white on the brand teal
# (--primary, #0e7490). Needs a headless Chromium. Run it only when the
# mark changes; the PNGs are committed.
#   any       192 and 512: rounded square, the mark fills most of it.
#   maskable  512: full square, the mark inside the safe zone (a circle of
#             80 % of the side: a launcher may crop the icon to it).
#   apple     180: full square (iOS rounds the corners itself).
set -euo pipefail
out="$(cd "$(dirname "$0")/.." && pwd)/static/icons"
tmp="$(mktemp -d)"
profile="${HOME}/.cache/orrby-chrome/pwa-icons"
mkdir -p "$profile"
chrome="${CHROMIUM:-chromium}"

# svg <file> <corner-radius> <mark-scale>: the mark lives in a 24x24 box (a
# ring of radius 9 and 2 wide, so 10 out to out), scaled around the centre
# of a 100x100 canvas: at scale 3.6 the mark is 72 % of the side.
svg() {
	local file="$1" rx="$2" scale="$3"
	cat >"$file" <<SVG
<!doctype html><html><body style="margin:0;background:transparent"><svg xmlns="http://www.w3.org/2000/svg" style="display:block;width:100vw;height:100vh" viewBox="0 0 100 100">
<rect width="100" height="100" rx="$rx" fill="#0e7490"/>
<g transform="translate(50 50) scale($scale) translate(-12 -12)">
<circle cx="12" cy="12" r="9" fill="none" stroke="#fff" stroke-width="2"/>
<circle cx="12" cy="12" r="4" fill="#fff"/>
</g></svg></body></html>
SVG
}

# shot <page> <size> <png>
shot() {
	"$chrome" --headless=new --no-sandbox --disable-gpu --hide-scrollbars \
		--user-data-dir="$profile" --default-background-color=00000000 \
		--window-size="$2,$2" --force-device-scale-factor=1 \
		--screenshot="$3" "file://$1" >/dev/null 2>&1
}

svg "$tmp/any.html" 22 3.6
svg "$tmp/maskable.html" 0 3.4
svg "$tmp/apple.html" 0 3.6
shot "$tmp/any.html" 192 "$out/icon-192.png"
shot "$tmp/any.html" 512 "$out/icon-512.png"
shot "$tmp/maskable.html" 512 "$out/icon-maskable-512.png"
shot "$tmp/apple.html" 180 "$out/apple-touch-icon.png"
rm -r "$tmp"

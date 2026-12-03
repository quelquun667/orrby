#!/bin/sh
# Collects the corresponding source of the Alpine packages of the Tools image:
# for each package origin, the build recipe (APKBUILD and its local files, from
# the aports repository) at the exact version installed, and the upstream
# archives that the recipe downloads, checked against its sha512sums.
#
#   tools/sources.sh <packages.txt> <output folder>
#
# packages.txt is /usr/share/orrby-tools/packages.txt of the image (the output
# of `apk list --installed`). It is meant to run in alpine:3.24 (busybox
# wget, ash, sha512sum), as the release workflow does:
#
#   docker run --rm -v "$PWD/tools:/tools:ro" -v "$list:/in/packages.txt:ro" \
#     -v "$out:/out" alpine:3.24 sh /tools/sources.sh /in/packages.txt /out
#
# It stops with an error if the aports recipe is not at the installed version
# (the repository moved on since the image was built): publishing the sources
# of another version than the one in the image would be wrong. Last run:
# 2026-12-03, in the release workflow on GitHub-hosted runners.
set -eu

list="${1:?usage: sources.sh <packages.txt> <output folder>}"
out="${2:?usage: sources.sh <packages.txt> <output folder>}"
branch="${ALPINE_BRANCH:-3.24-stable}"
aports="https://gitlab.alpinelinux.org/alpine/aports/-/raw/$branch"
# Alpine's own mirror of aports on GitHub, when its GitLab refuses the
# request: on 2026-12-03 it refused every request from GitHub's hosted runners
# (the release workflow), while it answered elsewhere. Both serve the same
# files; the version and checksum checks below hold for either.
aports_mirror="https://raw.githubusercontent.com/alpinelinux/aports/$branch"
# Alpine's copy of every upstream archive, by release: "v3.24", not "3.24".
distfiles="https://distfiles.alpinelinux.org/distfiles/v${branch%-stable}"

mkdir -p "$out"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# "name-1.2-r0 x86_64 {origin} (License) [installed]" -> "origin 1.2-r0".
# Without a version in the name, the line is not from `apk list`.
sed -n 's/^\(.*\)-\([^-][^-]*-r[0-9][0-9]*\) [^ ]* {\([^}]*\)}.*/\3 \2/p' "$list" | sort -u >"$work/origins"
[ -s "$work/origins" ] || { echo "no package in $list" >&2; exit 1; }
# An origin built in two versions would mean a mixed image: stop.
dup="$(cut -d' ' -f1 "$work/origins" | uniq -d)"
[ -z "$dup" ] || { echo "origins installed in two versions: $dup" >&2; exit 1; }
if [ -n "${ORRBY_SOURCES_ONLY:-}" ]; then
  for o in $ORRBY_SOURCES_ONLY; do grep "^$o " "$work/origins"; done >"$work/only"
  mv "$work/only" "$work/origins"
fi

fetch() { # fetch <url> <file>
  wget -q -T 60 -O "$2" "$1"
}

aports_fetch() { # aports_fetch <path in aports> <file>: GitLab, then the mirror
  fetch "$aports/$1" "$2" 2>/dev/null || fetch "$aports_mirror/$1" "$2"
}

sum_matches() { # sum_matches <folder> <file>: the file has the recipe's checksum
  (cd "$1" && grep "  $2\$" .sha512sums | sha512sum -c >/dev/null 2>&1)
}

: >"$out/sources.txt"
count=0
while read -r origin version; do
  dir="$out/$origin"
  mkdir -p "$dir"
  repo=""
  for r in main community; do
    if aports_fetch "$r/$origin/APKBUILD" "$dir/APKBUILD" 2>/dev/null; then repo="$r"; break; fi
  done
  [ -n "$repo" ] || { echo "$origin: no APKBUILD in main or community of $branch" >&2; exit 1; }

  # Read the variables of the recipe in a subshell: its functions are defined
  # and never run.
  vars="$(cd "$dir" && sh -c '
    set +eu
    . ./APKBUILD >/dev/null 2>&1
    echo "version=$pkgver-r$pkgrel"
    printf "source=%s\n" "$(echo $source)"
    echo "---"
    printf "%s\n" "$sha512sums"
  ')"
  have="$(printf '%s\n' "$vars" | sed -n 's/^version=//p')"
  if [ "$have" != "$version" ]; then
    echo "$origin: installed $version but $branch has $have: rebuild the image, then collect again" >&2
    exit 1
  fi
  sources="$(printf '%s\n' "$vars" | sed -n 's/^source=//p')"
  printf '%s\n' "$vars" | sed '1,/^---$/d' | sed '/^$/d' >"$dir/.sha512sums"

  files=""
  for entry in $sources; do
    case "$entry" in
      *::*) name="${entry%%::*}"; url="${entry#*::}" ;;
      *://*) name="${entry##*/}"; url="$entry" ;;
      *) name="$entry"; url="" ;; # a file of the recipe's folder (patch, init script)
    esac
    if [ -z "$url" ]; then
      aports_fetch "$repo/$origin/$name" "$dir/$name"
    elif ! fetch "$url" "$dir/$name" 2>/dev/null || ! sum_matches "$dir" "$name"; then
      # The upstream address is gone, down, or answers something else than
      # the archive (a "not a bot" page with a 200, seen on 2026-11-19 for
      # v4l-utils): Alpine keeps its own copy of the archive it built from.
      fetch "$distfiles/$name" "$dir/$name" || { echo "$origin: cannot download $url" >&2; exit 1; }
    fi
    files="$files $name"
  done

  # Each file against the recipe's checksum (what makes it the source that
  # the package was built from).
  if [ -n "$files" ]; then
    (cd "$dir" && sha512sum -c .sha512sums >/dev/null) || { echo "$origin: a checksum does not match its APKBUILD" >&2; exit 1; }
  fi
  rm -f "$dir/.sha512sums"
  echo "$origin $version $repo/$origin:$files" >>"$out/sources.txt"
  count=$((count + 1))
done <"$work/origins"
echo "collected the source of $count package origins ($(du -sk "$out" | cut -f1) KiB) in $out"

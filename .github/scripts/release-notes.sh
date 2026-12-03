#!/usr/bin/env bash
# Prints the release notes of one version: its section of CHANGELOG.md
# (without its heading), then where to find the images. The release workflow
# passes them to GoReleaser with --release-notes, so a GitHub release says what
# CHANGELOG.md says, in plain words, and not the list of commits.
#
# Usage: .github/scripts/release-notes.sh 0.2.0 [CHANGELOG.md]
# A pre-release (0.3.0-rc.1) without a section of its own takes the
# Unreleased section. A version without a section, or with an empty one, is
# an error: the release stops before anything is published.
set -euo pipefail

version=${1:?usage: release-notes.sh <version> [changelog]}
changelog=${2:-CHANGELOG.md}

# The lines between "## [<name>]" and the next "## [" heading or the link
# list at the end, without the blank lines around them. Each paragraph, list
# item and quote is put back on one line, its indentation kept: GitHub shows
# every line break of a release as a break, and CHANGELOG.md is wrapped at 80
# columns. A fenced code block is kept as it is.
section() {
  awk -v name="$1" '
    /^## \[/ { if (found) exit; if (index($0, "## [" name "]") == 1) { found = 1; next } }
    /^\[[^]]+\]: / { if (found) exit }
    found { print }
  ' "$changelog" | awk '
    function flush() { if (buf != "") print buf; buf = "" }
    /^ *```/ { flush(); print; code = !code; next }
    code { print; next }
    /^$/ { flush(); print ""; next }
    /^#/ { flush(); print; next }
    /^ *([-*+]|[0-9]+[.)]) / || /^ *>/ { flush(); buf = $0; next }
    { line = $0; sub(/^ +/, "", line); buf = (buf == "" ? line : buf " " line) }
    END { flush() }
  ' | sed -e '/./,$!d' | tac | sed -e '/./,$!d' | tac
}

# A relative link ("docs/x.md", "./README.md", "docs/x.md#part") means nothing
# on a release page, which is not at the root of the repository: it becomes
# https://github.com/quelquun667/orrby/blob/<tag>/<path>. Left as they are:
# absolute links (a scheme such as https: or mailto:, or "//host"), a lone
# anchor ("#part"), inline code between backticks and fenced code blocks.
absolute_links() {
  awk -v base="https://github.com/quelquun667/orrby/blob/v$1/" '
    function fix(seg,   out, t) {
      out = ""
      while (match(seg, /\]\([^)]*\)/)) {
        t = substr(seg, RSTART + 2, RLENGTH - 3)
        if (t == "" || t ~ /^#/ || t ~ /^[A-Za-z][A-Za-z0-9+.-]*:/ || t ~ /^\/\//) {
          out = out substr(seg, 1, RSTART + RLENGTH - 1)
        } else {
          sub(/^(\.\/)+/, "", t); sub(/^\/+/, "", t)
          out = out substr(seg, 1, RSTART + 1) base t ")"
        }
        seg = substr(seg, RSTART + RLENGTH)
      }
      return out seg
    }
    /^ *```/ { code = !code; print; next }
    code { print; next }
    {
      n = split($0, part, "`"); line = ""
      for (i = 1; i <= n; i++) {
        line = line (i > 1 ? "`" : "") (i % 2 ? fix(part[i]) : part[i])
      }
      print line
    }
  '
}

# Notes made only of headings say nothing.
has_text() { grep -q '^[^#]' <<<"$1"; }

notes=$(section "$version")
if ! has_text "$notes" && [[ "$version" == *-* ]]; then
  notes=$(section Unreleased)
fi
if ! has_text "$notes"; then
  echo "release-notes: $changelog has no notes for $version" >&2
  exit 1
fi

printf '%s\n\n---\n\n' "$(absolute_links "$version" <<<"$notes")"
printf 'Docker image: `ghcr.io/quelquun667/orrby:%s`.' "$version"
# The Tools container (video previews) is published since 0.2.0, with the
# Compose file that runs it: read the file of the version's tag when it exists
# (the release workflow runs on the tag's tree anyway).
if git rev-parse -q --verify "refs/tags/v$version" >/dev/null 2>&1; then
  compose=$(git show "v$version:deploy/docker-compose.yml" 2>/dev/null || true)
else
  compose=$(cat deploy/docker-compose.yml 2>/dev/null || true)
fi
if grep -q 'orrby-tools' <<<"$compose"; then
  printf ' Video previews and Convert also use `ghcr.io/quelquun667/orrby-tools:%s`.' "$version"
fi
printf '\n'
printf 'How to update: [Upgrade and roll back](https://github.com/quelquun667/orrby/blob/v%s/docs/upgrade.md).\n' "$version"

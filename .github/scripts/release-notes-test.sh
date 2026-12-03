#!/usr/bin/env bash
# Checks of release-notes.sh: relative links of a changelog section become
# absolute, the rest is left alone. Usage: .github/scripts/release-notes-test.sh
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT

cat >"$dir/CHANGELOG.md" <<'MD'
# Changelog

## [Unreleased]

## [1.2.3] - 2026-01-01

Sum-up.

- Relative: [a](docs/x.md), [b](docs/x.md#part), [c](./README.md), [d](/docs/y.md).
- Left alone: [e](https://example.com/p), [f](http://example.com), [g](mailto:a@b.c), [h](#part), [i](//cdn.example/x).
- Code: `[j](docs/x.md)` stays, [k](docs/z.md) changes, `[l](docs/x.md)` again.

```
[m](docs/x.md) in a block
```
MD

out=$("$here/release-notes.sh" 1.2.3 "$dir/CHANGELOG.md")
base=https://github.com/quelquun667/orrby/blob/v1.2.3
want=(
  "[a]($base/docs/x.md)" "[b]($base/docs/x.md#part)" "[c]($base/README.md)"
  "[d]($base/docs/y.md)" "[e](https://example.com/p)" "[f](http://example.com)"
  "[g](mailto:a@b.c)" "[h](#part)" "[i](//cdn.example/x)"
  '`[j](docs/x.md)` stays' "[k]($base/docs/z.md) changes" '`[l](docs/x.md)` again'
  '[m](docs/x.md) in a block'
)
fail=0
for w in "${want[@]}"; do
  if ! grep -qF -- "$w" <<<"$out"; then echo "missing: $w" >&2; fail=1; fi
done
# The footer link stays as it was.
grep -qF "[Upgrade and roll back]($base/docs/upgrade.md)" <<<"$out" || { echo "missing: footer link" >&2; fail=1; }
[[ $fail == 0 ]] && echo "release-notes-test: ok"
exit $fail

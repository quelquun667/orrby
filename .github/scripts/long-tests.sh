#!/bin/sh
# Runs the long tests: every top-level test that skips itself under -short.
# The backend job runs `go test -short`, which skips them; the long-tests job
# runs this script, so every test still runs in CI (issue #161).
#
#   .github/scripts/long-tests.sh [go test flags]   run them, package by package
#   LIST=1 .github/scripts/long-tests.sh            print "<package> <test>" only
#
# A test is long when its own body calls testing.Short(). A call anywhere
# else (a helper, a method, a func literal in a var) would hide which tests
# it skips: the script then fails, and the call must move into the tests
# themselves. Any line that starts in column 0 and is not a closing brace
# ends the current function, so a package-level declaration cannot lend its
# call to the test written before it.
#
# A test file with a `//go:build <tag>` line (one plain tag, such as
# addontest) is part of the long run: its package is run with -tags <tag>,
# since without the tag the file is not even compiled and its tests would
# be missed without an error. A more complex build expression fails the script.
set -eu
cd "$(dirname "$0")/../.."

# The scan goes through a file: in a pipeline, sh would only see the exit
# status of the last command, and awk's failure would pass unnoticed.
raw="$(mktemp)"
trap 'rm -f "$raw"' EXIT
find . -path ./web -prune -o -name '*_test.go' -print | sort | xargs awk '
	FNR == 1 { fn = ""; tag = "-" }
	/^\/\/go:build / { tag = substr($0, 12) }
	/^[^ \t}]/ {
		fn = ""
		if (match($0, /^func Test[A-Za-z0-9_]*\(/)) fn = substr($0, 6, RLENGTH - 6)
	}
	/testing\.Short\(\)/ {
		if (fn == "") {
			printf "%s:%d: testing.Short() outside a test function\n", FILENAME, FNR > "/dev/stderr"
			bad = 1
			next
		}
		if (tag != "-" && tag !~ /^[A-Za-z0-9_.]+$/) {
			printf "%s:%d: build constraint %s is too complex for long-tests.sh\n", FILENAME, FNR, tag > "/dev/stderr"
			bad = 1
			next
		}
		d = FILENAME
		sub(/\/[^\/]*$/, "", d)
		if (tag == "-") print d, fn
		else print d, fn, tag
	}
	END { exit bad }
' > "$raw"
found="$(sort -u "$raw")"

if [ -z "$found" ]; then
	echo "no long test found" >&2
	exit 1
fi
if [ "${LIST:-}" = 1 ]; then
	printf '%s\n' "$found"
	exit 0
fi

status=0
for dir in $(printf '%s\n' "$found" | cut -d' ' -f1 | sort -u); do
	names="$(printf '%s\n' "$found" | awk -v d="$dir" '$1 == d { print $2 }' | paste -sd'|' -)"
	tags="$(printf '%s\n' "$found" | awk -v d="$dir" '$1 == d && NF > 2 { print $3 }' | sort -u | paste -sd, -)"
	echo "== $dir: $names${tags:+ (tags: $tags)}"
	go test -race -count=1 ${tags:+-tags "$tags"} -run "^($names)\$" "$@" "$dir" || status=1
done
exit $status

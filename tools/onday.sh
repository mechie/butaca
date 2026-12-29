#!/bin/sh
# Runs a command as if it were another day (make test-on): what go builds
# in it, a program a test builds included, has the standard library's
# time.Now moved by whole days, through go's -overlay; the toolchain itself
# isn't touched. DAY is anything GNU date takes:
#   sh tools/onday.sh 2027-01-01 go test -count=1 ./internal/demo
# Only Go's clock moves, not the files' times or Chrome's. If a new Go
# writes time.Now another way, this stops and says so.
set -eu
day="$1"
shift
# Days between two local dates, as Go's clock is local; -u: each is 24 hours.
date="$(date -d "$day" +%F)"
days=$((($(date -u -d "$date" +%s) - $(date -u -d "$(date +%F)" +%s)) / 86400))

src="$(go env GOROOT)/src/time/time.go"
dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT
trap 'exit 1' HUP INT TERM
awk -v days="$days" '
	{ print }
	/^func Now\(\) Time \{$/ { now = 1; next }
	now && /^\tsec, nsec, mono := runtimeNow\(\)$/ { print "\tsec += " days " * 86400"; moved = 1 }
	{ now = 0 }
	END { exit !moved }
' "$src" > "$dir/time.go" || { echo "onday: time.Now isn't as expected in $src" >&2; exit 1; }
printf '{"Replace": {"%s": "%s"}}\n' "$src" "$dir/time.go" > "$dir/overlay.json"

echo "On $date ($days days from now): $*" >&2
GOFLAGS="${GOFLAGS:-} '-overlay=$dir/overlay.json'" "$@" # quoted: a TMPDIR can have a space

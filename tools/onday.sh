#!/bin/sh
# Runs a command as if it were another day (make test-on): what go builds
# in it, a program a test builds included, has the standard library's
# time.Now moved to this time on that day, through go's -overlay; the
# toolchain itself isn't touched. DAY is anything GNU date takes:
#   sh tools/onday.sh 2027-01-01 go test -count=1 ./internal/demo
# Only Go's clock moves, not the files' times or Chrome's. If a new Go
# writes time.Now another way, this stops and says so.
set -eu
day="$1"
shift
now="$(date +%s)"
date="$(date -d "$day" +%F)"
# This time on that day, as Go's clock is local: not a number of 24 hours
# on, as clocks change. Noon if they skip this time that day.
then="$(date -d "$date $(date -d "@$now" +%T)" +%s 2>/dev/null || date -d "$date 12:00" +%s)"

dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT
trap 'exit 1' HUP INT TERM
# Go won't overlay files in its module cache, where a toolchain it
# downloaded itself is, but takes that one through a link elsewhere.
ln -s "$(go env GOROOT)" "$dir/go"
export GOROOT="$dir/go" GOTOOLCHAIN=local PATH="$dir/go/bin:$PATH"

src="$GOROOT/src/time/time.go"
awk -v by="$((then - now))" '
	{ print }
	/^func Now\(\) Time \{$/ { now = 1; next }
	now && /^\tsec, nsec, mono := runtimeNow\(\)$/ { print "\tsec += " by; moved = 1 }
	{ now = 0 }
	END { exit !moved }
' "$src" > "$dir/time.go" || { echo "onday: time.Now isn't as expected in $src" >&2; exit 1; }
printf '{"Replace": {"%s": "%s"}}\n' "$src" "$dir/time.go" > "$dir/overlay.json"

echo "On $(date -d "@$then" '+%F %R'): $*" >&2
GOFLAGS="${GOFLAGS:-} '-overlay=$dir/overlay.json'" "$@" # quoted: a TMPDIR can have a space

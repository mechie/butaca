#!/bin/sh
# Smoke test of a built image, as docs/self-hosting.md deploys and restores it:
# fresh named volumes, the image's own user, socket and healthcheck. CI's
# image job runs it on every build; by hand: sh deploy/smoke.sh IMAGE.
set -eu

image=${1:?usage: sh deploy/smoke.sh IMAGE}
name=butaca-smoke-$$
vols="-v $name-data:/data -v $name-backups:/backups -v $name-run:/run/butaca"
migrations=$(ls "$(dirname "$0")/../internal/db/migrations" | grep -c '\.sql$')

cleanup() {
	docker rm -f "$name" >/dev/null 2>&1 || true
	docker volume rm "$name-data" "$name-backups" "$name-run" >/dev/null 2>&1 || true
}
trap cleanup EXIT

fail() {
	echo "smoke: $*" >&2
	docker logs "$name" >&2 2>&1 || true
	exit 1
}

# healthy waits for the app to answer its healthcheck (over the socket).
healthy() {
	i=0
	until docker exec "$name" butaca healthcheck >/dev/null 2>&1; do
		i=$((i + 1))
		[ "$i" -lt 30 ] || fail "not healthy after 30s"
		sleep 1
	done
}

# shellcheck disable=SC2086 # $vols is several flags
docker run -d --name "$name" $vols -e BUTACA_ALLOWED_LOGINS=smoke@example.com -e TZ=Europe/Madrid "$image" >/dev/null
healthy
echo "smoke: healthy"

[ "$(docker inspect -f '{{.Config.User}}' "$name")" = "nonroot:nonroot" ] || fail "not running as nonroot"
docker exec "$name" butaca sql "SELECT max(version) AS v FROM schema_migrations" | grep -qx "$migrations" ||
	fail "not migrated to version $migrations"
# TZ applies: the nightly snapshot is scheduled in the zone's time.
docker logs "$name" 2>&1 | grep '"snapshot: next run"' | grep -Eq '\+0[12]:00' ||
	fail "the nightly snapshot isn't scheduled in TZ's time"
echo "smoke: migrated to $migrations, TZ applied"

# A snapshot, as the image's user, into the backups volume.
snap=$(docker exec "$name" butaca snapshot | head -n 1)
case "$snap" in /backups/butaca-*.sqlite3) ;; *) fail "snapshot: $snap" ;; esac

# SIGTERM stops it cleanly.
docker stop -t 20 "$name" >/dev/null
[ "$(docker inspect -f '{{.State.ExitCode}}' "$name")" = 0 ] || fail "exit code $(docker inspect -f '{{.State.ExitCode}}' "$name") after SIGTERM"

# Restore with a one-off container on the same volumes, as docs/self-hosting.md
# says, then start again on the restored database.
# shellcheck disable=SC2086
docker run --rm $vols "$image" restore "$(basename "$snap")" || fail "restore"
docker start "$name" >/dev/null
healthy
echo "smoke: snapshot, clean stop, restore and restart ok ($(docker exec "$name" butaca version))"

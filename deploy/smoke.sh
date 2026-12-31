#!/bin/sh
# Smoke test of a built image, as docs/self-hosting.md deploys and restores it:
# fresh named volumes, the image's own user, socket and healthcheck. CI's
# image job runs it on every build; by hand: sh deploy/smoke.sh IMAGE.
set -eu

image=${1:?usage: sh deploy/smoke.sh IMAGE}
name=butaca-smoke-$$
vols="-v $name-data:/data -v $name-backups:/backups -v $name-run:/run/butaca -v $name-mcp:/run/butaca-mcp"
copy=$(mktemp)
# As compose.example.yml runs it.
flags="--network none --read-only --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges:true --memory 128m -e GOMEMLIMIT=100MiB"
# As compose.mcp.example.yml sets it.
mcp="-e BUTACA_MCP_ADDR=unix:/run/butaca-mcp/mcp.sock -e BUTACA_MCP_URL=https://butaca-mcp.example.ts.net -e BUTACA_APP_URL=https://butaca.example.ts.net"
migrations=$(ls "$(dirname "$0")/../internal/db/migrations" | grep -c '\.sql$')

cleanup() {
	rm -f "$copy"
	docker rm -f "$name" >/dev/null 2>&1 || true
	docker volume rm "$name-data" "$name-backups" "$name-run" "$name-mcp" >/dev/null 2>&1 || true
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

# logged waits for a line with $1 in the app's log and prints it.
logged() {
	i=0
	until docker logs "$name" 2>&1 | grep "$1"; do
		i=$((i + 1))
		[ "$i" -lt 30 ] || return 1
		sleep 1
	done
}

# shellcheck disable=SC2086 # $vols, $flags and $mcp are several flags
docker run -d --name "$name" $vols $flags $mcp -e BUTACA_ALLOWED_LOGINS=smoke@example.com -e TZ=Europe/Madrid "$image" >/dev/null
healthy
echo "smoke: healthy"

[ "$(docker inspect -f '{{.Config.User}}' "$name")" = "nonroot:nonroot" ] || fail "not running as nonroot"
docker exec "$name" butaca sql "SELECT max(version) AS v FROM schema_migrations" | grep -qx "$migrations" ||
	fail "not migrated to version $migrations"
logged '"remote MCP listening"' >/dev/null || fail "remote MCP isn't listening"
# TZ applies: the nightly snapshot is scheduled in the zone's time, once
# the one taken at startup is done.
next=$(logged '"snapshot: next run"') || fail "no nightly snapshot scheduled after 30s"
echo "$next" | grep -Eq '\+0[12]:00' || fail "the nightly snapshot isn't scheduled in TZ's time"
echo "smoke: migrated to $migrations, remote MCP on, TZ applied"

# A snapshot, as the image's user, into the backups volume.
out=$(docker exec "$name" butaca snapshot) || fail "snapshot"
snap=$(echo "$out" | head -n 1)
case "$snap" in /backups/butaca-*.sqlite3) ;; *) fail "snapshot: $snap" ;; esac
# The snapshot gets something that the database doesn't have, to tell them
# apart once it's restored.
docker cp -q "$name:$snap" "$copy"
python3 -c 'import sqlite3, sys
db = sqlite3.connect(sys.argv[1])
db.execute("CREATE TABLE smoke(x)")
db.execute("INSERT INTO smoke VALUES (?)", ("from the snapshot",))
db.commit()
db.close()' "$copy"
chmod 644 "$copy"
docker cp -q "$copy" "$name:$snap"

# SIGTERM stops it cleanly.
docker stop -t 20 "$name" >/dev/null
[ "$(docker inspect -f '{{.State.ExitCode}}' "$name")" = 0 ] || fail "exit code $(docker inspect -f '{{.State.ExitCode}}' "$name") after SIGTERM"

# Restore with a one-off container on the same volumes, as docs/self-hosting.md
# says, then start again on the restored database.
# shellcheck disable=SC2086
docker run --rm $vols $flags "$image" restore "$(basename "$snap")" || fail "restore"
docker start "$name" >/dev/null
healthy
docker exec "$name" butaca sql "SELECT x FROM smoke" | grep -qx "from the snapshot" || fail "the database isn't the snapshot's"
version=$(docker exec "$name" butaca version) || fail "version"
echo "smoke: snapshot, clean stop, restore and restart ok ($version)"

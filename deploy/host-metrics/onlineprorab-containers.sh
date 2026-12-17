#!/bin/sh
set -eu
dir=/var/lib/onlineprorab-monitor
tmp=$(mktemp "$dir/.status.XXXXXX")
trap 'rm -f -- "$tmp" "$tmp.json"' EXIT
# Keep the pipe out of this command so a daemon failure leaves the previous
# snapshot to expire. Never export environment, labels, mounts or commands.
docker ps -a --no-trunc --format '{"Names":[{{json .Names}}],"State":{{json .State}},"Status":{{json .Status}}}' > "$tmp"
python3 -c 'import json, sys; print(json.dumps([json.loads(line) for line in sys.stdin]))' < "$tmp" > "$tmp.json"
chmod 0644 "$tmp.json"
mv -f "$tmp.json" "$dir/containers.json"

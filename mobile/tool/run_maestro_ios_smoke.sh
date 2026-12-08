#!/usr/bin/env bash
# Boots an iOS simulator, installs the freshly built app and runs the launch
# smoke flow. Run from the repository root:
#
#   bash mobile/tool/run_maestro_ios_smoke.sh <bundle-id> <path-to-.app>
#
# The macOS job already builds the simulator app, so this only adds the part
# that was missing: actually starting it.
set -euo pipefail

app_id="${1:?bundle id is required}"
app_path="${2:?path to the built .app is required}"
temp="${RUNNER_TEMP:-/tmp}"
results="$temp/maestro-ios-results.xml"
cli_log="$temp/maestro-ios-cli.log"
flow="$temp/ios-launch-smoke.yaml"

test -d "$app_path"

# Runner images change their simulator line-up between releases, so take the
# newest available iPhone instead of naming one.
udid="$(xcrun simctl list devices available --json | python3 -c '
import json, sys
devices = json.load(sys.stdin)["devices"]
candidates = []
for runtime, entries in devices.items():
    if "iOS" not in runtime:
        continue
    for entry in entries:
        if entry.get("isAvailable") and entry.get("name", "").startswith("iPhone"):
            candidates.append((runtime, entry["udid"], entry["name"]))
if not candidates:
    sys.exit("no available iPhone simulator on this runner")
candidates.sort()
runtime, udid, name = candidates[-1]
print(udid)
sys.stderr.write("using %s (%s)\n" % (name, runtime))
')"

# Leaves the runner's simulator shut down and keeps a screenshot of whatever
# was on screen when the flow gave up.
capture_diagnostics() {
  xcrun simctl io "$udid" screenshot "$temp/maestro-ios-failure.png" >/dev/null 2>&1 || true
  xcrun simctl shutdown "$udid" >/dev/null 2>&1 || true
}
trap capture_diagnostics EXIT

# `boot` fails when the device is already booted, which is not an error here.
xcrun simctl boot "$udid" >/dev/null 2>&1 || true
xcrun simctl bootstatus "$udid" -b
xcrun simctl install "$udid" "$app_path"

# Maestro drives whichever simulator is booted; only ours is.
export MAESTRO_DRIVER_STARTUP_TIMEOUT="300000"
sed "s|\${APP_ID}|$app_id|g" mobile/.maestro/ios/launch-smoke.yaml > "$flow"

# macOS has no GNU timeout; the job's own timeout bounds this step.
maestro test --format junit --output "$results" "$flow" 2>&1 | tee "$cli_log"

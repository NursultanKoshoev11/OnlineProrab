#!/usr/bin/env bash
# Runs the Flutter integration test against the local API stack on a booted
# Android emulator. Expected to be called from the repository root by the
# emulator runner, with the stack already up on the host's port 8080.
set -euo pipefail

cli_log="${RUNNER_TEMP:-/tmp}/integration-cli.log"
failure_png="${RUNNER_TEMP:-/tmp}/integration-failure.png"
logcat="${RUNNER_TEMP:-/tmp}/integration-logcat.txt"

ready=0
for attempt in 1 2 3 4 5 6; do
  if adb shell cmd package list packages >/dev/null 2>&1; then
    ready=1
    break
  fi
  echo "Android package manager is not ready (attempt $attempt/6); retrying in 10s"
  sleep 10
done
test "$ready" -eq 1

# A freshly booted CI emulator is still busy, and Android's own apps sometimes
# stop responding. Their "isn't responding" dialogs would steal the focus from
# the app under test.
adb shell settings put global hide_error_dialogs 1 >/dev/null 2>&1 || true
sleep 20
adb shell am broadcast -a android.intent.action.CLOSE_SYSTEM_DIALOGS >/dev/null 2>&1 || true

# The test signs in from scratch, so no session may survive from an earlier
# install on this emulator.
adb shell pm clear kg.com.stroy.app >/dev/null 2>&1 || true

capture_diagnostics() {
  adb exec-out screencap -p >"$failure_png" 2>/dev/null || true
  adb logcat -d >"$logcat" 2>/dev/null || true
}
trap capture_diagnostics EXIT

device="$(adb devices | awk '/\tdevice$/ {print $1; exit}')"
test -n "$device"
echo "Running the integration test on $device"

cd mobile

# One invocation per file: `flutter test` builds and installs the app for each
# entrypoint, and a single run with two integration_test targets is not
# supported on a device.
run_test() {
  echo "=== $1"
  # 10.0.2.2 is the host as seen from the emulator, which is where the local
  # stack listens.
  timeout --signal=TERM --kill-after=30s 1500s flutter test \
    "$1" \
    --device-id="$device" \
    --dart-define=API_BASE_URL=http://10.0.2.2:8080 \
    --dart-define=OFFLINE_DEMO=false \
    --dart-define=DISABLE_PUSH_NOTIFICATIONS=true \
    --reporter expanded 2>&1 | tee -a "$cli_log"
}

: >"$cli_log"
run_test integration_test/login_design_test.dart
run_test integration_test/app_test.dart

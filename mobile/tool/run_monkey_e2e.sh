#!/usr/bin/env bash
# Random-input (monkey) testing of the debug APK against the local E2E stack.
#
# Each round signs in with a different phone (so SMS cooldowns never block the
# login), clears logcat, sends random taps, swipes and key events confined to
# the STROY package, and then scans logcat for crashes, ANRs and Flutter
# exceptions. Seeds are printed so any failure can be replayed exactly with
#   adb shell monkey -p kg.com.stroy.app -s <seed> ... <events>
set -uo pipefail

package="kg.com.stroy.app"
out="${RUNNER_TEMP:-/tmp}/monkey"
apk_path="mobile/build/app/outputs/flutter-apk/app-debug.apk"
events="${MONKEY_EVENTS:-1500}"
throttle_ms="${MONKEY_THROTTLE_MS:-150}"
base_seed="${MONKEY_SEED:-$(( ${GITHUB_RUN_NUMBER:-1} * 100 ))}"
# Seeded owner with data, seeded trial user, then two fresh accounts.
phones=("+996700000001" "+996700000002" "+996700000011" "+996700000012")
mkdir -p "$out"

# Random input can switch on airplane mode in quick settings. Restore the
# emulator before login, while leaving each round free to exercise offline use.
# Never reset network settings or inject random input on a physical phone.
if [[ "$(adb shell getprop ro.kernel.qemu | tr -d '\r')" != 1 && "$(adb shell getprop ro.boot.qemu | tr -d '\r')" != 1 ]]; then
  echo "::error title=Monkey setup::expected a single Android emulator"
  exit 1
fi

restore_network() {
  adb shell cmd connectivity airplane-mode disable >/dev/null || return 1
  adb shell svc wifi enable >/dev/null || return 1
  adb shell svc data enable >/dev/null || return 1
  for _ in {1..30}; do
    if [[ "$(adb shell settings get global airplane_mode_on | tr -d '\r')" == 0 ]] &&
        adb shell ip route get 10.0.2.2 2>/dev/null | grep -q ' dev '; then
      return 0
    fi
    sleep 1
  done
  return 1
}

installed=0
for attempt in 1 2 3 4 5 6; do
  if adb shell cmd package list packages >/dev/null 2>&1 && adb install -r "$apk_path"; then
    installed=1
    break
  fi
  echo "Android package manager is not ready (attempt $attempt/6); retrying in 10s"
  sleep 10
done
if [[ "$installed" -ne 1 ]]; then
  echo "::error title=Monkey setup::could not install the debug APK"
  exit 1
fi

# A freshly booted CI emulator is still busy, and Android's own apps (the
# launcher, Play services) sometimes stop responding. Their "isn't
# responding" dialogs would cover STROY, so hide them and let the system
# settle. Crashes of STROY are still detected from logcat.
adb shell settings put global hide_error_dialogs 1 >/dev/null 2>&1 || true
sleep 20
adb shell am broadcast -a android.intent.action.CLOSE_SYSTEM_DIALOGS >/dev/null 2>&1 || true

export MAESTRO_DRIVER_STARTUP_TIMEOUT="300000"
problems=0
round=0
for phone in "${phones[@]}"; do
  round=$((round + 1))
  seed=$((base_seed + round))
  prefix="$out/round-$round"
  echo "::group::Monkey round $round (seed $seed, $events events)"

  # Random input from the previous round may have pulled down the
  # notification shade or quick settings; close them so login sees STROY.
  adb shell input keyevent KEYCODE_WAKEUP >/dev/null 2>&1 || true
  adb shell wm dismiss-keyguard >/dev/null 2>&1 || true
  adb shell cmd statusbar collapse >/dev/null 2>&1 || true
  if ! restore_network; then
    echo "::error title=Monkey round $round::emulator has no route to the test API"
    problems=$((problems + 1))
    echo "::endgroup::"
    continue
  fi
  adb shell am broadcast -a android.intent.action.CLOSE_SYSTEM_DIALOGS >/dev/null 2>&1 || true

  if ! timeout --signal=TERM --kill-after=30s 600s maestro test \
      -e PHONE="$phone" mobile/.maestro/e2e/login.yaml >"$prefix-login.log" 2>&1; then
    echo "::error title=Monkey round $round::login before random input failed; see $prefix-login.log"
    # Surface the failing Maestro step in the check annotations, which stay
    # readable even when artifact uploads or raw logs are unavailable.
    echo "::error title=Monkey round $round login log tail::$(tail -n 12 "$prefix-login.log" | tr -d '\r' | tr '\n' ' ' | cut -c1-900)"
    adb exec-out screencap -p >"$prefix-login-failure.png" 2>/dev/null || true
    problems=$((problems + 1))
    echo "::endgroup::"
    continue
  fi

  adb logcat -c || true
  timeout --signal=TERM --kill-after=30s 900s adb shell monkey \
    -p "$package" -s "$seed" --throttle "$throttle_ms" \
    --pct-syskeys 0 --pct-appswitch 0 --pct-anyevent 0 \
    --ignore-crashes --ignore-timeouts --ignore-security-exceptions \
    -v "$events" >"$prefix-monkey.txt" 2>&1
  monkey_exit=$?
  echo "monkey exit code: $monkey_exit" >>"$prefix-monkey.txt"
  if [[ "$monkey_exit" != 0 ]] || ! grep -Eq "^Events injected: $events[[:space:]]*$" "$prefix-monkey.txt"; then
    echo "::error title=Monkey round $round::random input did not complete $events events (exit $monkey_exit)"
    problems=$((problems + 1))
  fi
  adb exec-out screencap -p >"$prefix-end.png" 2>/dev/null || true
  adb logcat -d >"$prefix-logcat.txt" 2>/dev/null || true

  # Signals of a real defect. Each is counted separately so the summary says
  # what kind of problem the round hit.
  # Only crashes of the STROY process count; on a busy emulator Android's own
  # system processes sometimes crash and are not our defect.
  crashes=$(grep -c -E "// CRASH: $package|AndroidRuntime: Process: $package," "$prefix-monkey.txt" "$prefix-logcat.txt" 2>/dev/null | awk -F: '{s+=$NF} END {print s+0}')
  anrs=$(grep -c -E "ANR in $package|// NOT RESPONDING: $package" "$prefix-monkey.txt" "$prefix-logcat.txt" 2>/dev/null | awk -F: '{s+=$NF} END {print s+0}')
  unhandled=$(grep -c -E "E/flutter.*Unhandled Exception" "$prefix-logcat.txt" 2>/dev/null || true)
  framework=$(grep -c -E "EXCEPTION CAUGHT BY" "$prefix-logcat.txt" 2>/dev/null || true)
  unhandled=${unhandled:-0}
  framework=${framework:-0}
  echo "round=$round seed=$seed phone_index=$round crashes=$crashes anrs=$anrs unhandled_dart=$unhandled flutter_framework=$framework" | tee -a "$out/summary.txt"
  if (( crashes + anrs + unhandled + framework > 0 )); then
    problems=$((problems + 1))
    echo "::error title=Monkey round $round (seed $seed)::crashes=$crashes ANRs=$anrs unhandled Dart exceptions=$unhandled Flutter framework exceptions=$framework"
    grep -E -B 1 -A 12 "AndroidRuntime: Process: $package,|ANR in $package|Unhandled Exception|EXCEPTION CAUGHT BY" "$prefix-logcat.txt" >"$prefix-excerpt.txt" 2>/dev/null || true
  fi
  echo "::endgroup::"
done

echo "Monkey summary:"
cat "$out/summary.txt" 2>/dev/null || true
if (( problems > 0 )); then
  echo "::error title=Monkey testing::$problems of ${#phones[@]} rounds found problems"
  exit 1
fi

# Maestro flows

The repository keeps four flows:

| Flow | Device | Runs in |
| --- | --- | --- |
| `.maestro/staging-login.yaml` | Android emulator | Mobile Maestro staging smoke (manual) |
| `.maestro/e2e/local-stack.yaml` | Android emulator | Local stack E2E, on every pull request |
| `.maestro/e2e/login.yaml` | Android emulator | signs in before each monkey round |
| `.maestro/ios/launch-smoke.yaml` | iOS simulator | Mobile CI, in the staging iOS job |

## iOS launch smoke

Everything above except the last flow runs on Android. iOS used to be compiled
in CI and never started, so a crash on the first frame, a plugin that fails to
register or a missing `Info.plist` key could only be found by a person opening
the app — or by App Review. `tool/run_maestro_ios_smoke.sh` now boots the
newest available iPhone simulator on the macOS runner, installs the app the job
just built, and checks that it reaches the login screen and does not land on
the update wall. It is deliberately a smoke test: the simulator build points at
the staging API and the job holds no staging credentials, so it signs nobody in.

Run it locally on a Mac from the repository root, after
`flutter build ios --simulator --debug --no-codesign`:

```sh
bash mobile/tool/run_maestro_ios_smoke.sh kg.com.stroy.app.staging \
  mobile/build/ios/iphonesimulator/Runner.app
```

# Maestro staging smoke test

The repository keeps the staging flow in `.maestro/staging-login.yaml`. It is
intentionally staging-only: the workflow rejects every API URL except
`https://stroy.com.kg/staging-api` and never uses the production API.

## One-time GitHub setup

Create a GitHub environment named `staging-mobile` and add these environment
secrets:

- `STAGING_TEST_PHONE`: the allowlisted staging phone in international format,
  for example `+996…`.
- `STAGING_TEST_CODE`: the six-digit staging-only code, normally `111111`.

Do not add these values to the repository, a workflow file, or an APK artifact.
The backend must have the same phone/code pair configured with
`APP_ENV=staging`; production rejects this fixed-code path.

## Run it

Open **Actions → Mobile Maestro staging smoke → Run workflow** and keep the
default API URL. The job first checks `/ready`, builds a debug APK with
`OFFLINE_DEMO=false`, starts a clean Android API 34 `pixel_2` emulator, and
runs the login-to-workspace flow with a pinned, checksum-verified Maestro CLI.
The runner waits for Android package and storage services after boot, allows up
to 60 minutes for the hosted emulator, and bounds the Maestro command to 15
minutes so a runner hang produces a diagnostic failure.
A JUnit result artifact is retained for 14 days.

On slow software-rendered runners Android may briefly show the system-level
`System UI isn't responding` dialog while the emulator settles. The staging
flow dismisses that dialog with the safe `Wait` action when it is present; it
does not bypass an application error or change production behavior.

The flow deliberately stops after the authenticated workspace is visible. It
does not create projects or expenses, so repeated runs do not consume project
limits or leave test data behind. The existing Flutter integration test remains
the broader server-flow test; a separate fixture-backed Maestro flow can be
added once a disposable staging project is provisioned.

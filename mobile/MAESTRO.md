# Maestro flows

The repository keeps three flows, all on Android:

| Flow | Device | Runs in |
| --- | --- | --- |
| `.maestro/staging-login.yaml` | Android emulator | Mobile Maestro staging smoke (manual) |
| `.maestro/e2e/local-stack.yaml` | Android emulator | Local stack E2E, on every pull request |
| `.maestro/e2e/login.yaml` | Android emulator | signs in before each monkey round |

## Starting the app on iPhone

iOS is not driven by Maestro. Its XCUITest driver needs minutes to come up on a
GitHub macOS runner and times out more often than it reports anything, and the
app is Flutter, so a Flutter test can assert what is on the screen directly.

`integration_test/ios_launch_test.dart` is run by the staging iOS job in Mobile
CI on a booted iPhone simulator. iOS used to be compiled in CI and never
started, so a crash on the first frame, a plugin that fails to register or a
missing `Info.plist` key could only be found by a person opening the app — or
by App Review. The test launches the real `main()`, waits for the login screen,
checks the update wall is not shown, and taps the submit button so the app's
own validation has to answer. Its API address is a closed port: the check must
not depend on staging being up, and an app that cannot reach the server has to
stay usable.

Run it locally on a Mac with a simulator already booted:

```sh
flutter test integration_test/ios_launch_test.dart \
  --dart-define=API_BASE_URL=http://127.0.0.1:9 --dart-define=OFFLINE_DEMO=false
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

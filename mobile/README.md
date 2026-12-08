# STROY mobile

Flutter construction-project workspace, redesigned from the supplied OnlineProrab archive.

## Run

```powershell
flutter pub get
flutter run -d emulator-5556 --dart-define=OFFLINE_DEMO=true
```

The demo uses seeded, in-memory projects and expenses. Changes reset when the process restarts. The default build uses the live API configured through `API_BASE_URL` (default: `https://api.stroy.com.kg`). No backend source was included.

## Checks

```powershell
flutter analyze --no-pub
flutter test --no-pub
```

See `QA_REPORT.md` for the completed run and its limitations, `DESIGN_NOTES.md` for visual decisions, and `ARCHIVE_REPAIR.md` for extraction recovery and compatibility changes. The original ZIP was not modified.

## Integration tests

`integration_test/` holds the tests that run the real app on a real device,
which is the only way to catch a plugin that fails to register or a screen
that never arrives.

| Test | Needs | Runs in |
| --- | --- | --- |
| `login_design_test.dart` | any device | Local stack E2E, on every pull request |
| `app_test.dart` | the local API stack | Local stack E2E, on every pull request |
| `ios_launch_test.dart` | an iPhone simulator | Mobile CI, in the staging iOS job |
| `offline_design_test.dart` | an iPhone simulator and a `flutter drive` driver | App Store Screenshot Capture (manual) |

`app_test.dart` signs a throwaway account in with the development SMS code
that the local stack returns, so that stack has to be up. From the repository
root, with an Android emulator booted:

```powershell
docker compose -f backend/e2e/docker-compose.e2e.yml up -d --build postgres api
```

```powershell
docker compose -f backend/e2e/docker-compose.e2e.yml run --rm seed
```

```powershell
bash mobile/tool/run_integration_e2e.sh
```

Screenshots are collected only when `SCREENSHOT_PREFIX` is set and a
`flutter drive` driver is attached to gather them; without it the same tests
run as plain assertions, which is how CI uses them.


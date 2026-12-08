#!/usr/bin/env python3
"""Checks that the iOS app can still receive push notifications.

Push on iOS is not code: it is two settings. The Runner target must claim the
`aps-environment` entitlement, and every build configuration that ships must
give that entitlement a value — `development` for Debug, `production` for
Release and Profile. If either goes missing the app still builds, still
uploads and still installs; it simply never receives a notification again, and
no emulator test can tell, because Android is unaffected.

Xcode rewrites project.pbxproj whenever a plugin, a Flutter upgrade or a
capability change touches the project, which is exactly when these lines get
dropped. Run from the mobile directory:

    python3 tool/validate_ios_push_capability.py
"""

from __future__ import annotations

import plistlib
import re
import sys
from pathlib import Path

ENTITLEMENTS = Path("ios/Runner/Runner.entitlements")
PROJECT = Path("ios/Runner.xcodeproj/project.pbxproj")

# The Runner target is the app; RunnerTests is a test bundle and never
# receives notifications, so it is expected to carry no push environment.
TEST_BUNDLE_SUFFIXES = (".RunnerTests",)

EXPECTED_ENVIRONMENTS = {
    "Debug": "development",
    "Release": "production",
    "Profile": "production",
}

CONFIG_BLOCK = re.compile(
    r"[0-9A-F]{24} /\* (?P<name>\w+) \*/ = \{\s*isa = XCBuildConfiguration;"
    r"(?P<body>.*?)\n\t\t\};",
    re.S,
)
APS = re.compile(r"APS_ENVIRONMENT = (?P<value>[\w$()]+);")
BUNDLE_ID = re.compile(r"PRODUCT_BUNDLE_IDENTIFIER = (?P<value>[^;]+);")


def entitlement_problems(entitlements: dict | None) -> list[str]:
    """Reports what is wrong with the Runner entitlements, if anything."""
    if entitlements is None:
        return [f"{ENTITLEMENTS} is missing; iOS push needs it"]
    value = entitlements.get("aps-environment")
    if value is None:
        return [
            f"{ENTITLEMENTS} has no aps-environment key, so iOS builds "
            "cannot register for push notifications"
        ]
    if value != "$(APS_ENVIRONMENT)":
        # A hardcoded value would ship a debug app signed for production APNs
        # or the other way round, and the device would be silently unreachable.
        return [
            f"{ENTITLEMENTS} sets aps-environment to {value!r}; it must stay "
            "$(APS_ENVIRONMENT) so each build configuration picks its own"
        ]
    return []


def app_push_environments(project_source: str) -> dict[str, str]:
    """Maps each app build configuration to its APS_ENVIRONMENT.

    A configuration present but without the setting maps to an empty string,
    which is the failure that matters: the entitlement then resolves to "".
    """
    environments: dict[str, str] = {}
    for match in CONFIG_BLOCK.finditer(project_source):
        body = match.group("body")
        bundle = BUNDLE_ID.search(body)
        if bundle is None:
            continue
        bundle_id = bundle.group("value").strip().strip('"')
        if bundle_id.endswith(TEST_BUNDLE_SUFFIXES):
            continue
        aps = APS.search(body)
        environments[match.group("name")] = aps.group("value") if aps else ""
    return environments


def project_problems(project_source: str) -> list[str]:
    """Reports build configurations that would ship without working push."""
    problems: list[str] = []
    environments = app_push_environments(project_source)
    for name, expected in EXPECTED_ENVIRONMENTS.items():
        actual = environments.get(name)
        if actual is None:
            problems.append(
                f"the Runner target has no {name} build configuration; "
                "expected one that sets APS_ENVIRONMENT"
            )
        elif actual == "":
            problems.append(
                f"the Runner {name} configuration sets no APS_ENVIRONMENT, so "
                "its entitlement resolves to an empty string and the app "
                "receives no notifications"
            )
        elif actual != expected:
            problems.append(
                f"the Runner {name} configuration sets APS_ENVIRONMENT="
                f"{actual}, expected {expected}"
            )
    return problems


def collect_problems(entitlements: dict | None, project_source: str) -> list[str]:
    return entitlement_problems(entitlements) + project_problems(project_source)


def main() -> int:
    entitlements: dict | None = None
    if ENTITLEMENTS.is_file():
        with ENTITLEMENTS.open("rb") as handle:
            entitlements = plistlib.load(handle)
    if not PROJECT.is_file():
        print(f"{PROJECT} is missing; run this from the mobile directory", file=sys.stderr)
        return 1

    problems = collect_problems(entitlements, PROJECT.read_text(encoding="utf-8"))
    if problems:
        print("iOS push notifications would not work:", file=sys.stderr)
        for problem in problems:
            print(f"  - {problem}", file=sys.stderr)
        return 1
    print("iOS push capability is configured for Debug, Release and Profile.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

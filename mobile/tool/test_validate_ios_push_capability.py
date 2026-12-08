import unittest

from validate_ios_push_capability import collect_problems


def configuration(name: str, bundle_id: str, aps: str | None) -> str:
    """Builds one XCBuildConfiguration block the way Xcode writes it."""
    aps_line = f"\n\t\t\t\tAPS_ENVIRONMENT = {aps};" if aps is not None else ""
    return (
        f"\t\t331C8088294A63A400263BE5 /* {name} */ = {{\n"
        "\t\t\tisa = XCBuildConfiguration;\n"
        "\t\t\tbuildSettings = {"
        f"{aps_line}\n"
        f"\t\t\t\tPRODUCT_BUNDLE_IDENTIFIER = {bundle_id};\n"
        "\t\t\t};\n"
        f"\t\t\tname = {name};\n"
        "\t\t};"
    )


def project(debug: str | None, release: str | None, profile: str | None) -> str:
    blocks = [
        configuration("Debug", "com.koshoev.stroy", debug),
        configuration("Release", "com.koshoev.stroy", release),
        configuration("Profile", "com.koshoev.stroy", profile),
        # The test bundle legitimately has no push environment.
        configuration("Debug", "com.koshoev.stroy.RunnerTests", None),
    ]
    return "\n".join(blocks)


ENTITLEMENTS = {"aps-environment": "$(APS_ENVIRONMENT)"}


class ValidateIOSPushCapabilityTests(unittest.TestCase):
    def test_accepts_the_shipping_configuration(self) -> None:
        self.assertEqual(
            collect_problems(
                ENTITLEMENTS, project("development", "production", "production")
            ),
            [],
        )

    def test_rejects_a_release_build_without_a_push_environment(self) -> None:
        problems = collect_problems(
            ENTITLEMENTS, project("development", None, "production")
        )
        self.assertEqual(len(problems), 1, problems)
        self.assertIn("Release", problems[0])
        self.assertIn("no notifications", problems[0])

    def test_rejects_a_release_signed_for_the_development_push_server(self) -> None:
        problems = collect_problems(
            ENTITLEMENTS, project("development", "development", "production")
        )
        self.assertEqual(len(problems), 1, problems)
        self.assertIn("expected production", problems[0])

    def test_rejects_a_missing_entitlement(self) -> None:
        problems = collect_problems(
            {}, project("development", "production", "production")
        )
        self.assertEqual(len(problems), 1, problems)
        self.assertIn("aps-environment", problems[0])

    def test_rejects_a_hardcoded_entitlement(self) -> None:
        problems = collect_problems(
            {"aps-environment": "development"},
            project("development", "production", "production"),
        )
        self.assertEqual(len(problems), 1, problems)
        self.assertIn("$(APS_ENVIRONMENT)", problems[0])

    def test_reports_a_missing_entitlements_file(self) -> None:
        problems = collect_problems(
            None, project("development", "production", "production")
        )
        self.assertEqual(len(problems), 1, problems)
        self.assertIn("missing", problems[0])

    def test_ignores_the_test_bundle_and_still_misses_a_whole_configuration(
        self,
    ) -> None:
        only_debug = configuration("Debug", "com.koshoev.stroy", "development")
        problems = collect_problems(ENTITLEMENTS, only_debug)
        self.assertEqual(len(problems), 2, problems)
        self.assertTrue(all("no Release" in p or "no Profile" in p for p in problems))


if __name__ == "__main__":
    unittest.main()

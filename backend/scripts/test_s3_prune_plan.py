"""Tests for the restore step that decides which objects to delete.

This code removes objects from the uploads bucket during a restore, so the
cases that matter are the ones where it must refuse to act, and the one where
it must not delete a file the snapshot still needs.
"""

import importlib.util
import json
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory

_MODULE_PATH = Path(__file__).with_name("s3-prune-plan.py")
_SPEC = importlib.util.spec_from_file_location("s3_prune_plan", _MODULE_PATH)
assert _SPEC is not None and _SPEC.loader is not None
prune = importlib.util.module_from_spec(_SPEC)
_SPEC.loader.exec_module(prune)


class ManifestReadingTests(unittest.TestCase):
    def test_reads_size_and_key(self):
        with TemporaryDirectory() as directory:
            path = Path(directory) / "uploads.manifest"
            path.write_text("12 a/b.jpg\n7 c.png\n", encoding="utf-8")
            self.assertEqual(
                prune.read_manifest(path), {"a/b.jpg": 12, "c.png": 7}
            )

    def test_keeps_spaces_inside_a_key(self):
        with TemporaryDirectory() as directory:
            path = Path(directory) / "uploads.manifest"
            path.write_text("5 holiday photo.jpg\n", encoding="utf-8")
            self.assertEqual(prune.read_manifest(path), {"holiday photo.jpg": 5})

    def test_refuses_a_line_without_a_key(self):
        with TemporaryDirectory() as directory:
            path = Path(directory) / "uploads.manifest"
            path.write_text("5\n", encoding="utf-8")
            with self.assertRaises(SystemExit):
                prune.read_manifest(path)

    def test_refuses_a_line_whose_size_is_not_a_number(self):
        with TemporaryDirectory() as directory:
            path = Path(directory) / "uploads.manifest"
            path.write_text("huge a/b.jpg\n", encoding="utf-8")
            with self.assertRaises(SystemExit):
                prune.read_manifest(path)


class ListingReadingTests(unittest.TestCase):
    def test_reads_aws_cli_listing(self):
        with TemporaryDirectory() as directory:
            path = Path(directory) / "listing.txt"
            path.write_text(
                "2026-11-30 09:18:35     630981 project/a.jpg\n"
                "2026-11-30 09:18:35         68 project/b.png\n",
                encoding="utf-8",
            )
            self.assertEqual(
                prune.read_listing(path),
                {"project/a.jpg": 630981, "project/b.png": 68},
            )

    def test_skips_directory_placeholders(self):
        with TemporaryDirectory() as directory:
            path = Path(directory) / "listing.txt"
            path.write_text(
                "2026-11-30 09:18:35          0 project/\n"
                "2026-11-30 09:18:35         68 project/b.png\n",
                encoding="utf-8",
            )
            self.assertEqual(prune.read_listing(path), {"project/b.png": 68})

    def test_refuses_an_unreadable_line(self):
        with TemporaryDirectory() as directory:
            path = Path(directory) / "listing.txt"
            path.write_text("something unexpected\n", encoding="utf-8")
            with self.assertRaises(SystemExit):
                prune.read_listing(path)


class PlanTests(unittest.TestCase):
    def run_plan(self, manifest: str, listing: str):
        directory = TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        root = Path(directory.name)
        (root / "uploads.manifest").write_text(manifest, encoding="utf-8")
        (root / "listing.txt").write_text(listing, encoding="utf-8")
        prune_dir = root / "prune-objects"
        prune_dir.mkdir()
        code = prune.main(
            [
                "s3-prune-plan.py",
                str(root / "uploads.manifest"),
                str(root / "listing.txt"),
                str(prune_dir),
            ]
        )
        batches = sorted(prune_dir.glob("*.json"))
        keys = []
        for batch in batches:
            keys.extend(
                item["Key"]
                for item in json.loads(batch.read_text(encoding="utf-8"))["Objects"]
            )
        return code, keys

    def test_plans_nothing_when_the_bucket_matches(self):
        code, keys = self.run_plan(
            "68 project/b.png\n",
            "2026-11-30 09:18:35         68 project/b.png\n",
        )
        self.assertEqual(code, 0)
        self.assertEqual(keys, [])

    def test_plans_removal_of_objects_newer_than_the_snapshot(self):
        code, keys = self.run_plan(
            "68 project/b.png\n",
            "2026-11-30 09:18:35         68 project/b.png\n"
            "2026-11-30 10:00:00        120 project/added-later.png\n",
        )
        self.assertEqual(code, 0)
        self.assertEqual(keys, ["project/added-later.png"])

    def test_refuses_when_the_mirror_lost_an_object(self):
        with self.assertRaises(SystemExit) as raised:
            self.run_plan(
                "68 project/b.png\n9 project/gone.png\n",
                "2026-11-30 09:18:35         68 project/b.png\n",
            )
        self.assertIn("missing", str(raised.exception))

    def test_refuses_when_a_restored_object_has_a_different_size(self):
        with self.assertRaises(SystemExit) as raised:
            self.run_plan(
                "68 project/b.png\n",
                "2026-11-30 09:18:35         70 project/b.png\n",
            )
        self.assertIn("differ in size", str(raised.exception))

    def test_splits_large_plans_into_batches_of_a_thousand(self):
        listing = "".join(
            f"2026-11-30 09:18:35         10 project/{index:05d}.bin\n"
            for index in range(2500)
        )
        code, keys = self.run_plan("", listing)
        self.assertEqual(code, 0)
        self.assertEqual(len(keys), 2500)
        self.assertEqual(len(set(keys)), 2500)


if __name__ == "__main__":
    unittest.main()

#!/usr/bin/env python3
"""Check a restored uploads bucket against a snapshot, and plan what to remove.

A restore first brings the uploads bucket to the contents of the S3-side mirror.
The mirror never deletes, so it holds every object that ever existed — a
superset of any one snapshot. This reads the snapshot's manifest and the bucket
as it now stands, and:

* fails if an object the snapshot names is missing, or is there at a different
  size, because then the restore is not the point in time it claims to be;
* writes `delete-objects` batches for everything the snapshot does not name,
  which is what the older archive-based restore achieved with `sync --delete`.

Batches hold at most 1000 keys, the limit S3 accepts in one DeleteObjects call.

Both inputs keep the key last on the line, so a key with spaces survives:
the manifest is "<size> <key>" and the listing is `aws s3 ls --recursive`
output, "<date> <time> <size> <key>".
"""

from __future__ import annotations

import json
import sys
from pathlib import Path

BATCH_LIMIT = 1000


def read_manifest(path: Path) -> dict[str, int]:
    """Reads the snapshot manifest: one "<size> <key>" line per object."""
    expected: dict[str, int] = {}
    with open(path, encoding="utf-8") as manifest_file:
        for line in manifest_file:
            line = line.rstrip("\n")
            if not line.strip():
                continue
            size, separator, key = line.partition(" ")
            if not separator or not key:
                raise SystemExit(f"malformed manifest line: {line!r}")
            try:
                expected[key] = int(size)
            except ValueError:
                raise SystemExit(f"malformed manifest line: {line!r}") from None
    return expected


def read_listing(path: Path) -> dict[str, int]:
    present: dict[str, int] = {}
    with open(path, encoding="utf-8") as listing_file:
        for line in listing_file:
            if not line.strip():
                continue
            parts = line.rstrip("\n").split(None, 3)
            if len(parts) != 4:
                raise SystemExit(f"cannot read the bucket listing: {line!r}")
            _date, _time, size, key = parts
            if key.endswith("/"):
                continue
            present[key] = int(size)
    return present


def write_batches(keys: list[str], prune_dir: Path) -> int:
    written = 0
    for start in range(0, len(keys), BATCH_LIMIT):
        batch = [{"Key": key} for key in keys[start : start + BATCH_LIMIT]]
        target = prune_dir / f"{written:05d}.json"
        target.write_text(
            json.dumps({"Objects": batch, "Quiet": False}), encoding="utf-8"
        )
        written += 1
    return written


def main(argv: list[str]) -> int:
    if len(argv) != 4:
        print(
            "usage: s3-prune-plan.py <uploads.manifest> <s3-ls-output> <prune-dir>",
            file=sys.stderr,
        )
        return 2
    expected = read_manifest(Path(argv[1]))
    present = read_listing(Path(argv[2]))
    prune_dir = Path(argv[3])

    missing = sorted(key for key in expected if key not in present)
    if missing:
        raise SystemExit(
            f"the uploads mirror is missing {len(missing)} object(s) this "
            f"snapshot needs, first: {missing[0]}"
        )
    wrong_size = sorted(
        key for key, size in expected.items() if present[key] != size
    )
    if wrong_size:
        raise SystemExit(
            f"{len(wrong_size)} restored object(s) differ in size from the "
            f"snapshot, first: {wrong_size[0]}"
        )

    extra = sorted(key for key in present if key not in expected)
    batches = write_batches(extra, prune_dir)
    print(
        f"restored {len(expected)} objects from the mirror; removing {len(extra)} "
        f"that the snapshot does not cover, in {batches} batch(es)",
        file=sys.stderr,
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))

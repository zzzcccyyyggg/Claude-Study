"""Verify the byte-preserved original deployment tree and optional source snapshot."""

from __future__ import annotations

import argparse
import ast
import hashlib
import json
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
DEFAULT_TREE = ROOT / "recovered" / "original-deployment"
DEFAULT_MANIFEST = ROOT / "docs" / "ORIGINAL-DEPLOYMENT-ARCHIVE.md"
ROW = re.compile(r"^\| `(?P<path>recovered/original-deployment/[^`]+)` \| (?P<size>\d+) \| `(?P<sha>[0-9a-f]{64})` \|$")


def sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for block in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def manifest_rows(path: Path) -> list[tuple[str, int, str]]:
    rows = []
    for line in path.read_text(encoding="utf-8").splitlines():
        match = ROW.match(line)
        if match:
            rows.append((match.group("path"), int(match.group("size")), match.group("sha")))
    if not rows:
        raise ValueError(f"no archive rows in {path}")
    return rows


def verify(tree: Path, manifest: Path, compare: Path | None, syntax: bool) -> dict[str, object]:
    checked = 0
    mismatches: list[str] = []
    rows = manifest_rows(manifest)
    prefix = "recovered/original-deployment/"
    expected = {name.removeprefix(prefix) for name, _size, _sha in rows}
    if len(expected) != len(rows):
        return {"files": len(rows), "checked": 0, "pythonFiles": 0, "mismatches": ["duplicate-manifest-entry"]}
    actual = {path.relative_to(tree).as_posix() for path in tree.rglob("*") if path.is_file()}
    extras = sorted(actual - expected)
    missing = sorted(expected - actual)
    mismatches.extend(f"extra:{name}" for name in extras)
    mismatches.extend(f"missing:{name}" for name in missing)
    for path in tree.rglob("*"):
        if path.is_symlink():
            mismatches.append(f"symlink:{path.relative_to(tree).as_posix()}")
    prefix = "recovered/original-deployment/"
    for archive_name, expected_size, expected_sha in rows:
        rel = archive_name.removeprefix(prefix)
        archived = tree / rel
        if not archived.is_file():
            mismatches.append(f"missing:{archive_name}")
            continue
        actual_size = archived.stat().st_size
        actual_sha = sha256(archived)
        if actual_size != expected_size or actual_sha != expected_sha:
            mismatches.append(f"archive:{archive_name}")
        if compare is not None:
            original = compare / rel
            if not original.is_file():
                mismatches.append(f"compare-missing:{rel}")
            elif original.stat().st_size != actual_size or sha256(original) != actual_sha:
                mismatches.append(f"compare:{rel}")
        checked += 1
    if syntax:
        for path in sorted(tree.rglob("*.py")):
            try:
                ast.parse(path.read_text(encoding="utf-8"), filename=str(path))
            except Exception as exc:  # pragma: no cover - command-line diagnostic
                mismatches.append(f"syntax:{path}:{exc}")
    return {"files": len(rows), "checked": checked, "pythonFiles": len(list(tree.rglob("*.py"))), "mismatches": mismatches}


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--tree", type=Path, default=DEFAULT_TREE)
    parser.add_argument("--manifest", type=Path, default=DEFAULT_MANIFEST)
    parser.add_argument("--compare-root", type=Path, help="deployment root containing usr/local/... paths")
    parser.add_argument("--syntax", action="store_true", help="parse every archived Python file")
    args = parser.parse_args()
    result = verify(args.tree, args.manifest, args.compare_root, args.syntax)
    print(json.dumps(result, ensure_ascii=False, sort_keys=True))
    return 1 if result["mismatches"] else 0


if __name__ == "__main__":
    raise SystemExit(main())

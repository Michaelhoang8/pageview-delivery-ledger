"""Hash the publishable tree, excluding caches, runtime state and this manifest."""

import argparse
import hashlib
import json
import os
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
MANIFEST = ROOT / "evidence/artifact-manifest.json"
IGNORED = {
    ".git",
    ".cache",
    "runtime",
    ".runtime",
    ".venv",
    ".ruff_cache",
    "node_modules",
    "__pycache__",
}


def inventory():
    result = []
    for directory, folders, files in os.walk(ROOT):
        folders[:] = sorted(folder for folder in folders if folder not in IGNORED)
        for name in sorted(files):
            path = Path(directory) / name
            if path == MANIFEST or path.suffix in {".exe", ".bolt", ".db", ".pyc"}:
                continue
            assert not path.is_symlink(), path
            size = path.stat().st_size
            assert size < 50 * 1024 * 1024, (path, size)
            hasher = hashlib.sha256()
            with path.open("rb") as stream:
                while block := stream.read(1024 * 1024):
                    hasher.update(block)
            result.append(
                {
                    "path": path.relative_to(ROOT).as_posix(),
                    "bytes": size,
                    "sha256": hasher.hexdigest(),
                }
            )
    return sorted(result, key=lambda item: item["path"])


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--write", action="store_true")
    args = parser.parse_args()
    files = inventory()
    if args.write:
        report = {
            "schema": 1,
            "created_at_utc": datetime.now(timezone.utc).isoformat(),
            "scope": "Publishable files; excludes runtime/caches and this manifest itself. No file exceeds 50 MiB.",
            "files": files,
            "file_count": len(files),
            "total_bytes": sum(item["bytes"] for item in files),
        }
        MANIFEST.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8", newline="\n")
    else:
        expected = json.loads(MANIFEST.read_text())
        assert expected["files"] == files, "publishable file inventory or content changed"
    print(
        "PASS",
        len(files),
        "publishable file hashes;",
        sum(item["bytes"] for item in files),
        "bytes",
    )


if __name__ == "__main__":
    main()

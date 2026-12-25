"""Byte-preserving coherent extracts from hash-pinned CC0 Wikimedia aggregates."""

from collections import Counter
from datetime import datetime, timedelta, timezone
import gzip
import hashlib
import json
from pathlib import Path
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
PROJECTS = {"full": {b"en", b"en.m", b"fr", b"fr.m"}, "ci": {b"fr", b"fr.m"}}
USER_AGENT = (
    "PageviewDeliveryLedger/1.0 (https://github.com/Michaelhoang8/pageview-delivery-ledger)"
)


def sha(path):
    value = hashlib.sha256()
    with path.open("rb") as stream:
        while block := stream.read(1024 * 1024):
            value.update(block)
    return value.hexdigest()


def main():
    sources = json.loads((ROOT / "data/source-lock.json").read_bytes())
    records = []
    for source in sources:
        name = source["url"].rsplit("/", 1)[-1]
        path = ROOT / ".cache/source" / name
        if not path.exists():
            path.parent.mkdir(parents=True, exist_ok=True)
            temporary = path.with_suffix(".part")
            request = urllib.request.Request(source["url"], headers={"User-Agent": USER_AGENT})
            with (
                urllib.request.urlopen(request, timeout=90) as response,
                temporary.open("wb") as output,
            ):
                while block := response.read(1024 * 1024):
                    output.write(block)
            assert sha(temporary) == source["sha256"], "publisher source hash differs"
            temporary.replace(path)
        assert sha(path) == source["sha256"], "cached source hash differs"
        end = datetime.strptime(name, "pageviews-%Y%m%d-%H%M%S.gz").replace(tzinfo=timezone.utc)
        writers, streams, paths, stats = {}, {}, {}, {}
        for scope in PROJECTS:
            destination = ROOT / "data" / scope / name
            destination.parent.mkdir(parents=True, exist_ok=True)
            paths[scope] = destination
            streams[scope] = destination.open("wb")
            writers[scope] = gzip.GzipFile(
                filename="", fileobj=streams[scope], mode="wb", compresslevel=6, mtime=0
            )
            stats[scope] = {
                "rows": 0,
                "raw_bytes": 0,
                "views": 0,
                "raw_sha256": hashlib.sha256(),
                "projects": Counter(),
                "legacy_values": Counter(),
                "invalid_utf8_titles": 0,
                "max_line_bytes": 0,
                "raw_key_order_inversions": 0,
            }
        source_rows = 0
        last = {}
        try:
            with gzip.open(path, "rb") as input_file:
                for line in input_file:
                    source_rows += 1
                    fields = line.removesuffix(b"\n").split(b" ")
                    assert len(fields) == 4 and line.endswith(b"\n"), "malformed publisher row"
                    project, title, raw_views, legacy = fields
                    if project not in PROJECTS["full"]:
                        continue
                    key = (project, title)
                    views = int(raw_views)
                    assert raw_views.isdigit() and legacy.isdigit() and views <= 2**64 - 1
                    invalid_utf8 = False
                    try:
                        title.decode("utf-8", errors="strict")
                    except UnicodeDecodeError:
                        invalid_utf8 = True
                    for scope, projects in PROJECTS.items():
                        if project not in projects:
                            continue
                        writers[scope].write(line)
                        summary = stats[scope]
                        # Publisher quoting/escaping can change byte ordering after
                        # its logical sort. Preserve bytes/order; do not re-sort.
                        summary["raw_key_order_inversions"] += scope in last and key < last[scope]
                        last[scope] = key
                        summary["rows"] += 1
                        summary["raw_bytes"] += len(line)
                        summary["views"] += views
                        summary["raw_sha256"].update(line)
                        summary["projects"][project.decode("ascii")] += 1
                        summary["legacy_values"][legacy.decode("ascii")] += 1
                        summary["invalid_utf8_titles"] += invalid_utf8
                        summary["max_line_bytes"] = max(summary["max_line_bytes"], len(line))
        finally:
            for scope in PROJECTS:
                writers[scope].close()
                streams[scope].close()
        assert source_rows == source["rows"]
        for scope, summary in stats.items():
            summary["raw_sha256"] = summary["raw_sha256"].hexdigest()
            record = {
                "scope": scope,
                "file": paths[scope].relative_to(ROOT).as_posix(),
                "compressed_sha256": sha(paths[scope]),
                "compressed_bytes": paths[scope].stat().st_size,
                "interval_start_utc": (end - timedelta(hours=1)).isoformat().replace("+00:00", "Z"),
                "interval_end_utc": end.isoformat().replace("+00:00", "Z"),
                "source_url": source["url"],
                "source_sha256": source["sha256"],
                **summary,
            }
            records.append(record)
            print(
                json.dumps(
                    {
                        key: record[key]
                        for key in [
                            "scope",
                            "file",
                            "rows",
                            "views",
                            "raw_bytes",
                            "compressed_bytes",
                            "invalid_utf8_titles",
                        ]
                    }
                ),
                flush=True,
            )
    manifest = {
        "schema_version": 1,
        "license": "CC0-1.0",
        "retrieved_on": "2026-11-29",
        "semantics": "Filename marks the END of the UTC interval. Counts are aggregate pageviews, not unique people or raw requests. Project suffix .m identifies a mobile site, not mobile devices or apps. Fourth field is retained as a legacy placeholder, not analyzed as bandwidth. Titles and all selected source line bytes are unchanged.",
        "selection": {
            scope: sorted(value.decode() for value in values) for scope, values in PROJECTS.items()
        },
        "records": records,
    }
    (ROOT / "data/manifest.json").write_text(
        json.dumps(manifest, indent=2) + "\n", encoding="utf-8", newline="\n"
    )


if __name__ == "__main__":
    main()

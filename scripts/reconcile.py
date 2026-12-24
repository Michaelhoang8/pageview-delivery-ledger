"""Independent gzip arithmetic, full delivery, database conservation and plans."""

from __future__ import annotations

import argparse
import base64
import collections
import gzip
import hashlib
import heapq
import json
import os
import platform
import statistics
import subprocess
import time
import urllib.parse
import urllib.request
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
AUTH = "Basic " + base64.b64encode(b"ledger:local-fixture-only").decode()


def request(sql, query_id=None):
    params = {
        "query": sql,
        "wait_end_of_query": "1",
        "max_threads": "2",
        "use_query_cache": "0",
        "use_query_condition_cache": "0",
        "max_execution_time": "60",
        "max_memory_usage": "1200000000",
        "log_queries": "1",
    }
    if query_id:
        params["query_id"] = query_id
    req = urllib.request.Request(
        "http://127.0.0.1:18823/?" + urllib.parse.urlencode(params),
        data=b"",
        headers={"Authorization": AUTH},
    )
    return urllib.request.urlopen(req, timeout=90)


def query(sql, query_id=None):
    with request(sql, query_id) as response:
        return response.read()


def records(sql):
    return [json.loads(line) for line in query(sql + " FORMAT JSONEachRow").splitlines()]


def source_scan(item):
    path = ROOT / item["file"]
    assert hashlib.sha256(path.read_bytes()).hexdigest() == item["compressed_sha256"]
    raw_hash = hashlib.sha256()
    rows = raw_bytes = views = 0
    projects = collections.defaultdict(lambda: {"rows": 0, "views": 0})
    top = []
    special = {}
    with gzip.open(path, "rb") as source:
        for line in source:
            assert line.endswith(b"\n")
            project, title, count, legacy = line[:-1].split(b" ")
            assert project.decode() in {"en", "en.m", "fr", "fr.m"}
            assert count.isdigit() and legacy.isdigit()
            value = int(count)
            assert 0 <= value < 2**64
            raw_hash.update(line)
            rows += 1
            raw_bytes += len(line)
            views += value
            bucket = projects[project.decode()]
            bucket["rows"] += 1
            bucket["views"] += value
            candidate = (value, project, title)
            if len(top) < 12:
                heapq.heappush(top, candidate)
            elif candidate > top[0]:
                heapq.heapreplace(top, candidate)
            if b'"' in title and "quoted" not in special:
                special["quoted"] = (project, title)
            if any(byte > 127 for byte in title) and "unicode" not in special:
                special["unicode"] = (project, title)
    assert (rows, raw_bytes, views, raw_hash.hexdigest()) == (
        item["rows"],
        item["raw_bytes"],
        item["views"],
        item["raw_sha256"],
    )
    return (
        {
            "rows": rows,
            "raw_bytes": raw_bytes,
            "views": str(views),
            "raw_sha256": raw_hash.hexdigest(),
            "projects": dict(projects),
        },
        top,
        special,
    )


def deliver(binary, state, db, item, key):
    command = [
        str(binary),
        "-mode",
        "deliver",
        "-state",
        str(state),
        "-database",
        db,
        "-file",
        item["file"],
        "-key",
        key,
        "-end",
        item["interval_end_utc"],
    ]
    start = time.perf_counter()
    result = subprocess.run(command, cwd=ROOT, capture_output=True, text=True, timeout=120)
    assert result.returncode == 0, result.stderr
    return json.loads(result.stdout), round((time.perf_counter() - start) * 1000, 3)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--scope", choices=["full", "ci"], default="full")
    parser.add_argument(
        "--binary", default="runtime/ledger.exe" if os.name == "nt" else "runtime/ledger"
    )
    parser.add_argument("--restart-container", action="store_true")
    args = parser.parse_args()
    manifest = json.loads((ROOT / "data/manifest.json").read_text())
    sources = [item for item in manifest["records"] if item["scope"] == args.scope]
    stamp = str(time.time_ns())
    db = "ledger_" + args.scope + "_" + stamp
    state = ROOT / "runtime" / (db + ".bolt")
    binary = (ROOT / args.binary).resolve()
    runs = []
    selected = set()
    for index, item in enumerate(sources):
        oracle, top, special = source_scan(item)
        selected.update((project, title) for _, project, title in sorted(top)[-2:])
        selected.update(special.values())
        result, elapsed = deliver(binary, state, db, item, f"{args.scope}-hour-{index:02}")
        receipt = result["delivery"]["receipt"]
        assert receipt["raw_sha256"] == oracle["raw_sha256"] and receipt["rows"] == oracle["rows"]
        assert receipt["views"] == oracle["views"]
        runs.append(
            {
                "source": item["file"],
                "interval_end_utc": item["interval_end_utc"],
                "oracle": oracle,
                "receipt": receipt,
                "delivery_wall_ms": elapsed,
            }
        )
        print("PASS delivered", item["file"], oracle["rows"], flush=True)
    restart = None
    if args.restart_container:
        docker = "docker"
        subprocess.run(
            [docker, "compose", "kill", "-s", "KILL", "clickhouse"],
            cwd=ROOT,
            check=True,
            capture_output=True,
        )
        subprocess.run(
            [docker, "compose", "up", "-d", "clickhouse"], cwd=ROOT, check=True, capture_output=True
        )
        deadline = time.monotonic() + 90
        while True:
            try:
                query("SELECT 1")
                break
            except Exception:
                assert time.monotonic() < deadline
                time.sleep(0.25)
        replays = []
        for index, item in enumerate(sources):
            result, _ = deliver(binary, state, db, item, f"{args.scope}-hour-{index:02}")
            assert result["replayed"] and result["delivery"]["receipt"] == runs[index]["receipt"]
            replays.append(result["delivery"]["receipt"])
        restart = {
            "signal": "SIGKILL",
            "owned_service": "clickhouse",
            "same_volume": True,
            "original_receipts_replayed_after_restart": replays,
        }
    for run in runs:
        end = run["interval_end_utc"].replace("T", " ").rstrip("Z")
        raw_hash = hashlib.sha256()
        raw_bytes = 0
        with request(
            f"SELECT raw_line FROM {db}.pageviews WHERE interval_end=toDateTime('{end}','UTC') ORDER BY source_ordinal FORMAT RawBLOB"
        ) as response:
            while block := response.read(1024 * 1024):
                raw_hash.update(block)
                raw_bytes += len(block)
        assert (raw_hash.hexdigest(), raw_bytes) == (
            run["oracle"]["raw_sha256"],
            run["oracle"]["raw_bytes"],
        )
        grouped = records(
            f"SELECT project,toString(count()) AS rows,toString(sum(toUInt128(views))) AS views FROM {db}.pageviews WHERE interval_end=toDateTime('{end}','UTC') GROUP BY project ORDER BY project"
        )
        assert {
            row["project"]: {"rows": int(row["rows"]), "views": int(row["views"])}
            for row in grouped
        } == run["oracle"]["projects"]
        run["database_roundtrip"] = {
            "raw_sha256": raw_hash.hexdigest(),
            "raw_bytes": raw_bytes,
            "projects": grouped,
        }
    # A second independent pass computes exact byte-key answers across hours.
    selected.add((b"fr", b"__ledger_absent_fixture__"))
    expectations = {key: [] for key in selected}
    for item in sources:
        with gzip.open(ROOT / item["file"], "rb") as source:
            for line in source:
                project, title, value, _ = line[:-1].split(b" ")
                if (project, title) in selected:
                    expectations[(project, title)].append(
                        {
                            "interval_end": item["interval_end_utc"].replace("T", " ").rstrip("Z"),
                            "views": str(int(value)),
                        }
                    )
    query(
        f"CREATE TABLE {db}.ordinal_baseline AS {db}.pageviews ENGINE=MergeTree PARTITION BY toYYYYMMDDhhmmss(interval_end) ORDER BY source_ordinal SETTINGS index_granularity=8192"
    )
    query(f"INSERT INTO {db}.ordinal_baseline SELECT * FROM {db}.pageviews")
    cases = []
    for number, ((project, title), expected) in enumerate(sorted(expectations.items())):
        predicate = f"project='{project.decode()}' AND page_title_token=unhex('{title.hex()}')"
        template = (
            "SELECT toString(interval_end) AS interval_end,toString(views) AS views FROM {table} WHERE "
            + predicate
            + " ORDER BY interval_end FORMAT JSONEachRow"
        )
        case = {
            "project": project.decode(),
            "title_token_hex": title.hex(),
            "title_display": title.decode("utf-8", errors="backslashreplace"),
            "expected": expected,
            "measurements": {},
        }
        for table in ("pageviews", "ordinal_baseline"):
            raw = query(template.format(table=db + "." + table))
            assert [json.loads(line) for line in raw.splitlines()] == expected
            case["measurements"][table] = {
                "query_ids": [],
                "wall_ms": [],
                "explain_indexes": query(
                    "EXPLAIN indexes=1 "
                    + template.format(table=db + "." + table).removesuffix(" FORMAT JSONEachRow")
                ).decode(),
            }
        # Alternate order to reduce systematic ordering bias. This is a warm,
        # single local host comparison; cache state is not controlled as cold.
        for repeat in range(7):
            order = (
                ("pageviews", "ordinal_baseline")
                if repeat % 2 == 0
                else ("ordinal_baseline", "pageviews")
            )
            for table in order:
                identifier = f"ledger-{stamp}-{number}-{repeat}-{table}"
                start = time.perf_counter()
                actual = query(template.format(table=db + "." + table), identifier)
                elapsed = (time.perf_counter() - start) * 1000
                assert [json.loads(line) for line in actual.splitlines()] == expected
                case["measurements"][table]["query_ids"].append(identifier)
                case["measurements"][table]["wall_ms"].append(round(elapsed, 4))
        cases.append(case)
    query("SYSTEM FLUSH LOGS")
    logged = records(
        "SELECT query_id,query_duration_ms,toString(read_rows) AS read_rows,toString(read_bytes) AS read_bytes,toString(memory_usage) AS memory_usage FROM system.query_log WHERE type='QueryFinish' "
        + f"AND startsWith(query_id,'ledger-{stamp}-') ORDER BY query_id"
    )
    logs = {item["query_id"]: item for item in logged}
    for case in cases:
        for measurement in case["measurements"].values():
            measurement["query_log"] = [logs[key] for key in measurement["query_ids"]]
            measurement["median_wall_ms"] = round(statistics.median(measurement["wall_ms"]), 4)
    snapshot = subprocess.run(
        [str(binary), "-mode", "snapshot", "-state", str(state)],
        capture_output=True,
        text=True,
        check=True,
    )
    report = {
        "schema": 1,
        "executed_at_utc": datetime.now(timezone.utc).isoformat(),
        "scope": args.scope,
        "database": db,
        "state_path": state.relative_to(ROOT).as_posix(),
        "platform": platform.platform(),
        "clickhouse_version": query("SELECT version() FORMAT TabSeparated").decode().strip(),
        "source_manifest_sha256": hashlib.sha256(
            (ROOT / "data/manifest.json").read_bytes()
        ).hexdigest(),
        "rows": sum(run["oracle"]["rows"] for run in runs),
        "views": str(sum(int(run["oracle"]["views"]) for run in runs)),
        "hours": runs,
        "container_restart": restart,
        "ledger": json.loads(snapshot.stdout),
        "query_scope": "Identical key queries over identical rows; warm local runs, one warmup and seven alternating repetitions per layout. Query result cache and query condition cache explicitly disabled to isolate the sorting-key effect. Filesystem/mark caches remain warm; no production throughput or cold-cache claim.",
        "query_cases": cases,
        "measured_queries": len(logged),
    }
    (ROOT / "evidence").mkdir(exist_ok=True)
    (ROOT / "evidence" / (args.scope + "-reconciliation.json")).write_text(
        json.dumps(report, indent=2) + "\n", encoding="utf-8", newline="\n"
    )
    print("PASS independent rows", report["rows"], "measured queries", len(logged), flush=True)


if __name__ == "__main__":
    main()

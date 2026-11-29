"""Offline source hashes and evidence invariants; no Go application imports."""

from __future__ import annotations

import collections
import gzip
import hashlib
import json
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def check_source(record):
    path = ROOT / record["file"]
    assert hashlib.sha256(path.read_bytes()).hexdigest() == record["compressed_sha256"]
    hasher = hashlib.sha256()
    rows = raw_bytes = views = 0
    projects = collections.Counter()
    with gzip.open(path, "rb") as source:
        for line in source:
            assert line.endswith(b"\n")
            project, title, count, legacy = line[:-1].split(b" ")
            assert title and project.decode() in {"en", "en.m", "fr", "fr.m"}
            assert count.isdigit() and legacy.isdigit()
            assert int(count) < 2**64 and int(legacy) < 2**64
            hasher.update(line)
            rows += 1
            raw_bytes += len(line)
            views += int(count)
            projects[project.decode()] += 1
    assert (rows, raw_bytes, views, hasher.hexdigest(), dict(projects)) == (
        record["rows"],
        record["raw_bytes"],
        record["views"],
        record["raw_sha256"],
        record["projects"],
    )
    return rows


def validate_publications(report, manifest):
    sources = [item for item in manifest["records"] if item["scope"] == report["scope"]]
    assert len(sources) == len(report["hours"]) == 3
    assert report["rows"] == sum(item["rows"] for item in sources)
    assert report["views"] == str(sum(item["views"] for item in sources))
    for source, hour in zip(sources, report["hours"], strict=True):
        receipt = hour["receipt"]
        assert (
            hour["source"] == source["file"]
            and hour["interval_end_utc"] == source["interval_end_utc"]
        )
        assert receipt["rows"] == source["rows"] and receipt["views"] == str(source["views"])
        assert (
            receipt["raw_sha256"] == source["raw_sha256"]
            and receipt["compressed_sha256"] == source["compressed_sha256"]
        )
        assert (
            receipt["revision"] == 1
            and hour["database_roundtrip"]["raw_sha256"] == source["raw_sha256"]
        )
        assert hour["database_roundtrip"]["raw_bytes"] == source["raw_bytes"]
        assert hour["oracle"]["raw_sha256"] == source["raw_sha256"]
        grouped = hour["database_roundtrip"]["projects"]
        assert sum(int(row["views"]) for row in grouped) == source["views"]
        assert {row["project"]: int(row["rows"]) for row in grouped} == source["projects"]
    ledger = report["ledger"]
    assert (
        len(ledger["deliveries"]) == len(ledger["partitions"]) == 3 and len(ledger["audit"]) == 18
    )
    assert [d["receipt"] for d in ledger["deliveries"]] == [h["receipt"] for h in report["hours"]]
    assert all(d["state"] == "acknowledged" for d in ledger["deliveries"])
    expected_queries = 0
    for case in report["query_cases"]:
        assert set(case["measurements"]) == {"pageviews", "ordinal_baseline"}
        for measurement in case["measurements"].values():
            assert (
                len(measurement["query_ids"])
                == len(measurement["query_log"])
                == len(measurement["wall_ms"])
                == 7
            )
            assert [item["query_id"] for item in measurement["query_log"]] == measurement[
                "query_ids"
            ]
            assert len(set(measurement["query_ids"])) == 7
            assert "PrimaryKey" in measurement["explain_indexes"]
            expected_queries += 7
    assert report["measured_queries"] == expected_queries


def validate_failures(report):
    assert report["passed"] == len(report["checks"]) == 16
    checks = {check["case"]: check for check in report["checks"]}
    assert len(checks) == 16
    phases = {
        "after_admission",
        "after_stage",
        "after_validation",
        "before_publish",
        "after_publish",
        "after_ledger_publish",
        "after_ack",
    }
    for phase in phases:
        case = checks["process_kill_" + phase]
        assert case["os_file_lock_rejected_second_process"] is True
        assert case["partition"]["raw_sha256"] == report["source_fixture"]["raw_sha256"]
        assert case["receipt"]["raw_sha256"] == report["source_fixture"]["raw_sha256"]
        assert case["receipt"]["rows"] == 2000
        assert case["audit"][-1]["to"] == "acknowledged"
    assert checks["process_kill_after_ack"]["server_startup_gc"] == {
        "orphan_stage_before_serve": 1,
        "orphan_stage_after_serve_startup": 0,
    }
    for mode in ("before_publish", "lost_publish_response", "truncated_insert"):
        case = checks[mode]
        assert case["failed_state"] == "retryable" and len(case["network"]) == 1
        assert case["network"][0]["fault"] == mode
        assert case["target_after_recovery"]["raw_sha256"] == report["source_fixture"]["raw_sha256"]
    lost = checks["lost_publish_response"]
    assert lost["network"][0]["forwarded"] is True and lost["network"][0]["origin_status"] == 200
    assert lost["target_before_recovery"]["rows"] == 2000
    assert checks["before_publish"]["network"][0]["forwarded"] is False
    assert checks["before_publish"]["target_before_recovery"]["rows"] == 0
    for case in (
        "network_lost_publish_response",
        "after_publish",
        "after_ledger_publish",
        "after_ack",
    ):
        assert checks["single_actual_publication_" + case]["successful_replace_queries"] == 1
    correction = checks["atomic_equal_row_count_correction"]
    old, new = correction["original_receipt"], correction["correction"]
    assert old["rows"] == new["rows"] == 2000
    assert old["raw_sha256"] != new["raw_sha256"] and int(new["views"]) == int(old["views"]) + 1
    observed = collections.Counter(sample["raw_sha256"] for sample in correction["samples"])
    assert set(observed) == {old["raw_sha256"], new["raw_sha256"]}
    assert dict(observed) == correction["observed_fingerprints"]
    for sample in correction["samples"]:
        receipt = old if sample["raw_sha256"] == old["raw_sha256"] else new
        assert sample["rows"] == receipt["rows"] and sample["views"] == receipt["views"]
    assert correction["old_replay_preserved_new_revision"] is True
    assert checks["external_column_mutation_fails_closed"]["error"] == "target_partition_drift"


def main():
    manifest = json.loads((ROOT / "data/manifest.json").read_text())
    rows = sum(check_source(record) for record in manifest["records"])
    for scope in ("full", "ci"):
        path = ROOT / "evidence" / (scope + "-reconciliation.json")
        if path.exists():
            validate_publications(json.loads(path.read_text()), manifest)
    validate_failures(json.loads((ROOT / "evidence/failure-qualification.json").read_text()))
    print(
        f"PASS {rows:,} committed extract rows independently hashed and counted; retained invariants valid"
    )


if __name__ == "__main__":
    main()

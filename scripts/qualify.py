"""Actual process and HTTP failure qualification against the owned ClickHouse.

No Go parser or state-machine helper is imported. Small fixtures retain the first
2,000 publisher rows; the equal-size correction deliberately changes one count
and is labeled a controlled test mutation, never a publisher correction.
"""

from __future__ import annotations

import argparse
import base64
import collections
import gzip
import hashlib
import http.client
import http.server
import json
import os
import socket
import subprocess
import threading
import time
import urllib.parse
import urllib.request
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
ORIGIN = "http://127.0.0.1:18823"
AUTH = "Basic " + base64.b64encode(b"ledger:local-fixture-only").decode()
END = "2026-11-28T00:00:00Z"


def query(sql: str, *, query_id: str | None = None) -> bytes:
    params = {"query": sql, "wait_end_of_query": "1", "max_threads": "2"}
    if query_id:
        params["query_id"] = query_id
    request = urllib.request.Request(
        ORIGIN + "/?" + urllib.parse.urlencode(params),
        data=b"",
        headers={"Authorization": AUTH},
    )
    with urllib.request.urlopen(request, timeout=60) as response:
        return response.read()


def digest(raw: bytes) -> str:
    return hashlib.sha256(raw).hexdigest()


def partition(db: str) -> dict:
    # One SELECT takes one table-part snapshot, including source order and bytes.
    raw = query(f"SELECT raw_line FROM {db}.pageviews ORDER BY source_ordinal FORMAT RawBLOB")
    views = sum(int(line.split(b" ")[2]) for line in raw.splitlines())
    return {"raw_sha256": digest(raw), "rows": raw.count(b"\n"), "views": str(views)}


class FaultProxy(http.server.ThreadingHTTPServer):
    daemon_threads = True

    def __init__(self, mode: str):
        super().__init__(("127.0.0.1", 18824), ProxyHandler)
        self.mode = mode
        self.events: list[dict] = []
        self.lock = threading.Lock()


class ProxyHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def read_body(self) -> bytes:
        if self.headers.get("Transfer-Encoding", "").lower() == "chunked":
            pieces = []
            size_total = 0
            while True:
                size = int(self.rfile.readline(100).split(b";", 1)[0], 16)
                if not size:
                    self.rfile.readline(100)
                    return b"".join(pieces)
                size_total += size
                if size_total > 16 * 1024 * 1024:
                    raise ValueError("qualification body bound")
                pieces.append(self.rfile.read(size))
                assert self.rfile.read(2) == b"\r\n"
        return self.rfile.read(int(self.headers.get("Content-Length", "0")))

    def do_POST(self):
        body = self.read_body()
        sql = urllib.parse.parse_qs(urllib.parse.urlsplit(self.path).query)["query"][0]
        with self.server.lock:
            matches = (
                self.server.mode in {"before_publish", "lost_publish_response"}
                and " REPLACE PARTITION " in sql
            ) or (self.server.mode == "truncated_insert" and sql.startswith("INSERT INTO"))
            mode = self.server.mode if matches else "forward"
            if matches:
                self.server.mode = "forward"  # A single deterministic network fault.
        if mode == "before_publish":
            self.server.events.append({"fault": mode, "forwarded": False})
            self.send_error(503, "controlled local qualification fault")
            return
        transmitted = body[: len(body) // 2 + 3] if mode == "truncated_insert" else body
        conn = http.client.HTTPConnection("127.0.0.1", 18823, timeout=60)
        conn.request("POST", self.path, transmitted, {"Authorization": AUTH})
        response = conn.getresponse()
        raw = response.read()
        status = response.status
        conn.close()
        if mode != "forward":
            self.server.events.append(
                {
                    "fault": mode,
                    "forwarded": True,
                    "origin_status": status,
                    "original_body_bytes": len(body),
                    "transmitted_body_bytes": len(transmitted),
                }
            )
        if mode == "lost_publish_response":
            assert status == 200, "fault must follow actual successful publication"
            self.connection.shutdown(socket.SHUT_RDWR)
            self.connection.close()
            return
        self.send_response(status)
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)


class Qualification:
    def __init__(self, binary: Path, run: Path):
        self.binary = binary
        self.run = run
        self.checks: list[dict] = []
        self.prefix = "q" + str(time.time_ns())
        self.fixture = run / "publisher-2000.gz"
        with gzip.open(ROOT / "data/ci/pageviews-20261128-000000.gz", "rb") as source:
            self.raw = b"".join(next(source) for _ in range(2000))
        self.fixture.write_bytes(gzip.compress(self.raw, mtime=0))
        rows = self.raw.splitlines(keepends=True)
        fields = rows[0].rstrip(b"\n").split(b" ")
        fields[2] = str(int(fields[2]) + 1).encode()
        rows[0] = b" ".join(fields) + b"\n"
        self.corrected_raw = b"".join(rows)
        self.corrected = run / "controlled-count-correction.gz"
        self.corrected.write_bytes(gzip.compress(self.corrected_raw, mtime=0))

    def command(self, case: str, mode: str, *extra: str, proxy: bool = False) -> list[str]:
        return [
            str(self.binary),
            "-mode",
            mode,
            "-state",
            str(self.run / f"{case}.bolt"),
            "-database",
            self.prefix + "_" + case,
            "-clickhouse",
            "http://127.0.0.1:18824" if proxy else ORIGIN,
            *extra,
        ]

    def execute(self, case: str, mode: str, *extra: str, expected: int = 0, proxy=False) -> dict:
        result = subprocess.run(
            self.command(case, mode, *extra, proxy=proxy),
            capture_output=True,
            timeout=100,
            text=True,
        )
        assert result.returncode == expected, (case, result.returncode, result.stderr)
        output = json.loads(result.stdout) if result.stdout.strip() else {}
        if result.stderr.strip():
            output["error"] = json.loads(result.stderr)["error"]
        return output

    def args(self, key="batch-original", revision=0, file=None) -> list[str]:
        return [
            "-file",
            str(file or self.fixture),
            "-key",
            key,
            "-end",
            END,
            "-expected-revision",
            str(revision),
        ]

    def verify(self, case: str, raw: bytes | None = None):
        expected = self.raw if raw is None else raw
        actual = partition(self.prefix + "_" + case)
        assert actual["raw_sha256"] == digest(expected), (case, actual)
        assert actual["rows"] == 2000
        return actual

    def crash(self, phase: str):
        marker = self.run / (phase + ".json")
        command = self.command(
            phase, "deliver", *self.args(), "-pause-at", phase, "-marker", str(marker)
        )
        process = subprocess.Popen(command, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        try:
            deadline = time.monotonic() + 70
            while not marker.exists():
                assert process.poll() is None, process.communicate()
                assert time.monotonic() < deadline, phase
                time.sleep(0.025)
            checkpoint = json.loads(marker.read_text())
            assert checkpoint["pid"] == process.pid
            # Demonstrate held bbolt OS lock in a genuinely separate process.
            blocked = self.execute(phase, "snapshot", expected=1)
            assert blocked["error"] == "dependency_error"
            process.kill()
            process.communicate(timeout=10)
        finally:
            if process.poll() is None:
                process.kill()
                process.communicate(timeout=10)
        startup_gc = None
        if phase == "after_ack":
            stage = checkpoint["delivery"]["stage_table"]
            db = self.prefix + "_" + phase
            sql = f"SELECT count() FROM system.tables WHERE database='{db}' AND name='{stage}' FORMAT TabSeparated"
            assert int(query(sql)) == 1
            server = subprocess.Popen(
                self.command(phase, "serve", "-listen", "127.0.0.1:8859"),
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
            )
            try:
                deadline = time.monotonic() + 20
                while int(query(sql)) != 0:
                    assert server.poll() is None and time.monotonic() < deadline
                    time.sleep(0.025)
                startup_gc = {"orphan_stage_before_serve": 1, "orphan_stage_after_serve_startup": 0}
            finally:
                server.kill()
                server.communicate(timeout=10)
        recovered = self.execute(phase, "recover")
        snapshot = self.execute(phase, "snapshot")
        delivery = snapshot["deliveries"][0]
        assert delivery["state"] == "acknowledged"
        replay = self.execute(phase, "deliver", *self.args())
        assert replay["replayed"] and replay["delivery"]["receipt"] == delivery["receipt"]
        self.checks.append(
            {
                "case": "process_kill_" + phase,
                "checkpoint_state": checkpoint["delivery"]["state"],
                "os_file_lock_rejected_second_process": True,
                "recovered": recovered,
                "partition": self.verify(phase),
                "receipt": delivery["receipt"],
                "audit": snapshot["audit"],
                "server_startup_gc": startup_gc,
            }
        )

    def network(self, mode: str):
        case = "network_" + mode
        proxy = FaultProxy(mode)
        thread = threading.Thread(target=proxy.serve_forever, daemon=True)
        thread.start()
        try:
            failed = self.execute(case, "deliver", *self.args(), expected=1, proxy=True)
            assert len(proxy.events) == 1
            before = partition(self.prefix + "_" + case)
            expected_rows = 2000 if mode == "lost_publish_response" else 0
            assert before["rows"] == expected_rows
            self.execute(case, "recover")
            snapshot = self.execute(case, "snapshot")
            receipt = snapshot["deliveries"][0]["receipt"]
            self.checks.append(
                {
                    "case": mode,
                    "network": proxy.events,
                    "failed_state": failed["delivery"]["state"],
                    "target_before_recovery": before,
                    "target_after_recovery": self.verify(case),
                    "receipt": receipt,
                    "audit": snapshot["audit"],
                }
            )
        finally:
            proxy.shutdown()
            proxy.server_close()
            thread.join(timeout=5)

    def atomic_reader(self):
        case = "atomic_reader"
        original = self.execute(case, "deliver", *self.args())["delivery"]
        samples: list[dict] = []
        errors: list[str] = []
        stop = threading.Event()

        def read():
            while not stop.is_set():
                try:
                    samples.append(
                        {
                            "elapsed_ms": round((time.monotonic() - start) * 1000, 3),
                            **partition(self.prefix + "_" + case),
                        }
                    )
                except Exception as error:
                    errors.append(type(error).__name__)
                    return

        start = time.monotonic()
        thread = threading.Thread(target=read, daemon=True)
        thread.start()
        try:
            time.sleep(0.15)
            correction = self.execute(
                case, "deliver", *self.args("batch-correction", 1, self.corrected)
            )
            time.sleep(0.15)
        finally:
            stop.set()
            thread.join(timeout=65)
        observed = collections.Counter(sample["raw_sha256"] for sample in samples)
        assert not errors and not thread.is_alive()
        assert set(observed) == {digest(self.raw), digest(self.corrected_raw)}, observed
        assert all(sample["rows"] == 2000 for sample in samples)
        replay = self.execute(case, "deliver", *self.args())
        assert replay["delivery"]["receipt"] == original["receipt"]
        self.verify(case, self.corrected_raw)
        conflict = self.execute(case, "deliver", *self.args(file=self.corrected), expected=1)
        stale = self.execute(case, "deliver", *self.args("stale-correction", 0), expected=1)
        assert (
            conflict["error"] == "delivery_key_conflict"
            and stale["error"] == "partition_revision_conflict"
        )
        self.checks.append(
            {
                "case": "atomic_equal_row_count_correction",
                "fixture": "controlled first-row count +1",
                "original_receipt": original["receipt"],
                "correction": correction["delivery"]["receipt"],
                "observed_fingerprints": dict(observed),
                "samples": samples,
                "old_replay_preserved_new_revision": True,
                "changed_key_error": conflict["error"],
                "stale_revision_error": stale["error"],
            }
        )

    def drift(self):
        case = "external_drift"
        self.execute(case, "deliver", *self.args())
        db = self.prefix + "_" + case
        query(
            f"ALTER TABLE {db}.pageviews UPDATE views=views+1 WHERE source_ordinal=1 SETTINGS mutations_sync=2"
        )
        failed = self.execute(
            case, "deliver", *self.args("drift-correction", 1, self.corrected), expected=1
        )
        assert failed["error"] == "target_partition_drift"
        actual = json.loads(
            query(f"SELECT toString(sum(views)) AS views FROM {db}.pageviews FORMAT JSONEachRow")
        )
        assert (
            int(actual["views"])
            == sum(int(row.split(b" ")[2]) for row in self.raw.splitlines()) + 1
        )
        self.checks.append(
            {
                "case": "external_column_mutation_fails_closed",
                "error": failed["error"],
                "raw_hash_still_source": self.verify(case)["raw_sha256"],
                "mutated_column_sum_unchanged_by_rejected_delivery": actual["views"],
            }
        )


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument(
        "--binary", default="runtime/ledger.exe" if os.name == "nt" else "runtime/ledger"
    )
    parser.add_argument("--report", default="evidence/failure-qualification.json")
    args = parser.parse_args()
    run = ROOT / "runtime" / ("qualification-" + str(time.time_ns()))
    run.mkdir(parents=True)
    q = Qualification((ROOT / args.binary).resolve(), run)
    for phase in (
        "after_admission",
        "after_stage",
        "after_validation",
        "before_publish",
        "after_publish",
        "after_ledger_publish",
        "after_ack",
    ):
        q.crash(phase)
        print("PASS process kill", phase, flush=True)
    for mode in ("before_publish", "lost_publish_response", "truncated_insert"):
        q.network(mode)
        print("PASS network", mode, flush=True)
    q.atomic_reader()
    q.drift()
    query("SYSTEM FLUSH LOGS")
    # Count actual successful publications: a recovered lost response must not
    # republish. Query logs are engine evidence, independent of bbolt audit text.
    for case in (
        "network_lost_publish_response",
        "after_publish",
        "after_ledger_publish",
        "after_ack",
    ):
        count = int(
            query(
                "SELECT count() FROM system.query_log WHERE type='QueryFinish' "
                f"AND startsWith(query,'ALTER TABLE {q.prefix}_{case}.pageviews REPLACE PARTITION') FORMAT TabSeparated"
            )
        )
        assert count == 1, (case, count)
        q.checks.append(
            {"case": "single_actual_publication_" + case, "successful_replace_queries": count}
        )
    report = {
        "schema": 1,
        "executed_at_utc": datetime.now(timezone.utc).isoformat(),
        "clickhouse_version": query("SELECT version() FORMAT TabSeparated").decode().strip(),
        "source_fixture": {
            "selection": "first 2000 rows of committed CI hour 00 extract",
            "raw_sha256": digest(q.raw),
            "rows": 2000,
        },
        "scope": "Actual local processes, ClickHouse and loopback HTTP; controlled faults, no distributed consensus or power-loss claim.",
        "checks": q.checks,
        "passed": len(q.checks),
    }
    path = ROOT / args.report
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8", newline="\n")
    print(f"PASS {len(q.checks)} actual failure/recovery checks")


if __name__ == "__main__":
    main()

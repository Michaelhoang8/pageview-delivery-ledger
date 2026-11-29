"""Real HTTP admission and restart checks against an isolated owned database."""

from __future__ import annotations

import argparse
import concurrent.futures
import gzip
import hashlib
import json
import os
import socket
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
BASE = "http://127.0.0.1:8858"


def call(path, *, method="GET", payload=None, headers=None, expected=200):
    request = urllib.request.Request(
        BASE + path, data=payload, method=method, headers=headers or {}
    )
    try:
        response = urllib.request.urlopen(request, timeout=40)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        raw = response.read()
        assert response.status == expected, (path, response.status, raw[:200])
        return json.loads(raw)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument(
        "--binary", default="runtime/ledger.exe" if os.name == "nt" else "runtime/ledger"
    )
    args = parser.parse_args()
    stamp = str(time.time_ns())
    run = ROOT / "runtime" / ("http-" + stamp)
    run.mkdir(parents=True)
    binary = (ROOT / args.binary).resolve()
    command = [
        str(binary),
        "-mode",
        "serve",
        "-state",
        str(run / "ledger.bolt"),
        "-database",
        "http_" + stamp,
        "-listen",
        "127.0.0.1:8858",
    ]
    checks = []
    processes = []

    def start():
        output = (run / f"server-{len(processes)}.log").open("wb")
        process = subprocess.Popen(command, cwd=ROOT, stdout=output, stderr=output)
        output.close()
        processes.append(process)
        deadline = time.monotonic() + 20
        while True:
            assert process.poll() is None
            try:
                return process, call("/api/state")
            except (OSError, urllib.error.URLError):
                assert time.monotonic() < deadline
                time.sleep(0.05)

    def wait_terminal(key):
        deadline = time.monotonic() + 30
        while True:
            state = call("/api/state")
            matches = [d for d in state["deliveries"] if d["key"] == key]
            if matches and matches[0]["state"] in {"acknowledged", "rejected"}:
                return matches[0], state
            assert time.monotonic() < deadline, key
            time.sleep(0.05)

    try:
        process, initial = start()
        token = initial["token"]
        for name, headers in [
            ("cross_origin", {"Origin": "https://attacker.invalid"}),
            ("cross_site", {"Sec-Fetch-Site": "cross-site"}),
            ("dns_rebinding_host", {"Host": "attacker.invalid:8858"}),
        ]:
            assert call("/api/state", headers=headers, expected=403)["error"] == "origin_rejected"
            checks.append({"case": name, "status": 403})
        assert (
            call("/api/deliver", method="POST", payload=b"", expected=403)["error"]
            == "csrf_rejected"
        )
        checks.append({"case": "csrf_missing", "status": 403})
        for path, method, status in [
            ("/api/state", "DELETE", 405),
            ("/api/state?x=1", "GET", 400),
            ("/api/evidence/../../runtime/private", "GET", 404),
            ("/api/retry/unknown", "POST", 404),
        ]:
            call(path, method=method, headers={"X-Ledger-Token": token}, expected=status)
            checks.append({"case": method + " " + path, "status": status})
        with gzip.open(ROOT / "data/ci/pageviews-20261128-000000.gz", "rb") as source:
            raw = b"".join(next(source) for _ in range(2000))
        payload = gzip.compress(raw, mtime=0)
        headers = {
            "Content-Type": "application/gzip",
            "X-Ledger-Token": token,
            "X-Delivery-Key": "http-original",
            "X-Interval-End": "2026-11-28T00:00:00Z",
            "X-Expected-Revision": "0",
        }
        admitted = call(
            "/api/deliver", method="POST", payload=payload, headers=headers, expected=202
        )
        assert admitted["delivery"]["compressed_sha256"] == hashlib.sha256(payload).hexdigest()
        done, state = wait_terminal("http-original")
        assert done["state"] == "acknowledged" and state["usage"]["spool_bytes"] == 0
        assert done["receipt"]["raw_sha256"] == hashlib.sha256(raw).hexdigest()
        checks.append({"case": "actual_http_publish_and_spool_release", "receipt": done["receipt"]})

        def replay(_):
            req = urllib.request.Request(
                BASE + "/api/deliver", data=payload, headers=headers, method="POST"
            )
            try:
                response = urllib.request.urlopen(req, timeout=40)
            except urllib.error.HTTPError as error:
                response = error
            with response:
                value = json.loads(response.read())
                assert response.status in {202, 429}
                if response.status == 202:
                    assert value["replayed"] and value["delivery"]["receipt"] == done["receipt"]
                else:
                    assert value["error"] == "upload_backpressure"
                return response.status

        with concurrent.futures.ThreadPoolExecutor(max_workers=12) as pool:
            statuses = list(pool.map(replay, range(12)))
        assert 202 in statuses and len(call("/api/state")["deliveries"]) == 1
        checks.append(
            {"case": "12_concurrent_replays", "statuses": statuses, "one_durable_identity": True}
        )
        changed = gzip.compress(raw + b"fr Controlled_extra_row 1 0\n", mtime=0)
        assert (
            call("/api/deliver", method="POST", payload=changed, headers=headers, expected=409)[
                "error"
            ]
            == "delivery_key_conflict"
        )
        checks.append({"case": "changed_content_conflict", "status": 409})
        call(
            "/api/retry/http-original",
            method="POST",
            headers={"X-Ledger-Token": token},
            expected=409,
        )
        checks.append({"case": "terminal_retry_rejected", "status": 409})
        bad_headers = {
            **headers,
            "X-Delivery-Key": "malformed-input",
            "X-Interval-End": "2026-11-28T02:00:00Z",
        }
        call("/api/deliver", method="POST", payload=b"not gzip", headers=bad_headers, expected=202)
        rejected, _ = wait_terminal("malformed-input")
        assert rejected["state"] == "rejected" and "receipt" not in rejected
        checks.append(
            {"case": "malformed_admitted_then_rejected_without_receipt", "error": rejected["error"]}
        )
        call(
            "/api/deliver",
            method="POST",
            payload=b"x" * (24 * 1024 * 1024 + 1),
            headers=bad_headers,
            expected=413,
        )
        checks.append({"case": "bounded_upload_body", "status": 413})
        project, title, count, _ = raw.splitlines()[0].split(b" ")
        params = {
            "project": project.decode(),
            "title_hex": title.hex(),
            "from": "2026-11-27T23:00:00Z",
            "to": "2026-11-28T00:00:00Z",
        }
        result = call("/api/query?" + urllib.parse.urlencode(params))
        assert len(result["rows"]) == 1 and result["rows"][0]["views"] == count.decode()
        assert result["rows"][0]["title_token_hex"].lower() == title.hex()
        checks.append(
            {"case": "live_exact_byte_query", "title_hex": title.hex(), "views": count.decode()}
        )
        for change in [
            {"title_hex": "00';DROP"},
            {"project": "fr' OR 1=1"},
            {"from": "2020-01-01T00:00:00Z"},
            {"to": "2026-11-27T23:00:00Z"},
            {"sql": "SELECT 1"},
        ]:
            call("/api/query?" + urllib.parse.urlencode({**params, **change}), expected=400)
            checks.append(
                {"case": "query_reject_" + next(iter(change)), "input": change, "status": 400}
            )
        call("/api/query?" + urllib.parse.urlencode(params) + "&project=en", expected=400)
        checks.append({"case": "duplicate_query_parameter", "status": 400})
        # Send the complete request body, then discard the connection before
        # reading the HTTP response. Durable processing must continue.
        with gzip.open(ROOT / "data/ci/pageviews-20261128-010000.gz", "rb") as source:
            raw2 = b"".join(next(source) for _ in range(2000))
        body2 = gzip.compress(raw2, mtime=0)
        disconnected = {
            **headers,
            "Host": "127.0.0.1:8858",
            "Content-Length": str(len(body2)),
            "X-Delivery-Key": "disconnected-producer",
            "X-Interval-End": "2026-11-28T01:00:00Z",
        }
        wire = (
            "POST /api/deliver HTTP/1.1\r\n"
            + "".join(f"{key}: {value}\r\n" for key, value in disconnected.items())
            + "\r\n"
        )
        with socket.create_connection(("127.0.0.1", 8858), timeout=5) as sock:
            sock.sendall(wire.encode() + body2)
        disconnected_done, _ = wait_terminal("disconnected-producer")
        assert disconnected_done["state"] == "acknowledged"
        assert disconnected_done["receipt"]["raw_sha256"] == hashlib.sha256(raw2).hexdigest()
        checks.append(
            {
                "case": "disconnected_http_producer_still_acknowledged",
                "receipt": disconnected_done["receipt"],
            }
        )
        before_restart = call("/api/state")
        process.kill()
        process.wait(timeout=10)
        _, after_restart = start()
        assert after_restart["deliveries"] == before_restart["deliveries"]
        assert after_restart["audit"] == before_restart["audit"]
        assert after_restart["token"] != token
        checks.append(
            {
                "case": "actual_server_restart_preserves_receipts_audit_and_zero_spool",
                "records": len(after_restart["deliveries"]),
                "audit_entries": len(after_restart["audit"]),
                "spool_bytes": after_restart["usage"]["spool_bytes"],
            }
        )
        # Never retain the per-process CSRF token in the evidence report.
        report = {
            "schema": 1,
            "executed_at_utc": datetime.now(timezone.utc).isoformat(),
            "scope": "Actual loopback HTTP and ClickHouse; isolated source-prefix fixtures",
            "passed": len(checks),
            "checks": checks,
        }
        (ROOT / "evidence/http-validation.json").write_text(
            json.dumps(report, indent=2) + "\n", encoding="utf-8", newline="\n"
        )
        print("PASS", len(checks), "actual HTTP checks")
    finally:
        for process in processes:
            if process.poll() is None:
                process.kill()
                process.wait(timeout=10)


if __name__ == "__main__":
    main()

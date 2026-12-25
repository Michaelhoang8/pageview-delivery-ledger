"""Actual Chromium inspection and recording of retained full/CI publications."""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import subprocess
import time
from datetime import datetime, timezone
from pathlib import Path

from playwright.sync_api import expect, sync_playwright

ROOT = Path(__file__).resolve().parents[1]
BASE = "http://127.0.0.1:8857"


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--scope", choices=["full", "ci"], default="full")
    parser.add_argument(
        "--binary", default="runtime/ledger.exe" if os.name == "nt" else "runtime/ledger"
    )
    args = parser.parse_args()
    report = json.loads((ROOT / "evidence" / (args.scope + "-reconciliation.json")).read_text())
    if args.scope == "ci":
        # Serve CI evidence in an isolated directory so a retained full report
        # cannot be mistaken for the current smaller live database in CI.
        evidence_dir = ROOT / "runtime/ci-evidence"
        evidence_dir.mkdir(exist_ok=True)
        for name in ("ci-reconciliation.json", "failure-qualification.json"):
            (evidence_dir / name).write_bytes((ROOT / "evidence" / name).read_bytes())
    else:
        evidence_dir = ROOT / "evidence"
    captures = ROOT / "runtime/screenshots"
    captures.mkdir(parents=True, exist_ok=True)
    videos = ROOT / "runtime/browser-video"
    videos.mkdir(parents=True, exist_ok=True)
    command = [
        str((ROOT / args.binary).resolve()),
        "-mode",
        "serve",
        "-state",
        report["state_path"],
        "-database",
        report["database"],
        "-evidence",
        str(evidence_dir),
    ]
    output = (ROOT / "runtime/browser-server.log").open("wb")
    server = subprocess.Popen(command, cwd=ROOT, stdout=output, stderr=output)
    output.close()
    checks = []
    errors = []
    screenshots = []
    layout_measurements = []

    def check(name, condition=True):
        assert condition, name
        checks.append(name)

    def capture(page, name, *, full=True):
        page.wait_for_timeout(900)
        path = captures / (name + ".png")
        page.screenshot(path=str(path), full_page=full, animations="disabled")
        screenshots.append(path.relative_to(ROOT).as_posix())

    def check_layout(page, name):
        diagnostic = page.evaluate("""() => ({
            viewport: innerWidth,
            document_width: document.documentElement.scrollWidth,
            candidates: [...document.querySelectorAll('main *')].map(element => {
                const rect = element.getBoundingClientRect();
                return {tag: element.tagName, id: element.id, class_name: element.className,
                    left: rect.left, right: rect.right, client_width: element.clientWidth,
                    scroll_width: element.scrollWidth, text: element.textContent.slice(0, 100)};
            }).filter(element => element.right > innerWidth + 0.5 || element.left < -0.5).slice(0, 40)
        })""")
        if diagnostic["document_width"] > diagnostic["viewport"]:
            stem = "overflow-" + name.replace(" ", "-")
            (ROOT / "runtime" / (stem + ".json")).write_text(
                json.dumps(diagnostic, indent=2) + "\n", encoding="utf-8", newline="\n"
            )
            page.screenshot(path=str(ROOT / "runtime" / (stem + ".png")), full_page=True)
        layout_measurements.append(
            {
                "check": name,
                "viewport": diagnostic["viewport"],
                "document_width": diagnostic["document_width"],
            }
        )
        check(name, diagnostic["document_width"] <= diagnostic["viewport"])

    try:
        with sync_playwright() as p:
            browser = p.chromium.launch(slow_mo=120)
            context = browser.new_context(
                viewport={"width": 1440, "height": 1000},
                record_video_dir=str(videos),
                record_video_size={"width": 1440, "height": 1000},
                reduced_motion="reduce",
            )
            page = context.new_page()
            page.on("pageerror", lambda error: errors.append(str(error)))
            page.on(
                "console",
                lambda message: errors.append(message.text) if message.type == "error" else None,
            )
            deadline = time.monotonic() + 20
            while True:
                try:
                    page.goto(BASE, wait_until="networkidle")
                    break
                except Exception:
                    assert server.poll() is None and time.monotonic() < deadline
                    time.sleep(0.05)
            expect(page.locator(".partition")).to_have_count(3)
            check("three_actual_published_partitions")
            expect(page.locator("#row-total")).to_have_text(f"{report['rows']:,}")
            check("live_row_count_matches_independent_report")
            expect(page.locator("#view-total")).to_have_text(f"{int(report['views']):,}")
            check("live_view_total_matches_independent_arithmetic")
            check(
                "source_end_timestamp_and_mobile_scope_visible",
                "end of each UTC hour" in page.locator("#deliveries").inner_text()
                and "do not identify people" in page.locator("#deliveries").inner_text(),
            )
            capture(page, "publications")
            page.wait_for_timeout(900)
            page.locator(".batch").last.click()
            first = report["hours"][0]["receipt"]
            expect(page.locator("#detail")).to_contain_text(first["raw_sha256"])
            check("selected_receipt_exact_source_digest")
            expect(page.locator(".timeline .done")).to_have_count(6)
            check("all_six_durable_transitions_visible")
            with page.expect_download() as download_event:
                page.get_by_role("button", name="Save receipt").click()
            download = download_event.value
            assert download.failure() is None
            downloaded = Path(download.path()).read_bytes()
            check("actual_browser_download_bytes_equal_receipt", json.loads(downloaded) == first)
            capture(page, "receipt-history")
            page.get_by_role("button", name="Look up a page", exact=True).click()
            chosen = next(
                (
                    case
                    for case in report["query_cases"]
                    if case["project"] == "en" and case["title_display"] == "Main_Page"
                ),
                report["query_cases"][0],
            )
            page.locator("#project").select_option(chosen["project"])
            page.locator("#title-token").fill(chosen["title_display"])
            page.get_by_role("button", name="Look up", exact=True).click()
            expect(page.locator("#query-results h2")).to_have_text(
                f"{len(chosen['expected'])} hours found"
            )
            check("live_exact_title_query_rows")
            actual_values = page.locator(
                "#query-results tbody tr td:nth-child(2)"
            ).all_text_contents()
            check(
                "live_query_values_equal_independent_source_scan",
                actual_values == [f"{int(item['views']):,}" for item in chosen["expected"]],
            )
            expect(page.locator("#query-hex")).to_contain_text(chosen["title_token_hex"])
            check("exact_title_byte_hex_visible")
            expect(page.locator(".bench-row")).to_have_count(len(report["query_cases"]))
            check("retained_measured_queries_loaded")
            capture(page, "query-inspector", full=False)
            page.wait_for_timeout(1100)
            page.locator(".bench-row").first.locator("summary").click()
            expect(page.locator(".bench-row").first.locator("pre").first).to_contain_text(
                "PrimaryKey"
            )
            check("actual_primary_key_plan_visible")
            page.locator(".bench-row").first.scroll_into_view_if_needed()
            capture(page, "query-plan", full=False)
            page.locator("#title-token").fill("__ledger_missing_browser_check__")
            page.get_by_role("button", name="Look up", exact=True).click()
            expect(page.locator("#query-results h2")).to_have_text("0 hours found")
            check("missing_title_has_no_fabricated_results")
            page.get_by_role("button", name="When things break", exact=True).click()
            expect(page.locator("#check-count")).to_have_text("16 checks passed")
            check("executed_failure_checks_visible")
            check(
                "equal_row_count_reader_samples_visible",
                page.locator(".reader-samples span").count() > 2,
            )
            check(
                "reader_contains_both_complete_versions",
                page.locator(".reader-samples .old").count() > 0
                and page.locator(".reader-samples .new").count() > 0,
            )
            capture(page, "recovery-checks")
            page.locator("#reader-proof").scroll_into_view_if_needed()
            page.wait_for_timeout(1100)
            capture(page, "concurrent-readers", full=False)
            page.get_by_role("button", name="Add an hour", exact=True).click()
            page.locator("#batch-file").set_input_files(str(ROOT / report["hours"][0]["source"]))
            page.locator("#delivery-key").fill(first["key"])
            page.locator("#delivery-end").fill(first["interval_end_utc"])
            page.locator("#expected-revision").fill("0")
            with page.expect_response(
                lambda response: response.url.endswith("/api/deliver")
                and response.request.method == "POST"
            ) as submitted:
                page.get_by_role("button", name="Add it", exact=True).click()
            response = submitted.value
            check(
                "actual_browser_gzip_replay_accepted",
                response.status == 202,
            )
            expect(page.locator("#delivery-result")).to_contain_text("Already had it")
            replay_state = page.request.get(BASE + "/api/state").json()
            check(
                "browser_replay_retains_original_receipt",
                next(d for d in replay_state["deliveries"] if d["key"] == first["key"])["receipt"]
                == first,
            )
            capture(page, "replay-admission")
            page.get_by_role("button", name="Every hour", exact=True).click()
            page.get_by_role("button", name="Refresh", exact=True).click()
            expect(page.locator(".batch")).to_have_count(3)
            check("replay_adds_no_delivery_or_revision")
            await_state = page.request.get(BASE + "/api/state").json()
            check(
                "replay_keeps_18_audit_entries_and_zero_spool",
                await_state["usage"]["audit_entries"] == 18
                and await_state["usage"]["spool_bytes"] == 0,
            )
            page.reload(wait_until="networkidle")
            expect(page.locator(".partition")).to_have_count(3)
            check("reload_preserves_published_state")
            video_path = Path(page.video.path())
            context.close()
            # Browser-only untrusted evidence fixture, isolated from captured
            # genuine reports and the actual ClickHouse dataset.
            hostile = json.loads(json.dumps(report))
            hostile["query_cases"][0]["title_display"] = (
                '<img src=x onerror="window.__injected=true">'
            )
            attack = browser.new_context(viewport={"width": 1440, "height": 1000})
            attack.route(
                "**/api/evidence/reconciliation.json", lambda route: route.fulfill(json=hostile)
            )
            attack_page = attack.new_page()
            attack_page.goto(BASE, wait_until="networkidle")
            expect(attack_page.locator(".bench-title").first).to_contain_text("<img")
            check(
                "untrusted_evidence_title_rendered_as_text",
                attack_page.locator(".bench-title img").count() == 0
                and attack_page.evaluate("window.__injected === undefined"),
            )
            attack.close()
            for width in (390, 768):
                mobile = browser.new_context(
                    viewport={"width": width, "height": 844}, reduced_motion="reduce"
                )
                mobile_page = mobile.new_page()
                mobile_page.goto(BASE, wait_until="networkidle")
                for name in ("Every hour", "Look up a page", "When things break", "Add an hour"):
                    mobile_page.get_by_role("button", name=name, exact=True).click()
                    check_layout(
                        mobile_page,
                        f"{width}px_{name}_no_horizontal_overflow",
                    )
                mobile_page.get_by_role("button", name="Every hour", exact=True).click()
                if width == 390:
                    capture(mobile_page, "mobile-publications")
                    mobile_page.get_by_role("button", name="Look up a page", exact=True).click()
                    capture(mobile_page, "mobile-query", full=False)
                mobile.close()
            # Retain the actual Linux CI case that exposed the fixed-pixel strip
            # overflow, then exercise a clearly labeled denser layout-only case.
            density_fixture = json.loads(
                (ROOT / "tests/fixtures/linux-reader-correction.json").read_text()
            )
            for sample_count in (len(density_fixture["correction"]["samples"]), 2000):
                density_report = json.loads(
                    (ROOT / "evidence/failure-qualification.json").read_text()
                )
                correction = json.loads(json.dumps(density_fixture["correction"]))
                if sample_count == 2000:
                    actual_samples = correction["samples"]
                    correction["samples"] = [
                        actual_samples[index % len(actual_samples)] for index in range(sample_count)
                    ]
                density_report["checks"] = [
                    correction if item["case"] == correction["case"] else item
                    for item in density_report["checks"]
                ]
                dense = browser.new_context(
                    viewport={"width": 390, "height": 844}, reduced_motion="reduce"
                )
                dense.route(
                    "**/api/evidence/failure-qualification.json",
                    lambda route: route.fulfill(json=density_report),
                )
                dense_page = dense.new_page()
                dense_page.goto(BASE, wait_until="networkidle")
                dense_page.get_by_role("button", name="When things break", exact=True).click()
                check(
                    f"density_{sample_count}_all_sample_elements_preserved",
                    dense_page.locator(".reader-samples span").count() == sample_count,
                )
                check_layout(dense_page, f"390px_density_{sample_count}_no_horizontal_overflow")
                dense.close()
            fingers = browser.new_context(
                viewport={"width": 390, "height": 844}, reduced_motion="reduce"
            )
            fingers_page = fingers.new_page()
            fingers_page.on("pageerror", lambda error: errors.append(str(error)))
            fingers_page.goto(BASE + "/fingers", wait_until="networkidle")
            fingers_page.locator("#fingers").fill("5")
            expect(fingers_page.locator("#guess .yes")).to_have_count(10)
            check_layout(fingers_page, "390px_fingers_no_horizontal_overflow")
            fingers.close()
            assert not errors, errors
            check("zero_unexpected_browser_errors")
            browser_version = browser.version
            browser.close()
        destination = ROOT / "runtime/walkthrough.mp4"
        subprocess.run(
            [
                "ffmpeg",
                "-hide_banner",
                "-loglevel",
                "error",
                "-y",
                "-i",
                str(video_path),
                "-c:v",
                "libx264",
                "-preset",
                "medium",
                "-crf",
                "25",
                "-pix_fmt",
                "yuv420p",
                "-movflags",
                "+faststart",
                str(destination),
            ],
            check=True,
        )
        duration = float(
            subprocess.check_output(
                [
                    "ffprobe",
                    "-v",
                    "error",
                    "-show_entries",
                    "format=duration",
                    "-of",
                    "default=noprint_wrappers=1:nokey=1",
                    str(destination),
                ],
                text=True,
            )
        )
        output_report = {
            "schema": 1,
            "executed_at_utc": datetime.now(timezone.utc).isoformat(),
            "browser": "Chromium " + browser_version,
            "playwright": "1.58.0",
            "scope": args.scope,
            "passed": len(checks),
            "checks": checks,
            "unexpected_errors": errors,
            "layout_measurements": layout_measurements,
            "screenshots": screenshots,
            "recording": {
                "file": "runtime/walkthrough.mp4",
                "duration_seconds": duration,
                "sha256": hashlib.sha256(destination.read_bytes()).hexdigest(),
                "description": "Actual automated browser interaction with live local Go and ClickHouse; no composited or generated screens.",
            },
        }
        (ROOT / "runtime/browser-validation.json").write_text(
            json.dumps(output_report, indent=2) + "\n", encoding="utf-8", newline="\n"
        )
        print("PASS", len(checks), "actual browser checks; recording", duration, "seconds")
    finally:
        if server.poll() is None:
            server.kill()
            server.wait(timeout=10)


if __name__ == "__main__":
    main()

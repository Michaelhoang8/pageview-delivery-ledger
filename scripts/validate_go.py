"""Run actual Go checks and retain machine-readable outcomes."""

import argparse
import json
import platform
import subprocess
import time
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--go", default="go")
    parser.add_argument("--race", action="store_true")
    args = parser.parse_args()
    command = [args.go, "test", "-mod=vendor", "-json", "-count=1", "-timeout=90s"]
    if args.race:
        command.append("-race")
    command.append("./...")
    start = time.perf_counter()
    result = subprocess.run(command, cwd=ROOT, capture_output=True, timeout=180)
    (ROOT / "evidence/go-tests.jsonl").write_bytes(result.stdout)
    assert result.returncode == 0, result.stderr.decode(errors="replace") + result.stdout.decode(
        errors="replace"
    )
    events = [json.loads(line) for line in result.stdout.splitlines()]
    passed = [
        event["Test"] for event in events if event.get("Action") == "pass" and "Test" in event
    ]
    assert not [
        event
        for event in events
        if event.get("Action") == "fail" or (event.get("Action") == "skip" and "Test" in event)
    ]
    vet = subprocess.run(
        [args.go, "vet", "-mod=vendor", "./..."],
        cwd=ROOT,
        capture_output=True,
        text=True,
        timeout=120,
    )
    assert vet.returncode == 0, vet.stderr
    report = {
        "executed_at_utc": datetime.now(timezone.utc).isoformat(),
        "platform": platform.platform(),
        "go_version": subprocess.check_output([args.go, "version"], text=True).strip(),
        "race_detector": args.race,
        "top_level_tests": len([name for name in passed if "/" not in name]),
        "subcases": len([name for name in passed if "/" in name]),
        "passed_names": passed,
        "go_vet": "passed",
        "wall_seconds": round(time.perf_counter() - start, 3),
    }
    (ROOT / "evidence/go-validation.json").write_text(
        json.dumps(report, indent=2) + "\n", encoding="utf-8", newline="\n"
    )
    print(
        "PASS",
        report["top_level_tests"],
        "Go tests +",
        report["subcases"],
        "subcases; race",
        args.race,
    )


if __name__ == "__main__":
    main()

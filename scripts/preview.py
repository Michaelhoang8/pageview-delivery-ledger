"""Open the local UI against the state created by a reconciliation run."""

import argparse
import json
import os
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
parser = argparse.ArgumentParser()
parser.add_argument("--scope", choices=["full", "ci"], default="ci")
parser.add_argument(
    "--binary", default="runtime/ledger.exe" if os.name == "nt" else "runtime/ledger"
)
args = parser.parse_args()
report = json.loads((ROOT / "evidence" / (args.scope + "-reconciliation.json")).read_text())
if not (ROOT / report["state_path"]).exists():
    raise SystemExit(
        "Run scripts/reconcile.py locally first; retained screenshots are not a live database."
    )
evidence_dir = ROOT / "evidence"
if args.scope == "ci":
    evidence_dir = ROOT / "runtime/ci-evidence"
    evidence_dir.mkdir(exist_ok=True)
    for name in ("ci-reconciliation.json", "failure-qualification.json"):
        source = ROOT / "evidence" / name
        if source.exists():
            (evidence_dir / name).write_bytes(source.read_bytes())
subprocess.run(
    [
        str((ROOT / args.binary).resolve()),
        "-mode",
        "serve",
        "-state",
        report["state_path"],
        "-database",
        report["database"],
        "-evidence",
        str(evidence_dir),
    ],
    cwd=ROOT,
    check=True,
)

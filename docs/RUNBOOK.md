# Local operation

Use one authoritative bbolt file for one exclusively owned ClickHouse database.
Keep that pairing together. A fresh ledger pointing at an existing populated
database must fail closed rather than assume ownership.

## Start and inspect

```sh
docker compose up -d --wait
go build -mod=vendor -o runtime/ledger ./cmd/ledger
python scripts/reconcile.py --scope ci --binary runtime/ledger
python scripts/qualify.py --binary runtime/ledger
python scripts/preview.py --scope ci --binary runtime/ledger
```

Windows: use `runtime/ledger.exe`; the Python scripts default to that path.
ClickHouse is limited to two CPUs and 2 GiB memory. No host firewall/routing
changes are required. The console uses port 8857; HTTP qualification uses 8858,
startup-cleanup qualification 8859, and the fault proxy 18824. All are loopback.
Stop another preview before launching browser QA against the same ledger.

The full-source run uses `--scope full`. An optional `--restart-container`
performs SIGKILL/up only on this compose project's ClickHouse service and verifies
original receipt replay and complete data afterward. Do not use that switch
while another test is using this owned service.

## Retry and correction

The UI accepts a gzip body, immutable key, UTC interval end, and expected current
revision. HTTP 202 means the body and identity were durably admitted, not that
publication has completed. Watch "Every hour" for when it is done or turned away.
An accepted request continues processing if its HTTP client disconnects.

For an offline CLI delivery:

```sh
runtime/ledger -mode deliver -state runtime/example.bolt -database example_ledger \
  -file data/ci/pageviews-20261128-000000.gz -key first-hour \
  -end 2026-11-28T00:00:00Z -expected-revision 0
runtime/ledger -mode recover -state runtime/example.bolt -database example_ledger
runtime/ledger -mode snapshot -state runtime/example.bolt
```

The CLI and server cannot open the same ledger simultaneously. Stop the server
before running snapshot/recover. The browser exposes the current snapshot while
the server owns the lock. Recover reattempts nonterminal work and terminal-stage
cleanup. A corrected hour requires a new key and the current partition revision.
The old gzip cannot be sent under the same key with different metadata. A replay
of an acknowledged key always returns that original receipt, even after a later
correction.

## Failures and capacity

| Error/state | Action |
|---|---|
| retryable / dependency_error | Restore the owned database or network path, then retry |
| target_partition_drift | Investigate database/ledger pairing and external writes; do not overwrite blindly |
| delivery_key_conflict | Use the original bytes/metadata, or deliberately create a new correction key |
| partition_revision_conflict | Refresh the current revision before deciding on a correction |
| rejected | Inspect parser/stage error; a rejected key remains immutable; use a new key for repaired input |
| admission_backpressure | Finish/recover pending work; maximum four pending identities |
| ledger_capacity / audit_capacity | Stop and archive a consistent lab instance; create a separate owned instance |

There is deliberately no "force publish" or arbitrary deletion API. Do not delete
a pending identity to free capacity while a publication might already exist.
There is no automatic archival/compaction workflow. Acknowledgment and rejection
release logical spool values; bbolt's physical file retains reusable free pages.
Terminal stage cleanup is best effort, bounded on server startup, and retryable
with explicit recover. At most 128 retained identities can own stage names.

Stop the preview with Ctrl+C; the server cancels its worker and closes the ledger
after it exits. `docker compose down` stops this project's service and preserves
the volume. The scripts create uniquely named test databases and ignored runtime
ledgers; repeated qualification accumulates test data until the operator archives
or removes this disposable instance. Do not run `down -v` if preserving its state
is desired.

## Validation and captures

Run the commands in README, plus `npm ci --ignore-scripts` and
`npm run format:check`. `scripts/verify_browser.py` starts and stops its own
preview and writes screenshots, a recording and its report to `runtime/`.
`scripts/verify_http.py` uses a separate database/ledger and cleans up its owned
server processes. The UI's measured-query evidence is a retained experiment;
the query form itself runs a live bounded ClickHouse query.

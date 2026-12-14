# Pageview Delivery Ledger

A Go delivery service that publishes complete hourly partitions to ClickHouse,
survives lost acknowledgments, and preserves the original source bytes for
independent reconciliation.

![Hourly Wikipedia pageview publications and one batch's delivery timeline](evidence/screenshots/readme-hero.png)

<sub>[Full screen](evidence/screenshots/publications.png)</sub>

The retained run uses **6,557,898 real Wikimedia aggregate pageview rows** across
three hours and four site projects. Python independently reconciles all
**25,578,375 pageviews**, per-project totals, and source-ordered export SHA-256
hashes. The database was killed and restarted against its existing volume before
the exports were checked.

This is a local engineering exercise informed by a verified Canadian
[Cloudflare data-platform role](https://job-boards.greenhouse.io/cloudflare/jobs/7462801),
not an employer system or a claim of production experience. The role is a
senior stretch reference; see [job mapping](docs/JOB-MAPPING.md).

## What is implemented

- Durable bbolt admission: received-byte identity, same-key conflict detection,
  revision preconditions, bounded pending work and payload retention.
- A real ClickHouse stage → validate → replace → acknowledge protocol. SQL checks
  keys, ordinals and parsed values; an ordered export checks the exact raw hash.
- Seven actual process-kill boundaries, three HTTP failure drills, lost-response
  reconciliation, external-drift refusal and an equal-row-count correction read
  concurrently by real database queries.
- An inspection UI with receipt downloads, durable transitions, bounded exact
  title queries, actual EXPLAIN plans and recorded failure evidence.
- Repeatable query experiments over identical rows and answers, plus a Python
  oracle, corruption regressions, race tests and real browser checks.

**The publication guarantee has a specific boundary:** one authoritative ledger
and exclusive writer ownership of its ClickHouse database. bbolt locks one file;
it does not coordinate two independent ledgers targeting the same database.
The protocol is not distributed consensus, a cross-database transaction, or an
unlimited "exactly once" guarantee. See [architecture](docs/ARCHITECTURE.md).

## Inspect the evidence

| Evidence | What it contains |
|---|---|
| [Full reconciliation](evidence/full-reconciliation.json) | All source hashes, per-project arithmetic, durable receipts, restart and 126 measured queries |
| [Failure qualification](evidence/failure-qualification.json) | 16 actual failure, reader and query-log assertions |
| [HTTP validation](evidence/http-validation.json) | 23 actual API checks, concurrent replay, disconnected producer and reload |
| [Browser validation](evidence/browser-validation.json) | 35 checks, real receipt bytes, XSS fixture, responsive views and dense-reader regression |
| [Go validation](evidence/go-validation.json) | Actual test names, race-detector environment and vet result |
| [Screenshots](evidence/screenshots/) · [recording](evidence/walkthrough.mp4) | Real local application captures; the video is an automated interaction recording |

![Exact title query and measured read counts](evidence/screenshots/query-inspector.png)

For the retained English `Main_Page` query, title-key sorting read **24,576 rows**
versus **6,557,898** in the ordinal baseline. Seven alternating warm runs produced
local wall-time medians of **6.34 ms** and **113.17 ms**. Both result caching and
query-condition caching were disabled; filesystem and mark caches remained warm.
These are measurements on this two-CPU local container, not a throughput promise.
[The cache confound discovered during the experiment](docs/RESULTS.md) is retained.

## Run locally

Requirements: Go 1.27.4, Python 3.13, Docker Compose, approximately 2 GiB available
for the ClickHouse container. Original Go dependencies are vendored. Browser QA
also uses Node 22, Playwright 1.58.0 and ffmpeg.

```sh
docker compose up -d --wait
go build -mod=vendor -o runtime/ledger ./cmd/ledger
python scripts/reconcile.py --scope ci --binary runtime/ledger
python scripts/qualify.py --binary runtime/ledger
python scripts/preview.py --scope ci --binary runtime/ledger
```

Open **http://127.0.0.1:8857**. On Windows build `runtime/ledger.exe`; the scripts
default to that filename, so the `--binary` arguments can be omitted. CI uses all
560,376 French-site rows from the same three source hours. Use `--scope full` for
the complete four-project run; add `--restart-container` to exercise the owned
database's forced restart. The data is already included, so ordinary validation
does not contact Wikimedia.

```sh
go test -mod=vendor -race -count=1 ./...
go vet -mod=vendor ./...
python scripts/verify_retained.py
python -m unittest discover -s scripts -p 'test_*.py' -v
python scripts/verify_http.py --binary runtime/ledger
python -m pip install -r requirements-dev.txt
python -m playwright install chromium
python scripts/verify_browser.py --scope ci --binary runtime/ledger
```

[Runbook](docs/RUNBOOK.md) covers corrections, retry, cleanup, capacity and shutdown.
[Threat model](docs/THREAT-MODEL.md) explains the loopback development profile.
[Interview guide](docs/INTERVIEW.md) gives a conversational explanation grounded
in the code and retained results.

## Source boundaries

The CC0 extracts preserve `en`, `en.m`, `fr` and `fr.m` separately. Filenames mark
the **end** of the UTC hour: the three files cover 2026-11-27 23:00 through
2026-11-28 02:00 UTC. Counts are pageviews, not unique people. `.m` identifies a
mobile site domain; it does not establish device type or mobile-app activity.
Title tokens are retained without decoding or unquoting. The fourth source field
is retained as a legacy placeholder, not treated as bandwidth.

[Provenance](docs/PROVENANCE.md) · [data license](data/LICENSE.md) ·
[original code license](LICENSE).

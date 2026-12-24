# Final validation record

Executed locally on 2026-11-29. Go 1.27.4 Windows/amd64, Windows 11; actual
ClickHouse 26.8.50.9 Linux/amd64 in the checksum-pinned Docker container.
The Windows race detector used the existing LLVM-MinGW clang toolchain.

| Check | Observed result |
|---|---|
| Go core, HTTP boundaries and strict database responses | 21 top-level tests + 16 subcases passed; no skipped tests |
| Go race detector and vet | Passed locally |
| Independent extract scan | 7,118,274 committed rows hashed/counted: full + overlapping CI subsets |
| Full publication / independent database reconciliation | 6,557,898 rows, 25,578,375 views, three exact raw hashes, per-project sums |
| Full database forced restart | SIGKILL/up on owned container, same volume, original receipts and content preserved |
| Actual failure qualification | 16 checks; seven process-kill points, three HTTP fault modes, reader correction, drift refusal, four query-log counts |
| Actual HTTP | 23 checks; origin/CSRF/path/query bounds, real publication, 12 concurrent replays, disconnected producer, restart |
| Browser | 35 checks; actual source-file replay, receipt-download bytes, live oracle-matched queries, hostile text fixture, reload, 390/768px overflow checks, actual Linux reader-density and 2,000-sample layout regressions |
| Retained-evidence mutation suite | 13 tests including unchanged baseline; 12 corruptions rejected |
| Full query experiment | Nine byte-key cases, 126 timed queries, identical answers across layouts |
| Smaller CI data path executed locally | 560,376 genuine rows, 1,146,020 views, eight query cases / 112 timed queries; browser path passed |
| Presentation | Nine actual screenshots, approximately 15-second actual browser recording, desktop/mobile visual review |
| Formatting | Go fmt, Prettier and Ruff checks |

`evidence/go-tests.jsonl` and `go-validation.json` identify every executed Go case.
Other JSON reports retain actual inputs, digests, receipts, audit events, network
fault outcomes, reader samples, query logs and capture metadata. Repeated
execution produces new run identifiers/timings and may produce different parts
or reader sample counts; the assertions do not require a particular timing win.

The GitHub workflow is configured for core tests on Ubuntu 24.04 and Windows 2025,
plus a real pinned ClickHouse/browser integration job on Ubuntu 24.04. The local
record above describes the Windows execution; GitHub's workflow result is the
authority for the separate remote environment.

The initial remote run passed both OS core jobs and the real database/recovery/API
checks, then caught mobile overflow with 157 reader samples rather than the 57 in
the retained Windows run. A fixed one-pixel minimum plus two-pixel gaps expanded
the 390px page to 514px. Fractional flex widths now preserve every sample without
fixed gaps or clipping. The exact Linux excerpt is a committed regression fixture;
a separate 2,000-sample layout-only fixture checks a denser case. Original
document-width assertions remain intact. Failed runs now retain element bounds
and a screenshot for diagnosis. See `evidence/linux-overflow-regression.json`.

An independent reviewer also performed a read-only live database audit without
using the Go parser: all source and reconstructed-column hashes, project sums,
ordinals, nine query answers and 126 measurement samples matched. This was a
separate review, not additional application test cases counted above.

## Capture guide

- `publications.png`: three real full-scope hourly partitions and durable history.
- `receipt-history.png`: first-hour exact digests and acknowledged receipt.
- `query-inspector.png`: live `Main_Page` answers and retained layout measurements.
- `query-plan.png`: actual EXPLAIN output from the retained experiment.
- `recovery-checks.png`: actual local failure-check results.
- `concurrent-readers.png`: equal-row-count correction with old/new content hashes.
- `replay-admission.png`: a real browser upload replay of the original gzip.
- `mobile-publications.png`, `mobile-query.png`: actual 390px Chromium layouts.
- `walkthrough.mp4`: actual automated browser navigation and replay. It is not a
  recording of manual employment work, a generated mockup, or a production system.

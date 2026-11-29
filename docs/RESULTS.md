# Retained execution results

## Conservation

| UTC interval end | Rows | Aggregate views |
|---|---:|---:|
| 2026-11-28 00:00 | 2,244,371 | 8,797,677 |
| 2026-11-28 01:00 | 2,168,781 | 8,397,149 |
| 2026-11-28 02:00 | 2,144,746 | 8,383,549 |
| Total | 6,557,898 | 25,578,375 |

Python reads the committed gzip streams independently of Go's parser, checks
integer arithmetic and project counts, and compares exact source-ordered database
export digests. The full run includes a real container SIGKILL and restart with
the original volume. No host power-loss or storage-device fault is simulated.

## Failure evidence

Seven actual process kills cover admission, completed stage, validation, durable
publishing intent, database publication, ledger publication and acknowledgment.
Three local HTTP proxy faults cover refusal before publication, lost success
response, and a deliberately truncated RowBinary insert. Four query-log checks
prove one successful actual replacement after the lost-response/post-publication
cases. The remaining checks cover concurrent equal-row-count correction and
observed external column drift. The after-ack case also proves server startup
removes its leftover stage table.

The correction increases one test-fixture count by one. Every concurrent-reader
sample uses a single SELECT and hashes its exact source-ordered content. Both
versions have 2,000 rows, so row counts alone cannot pass the check. All observed
hashes match the complete old or complete new content. This is evidence for the
executed run, not a proof against arbitrary external concurrent writers.

## Query layout experiment

Nine exact byte-key queries include quoted title tokens, Unicode, desktop/mobile
site keys and an absent title. Both tables contain the same rows. Each layout
receives one warmup and seven measured repetitions, alternating execution order:
126 measured queries in total. Actual result values match a second independent
source pass. EXPLAIN and query_log records are retained per query.

For English `Main_Page`, title-key sorting read 24,576 rows versus 6,557,898 under
ordinal sorting, with local median wall times 6.3380 and 113.1697 ms. Across these
nine cases, title-key read counts were 24,449–24,576; the baseline read all
6,557,898. Absent-title lookup still reads candidate granules: zero returned rows
does not imply zero rows examined.

The first experiment disabled the result cache but left query-condition caching
enabled. After warmup, the ordinal layout reused cached granule decisions and
read the same row counts as the indexed layout. That observation is retained in
`evidence/query-cache-observation.json`; it was not silently discarded.
The [official explanation of condition caching](https://clickhouse.com/blog/introducing-the-clickhouse-query-condition-cache)
describes this granule-skipping mechanism. Final experiments disable both caches
to isolate sorting-key selection. Filesystem and mark caches remain warm.

These measurements used Windows 11 with the official Linux amd64 ClickHouse
26.8.50.9 container limited to two CPUs/2 GiB. They are not cold-cache, multi-tenant,
distributed, production-throughput or percentile-SLO measurements. Part merges,
shared-host scheduling and cache state can change repeated results.

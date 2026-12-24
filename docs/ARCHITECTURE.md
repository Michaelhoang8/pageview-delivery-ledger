# Publication protocol

```text
gzip body + key + interval end + expected revision
                        │
                        ▼
      bbolt transaction: identity + payload + accepted event
                        │
                 one local worker
                        │
       source parse → private MergeTree staging table
                        │
      SQL invariants + source-ordered raw export SHA-256
                        │
          bbolt: durable publishing intent
                        │
     ClickHouse: REPLACE PARTITION from validated stage
                        │
          verify complete published content
                        │
       bbolt: partition revision + published event
                        │
   bbolt: immutable receipt + acknowledged event + payload deletion
                        │
           best-effort staging-table cleanup
```

## Identity and ordering

The authoritative input digest is SHA-256 of the actual received gzip bytes.
A key binds that digest, canonical UTC hour and expected prior revision. The
same identity replays its original result. Recompressing identical raw text can
change the gzip digest and therefore requires a different key. A correction uses
a new key and the current revision; it replaces the whole hour. Old receipt
replay cannot roll a newer revision back.

The source ordinal is assigned before sorting. MergeTree orders storage by
`(project,page_title_token,source_ordinal)` but an ordered `raw_line` export can
reconstruct the exact selected source stream. A primary key is not a uniqueness
constraint: validation explicitly checks unique `(project,title)` keys and a
contiguous, unique ordinal sequence. UInt64 source counts are summed with Go
big integers and ClickHouse UInt128, avoiding overflow of a UInt64 total.

## Recovery decisions

| Durable state / observed database | Recovery |
|---|---|
| Accepted, staging or validated; complete prior partition | Rebuild private stage from retained authoritative payload |
| Publishing/retryable; complete new partition matches identity | Record publication and acknowledge without another replacement |
| Published; exact new partition | Commit original receipt and release payload |
| Acknowledged | Return immutable receipt; never republish |
| Incomplete or unexpected target | Fail closed as retryable drift; do not overwrite |
| Invalid source or stage invariants | Reject without receipt; release payload |

The database replacement and bbolt updates are **not one transaction**. A
publication can be visible before its ledger acknowledgment. Explicit intent,
exact-content reconciliation and replay resolve that window under the ownership
assumption. A process may die after acknowledgment but before cleanup; startup
attempts terminal-stage garbage collection with a shared ten-second deadline.
Explicit `recover` also retries this cleanup.

## Ownership and atomicity limits

One bbolt OS lock excludes a second process opening that same ledger file.
One in-process mutex serializes target checks and publication. **Neither protects
against another ledger file, administrator, or service writing the same
ClickHouse database.** The operator must give this service exclusive writer
ownership of its database and preserve the ledger/database pairing.

The fingerprint aggregate and raw export are separate queries. External drift
seen by those checks is rejected, but checking followed by REPLACE is not a CAS
against an external writer mutating data between them. No distributed locking,
leader election, replication, consensus or multi-writer correctness is claimed.
The concurrent-reader proof uses one raw-export SELECT per sample, not the
two-query fingerprint. Atomicity applies to one partition replacement; separate
queries or multiple hours do not share a cross-query/cross-hour snapshot.

ClickHouse's documented
[REPLACE PARTITION operation](https://clickhouse.com/docs/reference/statements/alter/partition)
provides the local complete-partition visibility boundary. MergeTree deduplication
windows are not used as an unlimited idempotency mechanism.

## Resource and durability boundaries

At most two upload buffers, 24 MiB each; four pending identities; 96 MiB logical
payload spool; 128 lifetime delivery records; 4,096 audit entries; 96 MiB decoded
input, three million rows and 8,192 bytes per source line. A single worker
attempts durable pending work after a wake. Dependency failures remain retryable;
there is no automatic infinite retry loop. Request cancellation does not cancel
durably admitted work.

Terminal transitions delete payload values in the same bbolt transaction as the
receipt/rejection. bbolt reuses free pages; its file need not shrink after logical
payload release. No automatic compaction or unbounded historical retention is
claimed. The metadata/audit caps fail closed. Filesystem power loss, faulty disks,
host crashes and backup/restore correctness were not exercised. Process kills,
HTTP faults and a container SIGKILL against a retained volume were exercised.

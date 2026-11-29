# Explaining the project

## A conversational introduction

“I built a small delivery service around Go and ClickHouse using real Wikimedia
pageview data. The interesting problem was what happens when the database commits
an hourly batch but the sender never gets its acknowledgment. I keep the received
bytes and a delivery identity durably in bbolt, validate a private staging table,
and replace one complete hourly partition. On recovery I inspect the actual
published content before deciding whether to retry or simply acknowledge it.”

“I tested that by killing the real process at seven points, dropping a successful
database response through a local proxy, and reading during a correction. I also
wrote an independent Python check: all 6.56 million rows and 25.58 million views
reconcile, including the exact original source-byte hashes after a database
restart.”

## Questions worth preparing for

**Is this exactly once?**
“I would describe the precise behavior instead. One immutable delivery identity
has one durable receipt; retries can reconcile a completed partition without
publishing it again. There is no transaction spanning bbolt and ClickHouse.
The design assumes one authoritative ledger and exclusive ownership of the
database. It does not solve distributed consensus or arbitrary concurrent writers.”

**What was the hardest failure case?**
“A lost success response. The sender sees an error, but replaying immediately
could publish again. The retained intent and exact target fingerprint let recovery
recognize the already-complete new partition. I checked ClickHouse's actual query
log to confirm there was one successful replacement, rather than relying only
on the application's own audit messages.”

**Why preserve the raw source line?**
“Parsing is necessary for queries, but normalization can hide changes. The source
has quoted and escaped title tokens. Keeping each original line plus its ordinal
means I can reconstruct the selected stream exactly, while separately checking
that the parsed columns agree. Hashing only a caller-declared digest would not
prove the database contained the intended values.”

**How did you test atomic visibility?**
“A reader repeatedly exported one partition in source order while a correction
was published. Both versions deliberately had 2,000 rows, but one count changed.
Every observed content hash was either the full old version or the full new
version. Counts alone would have missed a mixed-content problem.”

**What did performance tuning teach you?**
“The first warm benchmark looked surprisingly similar for two sort layouts.
EXPLAIN showed one could prune by title, but query logs showed similar reads.
I found ClickHouse's query-condition cache was remembering which granules matched.
I kept that observation, then disabled both result and condition caches for the
sort-key comparison. The filesystem was still warm, so I don't call it a cold
benchmark. For one Main_Page query the final run read 24,576 versus 6.56 million
rows, with local medians around 6 and 113 milliseconds.”

**What would production require?**
“A deliberate coordination strategy for multiple writers, authenticated encrypted
ingress, storage and backup guarantees, retention/compaction, stronger operational
metrics, deployment and load testing. Here the bbolt lock coordinates one ledger
file; it cannot stop a second ledger or administrator writing the same database.”

**Where did the data come from?**
“Three official Wikimedia hourly gzip dumps, downloaded directly, not scraped
from web pages. The source lock records original URLs and hashes. I selected all
English/French desktop and mobile-site project rows without changing their bytes.
The filenames mark hour-end, and the counts are pageviews rather than people.”

## Defensible resume wording

- Built a Go/ClickHouse delivery lab with durable admission, bounded backpressure,
  complete-partition publication, replay conflict detection and crash recovery.
- Reconciled 6.56M public aggregate rows independently; tested seven process-kill
  boundaries, three HTTP fault modes, concurrent readers and persisted receipts.
- Investigated query plans and cache behavior using identical-answer experiments,
  retained query logs and automated browser/API validation.

Do not describe this as Cloudflare employment, production-scale delivery, a
distributed exactly-once platform, or work with individual user browsing data.

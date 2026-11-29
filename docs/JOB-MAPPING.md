# Job reference

Verified 2026-11-29 on the official
[Cloudflare Greenhouse posting](https://job-boards.greenhouse.io/cloudflare/jobs/7462801):
Distributed Systems Engineer – Data Platform (Delivery, Database, Retrieval).
Toronto is one hybrid location. The posting requests at least three years of
professional systems experience; application questions ask two years with
Go/Rust/C++ and one year in a relevant systems domain. This is a **stretch-role
reference**, not an early-career eligibility claim.

| Retained role theme | Implemented project evidence |
|---|---|
| Go delivery and retrieval systems | bbolt admission, one-worker state machine, actual HTTP API and bounded SQL retrieval |
| ClickHouse analytical storage | Actual pinned server, validated MergeTree staging and per-hour partition replacement |
| Backpressure, retries and idempotency | Logical quotas, immutable input identity, concurrent replay, lost acknowledgments and restart |
| Performance investigation | Equal-answer sort-layout experiments, EXPLAIN, query_log and a discovered cache confound |
| Operational degradation and observability | Durable transition audit, reader content fingerprints, refusal of observed drift, runbook |

Replication, distributed consensus, production SLOs, GraphQL, geographically
distributed delivery and high-scale operations are not implemented or claimed.
They remain role requirements beyond this focused local demonstration. The
dataset and protocol are project choices, not work supplied by Cloudflare.

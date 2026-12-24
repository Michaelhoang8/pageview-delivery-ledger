# Trust boundaries

This is an explicit local development profile. The application binds to
127.0.0.1:8857; ClickHouse HTTP is published only at 127.0.0.1:18823. The database
credential `ledger / local-fixture-only` is a public disposable fixture. There
is no production authentication, TLS termination or authorization system.

| Input or failure | Boundary / check |
|---|---|
| Arbitrary browser site, DNS rebinding | Exact Host/Origin checks, cross-site fetch refusal, per-process CSRF token for mutations, no CORS |
| Gzip bomb, large body, many pending items | Compressed/decompressed/line/row bounds, two upload slots, spool and metadata quotas |
| Reused key with different body or hour | Actual received-byte digest and request binding |
| Duplicate row keys or altered staged values | SQL uniqueness/ordinal/raw-column checks and full raw export hash |
| SQL injection through query parameters | Fixed query shape, project allowlist, exact hex bytes and typed parameters; no arbitrary SQL API |
| HTML-looking source or evidence text | DOM textContent, no dynamic innerHTML; browser-only hostile-title regression; restrictive CSP |
| Process death or lost network response | Durable input/intent, exact-content reconciliation, immutable receipt replay |
| Observed external database mutation | Refuse replacement and retain retryable state |
| A malicious local administrator or second writer ledger | Outside trust boundary; no atomic protection between external writes and publication |

All active HTTP work has timeouts. Exact title queries cover at most 24 hours
and return at most 24 hourly rows. Large/unknown rejected upload bodies are not
fully drained; a sender can receive a transport close rather than a readable
429. Retrying the same immutable identity is how it learns the durable outcome.
Small known bodies are drained up to 64 KiB for reliable backpressure responses.

Evidence contains public aggregate data and disposable identities. Per-process
CSRF tokens are neither rendered nor retained in test reports. Runtime ledgers,
raw downloads, databases and temporary browser videos are ignored. No real
accounts, personal telemetry, cloud credentials or production destinations are
used. A locally malicious process can reach this public-fixture database;
loopback binding is not multi-user isolation.

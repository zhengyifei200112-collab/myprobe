# Dashboard metadata read connections

Public node lists, node details and the visibility lookup before a public history
request need small, current reads while retention and incoming reports write to
SQLite. Previously those reads used the same four-connection pool as writers.
One SQLite writer plus concurrent writes waiting for it can occupy all four
connections, making an otherwise independent WAL read wait for a pool slot.

The aged-history reference run on main `1cfead8` measured overview P95
701.577708 ms and 30-day history P95 2748.276399 ms, exceeding the unchanged
500 ms and 2 s gates. Its failed result and original evidence remain retained.
Slow overview responses coincided with retention catch-up, but that timing alone
does not prove the cause of every slow request. The targeted regressions establish
the connection-queue mechanism; they do not certify the full aged workload.

## Connection ownership

File-backed Stores now own a separate read-only metadata pool with at most one
connection. It handles node snapshots, Agent display metadata, latest latency,
site settings, public visibility and current/fallback traffic usage. The existing
SQL predicates and presentation filtering remain in those methods. Some methods
also serve authenticated node details; moving their reads does not grant access.

This pool is separate from both the four primary connections and the two
[short-lived history readers](HISTORY_READ_CONNECTIONS.md). Reusing the history
pool alone would put the dashboard behind two long historical queries. A second
regression reserves both existing history slots and checks that node metadata
and visibility still complete.

Metadata connections use `mode=ro`, `query_only=ON`, `mmap_size=0`, and a 2 MiB
SQLite page-cache target. The single connection may remain idle for reuse and
is closed with the Store. The cache target does not limit total Go/SQLite memory;
normal process and aggregate memory acceptance still applies. No new environment
setting changes the existing history mapping policy or connection limits.

In-memory Stores and single-DB diagnostic fixtures keep their original shared
pool. Normal migration runs before readers are opened. Restore still activates
the staged database before Store startup; all reader pools close with the Store.

## Consistency and validation

Reads observe committed WAL contents. An uncommitted hidden-node change remains
invisible to readers; after commit a new public lookup returns not found. No
public response cache or alternative database is introduced. IP masking,
private Agent metadata removal, traffic period/reset arithmetic and historical
query admission remain governed by the existing code and contracts.

`TestPublicReadsAvoidWriterQueue` uses the production four-slot capacity: one
reserved writer and three concurrent blocked writes. Overview, settings,
visibility, details and billing fallback must complete while that pressure
remains. `TestPublicReadsAvoidHistoryQueue` separately occupies both long-history
slots. These cases failed before the corresponding isolation was added.
`TestPublicReadVisibilityFollowsCommit` checks committed privacy state, and
`TestPublicReadPoolReadonlyAndClosed` checks read-only access, the connection
bound, mapped-I/O state, writer usability and Store close.

These checks do not replace source-bound API P95 measurements, the original
20-node reference, full data/recovery comparison or steady-memory assessment.
The prior 24-hour/API/HTTP result remains evidence for its original source.

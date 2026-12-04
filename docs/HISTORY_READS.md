# History reads

Metric history with hour-aligned bucket widths uses counts and sums for complete
raw-metric hours. The final result combines those weighted values with retained
rollups. Fractional window edges, pending hours and narrower bucket widths read
their original samples. Visibility checks apply to every source. The public API
and Agent protocol keep their existing fields and range rules.

Migration 053 builds `metric_history_hours` from existing raw rows, excluding
counter anchors in the same way as the previous metric query. It also creates
the invalidation queue, source/anchor triggers and a partial index for legacy
timestamp prefixes that require the previous expression handling. The migration
and its version receipt commit in one transaction. On an existing installation,
startup includes this one-time backfill; its duration depends on the retained raw
data and storage. Raw reports, retained rollups and billing state remain the
authoritative data used by the existing backup and recovery procedures.

Source inserts, updates, replacements, deletes and anchor changes invalidate the
affected hours atomically. Until refresh commits, readers use those hours' source
rows. The background retention transaction refreshes at most 128 pending metric
hours per pass and continues while either retention or derived work remains.
Full retention, used by existing reference and recovery paths, refreshes all
pending hours in its transaction. SQL-generated load fixtures include the same
migration backfill during preparation, before the measured workload begins.

The two short-lived read connections keep their existing 256 MiB per-connection
mapping bound on 64-bit Linux. Hourly aggregation preserves sums and sample
weights; ordinary floating-point rounding can differ in the last few digits
when several source hours contribute to one output bucket. Full-load latency,
sampled RSS and steady-memory acceptance remain separate measurements.

Migration 054 adds a dedicated raw-traffic index whose keys match the existing
`captured_sort_ns, captured_at, id` order. Both canonical and legacy queries keep
their predicates, explicit ordering and counter arithmetic. Retained metric and
traffic indexes include their aggregate payloads behind the node/tier/time seek,
avoiding separate table lookups. The existing indexes remain available to their
other readers and retention operations.

The index definitions and their migration receipt commit atomically. Existing
installations build these indexes during startup; allow time and disk space
according to retained data. A controlled synthetic preimage of about 6.8 GiB
used about 482 MiB of additional index pages. All 240 paired read payloads and
point counts matched in that diagnostic, which included no Agents, browser or
live retention. Its timing and storage figures are observations, not capacity
guarantees. The original complete 20-node load gates and independent memory
conditions still apply to the final candidate.

Migration 055 derives complete retained-traffic hours from the canonical minute
and five-minute source buckets. Four uint32 limbs represent each hour's RX/TX
sums, preserving the previous uint64 wraparound without signed SQLite SUM
overflow. Non-integer payloads and legacy timestamp spellings keep their previous
source conversion and error behavior.

Source inserts, deletes, updates and replacements invalidate affected traffic
hours in the same transaction, including replacements with invalid payloads.
Until refresh commits, pending hours use their exact source buckets. Narrower
resolutions, partial-hour edges and legacy rows retain the original window
semantics; every edge or pending-hour seek uses only its own time boundaries.
Default retention refreshes at most 128 traffic hours per batch; full retention
and recovery paths drain the queue in their existing transaction.

Existing installations perform this derived backfill during startup. The cache
is rebuildable from authoritative traffic rollups; allow startup time and disk
space according to retained data. No API fields, Agent messages, billing records,
reader counts or mapping limits change. Component results from a local Windows
synthetic database are separate from complete runtime, steady-memory and physical
reference acceptance.

Migration 056 replaces the four traffic-hour invalidation triggers with exact
primary-key membership seeks. The previous composite `NOT IN` could scan the
dirty queue when an hour was absent; the new `NOT EXISTS` checks its non-null
node/hour key directly. The migration only replaces trigger definitions and
commits its receipt atomically: it does not rebuild or alter cached hours,
pending work or authoritative traffic. A local controlled 5000-hour queue
comparison measured 120 insertions at about 37.5 ms before and 5.5 ms after;
this component observation does not attribute all native preparation time or
replace full-load qualification.

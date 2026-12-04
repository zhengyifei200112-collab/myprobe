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

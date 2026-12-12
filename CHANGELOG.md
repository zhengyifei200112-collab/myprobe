# Changelog

All notable changes to MyProbe are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and releases
use [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Container frontend build

- Include the fixed Agent install guide in the frontend build stage so its
  source import is available when building container images.

### Bounded Windows disk sampling

- Isolate Windows disk discovery and usage in one-at-a-time, time-limited copies
  of the Agent executable. A slow native disk call no longer holds the main
  collection lock or delays configuration application and other reports.
- Keep actual local fixed-volume measurements in a cache for at most one minute;
  pending, unavailable and incomplete observations are explicit optional report
  metadata. No zero-capacity disk is invented when a probe fails. Linux collection
  and the legacy wire format when metadata is absent remain unchanged.
- Restrict discovery to classified local fixed volumes; network, removable,
  redirected and reparse-point paths are excluded. See
  [Windows disk sampling](docs/WINDOWS_DISK_COLLECTION.zh-CN.md) for limits and
  the distinction between protocol state and the existing dashboard display.

### Version-bound installation entry

- Stop generating floating remote Agent install commands after node creation or
  Token rotation. Without a verified artifact/checksum manifest, the console keeps
  automatic installation disabled and offers the one-time Token and a bundled
  Chinese guide instead. Query parameters and connection settings cannot select a
  download source.
- Do not turn stable-release comparisons into executable update commands without
  artifact evidence. This changes embedded UI resources and requires a new Server
  artifact; prior candidate binary acceptance does not transfer automatically.

### Network result admission under storage contention

- Capture network-result receipt on the authenticated Server socket before
  queued database work. A preceding slow commit no longer expires a result
  already received within its task lease; genuinely late arrivals stay rejected.
- Keep FIFO processing, durable-commit ACKs and connection-epoch checks. Bound
  each connection to 64 queued envelopes and close on overflow or disconnect,
  canceling pending work so unacknowledged results can be replayed.
- This fixes a locally reproduced admission failure; it does not establish
  full 20-node capacity or steady-state memory acceptance.

### Retained traffic history hours

- Read complete retained-traffic hours from derived integer summaries, preserving
  exact uint64 counter addition, negative-value clamping, legacy timestamps and
  complete-bucket window rules. Dirty hours and window edges keep source reads.
- Migration 055 backfills the summaries and atomic invalidation triggers. Default
  retention refreshes at most 128 dirty traffic hours per batch; full retention
  drains derived work in its transaction. Existing migrations and source rows
  remain unchanged.
- Preserve two history readers and their existing mapping limits. Local component
  measurements do not establish full-load latency or steady-memory acceptance.
- Migration 056 bounds every traffic-hour invalidation membership check to its
  exact primary key, avoiding a scan when a new dirty hour is absent. It preserves
  existing cached hours, pending work, source data and invalidation behavior.

### History read access paths

- Read raw traffic in its existing full timestamp and row identity order from
  a dedicated counter index, avoiding an extra sort of equal-time keys.
- Cover retained metric and traffic payloads with migration 054. Preserve
  counter resets, timestamp compatibility, visibility, bucket boundaries and
  all source rows; startup includes index construction on existing databases.
- Keep full-load latency and steady-memory acceptance separate from controlled
  index comparisons. See [history reads](docs/HISTORY_READS.md) for storage costs.

### Raw metric history hours

- Serve complete raw-metric hours from weighted sums and counts for history
  buckets divisible by one hour, reducing repeated scans of individual reports.
- Invalidate affected hours in the same transaction as source and counter-anchor
  changes; read pending hours and exact window edges from their source rows.
- Migration 053 backfills the derived state atomically. Retention refreshes at
  most 128 pending metric hours per batch while retaining the existing reader
  limits and traffic accounting rules. See [history reads](docs/HISTORY_READS.md).

### HTTP dispatch cancellation

- Preserve request cancellation and deadlines when SQLite returns its native
  interrupt during dispatch reads, transaction startup or insertion.
- Recheck cancellation after acquiring the initial writer, including successful
  acquisition, before continuing to business writes. Preserve unrelated database
  failures and completed outcomes.

### Dashboard read isolation

- Keep public node snapshots, site settings, visibility checks and billing reads
  responsive when concurrent writes occupy the primary SQLite pool.
- Use one read-only metadata connection, separate from the two long-history
  readers, with mapped I/O disabled and a 2 MiB SQLite page-cache target.
- Preserve committed visibility changes, IP masking and existing billing rules;
  the actual aged-load performance and steady-memory gates remain separate.

### HTTP dispatch diagnostics

- Distinguish expiry before HTTP dispatch from expiry during dispatch in private
  last-cycle health diagnostics, with measured assignment-read, queue and call times.
- Preserve one aggregate log record for incomplete due cycles so transient
  scheduler evidence survives the next health snapshot without logging targets or identifiers.

### HTTP session cancellation

- Let expired HTTP dispatch and result operations return while another operation
  holds the session HTTP mutex, so canceled work does not pin dispatch workers.
- Preserve the five-second dispatch window, pending-task ownership, current-session
  result checks and first-result persistence rules.

### HTTP result writer contention

- Keep a valid completed HTTP probe result eligible while transient SQLite writer
  contention clears, using the existing bounded writer reservation policy.
- Recheck current service revision, enablement and node assignment before storing
  only the first result; preserve caller cancellation and the original receipt time.

### Canceled Gateway writes

- Let a canceled or expired write return while waiting for the session writer,
  and avoid passing that stale queued operation to a still-usable WebSocket.
- Preserve normal v1/v2 writes and the original dispatch deadline.

### Completed network probe delivery

- Retain an already generated network probe result when its task connection is
  canceled during queue admission, so it remains eligible for delivery after
  reconnection until the original task deadline.
- Keep early cancellation, queue capacity, shutdown and ACK fencing unchanged.

### HTTP task dispatch deadlines

- Start a live HTTP task's execution window after acquiring the SQLite writer,
  so a busy database does not expire a short check before it reaches the Agent.
- Recheck service revision and node assignment before committing the task.


### History reader memory budget

- Limit each 64-bit Linux history reader to 256 MiB of mapped database address
  space, for at most 512 MiB across the two-reader pool. Larger database regions
  continue using buffered reads; the existing mmap opt-out remains available.
- Keep queries, data formats, visibility and reader closure unchanged. The lower
  mapping limit reduces active working ranges, while final-source performance
  and long-run memory remain subject to their existing acceptance checks.

### Dashboard node details

- Keep expanded dashboard nodes in compact rectangular cards, showing resource
  capacity, traffic and recent latency together. Secondary facts remain available
  under “更多信息”; desktop layouts show three or four cards per row.
- Reserve bold text for node names; metrics, status, pricing and card actions use
  regular weight so routine details do not compete with the title.

### Traffic history memory

- Read historical traffic counters in exact chronological order and accumulate
  graph buckets as rows arrive, avoiding complete raw-counter buffers and copies.
- Keep raw and retained traffic scans in one read snapshot so concurrent retention
  cannot omit or double-count traffic. Preserve reset handling, equivalent
  timestamp spellings, visibility, cancellation and existing billing behavior.

### Release publication

- Keep candidates as drafts until all eleven program assets, checksums and both
  versioned container images have been verified. Add a source/asset/image manifest.
- Resume matching partial drafts without replacing existing assets; published
  releases are verified and reused. Upload conflicts and unknown outcomes retain
  the existing bytes. Publication uses no destructive asset clobber.
- Promote stable `latest` images only after the complete release is public;
  prereleases and older stable versions do not replace the current stable latest.
  A failed latest promotion can be retried without rebuilding or republishing.

### Offline legacy rollback preparation

- Add an offline `rollback-prepare` command and Linux amd64/arm64 and Windows
  amd64 release assets. It prepares a separate, verified schema-013 backup with
  three history lookup indexes, retaining the original file and stored content.
  It rejects incomplete or unexpected migration histories and never replaces an
  existing destination. This prepares an old restore point; it does not downgrade
  a newer application database or preserve subsequent writes.

### Retained latency hour summaries

- Reduce retained latency reads for long history windows with weighted hour
  summaries, transactionally invalidated source hours and bounded refresh.
  Migration 052 backfills existing retained history and adds summary storage.

### Joint runtime and startup evidence

- Server startup logs include restore, database open, initial retention, and listener phases with elapsed times for completed phases.
- The opt-in joint harness reconciles Agent messages with receipts and database rows, records request timings by fixture node, and checks owned Server processes have exited before releasing test data.

### Agent test observation

- Complete private message lifecycle observations for transport diagnostics while retaining existing wire sequences, HTTP fallback sampling and reliable network-result delivery. Production observation remains disabled.

### Current certificate reminder work

- Evaluate enabled alert rules and synchronize current certificate definitions without revisiting closed, disabled history on every tick. Administrative history and permanent fingerprint deduplication remain complete.
- Add original forward migration048 partial indexes; retain the global new-identity limit, receipt history and backup/recovery behavior.

### Bounded host history catch-up

- Start after one closed raw minute, up to eight complete node/five-minute groups and bounded expiry pruning; continue host and HTTP catch-up in separate transactions with yields and error backoff.
- Add forward migration049 for durable traffic-anchor identities without raw-history backfill; retain fractional capture ordering, atomic rollup/prune/anchor commits and rollback of failed batches.
- Keep processed counter anchors as traffic baselines without counting them again in metric history or recreating already promoted minute buckets; initialize covered legacy anchors on the first catch-up pass.


### Bounded report writer reservation

- Report ingestion retries exact SQLITE_BUSY only while acquiring its initial writer, at most three attempts with cancellable waits. No reads, business mutations, COMMIT or other error classes are replayed; traffic/deduplication and ACK-after-commit remain unchanged.

### Isolated historical read connections

- File history uses at most two short-lived read-only connections, keeping the four primary connections available for reports and workers; in-memory stores retain the existing pool.
- On64-bit Linux, bounded mappings close with readers. MYPROBE_HISTORY_MMAP_ENABLED=false keeps buffered reads with the same read-only pool and bounds. Existing queries, payloads, migrations and retention remain unchanged.
- Upgrade the SQLite Go driver from v1.39.1 to v1.42.2 to close Rows cancelled while returning the first result and finish the interrupt before reusing a connection, preventing pinned WAL readers and cancellation leaking into the next query. SQLite remains 3.50.4 and transitive dependency versions are unchanged.

### Covering historical reads

- Add original forward migrations050/051 for retained latency and raw metric/latency/traffic covering indexes; preserve source rows, existing unique/retention indexes and exact equal-time order.
- Read bounded projections from indexes while retaining weights, nulls, scopes, counter resets and integer totals. Index creation adds startup/write/disk costs on populated data; current native20-node performance is verified separately.

### Bounded historical queries

- Aggregate latency sources before metadata joins, seek explicit historical target/kind/time ranges and avoid repeated visibility lookups.
- Overlap node-history components under a shared two-reader limit; retain cancellation and join all readers before returning. Sort traffic counters once with exact-time/text/row-order ties.
- Preserve weighted statistics, null observations, hidden-node scopes, time bounds, traffic resets and integer totals. Current20-node performance and same-source24h remain separate acceptance gates.

### Official release awareness

- Add private stable-release comparisons for Server and last-advertised Agent versions, bounded shared cache/cooldown and optional daily checks.
- Keep unavailable, stale and unknown evidence explicit; software ordering does not assert protocol compatibility. Release links and installer guidance remain advisory.

### Private diagnostic exports

- Add administrator previews of explicitly redacted diagnostic snapshots and audited downloads of the same frozen bytes, bound to one login session with five-minute expiry and bounded memory.
- Keep credentials, paths, addresses, names, payloads and arbitrary version labels out of exports; busy observers remain unavailable. Full current-source verification and production acceptance are tracked separately.

### Agent contact and metric freshness

- Persist authenticated current-session heartbeats and independent HTTP fallback contact without generating metric samples or report receipts.
- Separate contact time, capture freshness and report ingress in node status and pages, preserving resource-alert freshness requirements.

### Network probe evidence

- Add mutually negotiated v2 address-family and bounded ICMP packet execution, durable connection-fenced receipts, migration045 and configuration-v3 requested profiles.
- Preserve actual family/count coverage in NQS2 archives and scoped comparison; legacy history stays unknown, incomplete ICMP counts remain partial and TCP packet loss is inapplicable.
- Keep legacy auto/single-packet paths and explicit unsupported-session provenance. Current-source native/browser/race, capacity and continuous-operation acceptance are checked separately.

### Scheduled backups

- Optional daily encrypted local backups use independent passphrase files, durable date claims, owned retention and asynchronous private controls.
- Isolated restore verifies database integrity and notification-credential decryption before recording recovery evidence; interrupted jobs generate durable failure reminders.
- Original migration039 adds backup jobs and system notifications. Current source validation and full recovery/capacity acceptance remain separate.

### Agent runtime evidence

- Negotiate sampling configuration application with current-connection/revision/nonce fences; show actual committed report transport in private node diagnostics.
- Keep sampling and upload independent, discard old-generation samples and retain legacy HTTP acknowledgement configuration without recursive sampling locks.
- Add forward-only migration040 without inventing historical configuration or ingress evidence. Full recovery, capacity and production acceptance remain separate.

### Fixed

- Reject unsupported database migration histories before staging or activating a
  restore, and before opening an existing database for writes. Preserve supported
  older upgrades and avoid echoing untrusted migration names in errors.

- Keep the network-quality comparison entry visible on narrow dashboard headers
  with an icon when mobile styles hide button text; retain its accessible name.

- Match cached reports against the existing nanosecond capture key, preventing
  duplicate history when retained UTC timestamp text has trailing fractional zeros.
  Preserve original timestamps and reject conflicting payloads for the same instant.
- Preserve unchanged network target assignments and their active probe tasks during node batches. Compare preview expiry and replay retention at exact UTC nanosecond boundaries.

- Give authenticated database backup/restore transfers a bounded 15-minute
  transport and processing budget so slow transfers can return their result.
  Preserve earlier request deadlines and stop archive reads after cancellation.
- Retain at most32 immutable completed network-result envelopes until exact current-socket application ACK or original task expiry. Retry unchanged results after loss/reconnect without re-executing probes, and reject unsupported-channel replay, overflow and late shutdown completion.

- HTTP scheduler diagnostics measure start delay from the original tick while
  selecting current valid slots; the health page displays that delay.

- HTTP transport failures remain accessible in private diagnostics. Recreated
  services fence old incident and delivery snapshots even when revisions restart.

- Expired HTTP history drains in bounded batches with retry, preserving its
  monotonic retention floor and existing host history semantics.

- HTTP connection resets, early connection closure and truncated responses now
  count as failed observations instead of inflating service success rates.

- Empty and future-only notification delivery polling no longer reserves the SQLite
  writer; due jobs and expired leases retain transactional checks and recovery.

- Patch pinned Vue, Vite and compatible CSS/source-map dependencies to address
  known dependency advisories; CI now rejects moderate or higher npm audit findings.

- Agents now apply welcome configuration and independently schedule collection and
  reporting, including interval updates on existing connections and HTTP fallback.
  Interval-only settings preserve local interface/mount selections. Upgrade Agents
  to obtain this behavior; management saves confirm desired configuration.
- Exact cached metric replays refresh last contact without duplicating history.
  Distinct late captures remain in history without moving latest metrics or traffic
  counters backwards; conflicting payloads at an existing capture time are rejected.


### Added

- Public, private-share and administrator network comparison dialogs select up to
  eight observers and scoped target aliases, with bounded aligned RTT/failure/coverage
  charts, explicit unknown evidence, local-time ranges and a completed evening preset.

- Network-quality series share the authorized range snapshot, bound each observer
  to 2000 UTC-aligned points and retain truthful unknown/clipped/failed gaps.
  Point distributions retain sample weights; range jitter crosses graph boundaries.

- Scoped public, password-share and administrator network-quality summary routes
  compare up to eight nodes in one read snapshot, with explicit privacy projections,
  availability, sample weights and quantile bounds. Series and comparison UI follow.

- Network quality stores bounded raw/minute/five-minute history with atomic
  archival, weighted histogram quantiles and gap-aware jitter. Migration 044
  preserves monotonic retention floors; private health reports the independent
  catch-up worker. Public quality routes, comparison UI and capacity remain pending.

- Network probes keep immutable assignment epochs and unique current-slot tasks
  across restart, atomically accept and acknowledge results, and distinguish
  offline retry from uncertain sends. Historical coverage and quality statistics
  remain separate follow-up work; migrations 042/043 establish new evidence boundaries.

- Private system and node diagnostics show actual process identity, database/WAL,
  scheduler and cleanup observations, Agent connections, notification queues and
  encrypted-backup generation. Missing evidence remains unavailable; login/reload
  preserves diagnostic navigation and refresh failures mark old values stale.

- HTTP service health now distinguishes healthy, degraded and unknown observers;
  private incidents and certificate reminders reuse durable notification delivery.
  Maintenance-aware statistics retain both raw and adjusted counts. Migrations
  034–038 add service-alert, certificate, diagnostics and retention indexes.

- Optional HTTP/HTTPS service checks use negotiated v2 Agents, bounded requests,
  private service configuration and durable observed/missing statistics. The
  five forward-only migrations 016–020 require a verified pre-upgrade backup.
  Service incident notifications, maintenance accounting and certificate reminders
  remain separate follow-up work.

- Node detail timelines link retained reporting observations, reboot hints and private
  incident/maintenance/configuration events with pageable, keyboard-accessible curve
  navigation. New migrations 041 and 047 add exact timestamp indexes without changing
  original evidence or Agent protocol; back up before index creation.

- Durable bounded notification aggregates retain member attempts, frozen content and
  destinations, authenticated incident/aggregate links, and shared channel retry waits.

- Incident silence supports explicit expiry/cancel and acknowledgement-with-silence;
  maintenance and silence combine while evaluation and genuine recovery continue.

- Private incident acknowledgement records actor, time and note with replay-safe
  actions; acknowledgement does not resolve or silence the fault.

- Confirmed maintenance windows freeze selected members, retain timezones/reasons,
  support revision-aware cancellation and idempotent retries, and expose combined
  incident/delivery suppression context without inventing recovery.

- Scoped alert policies select nodes or all/any tags with stable keys, priorities,
  inheritance previews and runtime application status; legacy rules retain their
  incident/delivery identities when mapped into policies.
- Versioned policy export/import uses explicit reference mapping, confirmation-bound
  previews, transactional reference checks and persistent idempotent retries.

- Legacy integer prices without a configured currency remain editable and preserve
  their original minor units until a valid currency is selected.

- Human-readable amount, billing-cycle, bandwidth, traffic and duration editors,
  with exact integer conversion and explicit rejection of unsafe numeric values.
- Currency-aware public prices and local timezone guidance when editing expiry;
  saving an unchanged expiry preserves its original timestamp precision.
- Public dashboard search, intersecting tag/status filters, explicit target-based
  sorting, shareable query links and remembered presentation preferences.
- A keyboard-accessible node comparison table with a sticky identity column on
  small screens, and throttled live ordering that pauses during list interaction.
- Distinct waiting, interrupted-report and stale-data states, public attention
  reasons, and filtered totals that exclude stale samples from live rates.
- Transactional node batch configuration previews with ownership, ten-minute
  expiry, revision conflicts, persistent idempotency and atomic audit recording.
- Administrative batch selection across pages for tags, visibility, sampling
  configuration and additive/removal/replacement probe-target assignment.

- Accessible node ordering with up/down controls, Alt+arrow shortcuts, position
  announcements and explicit cancel/save. Complete-list saves reject stale order
  changes, commit ordering and audit atomically, and safely replay lost responses.


- Node-detail API foundation: a non-cacheable single public-node endpoint reuses
  visibility and privacy filtering. Public and scoped-share history endpoints accept
  bounded absolute times, return interval metadata and omit partial retention buckets.
  A fixed public detail page supports URL-persisted time selection, separate linked
  charts, gap display and zoom/reset controls. Authenticated administrator detail
  supports hidden nodes and preserves the destination across login and session expiry.


- In-development migration 015 introduces separate incident, notification delivery
  and attempt storage, with compatibility import of existing active/pending states.
  This foundation must ship together with the new evaluation and delivery engine;
  it is not yet a completed incident-center release.



- A server-persisted Settings Center for site identity, dashboard copy, browser title,
  logo/favicon, footer links, Light/Dark/System themes, five accent presets, and
  independent public, admin, and login background presentation.
- A public read-only settings endpoint so branding and appearance can load before
  authentication without exposing administrator-only data.
- A unified Vue design system with semantic light/dark/system-ready tokens and
  accessible primitives for controls, surfaces, overlays, navigation, and feedback.
- Node creation and Agent token rotation now show a ready-to-copy Linux one-click
  Agent installation command using the current Server URL.
- Site settings now support a custom reverse-proxy-safe Agent connection address,
  public dashboard title/description, and sanitized header/footer content.
- Ping and TCPing targets can now be assigned directly to selected nodes from either
  the target editor or the node editor.
- A unified notification workspace supports encrypted Webhook, Telegram, Discord, and
  STARTTLS SMTP channels, test delivery, alert rules, reusable templates, recovery
  notifications, cooldowns, deduplication, and delivery history.
- Optional GitHub OAuth authentication uses single-use expiring state values and a
  case-insensitive username allowlist while retaining password login as a safe fallback.
- Reviewed Nginx and Cloudflare configuration provides the production HTTPS domain,
  WebSocket upgrades, real-client-IP handling, HSTS, and certificate renewal hooks.

### Changed

- Existing site settings JSON upgrades in place with complete defaults and legacy
  dashboard-copy compatibility; no database table migration is required.
- Redesigned the administration shell and node-management workspace with a calmer
  responsive layout, focused node metadata, grouped settings navigation, an add-node
  sheet, read-only configuration summaries, compact action menus, and accessible
  confirmations for destructive node operations.
- Redesigned the public dashboard around four focused summary cards and adaptive
  one/two/three-column node cards, with an optional four-column compact ultra-wide
  layout, prioritizing health, resources, network rate, and clear offline reporting
  while preserving detailed traffic, latency, and history views.
- Removed the standalone target-group screen from the administration UI; existing
  group assignments are migrated forward into direct node-target assignments.
- Unified the public dashboard's Apple-inspired information hierarchy across compact
  and detailed node-card modes, typography, badges, traffic, resources, latency, and
  responsive layouts.
- Increased dashboard typography and numeric hierarchy, tightened the node-toolbar
  spacing, and replaced character glyphs with a consistent responsive SVG icon set.
- Replaced platform-dependent flag emoji with bundled country flag artwork.
- Standardized percentages, byte totals, transfer rates, latency, temperatures, load,
  process counts, uptime, and chart tooltips across the dashboard and history views.
- Polished public and administration layouts at phone, tablet, laptop, desktop, and
  ultra-wide breakpoints, including safe-area handling and reduced-motion behavior.

### Fixed

- Unified notification and GitHub OAuth form controls with the larger design-system
  sizing, rounded surfaces, spacing, hover states, and accessible focus treatment.
- Reworked long-range history aggregation to avoid a correlated rollup scan that could
  leave node history charts waiting indefinitely on larger SQLite databases.
- Aligned public node facts, resource usage, network rates, and hardware capacity to a
  shared three-column grid, with responsive one/two/three-column node cards and an
  optional four-column compact layout on ultra-wide screens.

## [0.2.1] - 2026-07-22

### Changed

- Fresh Server installations and the default Compose configuration now expose
  `http://SERVER_IP:25775` directly, while an explicit reverse-proxy mode retains
  loopback binding and HTTPS-only session cookies.

## [0.2.0] - 2026-07-22

### Added

- A dedicated Agent container image and Linux host-monitoring Compose template now
  expose host metrics through read-only mounts while retaining outbound-only Agent
  communication.

### Fixed

- Agent containers no longer inherit the Server `/healthz` check, include the `ping`
  utility required by Ping tasks, and report logical host mount paths instead of the
  container bind-mount prefix.

## [0.1.1] - 2026-07-22

### Fixed

- Docker release builds now copy Vite output from the configured embedded asset path,
  with a pull-request container build preventing regressions before a release tag.

## [0.1.0] - 2026-07-22

### Added

- Multi-path deployment with a checksum-verifying Linux one-click installer for Server
  and Agent, lifecycle commands, published GHCR images, binary instructions, and
  Chinese installation documentation.
- Complete Simplified Chinese README covering features, deployment, configuration,
  security, development, and maintenance workflows.
- Repository governance baseline for GitHub Flow, Conventional Commits, code ownership,
  structured issues and pull requests, dependency updates, security reporting, and
  repeatable releases.
- Original Go Server and Agent, Vue dashboard, SQLite persistence, realtime monitoring,
  historical rollups, administration, alerts, sharing, maintenance, and deployment
  packaging.

[Unreleased]: https://github.com/zhengyifei200112-collab/myprobe/compare/v0.2.1...HEAD
[0.2.1]: https://github.com/zhengyifei200112-collab/myprobe/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/zhengyifei200112-collab/myprobe/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/zhengyifei200112-collab/myprobe/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/zhengyifei200112-collab/myprobe/releases/tag/v0.1.0

### Incident queue development (unreleased)

- Decouple incident evaluation from notification delivery with transactional jobs,
  four leased workers, bounded retries, safe error classifications and Retry-After.
- Preserve incident tracking when channel decryption is unavailable. This draft
  work still requires freshness validation and administrator workflow completion.

- Fix notification center form save buttons to submit, and make new-rule recovery
  windows follow trigger duration unless explicitly overridden.

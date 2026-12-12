# Agent protocol v1

The v1 runtime contract below remains unchanged. An opt-in v2 HTTP-check contract
is being developed in [HTTP service monitoring](HTTP_SERVICE_MONITORING.md).
The Server offers `/api/v2/agent/ws` with explicit v2 envelopes and a capabilities
array in its welcome. HTTP capability requires `MYPROBE_HTTP_PROBES_ENABLED=true`
on the Server and explicit Agent support; do not send HTTP tasks
to v1 Agents or assume that a v2 connection establishes HTTP execution support.

The independent `config_apply.v1` optional v2 capability manages sampling periods
only. Mutually negotiated peers receive `welcome.runtime_config` and live `config`,
then acknowledge actual application with `config_applied`. Revision, connection
generation, nonce and exact values fence current proof. Unnegotiated v1/v2 peers
receive no new frames. See [Agent runtime evidence](AGENT_RUNTIME_EVIDENCE.md) for
the payload, independent collection/report semantics and released-Agent checks.

Private service diagnostics use already admitted HTTP results, not a new Agent
request. Failure categories identify available evidence; the Agent still reports
only total duration, not DNS/TCP/TLS phase timing or resolved addresses. See
[service diagnostics](SERVICE_DIAGNOSTICS.md) for the protected history/navigation
contract and Server-only migration 036. No new public or Agent fields are required.

The independent `network_probe.v1` v2 capability negotiates `network_task` and
`network_result` for typed Ping/TCP probes. The current Server enables this after
schema initialization; both Hello and Welcome must explicitly agree. Requested
family and packet limits are immutable task inputs, while result family/counts
are actual optional evidence. No resolved address or tool output is returned.
v1 remains unchanged; unsupported advanced profiles are recorded as a Server
dispatch decision without executing in a different family. Result admission is
fenced by the current authenticated connection generation; ACK follows the
atomic receipt/sample commit. The Agent retains up to 32 completed result envelopes
in memory until their exact ACK or original task expiry; retries preserve the
sequence and body and require a current mutually negotiated socket. It has no
durable result retry queue. See [bounded result delivery](NETWORK_RESULT_DELIVERY.md)
and [network evidence](NETWORK_PROBE_EVIDENCE.md) for exact contracts,
timeouts, packet semantics, idempotency and native test limitations.

## Transport

- Primary: `GET /api/v1/agent/ws` using WebSocket.
- Fallback: `POST /api/v1/agent/report`.
- Authentication: `Authorization: Bearer <agent-token>`.
- Production deployments must use HTTPS/WSS.
- JSON messages use UTF-8 and have a maximum accepted size of 256 KiB.

## Envelope

```json
{
  "version": 1,
  "type": "report",
  "sequence": 42,
  "sent_at": "2026-07-20T12:00:00Z",
  "payload": {}
}
```

New envelopes receive monotonically increasing `sequence` values for the life of
an Agent process. A delivery retry reuses its original value. The Server uses it
for diagnostics and acknowledges the accepted envelope's sequence; a later ACK
does not cumulatively acknowledge earlier pending network results.

## Agent to server messages

### `hello`

Identifies the agent version, host identity, supported capabilities, operating system,
architecture, and collection interval.

### `report`

Carries absolute resource values and network counters plus elapsed-time-derived rates.
Percentages are included for display convenience but never replace absolute values.

Windows Agents may additionally send `disk_collection`: `state` is `pending`,
`unavailable` or `cached`. Pending/unavailable observations have no disk values or
cache timestamps. Cached observations contain nonzero capacities, `observed_at`
and `expires_at` (at most one minute apart), plus optional `incomplete` when some
local volumes could not be measured. A failed refresh does not extend expiry;
expired values are omitted. These timestamps describe the disk observation,
independently of the containing report's `captured_at`.

The field contains status and timestamps only, with no new host, path, address or
credential fields. Legacy Agents and non-Windows collectors omit it. JSON peers
that ignore additive optional fields still receive ordinary disk measurements;
this does not add an envelope type, protocol version or database migration. The
current dashboard and aggregated disk history do not yet expose these states as
separate labels/gaps; an empty disk list must not be interpreted as measured zero
capacity. See [Windows collection limits](WINDOWS_DISK_COLLECTION.zh-CN.md).

### `ping_result` and `tcping_result`

Return the task ID, target ID, latency, success state, error class, and completion time.

### `heartbeat`

Keeps an otherwise idle connection alive. Regular reports also count as heartbeats.

Current Agents send the existing heartbeat envelope every five seconds, independently
of metric collection/report periods. The Server commits authenticated contact for
the current socket generation before acknowledging it. A heartbeat does not create
a metric sample, report-ingress record or configuration-application receipt. Old
Agents keep their existing envelope/cadence; there are no new required wire fields.
When no socket is available, current Agents independently repeat the existing
authenticated HTTP hello every five seconds with a bounded request. The Server
stores metadata and contact together; HTTP contact does not create a socket or
claim a report transport. This also works while a preferred socket dial is pending.

## Server to agent messages

### `welcome`

Confirms authentication, server time, reporting interval, and connection ID.

### `ack`

Acknowledges the latest accepted sequence. HTTP hello/report responses remain plain
acknowledgement objects and may additionally contain `config` with the current
collection/report intervals. Older agents ignore this optional field; newer agents
accept older responses without it, including empty HTTP success responses.

### `config`

Updates collection/report intervals, monitored interfaces and mount points.
Intervals are independently validated in the range 1–3600 seconds. An omitted or
invalid interval leaves its current value unchanged. Omitted interface/mount lists
preserve local Agent selections; explicit empty lists reset to automatic discovery.

Agents advertising `config.intervals.v1` apply both welcome and subsequent config
messages. They collect independently of reporting, retain only the latest successful
sample, and preserve its `captured_at` on repeat uploads. Intermediate samples are
not buffered for replay when collection is faster than reporting. Shortening an
interval restarts its timer immediately; an already running collection or upload
finishes within its existing timeout. Collection starts immediately on Agent startup.

The server refreshes desired WebSocket intervals on the next report or heartbeat
(the Agent heartbeat interval is 25 seconds). HTTP fallback receives them on the
next hello/report response. This is eventual application, not a synchronous Agent
acknowledgement of a management save. Exact cached replays refresh last contact without adding history. Distinct late
captures remain in history without overwriting newer metrics or changing traffic
accounting. A different payload at an existing capture time is rejected.
Capture time remains the basis for determining data freshness. Agents released
before this capability must be upgraded to obtain independent interval behavior.

### `task`

Schedules a typed Ping or TCPing operation. Arbitrary commands are not supported.
Tasks carry a short expiry, strict timeout, validated host, and (for TCPing) a valid port.
The agent caps concurrent probes and invokes the operating system's fixed `ping` program
without a shell; TCPing uses a direct socket connection.

## Connection lifecycle

1. Agent connects with a bearer token and sends `hello` within five seconds.
2. Server replies with `welcome` and the effective configuration.
3. Agent sends reports and reads tasks concurrently.
4. Both peers maintain read deadlines and Ping/Pong heartbeats.
5. Agent reconnects using exponential backoff with jitter, capped at one minute.
6. When WebSocket is unavailable, reports use HTTP without disabling reconnect attempts.

## Compatibility

- Unknown fields must be ignored.
- Unknown message types return a protocol error without terminating a healthy connection.
- Breaking changes require a new versioned endpoint and envelope version.

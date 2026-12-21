# Agent protocol, version 1

This is the contract between the agent and the DockWorthy API. The agent's side of it is
[internal/protocol](internal/protocol/protocol.go). The API accepts any agent that follows it, so
a change here must stay backward compatible: new fields are optional, and existing fields keep
their names and meanings. A change that can't do that becomes version 2, sent to new paths.

Every request is a `POST` with a JSON body, `Content-Type: application/json` and
`Authorization: Bearer <DW_HOST_TOKEN>`. A `2xx` answer means it was accepted. The agent retries
after a `5xx`, a `429` or a network error, backing off up to 5 minutes, and drops the request
after any other `4xx`. It keeps at most 100 unsent events, dropping the oldest.

## `POST /v1/ingest/heartbeat`

Sent once a minute. The API marks a host offline when heartbeats stop.

| Field | Type | |
| --- | --- | --- |
| `host_name` | string | `DW_HOST_NAME` |
| `agent_version` | string | such as `0.2.0` |
| `uptime_sec` | integer | seconds since the agent started |
| `running` | integer | containers that are running |
| `containers` | array of Container | every container, running or not |

## `POST /v1/ingest/event`

Sent when a container fails, while it stays failed, and when it recovers.

| Field | Type | |
| --- | --- | --- |
| `time` | RFC 3339 time | when it happened |
| `reason` | string | one of the reasons below |
| `container` | Container | |
| `exit_code` | integer | |
| `oom_killed` | boolean | |
| `finished_at` | string, optional | Docker's `State.FinishedAt` |
| `labels` | object, optional | only `org.opencontainers.image.revision`, `org.opencontainers.image.source` and `com.docker.compose.service` |
| `repeats` | integer, optional | how many more times it failed since the last report |
| `since` | RFC 3339 time, optional | when the problem began |
| `logs` | string, optional | the end of the container's logs, redacted, at most 64 KB |
| `health` | Health, optional | the container's own health check, when it has one; sent with logs |

Reasons:

- `exit`: stopped with a non-zero exit code, not by request.
- `oom`: killed for running out of memory.
- `unhealthy`: its health check failed.
- `crash_loop`: it keeps restarting.
- `unresolved`: a reminder that an earlier problem is still going on.
- `recovered`: it has run cleanly for `DW_RECOVERED_AFTER` since the problem.

## Container

| Field | Type | |
| --- | --- | --- |
| `id` | string | the first 12 characters of the container id |
| `name` | string | |
| `image` | string | the image reference it was started from |
| `image_digest` | string, optional | the registry digest, empty for local builds |
| `state` | string | Docker's state, such as `running` or `exited` |
| `status` | string, optional | Docker's status text, such as `Up 3 days (healthy)` |
| `started_at` | string, optional | Docker's `State.StartedAt` |

## Health

| Field | Type | |
| --- | --- | --- |
| `status` | string | Docker's health status: `healthy`, `unhealthy` or `starting` |
| `test` | string, optional | the health check's command, redacted |
| `failing_streak` | integer, optional | how many checks in a row have failed |
| `checks` | array, optional | the last 3 runs, oldest first: `end` (string), `exit_code` (integer) and `output` (string, redacted, at most 1 KB) |

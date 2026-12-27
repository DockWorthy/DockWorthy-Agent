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
| `agent_version` | string | such as `0.3.2` |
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
| `setup` | Setup, optional | how the container was set up (0.5.0 and later), as far as `send` allows |
| `recheck` | string, optional | the ID of the recheck this event answers (see below) |

Reasons:

- `exit`: stopped with a non-zero exit code, not by request.
- `oom`: killed for running out of memory.
- `unhealthy`: its health check failed.
- `crash_loop`: it keeps restarting.
- `unresolved`: a reminder that an earlier problem is still going on.
- `recovered`: it has run cleanly for `DW_RECOVERED_AFTER` since the problem.
- `ok`: only with `recheck`: it is running and its health check, if any, isn't failing.
- `stopped`: only with `recheck`: it is stopped without an error (exited with code 0, created or
  paused), or it no longer exists (`state` is then `removed`).

An event with `recheck` says how the container is now, whatever was reported before, and carries
logs and health when it is failing. The API answers it even for a container whose alerts are
ignored, and drops one whose recheck it doesn't know or has already had an answer to.

## `POST /v1/ingest/commands`

Agent 0.3.0 and later send this every 10 seconds, with the body `{}`, to ask whether the API
wants anything. The answer is `200` with a JSON object; unknown fields are for newer agents and
are ignored. `204` means nothing is wanted. An API without this endpoint answers `404`, and the
agent then asks only every 5 minutes.

| Field | Type | |
| --- | --- | --- |
| `recheck` | array, optional | containers to look at again now: `id` (string) and `container` (the name) |
| `dismiss` | array of strings, optional | names of containers whose problem someone deleted |
| `send` | object, optional | what the user lets agents send with a failure (0.5.0 and later) |

`send` holds four booleans: `logs` (logs and health check results), `ports` (published ports and
network mode), `mounts` (mounted folders and volumes) and `limits` (restart policy and count, and
memory limit). The agent asks as it starts, keeps the last answer across restarts, and obeys it for
the events that follow. Until the API has ever answered with `send`, it sends logs and no setup.

For each recheck the agent inspects the container and sends an event with `recheck` set to its
`id`. If the container had an open problem and is now well (its health check passes, or it has
none and has been up a minute), the reason is `recovered` rather than `ok`, without waiting for
`DW_RECOVERED_AFTER` (0.3.1 and later). A container that Docker has restarted 3 times or more, the
last within 5 minutes, was only caught between crashes: the reason is `crash_loop` even though it is
running, and it isn't `recovered` until it has been up for `DW_RECOVERED_AFTER`, or 5 minutes if that
is longer (0.3.2 and later). A recheck is given to the agent once; one that isn't answered is shown as
unanswered.

For each name in `dismiss` the agent (0.4.0 and later) treats that container's open problem as
closed for alerting: its next failure is sent as a new one. No `recovered` event follows for the
deleted problem. If it stays failed with nothing new happening, the usual `unresolved` reminder
still comes, one reminder interval after the deletion. Each name is given to the agent once.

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

## Setup

It never holds environment variables, the container's command, or labels. A field that `send`
rules out is absent or null; an empty array means there are none.

| Field | Type | |
| --- | --- | --- |
| `ports` | array, optional | published ports, at most 30: `container` (such as `5432/tcp`) and `host` (such as `8080` or `127.0.0.1:8080`; absent when Docker picks) |
| `mounts` | array, optional | at most 30: `type` (`bind` or `volume`), `source` (host path or volume name, redacted), `target` (path in the container, redacted) and `read_only` |
| `network_mode` | string, optional | Docker's `HostConfig.NetworkMode` |
| `restart_policy` | string, optional | such as `no`, `unless-stopped` or `on-failure:5` |
| `restart_count` | integer, optional | restarts by that policy since it was last started by hand |
| `memory_limit` | integer, optional | bytes; `0` is no limit |

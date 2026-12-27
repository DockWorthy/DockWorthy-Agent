# DockWorthy agent

The agent runs on each host that [DockWorthy](https://dockworthy.dev) monitors. It watches the
host's Docker containers and, when one crashes, runs out of memory, goes unhealthy or gets stuck
in a restart loop, sends the details to the DockWorthy API, which alerts you. This repository is
the agent's complete source, published so you can check what you are giving access to your
Docker socket. The DockWorthy service itself is not part of it.

## What it reads

The agent only sends `GET` requests to the Docker API. It never starts, stops, restarts,
creates or removes anything. It reads:

- `GET /containers/json?all=1`: the list of containers, at startup and once a minute.
- `GET /containers/{id}/json`: one container's details, when it fails and while it stays failed.
- `GET /images/{id}/json`: the registry digest of a container's image.
- `GET /containers/{id}/logs?tail=N`: the last `DW_LOG_LINES` lines (2000 by default, at most 64 KB) of a
  container that failed.
- `GET /events`: the stream of container events (`die`, `oom`, `kill`, `stop`, `start`,
  `health_status` and so on).

It also writes its own state file, `/data/state.json`, so that a restart doesn't repeat alerts, and
beside it `state.json.withheld`, what the dashboard switched off.

## What it sends

Everything goes over HTTPS to `DW_API_URL` (`https://api.dockworthy.dev` by default), with your
host's token as a bearer token. It refuses a plain `http://` address unless you set
`DW_ALLOW_HTTP=1` for local testing. There are three requests, described field by field in
[PROTOCOL.md](PROTOCOL.md):

- **A heartbeat** (`POST /v1/ingest/heartbeat`) once a minute: the host name, the agent's version
  and uptime, and for each container its short id, name, image, image digest, state and Docker's
  status text (such as `Up 3 days (healthy)`).
- **An event** (`POST /v1/ingest/event`) when a container fails, as a reminder every 24 hours while
  it stays failed, and once when it recovers. It holds the container's summary, the reason, the
  exit code, whether it was killed for memory, the times, and three labels only:
  `org.opencontainers.image.revision`, `org.opencontainers.image.source` and
  `com.docker.compose.service`. Other labels are never sent, because they can hold secrets. The
  first alert and reminders also carry the last `DW_LOG_LINES` lines of the container's logs (2,000
  by default, at most 64 KB) and, if the container has a health check, the check's command and
  its last three results (each at most 1 KB). They also carry how the container was set up: its
  published ports, mounts (host path or volume name, and the path in the container), network mode,
  restart policy and count, and memory limit. An admin can switch logs, health check results or this
  setup off under **What your agents send** on the dashboard's Hosts page.
- **A request for commands** (`POST /v1/ingest/commands`) every 10 seconds, which is how the
  Recheck button on an alert or a dashboard tile reaches the agent. The answer names containers
  to look at again; the agent inspects each one and answers with an event that says how it is
  now, with fresh logs if it is still failing. It can also name containers whose alert you
  deleted, so that their next failure is reported again, and what has been switched off, which the
  agent then leaves out of events. That choice can only take things away: it can't make the agent
  send logs that `DW_LOG_LINES=0` keeps on the host. The API can't make the agent run, stop or
  change anything.

Before logs, health check output and mount paths leave the host, [internal/redact](internal/redact/redact.go) masks the secret formats
it recognises: private keys, bearer and basic credentials, GitHub, OpenAI-style, AWS and
DockWorthy tokens, JWTs, Discord, Slack and Teams webhook addresses, passwords in connection
strings, and `PASSWORD=`, `api_key:` and similar settings. Not every secret can be recognised, so
set `DW_LOG_LINES=0` if a container's logs must not leave the host at all (that also stops
health check output being sent).

Nothing else is collected: no environment variables, no files from other containers, no host
metrics.

## Run it

Add the host on the Hosts page of your DockWorthy dashboard to get its token, then:

```sh
docker run -d --name dockworthy-agent --restart unless-stopped \
  --read-only --cap-drop ALL --security-opt no-new-privileges:true \
  -e DW_HOST_TOKEN=<token> -e DW_HOST_NAME=<name on the Hosts page> \
  -v /var/run/docker.sock:/var/run/docker.sock:ro \
  -v dockworthy-agent:/data \
  ghcr.io/dockworthy/dockworthy-agent:latest
```

Or build it from this source with `docker compose up -d --build` after setting `DW_HOST_TOKEN`
and `DW_HOST_NAME` in `.env`.

| Variable | Default | |
| --- | --- | --- |
| `DW_HOST_TOKEN` | | Required. The host's token from the dashboard. |
| `DW_HOST_NAME` | the machine's host name | Must match the name on the Hosts page. |
| `DW_API_URL` | `https://api.dockworthy.dev` | Where to send reports. |
| `DW_LOG_LINES` | `2000` | Log lines to send with an alert, at most 64 KB. `0` sends none. |
| `DW_REMINDER_INTERVAL` | `24h` | How often to remind about a problem that persists. |
| `DW_RECOVERED_AFTER` | `10m` | How long a container must run cleanly to count as recovered. |
| `DW_STATE_FILE` | `/data/state.json` | Where open problems are saved. |
| `DOCKER_HOST` | `/var/run/docker.sock` | The Docker socket, for example a socket proxy's. |

Label a container `dockworthy.ignore=true` to leave it out, for one-off jobs and tests.

## Know before you run it

- **The Docker socket is root access.** The agent only sends `GET` requests, but `:ro` does not
  enforce that: anything holding the socket can control Docker. If you want that enforced, put a
  socket proxy in front that allows only `GET` on the endpoints listed above, and point
  `DOCKER_HOST` at it.
- **Removed containers are missed.** A container removed immediately (`--rm`) can't be inspected,
  so its crash is not reported.

## Verify the image

Images are built from this repository by [.github/workflows/image.yml](.github/workflows/image.yml)
for amd64 and arm64, and signed with Sigstore's keyless signing. To check that an image came from
this repository's workflow:

```sh
cosign verify ghcr.io/dockworthy/dockworthy-agent:latest \
  --certificate-identity-regexp '^https://github.com/DockWorthy/DockWorthy-Agent/\.github/workflows/image\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Each image is also tagged with the commit it was built from.

## Build and test

```sh
go test ./...
go build -o dockworthy-agent ./cmd/agent
```

It needs Go 1.26 or later and has no dependencies outside the standard library.

## License

Copyright 2026 DockWorthy. Licensed under the [Elastic License 2.0](LICENSE). In short, you can
read, run and modify the agent, but you may not provide it to others as a hosted or managed
service, remove or get around its license checks, or remove the licensing and copyright notices.
The LICENSE file is the full and binding text.

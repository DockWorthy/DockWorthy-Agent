// Package protocol defines the JSON sent from the agent to the ingest API.
package protocol

import "time"

type Container struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Image       string `json:"image"`
	ImageDigest string `json:"image_digest,omitempty"`
	State       string `json:"state"`
	Status      string `json:"status,omitempty"` // Docker\'s own wording, e.g. "Up 3 days (healthy)"
	StartedAt   string `json:"started_at,omitempty"`
}

type Heartbeat struct {
	HostName     string      `json:"host_name"`
	AgentVersion string      `json:"agent_version"`
	UptimeSec    int64       `json:"uptime_sec"`
	Running      int         `json:"running"`
	Containers   []Container `json:"containers"`
}

// Reasons an incident can be raised.
const (
	ReasonExit      = "exit"
	ReasonOOM       = "oom"
	ReasonUnhealthy = "unhealthy"
	ReasonCrashLoop = "crash_loop"
	// Follow-ups on a problem that was already alerted.
	ReasonUnresolved = "unresolved"
	ReasonRecovered  = "recovered"
	// Only in answer to a recheck (Event.Recheck): the container is fine, or
	// stopped without an error.
	ReasonOK      = "ok"
	ReasonStopped = "stopped"
)

type Event struct {
	Time       time.Time         `json:"time"`
	Reason     string            `json:"reason"`
	Container  Container         `json:"container"`
	ExitCode   int               `json:"exit_code"`
	OOMKilled  bool              `json:"oom_killed"`
	FinishedAt string            `json:"finished_at,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	Repeats    int               `json:"repeats,omitempty"`
	Since      *time.Time        `json:"since,omitempty"` // when the problem started
	Logs       string            `json:"logs,omitempty"`
	Health     *Health           `json:"health,omitempty"`
	Setup      *Setup            `json:"setup,omitempty"` // how the container was set up
	// Recheck is the ID of the recheck this answers, from Commands. The
	// event then says how the container is now, whatever it was before.
	Recheck string `json:"recheck,omitempty"`
}

// Commands is the answer to POST /v1/ingest/commands: work the API asks of
// the agent. Unknown fields are for newer agents and are ignored.
type Commands struct {
	Recheck []Recheck `json:"recheck,omitempty"`
	// Dismiss names containers whose problem someone deleted: the next
	// failure is to be alerted on as if it were the first.
	Dismiss []string `json:"dismiss,omitempty"`
	// Send is what the user lets agents send with a failure (0.5.0 and later).
	// Absent means nothing has changed.
	Send *Send `json:"send,omitempty"`
}

// Send is what may go with a failure beyond the container's name, image, state
// and exit code.
type Send struct {
	Logs   bool `json:"logs"`   // logs and health check results
	Ports  bool `json:"ports"`  // published ports and network mode
	Mounts bool `json:"mounts"` // mounted folders and volumes
	Limits bool `json:"limits"` // restart policy and count, and memory limit
}

// Recheck asks the agent to look at a container again now and send an event
// that says how it is, with fresh logs when it is failing.
type Recheck struct {
	ID        string `json:"id"`
	Container string `json:"container"` // its name
}

// Setup is how a container was set up, where that helps explain a failure. It
// never holds environment variables, the command or other labels. A field the
// user chose not to send is null or absent; an empty list means there are none.
type Setup struct {
	Ports         []Port  `json:"ports"` // published ports only
	Mounts        []Mount `json:"mounts"`
	NetworkMode   string  `json:"network_mode,omitempty"`
	RestartPolicy string  `json:"restart_policy,omitempty"` // such as "no" or "on-failure:3"
	RestartCount  int     `json:"restart_count,omitempty"`  // by the policy, since it was last started by hand
	MemoryLimit   *int64  `json:"memory_limit,omitempty"`   // bytes; 0 is no limit
}

// Port is a container port published on the host.
type Port struct {
	Container string `json:"container"`      // such as "5432/tcp"
	Host      string `json:"host,omitempty"` // such as "8080" or "127.0.0.1:8080"; empty lets Docker pick
}

// Mount is a volume or host folder the container can see.
type Mount struct {
	Type     string `json:"type"`             // bind or volume
	Source   string `json:"source,omitempty"` // host path or volume name, redacted
	Target   string `json:"target"`           // path in the container, redacted
	ReadOnly bool   `json:"read_only,omitempty"`
}

// Health is the container's own health check, when it has one.
type Health struct {
	Status        string        `json:"status"`         // healthy, unhealthy or starting
	Test          string        `json:"test,omitempty"` // the check's command, redacted
	FailingStreak int           `json:"failing_streak,omitempty"`
	Checks        []HealthCheck `json:"checks,omitempty"` // the latest last
}

// HealthCheck is one run of the health check.
type HealthCheck struct {
	End      string `json:"end,omitempty"`
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output,omitempty"` // redacted, at most 1 KB
}

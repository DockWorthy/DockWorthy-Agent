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

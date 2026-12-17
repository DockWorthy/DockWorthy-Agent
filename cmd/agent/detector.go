package main

import (
	"strings"
	"time"

	"dockworthy/internal/protocol"
)

const (
	stopWindow = 5 * time.Minute // how long a kill signal explains a later exit
	oomWait    = 5 * time.Second // how long an oom event waits for its die
	loopWindow = 5 * time.Minute
	loopCount  = 3
)

// incident is a decision to alert about one container.
type incident struct {
	ID       string
	Reason   string
	ExitCode int
	OOM      bool
	At       time.Time
}

// detector turns the Docker event stream into incidents. It does no I/O and
// takes time from the events, so replayed history behaves like live events.
type detector struct {
	stopped map[string]time.Time   // containers someone asked to stop
	oom     map[string]time.Time   // oom events not yet matched to a die
	exits   map[string][]time.Time // recent unrequested exits
}

func newDetector() *detector {
	return &detector{map[string]time.Time{}, map[string]time.Time{}, map[string][]time.Time{}}
}

func (d *detector) handle(action, id string, attrs map[string]string, at time.Time) *incident {
	switch {
	case action == "kill":
		// Reload signals (HUP, USR1, USR2, WINCH) don't mean "stop".
		switch attrs["signal"] {
		case "1", "10", "12", "28":
		default:
			d.stopped[id] = at
		}
	case action == "start":
		delete(d.stopped, id)
	case action == "oom":
		d.oom[id] = at
	case action == "destroy":
		delete(d.stopped, id)
		delete(d.oom, id)
		delete(d.exits, id)
	case strings.HasPrefix(action, "health_status") && strings.HasSuffix(action, "unhealthy"):
		return &incident{ID: id, Reason: protocol.ReasonUnhealthy, At: at}
	case action == "die":
		return d.died(id, attrs, at)
	}
	return nil
}

func (d *detector) died(id string, attrs map[string]string, at time.Time) *incident {
	code := atoi(attrs["exitCode"])
	killedAt, requested := d.stopped[id]
	requested = requested && at.Sub(killedAt) <= stopWindow
	delete(d.stopped, id)
	_, oom := d.oom[id]
	delete(d.oom, id)

	in := &incident{ID: id, ExitCode: code, OOM: oom, At: at}
	if oom {
		in.Reason = protocol.ReasonOOM
		return in
	}
	if requested {
		return nil
	}

	recent := d.exits[id][:0]
	for _, t := range d.exits[id] {
		if at.Sub(t) <= loopWindow {
			recent = append(recent, t)
		}
	}
	d.exits[id] = append(recent, at)

	switch {
	case len(d.exits[id]) >= loopCount:
		in.Reason = protocol.ReasonCrashLoop
	case code != 0:
		in.Reason = protocol.ReasonExit
	default:
		return nil
	}
	return in
}

// flush reports oom events that no die followed, such as a killed child process.
func (d *detector) flush(now time.Time) []*incident {
	var out []*incident
	for id, at := range d.oom {
		if now.Sub(at) >= oomWait {
			delete(d.oom, id)
			out = append(out, &incident{ID: id, Reason: protocol.ReasonOOM, OOM: true, At: at})
		}
	}
	return out
}

// cooldown suppresses repeats of the same alert and counts them.
type cooldown struct {
	period  time.Duration
	last    map[string]time.Time
	skipped map[string]int
}

func newCooldown(p time.Duration) *cooldown {
	return &cooldown{p, map[string]time.Time{}, map[string]int{}}
}

// allow reports whether to send, and how many repeats were suppressed since the last send.
func (c *cooldown) allow(key string, at time.Time) (bool, int) {
	if t, ok := c.last[key]; ok && at.Sub(t) < c.period {
		c.skipped[key]++
		return false, 0
	}
	n := c.skipped[key]
	c.last[key], c.skipped[key] = at, 0
	return true, n
}

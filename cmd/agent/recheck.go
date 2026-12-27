package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/dockworthy/dockworthy-agent/internal/protocol"
)

const (
	commandsEvery = 10 * time.Second // how often to ask the API for rechecks
	commandsIdle  = 5 * time.Minute  // how often once the API says it has none to give
)

// commands asks the API for rechecks and dismissals every few seconds and
// passes them to the watch loop, which owns the tracker. An API too old to have the
// endpoint answers 404, and is then asked only now and then.
func (a *agent) commands(ctx context.Context, out chan<- protocol.Recheck, dismiss chan<- string, heard chan<- struct{}) {
	wait := time.Duration(0) // the first time, ask at once
	for first := true; ; first = false {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
		cmds, err := a.fetchCommands(ctx)
		if err == nil {
			a.withhold(cmds.Withhold) // before any recheck in the same answer
		}
		if first {
			close(heard) // before anything that could wait on the watch loop
		}
		switch {
		case errors.Is(err, errNoCommands):
			wait = commandsIdle
			continue
		case err != nil:
			if ctx.Err() == nil {
				log.Printf("commands: %v", err)
			}
			wait = min(max(wait*2, commandsEvery), commandsIdle)
			continue
		}
		wait = commandsEvery
		for _, name := range cmds.Dismiss {
			select {
			case dismiss <- name:
			case <-ctx.Done():
				return
			}
		}
		for _, r := range cmds.Recheck {
			if r.ID == "" || r.Container == "" {
				continue
			}
			select {
			case out <- r:
			case <-ctx.Done():
				return
			}
		}
	}
}

var errNoCommands = errors.New("the API has no commands endpoint")

func (a *agent) fetchCommands(ctx context.Context) (protocol.Commands, error) {
	var cmds protocol.Commands
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.api+"/v1/ingest/commands", bytes.NewReader([]byte("{}")))
	if err != nil {
		return cmds, err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := a.client.Do(req)
	if err != nil {
		return cmds, err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed:
		return cmds, errNoCommands
	case res.StatusCode == http.StatusNoContent:
		return cmds, nil
	case res.StatusCode/100 != 2:
		return cmds, fmt.Errorf("/v1/ingest/commands: %s", res.Status)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&cmds); err != nil && !errors.Is(err, io.EOF) {
		return cmds, fmt.Errorf("/v1/ingest/commands: %v", err)
	}
	return cmds, nil
}

// upFor reports whether a container started at least d ago.
func upFor(c inspected, d time.Duration, now time.Time) bool {
	started, err := time.Parse(time.RFC3339Nano, c.State.StartedAt)
	return err == nil && now.Sub(started) >= d
}

// recheckReason says how a container is now: one of the failure reasons, or
// ok or stopped. One in a crash loop is running for a moment between crashes,
// so running after repeated restarts, the latest just now, is still the loop.
func recheckReason(c inspected, now time.Time) string {
	switch c.State.Status {
	case "restarting":
		return protocol.ReasonCrashLoop
	case "running":
		if c.State.Health.Status == "unhealthy" {
			return protocol.ReasonUnhealthy
		}
		if c.RestartCount >= loopCount && !upFor(c, loopWindow, now) {
			return protocol.ReasonCrashLoop
		}
		return protocol.ReasonOK
	case "exited", "dead":
		switch {
		case c.State.OOMKilled:
			return protocol.ReasonOOM
		case c.State.ExitCode != 0 || c.State.Status == "dead":
			return protocol.ReasonExit
		}
	}
	return protocol.ReasonStopped // created, paused, or exited cleanly
}

func failing(reason string) bool {
	return reason != protocol.ReasonOK && reason != protocol.ReasonStopped && reason != protocol.ReasonRecovered
}

// settledAfter is how long a container without a health check must have been
// up before a recheck takes "running" to mean it has recovered.
const settledAfter = time.Minute

// settled reports whether a running container can be trusted to be well: its
// health check passes, or it has none and has been up a little while. One
// caught between two crashes is neither: if Docker has kept restarting it, it
// must have been up for the quiet period, as without a recheck.
func settled(c inspected, quiet time.Duration, now time.Time) bool {
	if c.RestartCount >= loopCount && !upFor(c, max(quiet, loopWindow), now) {
		return false
	}
	switch c.State.Health.Status {
	case "healthy":
		return true
	case "", "none":
		return upFor(c, settledAfter, now)
	}
	return false
}

// recheck looks at a container again, as the API asked, and says how it is.
// It is sent even for an ignored container, since someone asked. A failure
// the agent wasn't tracking yet starts being tracked, so reminders and the
// recovered notice follow as usual.
func (a *agent) recheck(ctx context.Context, r protocol.Recheck, now time.Time) {
	c, err := a.docker.inspect(ctx, r.Container)
	if errors.Is(err, errNotFound) {
		a.enqueue(protocol.Event{Time: now.UTC(), Reason: protocol.ReasonStopped, Recheck: r.ID,
			Container: protocol.Container{Name: r.Container, State: "removed"}})
		return
	}
	if err != nil {
		log.Printf("recheck %s: %v", r.Container, err)
		return // the API says it wasn't answered
	}
	reason := recheckReason(c, now)
	// Someone looked and it is well, so the problem is over without waiting
	// out DW_RECOVERED_AFTER. A later failure alerts afresh.
	name := strings.TrimPrefix(c.Name, "/")
	var closed *problem
	if reason == protocol.ReasonOK && settled(c, a.tracker.quiet, now) {
		if p := a.tracker.open[name]; p != nil && !p.Dismissed {
			reason, closed = protocol.ReasonRecovered, p
			delete(a.tracker.open, name)
			a.save()
		}
	}
	bad := failing(reason)
	ev := a.event(ctx, c, reason, bad)
	ev.Time, ev.Recheck = now.UTC(), r.ID
	ev.ExitCode, ev.OOMKilled = c.State.ExitCode, c.State.OOMKilled
	if closed != nil {
		since := closed.First.UTC()
		ev.Since, ev.ExitCode, ev.OOMKilled, ev.Repeats = &since, closed.ExitCode, closed.OOM, closed.Repeats
	} else if p := a.tracker.open[name]; p != nil && !p.Dismissed {
		since := p.First.UTC()
		ev.Since = &since
		if bad && c.State.Status == "running" {
			// Docker forgets how it last exited once it is running again.
			ev.ExitCode, ev.OOMKilled = p.ExitCode, p.OOM
		}
	} else if bad && !ignored(c) {
		// A deleted problem that is found again starts over.
		a.tracker.failed(name, &incident{ID: c.ID, Reason: reason, ExitCode: ev.ExitCode, OOM: ev.OOMKilled, At: now})
		a.save()
	}
	a.enqueue(ev)
}

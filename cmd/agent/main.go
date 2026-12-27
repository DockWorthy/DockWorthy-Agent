// Command agent watches local containers and reports crashes to the DockWorthy API.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/dockworthy/dockworthy-agent/internal/protocol"
	"github.com/dockworthy/dockworthy-agent/internal/redact"
)

const (
	version   = "0.5.0"
	queueSize = 100
)

var labelKeys = []string{
	"org.opencontainers.image.revision",
	"org.opencontainers.image.source",
	"com.docker.compose.service",
}

type agent struct {
	docker   *docker
	detector *detector
	tracker  *tracker
	state    string // file that open problems are saved in
	queue    chan protocol.Event
	client   *http.Client
	api      string
	token    string
	host     string
	logLines int
	// withheld is what the dashboard switched off, as the API last said.
	withheld atomic.Pointer[[]string]
	started  time.Time
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func duration(key string, def time.Duration) time.Duration {
	d, err := time.ParseDuration(env(key, def.String()))
	if err != nil || d <= 0 {
		log.Fatalf("%s must be a duration such as 24h", key)
	}
	return d
}

func main() {
	hostname, _ := os.Hostname()
	socket := strings.TrimPrefix(env("DOCKER_HOST", "/var/run/docker.sock"), "unix://")
	a := &agent{
		docker:   newDocker(socket),
		detector: newDetector(),
		tracker:  newTracker(duration("DW_REMINDER_INTERVAL", 24*time.Hour), duration("DW_RECOVERED_AFTER", 10*time.Minute)),
		state:    env("DW_STATE_FILE", "/data/state.json"),
		queue:    make(chan protocol.Event, queueSize),
		client:   &http.Client{Timeout: 15 * time.Second},
		api:      strings.TrimRight(env("DW_API_URL", "https://api.dockworthy.dev"), "/"),
		token:    os.Getenv("DW_HOST_TOKEN"),
		host:     env("DW_HOST_NAME", hostname),
		logLines: atoi(env("DW_LOG_LINES", "2000")),
		started:  time.Now(),
	}
	if a.token == "" {
		log.Fatal("DW_HOST_TOKEN is required")
	}
	// The token and logs must not cross a network unencrypted.
	if !strings.HasPrefix(a.api, "https://") && os.Getenv("DW_ALLOW_HTTP") != "1" {
		log.Fatal("DW_API_URL must use https (set DW_ALLOW_HTTP=1 for local testing only)")
	}

	if err := a.tracker.load(a.state); err != nil {
		log.Printf("load state: %v", err)
	}
	if err := a.loadWithheld(); err != nil {
		log.Printf("load what not to send: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	log.Printf("dockworthy-agent %s: host %q, api %s", version, a.host, a.api)
	go a.send(ctx)
	go a.heartbeats(ctx)
	rechecks := make(chan protocol.Recheck, 16)
	dismissed := make(chan string, 16)
	// Ask what not to send before anything can be sent.
	heard := make(chan struct{})
	go a.commands(ctx, rechecks, dismissed, heard)
	select {
	case <-heard:
	case <-ctx.Done():
		return
	}
	a.watch(ctx, rechecks, dismissed)
}

// watch follows the event stream, reconnecting and replaying what was missed.
func (a *agent) watch(ctx context.Context, rechecks <-chan protocol.Recheck, dismissed <-chan string) {
	events := make(chan event, 64)
	// Look back a little so a crash just before startup is still reported.
	since := a.started.Add(-2 * time.Minute).UnixNano()

	go func() {
		cursor := since
		for ctx.Err() == nil {
			in := make(chan event)
			done := make(chan error, 1)
			go func(from int64) { done <- a.docker.events(ctx, from, in) }(cursor)
		stream:
			for {
				select {
				case e := <-in:
					cursor = e.TimeNano + 1
					select {
					case events <- e:
					case <-ctx.Done():
						return
					}
				case err := <-done:
					if ctx.Err() == nil {
						log.Printf("event stream lost: %v; retrying", err)
					}
					break stream
				}
			}
			select {
			case <-time.After(5 * time.Second):
			case <-ctx.Done():
			}
		}
	}()

	a.scan(ctx)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	review := time.NewTicker(15 * time.Second)
	defer review.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-events:
			at := time.Unix(0, e.TimeNano)
			// Docker sends "stop" only when someone asked for it.
			if e.Action == "stop" {
				a.tracker.stopped(e.Actor.Attributes["name"], at)
				a.save()
			}
			if in := a.detector.handle(e.Action, e.Actor.ID, e.Actor.Attributes, at); in != nil {
				a.report(ctx, in)
			}
		case now := <-review.C:
			a.review(ctx, now)
		case r := <-rechecks:
			a.recheck(ctx, r, time.Now())
		case name := <-dismissed:
			a.tracker.dismiss(name, time.Now())
			a.save()
		case now := <-tick.C:
			for _, in := range a.detector.flush(now) {
				a.report(ctx, in)
			}
		}
	}
}

// scan reports containers that are already in a bad state at startup.
func (a *agent) scan(ctx context.Context) {
	all, err := a.docker.list(ctx)
	if err != nil {
		log.Printf("startup scan: %v", err)
		return
	}
	for _, c := range all {
		var reason string
		switch {
		case c.State == "restarting":
			reason = protocol.ReasonCrashLoop
		case c.State == "dead":
			reason = protocol.ReasonExit
		case strings.Contains(c.Status, "(unhealthy)"):
			reason = protocol.ReasonUnhealthy
		default:
			continue
		}
		a.report(ctx, &incident{ID: c.ID, Reason: reason, At: time.Now()})
	}
}

// report alerts on an incident unless the container already has an open problem.
func (a *agent) report(ctx context.Context, in *incident) {
	c, err := a.docker.inspect(ctx, in.ID)
	if err != nil {
		log.Printf("inspect %s: %v (removed containers can't be reported)", shortID(in.ID), err)
		return
	}
	if ignored(c) {
		return
	}
	send := a.tracker.failed(strings.TrimPrefix(c.Name, "/"), in)
	a.save()
	if !send {
		return
	}
	ev := a.event(ctx, c, in.Reason, true)
	ev.Time, ev.ExitCode, ev.OOMKilled = in.At.UTC(), in.ExitCode, in.OOM || c.State.OOMKilled
	// A loop is the same problem going on, so say when it began.
	if p := a.tracker.open[strings.TrimPrefix(c.Name, "/")]; in.Reason == protocol.ReasonCrashLoop && p != nil && p.First.Before(in.At) {
		since := p.First.UTC()
		ev.Since = &since
	}
	a.enqueue(ev)
}

// review sends reminders for problems that persist and notes those that cleared.
func (a *agent) review(ctx context.Context, now time.Time) {
	for name, p := range a.tracker.open {
		c, err := a.docker.inspect(ctx, name)
		if errors.Is(err, errNotFound) {
			// Removed. Allow time for a redeploy to recreate it.
			if now.Sub(p.Last) >= a.tracker.quiet {
				delete(a.tracker.open, name)
				a.save()
			}
			continue
		}
		if err != nil {
			log.Printf("review %s: %v", name, err)
			continue
		}
		started, _ := time.Parse(time.RFC3339Nano, c.State.StartedAt)
		health := c.State.Health.Status
		healthy := c.State.Status == "running" && health != "unhealthy" && health != "starting" &&
			now.Sub(started) >= a.tracker.quiet
		reason, was := a.tracker.check(name, healthy, now)
		if reason == "" {
			continue
		}
		a.save()
		ev := a.event(ctx, c, reason, reason == protocol.ReasonUnresolved)
		since := was.First.UTC()
		ev.Time, ev.Since, ev.Repeats = now.UTC(), &since, was.Repeats
		ev.ExitCode, ev.OOMKilled = was.ExitCode, was.OOM
		a.enqueue(ev)
	}
}

// ignoreLabel opts a container out of monitoring, for one-off jobs and tests.
const ignoreLabel = "dockworthy.ignore"

func ignored(c inspected) bool {
	v, _ := strconv.ParseBool(strings.TrimSpace(c.Config.Labels[ignoreLabel]))
	return v
}

func (a *agent) save() {
	if err := a.tracker.save(a.state); err != nil {
		log.Printf("save state: %v (alerts may repeat after a restart)", err)
	}
}

// event gathers the details of a container.
func (a *agent) event(ctx context.Context, c inspected, reason string, withLogs bool) protocol.Event {
	ev := protocol.Event{
		Reason:     reason,
		Container:  a.docker.summary(ctx, c),
		FinishedAt: c.State.FinishedAt,
		Labels:     map[string]string{},
	}
	// Other labels can hold secrets, so only these are sent.
	for _, k := range labelKeys {
		if v := c.Config.Labels[k]; v != "" {
			ev.Labels[k] = v
		}
	}
	if withLogs && a.sends(protocol.SendSetup) {
		ev.Setup = setup(c)
	}
	if withLogs && a.logLines > 0 {
		if a.sends(protocol.SendLogs) {
			logs, err := a.docker.logs(ctx, c.ID, c.Config.Tty, a.logLines)
			if err != nil {
				log.Printf("logs %s: %v", ev.Container.Name, err)
			}
			logs = redact.String(logs) // redact before cutting
			if len(logs) > maxLogBytes {
				logs = logs[len(logs)-maxLogBytes:]
			}
			ev.Logs = logs
		}
		if a.sends(protocol.SendHealth) {
			ev.Health = health(c)
		}
	}
	return ev
}

const (
	maxHealthChecks = 3
	maxHealthOutput = 1024
)

// health is what the container's health check last said, or nil without one.
// It says why a container is unhealthy, which its logs often don't.
func health(c inspected) *protocol.Health {
	h := c.State.Health
	if h.Status == "" || h.Status == "none" {
		return nil
	}
	out := &protocol.Health{Status: h.Status, FailingStreak: h.FailingStreak}
	if c.Config.Healthcheck != nil {
		out.Test = redact.String(healthTest(c.Config.Healthcheck.Test))
	}
	runs := h.Log
	if len(runs) > maxHealthChecks {
		runs = runs[len(runs)-maxHealthChecks:]
	}
	for _, r := range runs {
		o := strings.TrimSpace(redact.String(r.Output)) // redact before cutting
		if len(o) > maxHealthOutput {
			o = strings.ToValidUTF8(o[len(o)-maxHealthOutput:], "")
		}
		out.Checks = append(out.Checks, protocol.HealthCheck{End: r.End, ExitCode: r.ExitCode, Output: o})
	}
	return out
}

// healthTest is a health check's command as it would be typed.
func healthTest(test []string) string {
	if len(test) == 0 {
		return ""
	}
	switch test[0] {
	case "CMD", "CMD-SHELL":
		test = test[1:]
	case "NONE":
		return ""
	}
	return strings.Join(test, " ")
}

func (a *agent) enqueue(ev protocol.Event) {
	log.Printf("incident: %s %s (exit %d)", ev.Container.Name, ev.Reason, ev.ExitCode)
	for {
		select {
		case a.queue <- ev:
			return
		default:
			<-a.queue // full: drop the oldest
		}
	}
}

// send delivers queued events, backing off while the API is unreachable.
func (a *agent) send(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-a.queue:
			for wait := time.Second; ; wait = min(wait*2, 5*time.Minute) {
				retry, err := a.post(ctx, "/v1/ingest/event", ev)
				if err == nil {
					break
				}
				log.Printf("send event: %v", err)
				if !retry {
					break
				}
				select {
				case <-time.After(wait):
				case <-ctx.Done():
					return
				}
			}
		}
	}
}

// post sends v as JSON. retry is false when trying again cannot help.
func (a *agent) post(ctx context.Context, path string, v any) (retry bool, err error) {
	body, err := json.Marshal(v)
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.api+path, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := a.client.Do(req)
	if err != nil {
		return true, err
	}
	res.Body.Close()
	if res.StatusCode/100 == 2 {
		return false, nil
	}
	return res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests,
		fmt.Errorf("%s: %s", path, res.Status)
}

func (a *agent) heartbeats(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		a.heartbeat(ctx)
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
	}
}

func (a *agent) heartbeat(ctx context.Context) {
	// If Docker can't be read, stay silent so the API reports the host.
	all, err := a.docker.list(ctx)
	if err != nil {
		log.Printf("heartbeat: %v", err)
		return
	}
	hb := protocol.Heartbeat{
		HostName:     a.host,
		AgentVersion: version,
		UptimeSec:    int64(time.Since(a.started).Seconds()),
		Containers:   []protocol.Container{},
	}
	for _, c := range all {
		if c.State == "running" {
			hb.Running++
		}
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		hb.Containers = append(hb.Containers, protocol.Container{
			ID: shortID(c.ID), Name: name, Image: c.Image,
			ImageDigest: a.docker.digest(ctx, c.ImageID), State: c.State, Status: c.Status,
		})
	}
	if _, err := a.post(ctx, "/v1/ingest/heartbeat", hb); err != nil {
		log.Printf("heartbeat: %v", err)
	}
}

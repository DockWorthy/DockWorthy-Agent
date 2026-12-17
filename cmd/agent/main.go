// Command agent watches local containers and reports crashes to the DockWorthy API.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"dockworthy/internal/protocol"
	"dockworthy/internal/redact"
)

const (
	version   = "0.2.0"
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
	cooldown *cooldown
	queue    chan protocol.Event
	client   *http.Client
	api      string
	token    string
	host     string
	logLines int
	started  time.Time
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	hostname, _ := os.Hostname()
	socket := strings.TrimPrefix(env("DOCKER_HOST", "/var/run/docker.sock"), "unix://")
	a := &agent{
		docker:   newDocker(socket),
		detector: newDetector(),
		cooldown: newCooldown(15 * time.Minute),
		queue:    make(chan protocol.Event, queueSize),
		client:   &http.Client{Timeout: 15 * time.Second},
		api:      strings.TrimRight(env("DW_API_URL", "https://api.dockworthy.dev"), "/"),
		token:    os.Getenv("DW_HOST_TOKEN"),
		host:     env("DW_HOST_NAME", hostname),
		logLines: atoi(env("DW_LOG_LINES", "150")),
		started:  time.Now(),
	}
	if a.token == "" {
		log.Fatal("DW_HOST_TOKEN is required")
	}
	// The token and logs must not cross a network unencrypted.
	if !strings.HasPrefix(a.api, "https://") && os.Getenv("DW_ALLOW_HTTP") != "1" {
		log.Fatal("DW_API_URL must use https (set DW_ALLOW_HTTP=1 for local testing only)")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	log.Printf("dockworthy-agent %s: host %q, api %s", version, a.host, a.api)
	go a.send(ctx)
	go a.heartbeats(ctx)
	a.watch(ctx)
}

// watch follows the event stream, reconnecting and replaying what was missed.
func (a *agent) watch(ctx context.Context) {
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
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-events:
			at := time.Unix(0, e.TimeNano)
			if in := a.detector.handle(e.Action, e.Actor.ID, e.Actor.Attributes, at); in != nil {
				a.report(ctx, in)
			}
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

// report gathers details for an incident and queues it.
func (a *agent) report(ctx context.Context, in *incident) {
	c, err := a.docker.inspect(ctx, in.ID)
	if err != nil {
		log.Printf("inspect %s: %v (removed containers can't be reported)", shortID(in.ID), err)
		return
	}
	send, repeats := a.cooldown.allow(fmt.Sprintf("%s|%s|%d", c.Name, in.Reason, in.ExitCode), in.At)
	if !send {
		return
	}
	ev := protocol.Event{
		Time:       in.At.UTC(),
		Reason:     in.Reason,
		Container:  a.docker.summary(ctx, c),
		ExitCode:   in.ExitCode,
		OOMKilled:  in.OOM || c.State.OOMKilled,
		FinishedAt: c.State.FinishedAt,
		Labels:     map[string]string{},
		Repeats:    repeats,
	}
	// Other labels can hold secrets, so only these are sent.
	for _, k := range labelKeys {
		if v := c.Config.Labels[k]; v != "" {
			ev.Labels[k] = v
		}
	}
	if a.logLines > 0 {
		logs, err := a.docker.logs(ctx, in.ID, c.Config.Tty, a.logLines)
		if err != nil {
			log.Printf("logs %s: %v", ev.Container.Name, err)
		}
		logs = redact.String(logs) // redact before cutting
		if len(logs) > maxLogBytes {
			logs = logs[len(logs)-maxLogBytes:]
		}
		ev.Logs = logs
	}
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
			ImageDigest: a.docker.digest(ctx, c.ImageID), State: c.State,
		})
	}
	if _, err := a.post(ctx, "/v1/ingest/heartbeat", hb); err != nil {
		log.Printf("heartbeat: %v", err)
	}
}

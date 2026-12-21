package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/dockworthy/dockworthy-agent/internal/protocol"
)

func TestRecheckReason(t *testing.T) {
	c := func(status, health string, code int, oom bool) inspected {
		var c inspected
		c.State.Status, c.State.Health.Status, c.State.ExitCode, c.State.OOMKilled = status, health, code, oom
		return c
	}
	for _, tc := range []struct {
		c    inspected
		want string
	}{
		{c("running", "", 0, false), protocol.ReasonOK},
		{c("running", "healthy", 0, false), protocol.ReasonOK},
		{c("running", "starting", 0, false), protocol.ReasonOK},
		{c("running", "unhealthy", 0, false), protocol.ReasonUnhealthy},
		{c("restarting", "", 1, false), protocol.ReasonCrashLoop},
		{c("exited", "", 1, false), protocol.ReasonExit},
		{c("exited", "", 137, true), protocol.ReasonOOM},
		{c("dead", "", 0, false), protocol.ReasonExit},
		{c("exited", "", 0, false), protocol.ReasonStopped},
		{c("paused", "", 0, false), protocol.ReasonStopped},
		{c("created", "", 0, false), protocol.ReasonStopped},
	} {
		if got := recheckReason(tc.c, time.Now()); got != tc.want {
			t.Errorf("%s/%s exit %d oom %v: %s, want %s", tc.c.State.Status, tc.c.State.Health.Status,
				tc.c.State.ExitCode, tc.c.State.OOMKilled, got, tc.want)
		}
	}
}

func TestFetchCommands(t *testing.T) {
	status, body := http.StatusOK, `{"recheck":[{"id":"r1","container":"web"}],"later":true}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/ingest/commands" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("got %s %s with %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	defer srv.Close()
	a := &agent{client: srv.Client(), api: srv.URL, token: "tok"}
	cmds, err := a.fetchCommands(context.Background())
	if err != nil || len(cmds.Recheck) != 1 || cmds.Recheck[0] != (protocol.Recheck{ID: "r1", Container: "web"}) {
		t.Fatalf("got %+v, %v", cmds, err)
	}
	status, body = http.StatusNoContent, ""
	if cmds, err := a.fetchCommands(context.Background()); err != nil || len(cmds.Recheck) != 0 {
		t.Errorf("204: got %+v, %v", cmds, err)
	}
	// An API from before rechecks.
	status, body = http.StatusNotFound, "404 page not found"
	if _, err := a.fetchCommands(context.Background()); !errors.Is(err, errNoCommands) {
		t.Errorf("404: got %v", err)
	}
	status = http.StatusInternalServerError
	if _, err := a.fetchCommands(context.Background()); err == nil || errors.Is(err, errNoCommands) {
		t.Errorf("500: got %v", err)
	}
}

func TestSettled(t *testing.T) {
	now := time.Now()
	c := func(health string, up time.Duration) inspected {
		var c inspected
		c.State.Health.Status, c.State.StartedAt = health, now.Add(-up).Format(time.RFC3339Nano)
		return c
	}
	for _, tc := range []struct {
		health string
		up     time.Duration
		want   bool
	}{
		{"healthy", time.Second, true},
		{"starting", time.Hour, false},
		{"", 5 * time.Second, false},
		{"", 2 * time.Minute, true},
		{"none", 2 * time.Minute, true},
	} {
		if got := settled(c(tc.health, tc.up), 10*time.Minute, now); got != tc.want {
			t.Errorf("health %q up %s: %v", tc.health, tc.up, got)
		}
	}
}

// A container in a crash loop is running for a moment between crashes. A
// recheck that catches it then must not call it well or close its problem.
func TestRecheckCrashLoopCaughtRunning(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name     string
		restarts int
		up       time.Duration
		health   string
		open     bool
		want     string
	}{
		{"just restarted again", 1089, 5 * time.Second, "", true, protocol.ReasonCrashLoop},
		{"up over a minute between crashes", 1089, 90 * time.Second, "", true, protocol.ReasonCrashLoop},
		{"healthy between crashes", 1089, 90 * time.Second, "healthy", true, protocol.ReasonCrashLoop},
		{"loop with no alert yet", 5, 5 * time.Second, "", false, protocol.ReasonCrashLoop},
		{"up a while, not yet trusted", 1089, 7 * time.Minute, "", true, protocol.ReasonOK},
		{"up for the quiet period", 1089, 11 * time.Minute, "", true, protocol.ReasonRecovered},
		{"fixed and started by hand", 0, 90 * time.Second, "", true, protocol.ReasonRecovered},
		{"restarted once", 1, 90 * time.Second, "", true, protocol.ReasonRecovered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock := filepath.Join(t.TempDir(), "d.sock")
			l, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatal(err)
			}
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/containers/web/json" {
					http.NotFound(w, r)
					return
				}
				state := map[string]any{"Status": "running", "ExitCode": 0, "StartedAt": now.Add(-tc.up).Format(time.RFC3339Nano)}
				if tc.health != "" {
					state["Health"] = map[string]any{"Status": tc.health}
				}
				json.NewEncoder(w).Encode(map[string]any{"Id": "0123456789abcdef", "Name": "/web",
					"RestartCount": tc.restarts, "Config": map[string]any{"Image": "web"}, "State": state})
			})}
			go srv.Serve(l)
			defer srv.Close()

			a := &agent{docker: newDocker(sock), tracker: newTracker(24*time.Hour, 10*time.Minute),
				state: filepath.Join(t.TempDir(), "state.json"), queue: make(chan protocol.Event, 1)}
			if tc.open {
				a.tracker.open["web"] = &problem{Reason: protocol.ReasonCrashLoop, ExitCode: 3,
					First: now.Add(-48 * time.Hour), Last: now.Add(-tc.up), Alerted: now.Add(-time.Hour)}
			}
			a.recheck(context.Background(), protocol.Recheck{ID: "r1", Container: "web"}, now)
			ev := <-a.queue
			if ev.Reason != tc.want {
				t.Fatalf("reason = %s, want %s", ev.Reason, tc.want)
			}
			if tc.want == protocol.ReasonCrashLoop && tc.open && ev.ExitCode != 3 {
				t.Errorf("exit = %d, want the last crash's 3", ev.ExitCode)
			}
			if tracked := a.tracker.open["web"] != nil; tracked != (tc.want != protocol.ReasonRecovered) {
				t.Errorf("still tracked = %v", tracked)
			}
		})
	}
}

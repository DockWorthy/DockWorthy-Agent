package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
		if got := recheckReason(tc.c); got != tc.want {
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
		if got := settled(c(tc.health, tc.up), now); got != tc.want {
			t.Errorf("health %q up %s: %v", tc.health, tc.up, got)
		}
	}
}

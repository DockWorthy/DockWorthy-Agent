package main

import (
	"strings"
	"testing"
)

func TestHealthKeepsLatestChecksRedacted(t *testing.T) {
	var c inspected
	c.Config.Healthcheck = &struct{ Test []string }{[]string{"CMD-SHELL", "curl -f http://localhost:3000/health"}}
	c.State.Health.Status = "unhealthy"
	c.State.Health.FailingStreak = 4
	for _, o := range []string{"first", "second", "third", strings.Repeat("x", 2000) + " password=hunter2 connection refused"} {
		c.State.Health.Log = append(c.State.Health.Log, struct {
			End      string
			ExitCode int
			Output   string
		}{"2026-12-20T22:00:00Z", 1, o})
	}
	h := health(c)
	if h == nil || h.Status != "unhealthy" || h.FailingStreak != 4 {
		t.Fatalf("health = %+v", h)
	}
	if h.Test != "curl -f http://localhost:3000/health" {
		t.Errorf("test = %q", h.Test)
	}
	if len(h.Checks) != maxHealthChecks || h.Checks[0].Output != "second" {
		t.Fatalf("checks = %+v", h.Checks)
	}
	last := h.Checks[len(h.Checks)-1].Output
	if len(last) > maxHealthOutput || !strings.HasSuffix(last, "connection refused") || strings.Contains(last, "hunter2") {
		t.Errorf("last output = %q", last)
	}
}

func TestNoHealthCheck(t *testing.T) {
	var c inspected
	if health(c) != nil {
		t.Error("a container without a health check has no health")
	}
	if healthTest([]string{"NONE"}) != "" || healthTest([]string{"CMD", "pg_isready", "-U", "app"}) != "pg_isready -U app" {
		t.Error("healthTest")
	}
}

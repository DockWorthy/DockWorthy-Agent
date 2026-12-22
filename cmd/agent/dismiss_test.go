package main

import (
	"testing"
	"time"

	"github.com/dockworthy/dockworthy-agent/internal/protocol"
)

func TestDismissedProblemAlertsAgain(t *testing.T) {
	tr, at := newTracker(24*time.Hour, 10*time.Minute), time.Now()
	fail := func(d time.Duration) bool {
		return tr.failed("web", &incident{Reason: protocol.ReasonExit, At: at.Add(d)})
	}
	if !fail(0) || fail(time.Second) {
		t.Fatal("want one alert for a problem that goes on")
	}
	tr.dismiss("web", at.Add(2*time.Second))
	tr.dismiss("never-failed", at)
	if !fail(3 * time.Second) {
		t.Fatal("a deleted problem must alert at its next failure")
	}
	if fail(4 * time.Second) {
		t.Fatal("and then be quiet again")
	}
}

func TestDismissedProblemThatStaysFailed(t *testing.T) {
	tr, at := newTracker(24*time.Hour, 10*time.Minute), time.Now()
	tr.failed("web", &incident{Reason: protocol.ReasonUnhealthy, At: at})
	tr.dismiss("web", at.Add(time.Hour))
	if r, _ := tr.check("web", false, at.Add(24*time.Hour)); r != "" {
		t.Fatalf("reminded %q too soon", r)
	}
	if r, _ := tr.check("web", false, at.Add(25*time.Hour)); r != protocol.ReasonUnresolved {
		t.Fatalf("got %q, want the reminder", r)
	}
	if r, _ := tr.check("web", true, at.Add(26*time.Hour)); r != protocol.ReasonRecovered {
		t.Fatalf("got %q: once reminded it is tracked as usual", r)
	}
}

func TestDismissedProblemClearsQuietly(t *testing.T) {
	tr, at := newTracker(24*time.Hour, 10*time.Minute), time.Now()
	tr.failed("web", &incident{Reason: protocol.ReasonExit, At: at})
	tr.dismiss("web", at)
	if r, _ := tr.check("web", true, at.Add(time.Hour)); r != "" || tr.open["web"] != nil {
		t.Fatalf("got %q, %v", r, tr.open["web"])
	}
}

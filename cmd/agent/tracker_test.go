package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/dockworthy/dockworthy-agent/internal/protocol"
)

func failure(reason string, at time.Time) *incident {
	return &incident{Reason: reason, ExitCode: 3, At: at}
}

func TestOneAlertThenDailyReminder(t *testing.T) {
	tr := newTracker(24*time.Hour, 10*time.Minute)
	if !tr.failed("web", failure(protocol.ReasonExit, t0)) {
		t.Fatal("first failure not sent")
	}
	if !tr.failed("web", failure(protocol.ReasonCrashLoop, t0.Add(time.Minute))) {
		t.Fatal("start of loop not sent")
	}
	for i := 2; i < 100; i++ {
		if tr.failed("web", failure(protocol.ReasonCrashLoop, t0.Add(time.Duration(i)*time.Minute))) {
			t.Fatal("repeat was sent")
		}
	}
	if got, _ := tr.check("web", false, t0.Add(23*time.Hour)); got != "" {
		t.Fatalf("early: %q", got)
	}
	got, p := tr.check("web", false, t0.Add(25*time.Hour))
	if got != protocol.ReasonUnresolved || p.Repeats != 98 || !p.First.Equal(t0) {
		t.Fatalf("reminder: %q %+v", got, p)
	}
	if got, _ := tr.check("web", false, t0.Add(26*time.Hour)); got != "" {
		t.Fatalf("second reminder too soon: %q", got)
	}
}

func TestRecovery(t *testing.T) {
	tr := newTracker(24*time.Hour, 10*time.Minute)
	tr.failed("web", failure(protocol.ReasonExit, t0))
	if got, _ := tr.check("web", true, t0.Add(time.Minute)); got != "" {
		t.Fatalf("too soon: %q", got)
	}
	if got, _ := tr.check("web", true, t0.Add(11*time.Minute)); got != protocol.ReasonRecovered {
		t.Fatalf("got %q", got)
	}
	if !tr.failed("web", failure(protocol.ReasonExit, t0.Add(time.Hour))) {
		t.Fatal("new failure after recovery not sent")
	}
}

func TestStoppedContainerIsNotReminded(t *testing.T) {
	tr := newTracker(24*time.Hour, 10*time.Minute)
	tr.failed("web", failure(protocol.ReasonExit, t0))
	tr.stopped("web", t0.Add(time.Second))
	if got, _ := tr.check("web", false, t0.Add(48*time.Hour)); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestReplayedEventsAreIgnored(t *testing.T) {
	tr := newTracker(24*time.Hour, 10*time.Minute)
	tr.failed("web", failure(protocol.ReasonExit, t0))
	tr.failed("web", failure(protocol.ReasonCrashLoop, t0.Add(time.Minute)))
	tr.stopped("web", t0.Add(2*time.Minute))
	if tr.failed("web", failure(protocol.ReasonExit, t0)) || tr.failed("web", failure(protocol.ReasonCrashLoop, t0.Add(time.Minute))) {
		t.Fatal("replayed failure was sent")
	}
	if !tr.failed("web", failure(protocol.ReasonExit, t0.Add(time.Hour))) {
		t.Fatal("new failure after a stop not sent")
	}
}

func TestStateSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	a := newTracker(time.Hour, time.Minute)
	a.failed("web", failure(protocol.ReasonExit, t0))
	if err := a.save(path); err != nil {
		t.Fatal(err)
	}
	b := newTracker(time.Hour, time.Minute)
	if err := b.load(path); err != nil {
		t.Fatal(err)
	}
	if b.failed("web", failure(protocol.ReasonExit, t0.Add(time.Minute))) {
		t.Fatal("alerted again after restart")
	}
}

func TestIgnoreLabel(t *testing.T) {
	for v, want := range map[string]bool{"true": true, "1": true, " TRUE ": true, "false": false, "": false, "yes please": false} {
		var c inspected
		c.Config.Labels = map[string]string{ignoreLabel: v}
		if ignored(c) != want {
			t.Errorf("%q: got %v", v, !want)
		}
	}
}

package main

import (
	"testing"
	"time"

	"dockworthy/internal/protocol"
)

var t0 = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

func die(d *detector, code string, at time.Time) *incident {
	return d.handle("die", "c", map[string]string{"exitCode": code}, at)
}

func reason(in *incident) string {
	if in == nil {
		return ""
	}
	return in.Reason
}

func TestExitCodes(t *testing.T) {
	if got := reason(die(newDetector(), "1", t0)); got != protocol.ReasonExit {
		t.Errorf("exit 1: %q", got)
	}
	if got := reason(die(newDetector(), "0", t0)); got != "" {
		t.Errorf("clean exit: %q", got)
	}
}

func TestRequestedStopIsQuiet(t *testing.T) {
	d := newDetector()
	d.handle("kill", "c", map[string]string{"signal": "15"}, t0)
	if got := reason(die(d, "143", t0.Add(time.Second))); got != "" {
		t.Errorf("docker stop alerted: %q", got)
	}
}

func TestReloadSignalDoesNotHideCrash(t *testing.T) {
	d := newDetector()
	d.handle("kill", "c", map[string]string{"signal": "1"}, t0)
	if got := reason(die(d, "1", t0.Add(time.Second))); got != protocol.ReasonExit {
		t.Errorf("got %q", got)
	}
}

func TestOOM(t *testing.T) {
	d := newDetector()
	d.handle("oom", "c", nil, t0)
	if got := reason(die(d, "137", t0.Add(time.Second))); got != protocol.ReasonOOM {
		t.Errorf("oom then die: %q", got)
	}
	if n := len(d.flush(t0.Add(time.Minute))); n != 0 {
		t.Errorf("oom reported twice: %d", n)
	}
	d.handle("oom", "c", nil, t0)
	if n := len(d.flush(t0.Add(time.Minute))); n != 1 {
		t.Errorf("lone oom: %d", n)
	}
}

func TestCrashLoop(t *testing.T) {
	d := newDetector()
	die(d, "0", t0)
	die(d, "0", t0.Add(time.Minute))
	if got := reason(die(d, "0", t0.Add(2*time.Minute))); got != protocol.ReasonCrashLoop {
		t.Errorf("got %q", got)
	}
}

func TestCooldown(t *testing.T) {
	c := newCooldown(15 * time.Minute)
	c.allow("k", t0)
	if ok, _ := c.allow("k", t0.Add(time.Minute)); ok {
		t.Error("repeat was sent")
	}
	if ok, n := c.allow("k", t0.Add(16*time.Minute)); !ok || n != 1 {
		t.Errorf("ok=%v repeats=%d", ok, n)
	}
}

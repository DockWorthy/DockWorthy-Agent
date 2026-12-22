package main

import (
	"encoding/json"
	"os"
	"time"

	"github.com/dockworthy/dockworthy-agent/internal/protocol"
)

// problem is a container that has been alerted on and has not yet recovered.
type problem struct {
	Reason   string    `json:"reason"`
	ExitCode int       `json:"exit_code"`
	OOM      bool      `json:"oom"`
	First    time.Time `json:"first"`   // when it started failing
	Last     time.Time `json:"last"`    // latest failure seen
	Alerted  time.Time `json:"alerted"` // latest alert or reminder
	Repeats  int       `json:"repeats"` // failures not yet reported
	Stopped  bool      `json:"stopped"` // someone stopped it: no reminders
	// Someone deleted it on the dashboard: the next failure alerts afresh.
	Dismissed bool `json:"dismissed,omitempty"`
}

// tracker keeps one open problem per container name, so a container that keeps
// failing alerts once and then only gets periodic reminders.
type tracker struct {
	reminder time.Duration // how often to repeat an unresolved problem
	quiet    time.Duration // how long without failure counts as recovered
	open     map[string]*problem
}

func newTracker(reminder, quiet time.Duration) *tracker {
	return &tracker{reminder, quiet, map[string]*problem{}}
}

// failed records a failure and reports whether to alert now.
func (t *tracker) failed(name string, in *incident) bool {
	p := t.open[name]
	// After a restart the agent replays recent events. Skip those already counted.
	if p != nil && !in.At.After(p.Last) {
		return false
	}
	if p == nil || p.Stopped || p.Dismissed {
		t.open[name] = &problem{Reason: in.Reason, ExitCode: in.ExitCode, OOM: in.OOM,
			First: in.At, Last: in.At, Alerted: in.At}
		return true
	}
	p.Last, p.ExitCode, p.OOM = in.At, in.ExitCode, in.OOM
	// Say so once when single failures turn into a loop.
	if in.Reason == protocol.ReasonCrashLoop && p.Reason != protocol.ReasonCrashLoop {
		p.Reason, p.Alerted, p.Repeats = in.Reason, in.At, 0
		return true
	}
	p.Repeats++
	return false
}

func (t *tracker) stopped(name string, at time.Time) {
	// An older, replayed stop says nothing about failures seen since.
	if p := t.open[name]; p != nil && !at.Before(p.Last) {
		p.Stopped = true
	}
}

// dismiss notes that a problem was deleted on the dashboard. It is kept so
// that, if the container stays failed with nothing new happening, a reminder
// still brings it back.
func (t *tracker) dismiss(name string, now time.Time) {
	if p := t.open[name]; p != nil {
		p.Dismissed, p.Alerted, p.Repeats = true, now, 0
	}
}

// check says what to send for an open problem, given whether the container has
// been up and healthy for at least the quiet period. It returns the problem as
// it stood, so the message can say how long it lasted.
func (t *tracker) check(name string, healthy bool, now time.Time) (string, problem) {
	p := t.open[name]
	if p == nil {
		return "", problem{}
	}
	was := *p
	switch {
	case healthy:
		if now.Sub(p.Last) >= t.quiet {
			delete(t.open, name)
			if was.Dismissed {
				return "", was // nobody is waiting to hear that it cleared
			}
			return protocol.ReasonRecovered, was
		}
	case !p.Stopped && now.Sub(p.Alerted) >= t.reminder:
		p.Alerted, p.Repeats, p.Dismissed = now, 0, false
		return protocol.ReasonUnresolved, was
	}
	return "", was
}

// load and save keep open problems across agent restarts.
func (t *tracker) load(path string) error {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	open := map[string]*problem{}
	if err := json.Unmarshal(b, &open); err != nil {
		return err
	}
	t.open = open
	return nil
}

func (t *tracker) save(path string) error {
	b, err := json.Marshal(t.open)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

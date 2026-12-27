package main

import (
	"path/filepath"
	"testing"

	"github.com/dockworthy/dockworthy-agent/internal/protocol"
)

func TestWithheld(t *testing.T) {
	a := &agent{state: filepath.Join(t.TempDir(), "state.json")}
	if !a.sends(protocol.SendLogs) {
		t.Fatal("everything is sent until the API says otherwise")
	}
	a.withhold([]string{protocol.SendLogs})
	if a.sends(protocol.SendLogs) || !a.sends(protocol.SendSetup) {
		t.Fatal("only logs are switched off")
	}
	// The choice outlives a restart.
	again := &agent{state: a.state}
	if err := again.loadWithheld(); err != nil {
		t.Fatal(err)
	}
	if again.sends(protocol.SendLogs) {
		t.Fatal("logs are sent after a restart")
	}
	again.withhold(nil)
	later := &agent{state: a.state}
	if err := later.loadWithheld(); err != nil {
		t.Fatal(err)
	}
	if !later.sends(protocol.SendLogs) {
		t.Fatal("logs stay switched off")
	}
}

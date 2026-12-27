package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dockworthy/dockworthy-agent/internal/protocol"
)

func TestChoicesAreKept(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state.json")
	c := newChoices(state)
	if got := c.get(); got != (protocol.Send{Logs: true}) {
		t.Fatalf("before the API says: %+v", got)
	}
	c.set(protocol.Send{Mounts: true})
	if got := newChoices(state).get(); got != (protocol.Send{Mounts: true}) {
		t.Fatalf("after a restart: %+v", got)
	}
	os.WriteFile(filepath.Join(filepath.Dir(state), "send.json"), []byte("{"), 0o600)
	if got := newChoices(state).get(); got != (protocol.Send{}) {
		t.Fatalf("with a damaged file: %+v", got)
	}
}

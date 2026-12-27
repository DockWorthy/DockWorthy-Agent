package main

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/dockworthy/dockworthy-agent/internal/protocol"
)

// choices is what the user, on the dashboard, lets the agent send. The last
// answer is kept on disk, so a restart while the API is away still obeys it.
type choices struct {
	mu   sync.Mutex
	path string
	send protocol.Send
}

// newChoices reads the last answer kept beside the state file. Until the API
// has ever said, logs are sent, as they always were, and setup isn't.
func newChoices(state string) *choices {
	c := &choices{path: filepath.Join(filepath.Dir(state), "send.json"), send: protocol.Send{Logs: true}}
	b, err := os.ReadFile(c.path)
	if err == nil {
		var kept protocol.Send
		if err = json.Unmarshal(b, &kept); err == nil {
			c.send = kept
		}
	}
	if err != nil && !os.IsNotExist(err) {
		// What was chosen can't be told, so send the least.
		c.send = protocol.Send{}
		log.Printf("read %s: %v; sending no logs or setup until the API answers", c.path, err)
	}
	return c
}

func (c *choices) get() protocol.Send {
	if c == nil {
		return protocol.Send{Logs: true}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.send
}

func (c *choices) set(send protocol.Send) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if send == c.send {
		if _, err := os.Stat(c.path); err == nil {
			return
		}
	}
	c.send = send
	b, err := json.Marshal(send)
	if err == nil {
		err = os.WriteFile(c.path, b, 0o600)
	}
	if err != nil {
		log.Printf("save %s: %v", c.path, err)
	}
}

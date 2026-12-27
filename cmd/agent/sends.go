package main

import (
	"encoding/json"
	"log"
	"os"
	"slices"
)

// sends reports whether the dashboard leaves what switched on.
func (a *agent) sends(what string) bool {
	off := a.withheld.Load()
	return off == nil || !slices.Contains(*off, what)
}

// The choice is saved beside the open problems, so that a restart while the
// API can't be reached does not send what was switched off.
func (a *agent) withheldFile() string { return a.state + ".withheld" }

func (a *agent) loadWithheld() error {
	b, err := os.ReadFile(a.withheldFile())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var off []string
	if err := json.Unmarshal(b, &off); err != nil {
		return err
	}
	a.withheld.Store(&off)
	return nil
}

// withhold takes the API's latest word on what not to send.
func (a *agent) withhold(off []string) {
	if old := a.withheld.Load(); old == nil && len(off) == 0 || old != nil && slices.Equal(*old, off) {
		return
	}
	a.withheld.Store(&off)
	b, err := json.Marshal(off)
	if err == nil {
		err = os.WriteFile(a.withheldFile(), b, 0o600)
	}
	if err != nil {
		log.Printf("save what not to send: %v", err)
	}
	log.Printf("switched off on the dashboard: %v", off)
}

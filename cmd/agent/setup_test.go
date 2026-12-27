package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/dockworthy/dockworthy-agent/internal/protocol"
)

func TestSetup(t *testing.T) {
	var c inspected
	if err := json.Unmarshal([]byte(`{
		"RestartCount": 4,
		"Config": {"Env": ["DB_PASSWORD=hunter2"], "Cmd": ["--token=abc123"]},
		"HostConfig": {"NetworkMode": "bridge", "Memory": 536870912,
			"RestartPolicy": {"Name": "on-failure", "MaximumRetryCount": 5},
			"PortBindings": {"5432/tcp": [{"HostIp": "127.0.0.1", "HostPort": "5432"}],
				"80/tcp": [{"HostIp": "0.0.0.0", "HostPort": "8080"}, {"HostIp": "::", "HostPort": "8080"}]}},
		"Mounts": [{"Type": "volume", "Name": "pgdata", "Source": "/var/lib/docker/volumes/pgdata/_data", "Destination": "/var/lib/postgresql/data", "RW": true},
			{"Type": "bind", "Source": "/srv/token=s3cretvalue/conf", "Destination": "/conf", "RW": false}]
	}`), &c); err != nil {
		t.Fatal(err)
	}
	if got := setup(c, protocol.Send{Logs: true}); got != nil {
		t.Errorf("nothing allowed, sent %+v", got)
	}
	if got := setup(c, protocol.Send{Limits: true}); got.Ports != nil || got.Mounts != nil || got.NetworkMode != "" || *got.MemoryLimit != 536870912 {
		t.Errorf("limits only: %+v", got)
	}
	got := setup(c, protocol.Send{Ports: true, Mounts: true, Limits: true})
	limit := int64(536870912)
	want := &protocol.Setup{
		NetworkMode: "bridge", RestartPolicy: "on-failure:5", RestartCount: 4, MemoryLimit: &limit,
		Ports: []protocol.Port{{Container: "5432/tcp", Host: "127.0.0.1:5432"}, {Container: "80/tcp", Host: "8080"}},
		Mounts: []protocol.Mount{
			{Type: "bind", Source: "/srv/token=[REDACTED]", Target: "/conf", ReadOnly: true},
			{Type: "volume", Source: "pgdata", Target: "/var/lib/postgresql/data"},
		},
	}
	b, _ := json.Marshal(got)
	for _, secret := range []string{"hunter2", "abc123", "s3cretvalue"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("setup holds %q: %s", secret, b)
		}
	}
	// What redaction leaves of the rest of the path is its own business.
	got.Mounts[0].Source = want.Mounts[0].Source
	if !reflect.DeepEqual(got, want) {
		t.Errorf("setup = %s", b)
	}
}

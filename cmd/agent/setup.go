package main

import (
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/dockworthy/dockworthy-agent/internal/protocol"
	"github.com/dockworthy/dockworthy-agent/internal/redact"
)

const (
	maxPorts  = 30
	maxMounts = 30
	maxPath   = 300 // bytes of a mount's path or volume name
)

// setup is how the container was set up. It takes only the fields below from
// Docker's answer: environment variables and the command are never read.
func setup(c inspected) *protocol.Setup {
	h := c.HostConfig
	out := &protocol.Setup{
		NetworkMode:   h.NetworkMode,
		RestartPolicy: h.RestartPolicy.Name,
		RestartCount:  c.RestartCount,
		MemoryLimit:   h.Memory,
	}
	if out.RestartPolicy == "on-failure" && h.RestartPolicy.MaximumRetryCount > 0 {
		out.RestartPolicy += ":" + strconv.Itoa(h.RestartPolicy.MaximumRetryCount)
	}
	for port, bindings := range h.PortBindings {
		for _, b := range bindings {
			on := b.HostPort
			if b.HostIp != "" && b.HostIp != "0.0.0.0" && b.HostIp != "::" {
				on = net.JoinHostPort(b.HostIp, b.HostPort)
			}
			out.Ports = append(out.Ports, protocol.Port{Container: port, Host: on})
		}
	}
	// Docker's maps and mount list have no fixed order.
	slices.SortFunc(out.Ports, func(a, b protocol.Port) int {
		if n := strings.Compare(a.Container, b.Container); n != 0 {
			return n
		}
		return strings.Compare(a.Host, b.Host)
	})
	// The same port published on IPv4 and IPv6 is one.
	out.Ports = slices.Compact(out.Ports)
	for _, m := range c.Mounts {
		source := m.Source
		if m.Type == "volume" {
			source = m.Name
		}
		out.Mounts = append(out.Mounts, protocol.Mount{Type: m.Type, Source: cutPath(source), Target: cutPath(m.Destination), ReadOnly: !m.RW})
	}
	slices.SortFunc(out.Mounts, func(a, b protocol.Mount) int { return strings.Compare(a.Target, b.Target) })
	out.Ports = out.Ports[:min(len(out.Ports), maxPorts)]
	out.Mounts = out.Mounts[:min(len(out.Mounts), maxMounts)]
	return out
}

// cutPath redacts a path, which can hold a secret, then limits its length.
func cutPath(s string) string {
	s = redact.String(s)
	if len(s) > maxPath {
		s = strings.ToValidUTF8(s[:maxPath], "")
	}
	return s
}

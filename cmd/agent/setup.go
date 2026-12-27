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

// setup is how the container was set up, as far as the user lets it be sent,
// or nil if none of it may be. It takes only the fields below from Docker's
// answer: environment variables and the command are never read.
func setup(c inspected, send protocol.Send) *protocol.Setup {
	if !send.Ports && !send.Mounts && !send.Limits {
		return nil
	}
	h := c.HostConfig
	out := &protocol.Setup{}
	if send.Limits {
		out.RestartPolicy, out.RestartCount, out.MemoryLimit = h.RestartPolicy.Name, c.RestartCount, &h.Memory
		if out.RestartPolicy == "" {
			out.RestartPolicy = "no"
		}
		if out.RestartPolicy == "on-failure" && h.RestartPolicy.MaximumRetryCount > 0 {
			out.RestartPolicy += ":" + strconv.Itoa(h.RestartPolicy.MaximumRetryCount)
		}
	}
	if send.Ports {
		out.NetworkMode, out.Ports = h.NetworkMode, ports(h.PortBindings)
	}
	if send.Mounts {
		out.Mounts = mounts(c)
	}
	return out
}

func ports(bound map[string][]portBinding) []protocol.Port {
	out := []protocol.Port{} // empty, not nil: there are none
	for port, bindings := range bound {
		for _, b := range bindings {
			on := b.HostPort
			if b.HostIp != "" && b.HostIp != "0.0.0.0" && b.HostIp != "::" {
				on = net.JoinHostPort(b.HostIp, b.HostPort)
			}
			out = append(out, protocol.Port{Container: port, Host: on})
		}
	}
	// Docker's maps have no fixed order.
	slices.SortFunc(out, func(a, b protocol.Port) int {
		if n := strings.Compare(a.Container, b.Container); n != 0 {
			return n
		}
		return strings.Compare(a.Host, b.Host)
	})
	// The same port published on IPv4 and IPv6 is one.
	out = slices.Compact(out)
	return out[:min(len(out), maxPorts)]
}

func mounts(c inspected) []protocol.Mount {
	out := []protocol.Mount{}
	for _, m := range c.Mounts {
		source := m.Source
		if m.Type == "volume" {
			source = m.Name
		}
		out = append(out, protocol.Mount{Type: m.Type, Source: cutPath(source), Target: cutPath(m.Destination), ReadOnly: !m.RW})
	}
	slices.SortFunc(out, func(a, b protocol.Mount) int { return strings.Compare(a.Target, b.Target) })
	return out[:min(len(out), maxMounts)]
}

// cutPath redacts a path, which can hold a secret, then limits its length.
func cutPath(s string) string {
	s = redact.String(s)
	if len(s) > maxPath {
		s = strings.ToValidUTF8(s[:maxPath], "")
	}
	return s
}

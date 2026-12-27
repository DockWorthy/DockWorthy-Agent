package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/dockworthy/dockworthy-agent/internal/protocol"
)

const maxLogBytes = 64 * 1024

var errNotFound = errors.New("not found")

// docker is a small read-only client for the Engine API (Docker or Podman).
// It only ever sends GET requests.
type docker struct{ http *http.Client }

func newDocker(socket string) *docker {
	return &docker{&http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}
}

func (d *docker) get(ctx context.Context, path string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	if err != nil {
		return nil, err
	}
	res, err := d.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		if res.StatusCode == http.StatusNotFound {
			return nil, errNotFound
		}
		return nil, fmt.Errorf("docker %s: %s", path, res.Status)
	}
	return res.Body, nil
}

func (d *docker) getJSON(ctx context.Context, path string, v any) error {
	body, err := d.get(ctx, path)
	if err != nil {
		return err
	}
	defer body.Close()
	return json.NewDecoder(body).Decode(v)
}

type listed struct {
	ID      string `json:"Id"`
	Names   []string
	Image   string
	ImageID string
	State   string
	Status  string
}

func (d *docker) list(ctx context.Context) ([]listed, error) {
	var out []listed
	return out, d.getJSON(ctx, "/containers/json?all=1", &out)
}

type inspected struct {
	ID    string `json:"Id"`
	Name  string
	Image string // image ID
	// Restarts by Docker's restart policy. Starting it by hand sets it back to 0.
	RestartCount int
	Config       struct {
		Image       string
		Tty         bool
		Labels      map[string]string
		Healthcheck *struct{ Test []string }
	}
	HostConfig struct {
		NetworkMode   string
		Memory        int64
		RestartPolicy struct {
			Name              string
			MaximumRetryCount int
		}
		PortBindings map[string][]portBinding
	}
	Mounts []struct {
		Type, Name, Source, Destination string
		RW                              bool
	}
	State struct {
		Status string
		Health struct {
			Status        string
			FailingStreak int
			Log           []struct {
				End      string
				ExitCode int
				Output   string
			}
		}
		ExitCode   int
		OOMKilled  bool
		StartedAt  string
		FinishedAt string
	}
}

type portBinding struct{ HostIp, HostPort string }

func (d *docker) inspect(ctx context.Context, id string) (inspected, error) {
	var out inspected
	return out, d.getJSON(ctx, "/containers/"+url.PathEscape(id)+"/json", &out)
}

// digest returns the registry digest of an image, or "" for local builds.
func (d *docker) digest(ctx context.Context, imageID string) string {
	var img struct{ RepoDigests []string }
	if d.getJSON(ctx, "/images/"+imageID+"/json", &img) != nil || len(img.RepoDigests) == 0 {
		return ""
	}
	_, digest, _ := strings.Cut(img.RepoDigests[0], "@")
	return digest
}

func (d *docker) logs(ctx context.Context, id string, tty bool, lines int) (string, error) {
	body, err := d.get(ctx, "/containers/"+url.PathEscape(id)+"/logs?stdout=1&stderr=1&tail="+strconv.Itoa(lines))
	if err != nil {
		return "", err
	}
	defer body.Close()
	return readLogs(body, tty)
}

// tail keeps only the last max bytes written to it.
type tail struct {
	buf []byte
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-t.max:]...)
	}
	return len(p), nil
}

// readLogs reads a log stream. Without a TTY, Docker frames each chunk with an
// 8-byte header whose last four bytes are the length.
func readLogs(r io.Reader, tty bool) (string, error) {
	// Read a little more than we send, so redaction sees whole secrets before the cut.
	out := &tail{max: 2 * maxLogBytes}
	if tty {
		_, err := io.Copy(out, r)
		return string(out.buf), err
	}
	var head [8]byte
	for {
		if _, err := io.ReadFull(r, head[:]); err != nil {
			if err == io.EOF {
				err = nil
			}
			return string(out.buf), err
		}
		if _, err := io.CopyN(out, r, int64(binary.BigEndian.Uint32(head[4:]))); err != nil {
			return string(out.buf), err
		}
	}
}

type event struct {
	Action string
	Actor  struct {
		ID         string
		Attributes map[string]string
	}
	TimeNano int64 `json:"timeNano"`
}

// events streams container events from sinceNano until the connection drops.
func (d *docker) events(ctx context.Context, sinceNano int64, out chan<- event) error {
	q := url.Values{}
	q.Set("filters", `{"type":["container"]}`)
	q.Set("since", fmt.Sprintf("%d.%09d", sinceNano/1e9, sinceNano%1e9))
	body, err := d.get(ctx, "/events?"+q.Encode())
	if err != nil {
		return err
	}
	defer body.Close()
	dec := json.NewDecoder(body)
	for {
		var e event
		if err := dec.Decode(&e); err != nil {
			return err
		}
		select {
		case out <- e:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func (d *docker) summary(ctx context.Context, c inspected) protocol.Container {
	return protocol.Container{
		ID:          shortID(c.ID),
		Name:        strings.TrimPrefix(c.Name, "/"),
		Image:       c.Config.Image,
		ImageDigest: d.digest(ctx, c.Image),
		State:       c.State.Status,
		StartedAt:   c.State.StartedAt,
	}
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

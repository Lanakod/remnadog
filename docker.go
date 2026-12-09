package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

var (
	errMissing          = errors.New("container missing")
	errInvalidCaddyfile = errors.New("Caddyfile validation failed")
	errDocker           = errors.New("Docker API unavailable or returned an error")
)

type containerState struct {
	id, status, health string
	started            time.Time
}

type dockerEngine struct {
	client *http.Client
	base   string
}

func newDockerEngine(socket string) *dockerEngine {
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	return &dockerEngine{
		client: &http.Client{Transport: transport, CheckRedirect: rejectRedirect},
		base:   "http://docker",
	}
}

func rejectRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func (d *dockerEngine) request(ctx context.Context, method, path string, input, output any) error {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return errDocker
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.base+path, body)
	if err != nil {
		return errDocker
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errDocker
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errMissing
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errDocker
	}
	if output != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(output); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errDocker
		}
	}
	return nil
}

func (d *dockerEngine) inspect(ctx context.Context, name string) (containerState, error) {
	var result struct {
		ID, Name string
		State    *struct {
			Status                            string
			Running, Paused, Restarting, Dead bool
			StartedAt                         time.Time
			Health                            *struct{ Status string }
		}
	}
	err := d.request(ctx, http.MethodGet, "/containers/"+url.PathEscape(name)+"/json", nil, &result)
	if err != nil {
		return containerState{}, err
	}
	if result.Name != "/"+name {
		// The inspect route also accepts IDs and prefixes.
		return containerState{}, errMissing
	}
	if result.ID == "" || result.State == nil || result.State.Status == "" {
		return containerState{}, errDocker
	}
	state := containerState{id: result.ID, status: result.State.Status, started: result.State.StartedAt}
	switch {
	case result.State.Paused:
		state.status = "paused"
	case result.State.Restarting:
		state.status = "restarting"
	case result.State.Dead:
		state.status = "dead"
	case state.status == "running" && (!result.State.Running || state.started.IsZero()):
		return containerState{}, errDocker
	}
	if result.State.Health != nil {
		state.health = result.State.Health.Status
		if state.health == "" {
			return containerState{}, errDocker
		}
	}
	return state, nil
}

func (d *dockerEngine) validate(ctx context.Context, id, configPath string) error {
	var created struct{ ID string }
	command := struct{ Cmd []string }{Cmd: []string{"caddy", "validate", "--config", configPath, "--adapter", "caddyfile"}}
	err := d.request(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/exec", command, &created)
	if err != nil {
		return err
	}
	if created.ID == "" {
		return errDocker
	}
	path := "/exec/" + url.PathEscape(created.ID)
	if err := d.request(ctx, http.MethodPost, path+"/start", struct{ Detach bool }{true}, nil); err != nil {
		return err
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		var result struct {
			Running  bool
			ExitCode *int
		}
		err := d.request(ctx, http.MethodGet, path+"/json", nil, &result)
		if err != nil {
			return err
		}
		if !result.Running && result.ExitCode != nil {
			if *result.ExitCode != 0 {
				return errInvalidCaddyfile
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (d *dockerEngine) restart(ctx context.Context, id string) error {
	// Docker uses the target's configured stop timeout and stop signal.
	return d.request(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/restart", nil, nil)
}

func diagnosis(c containerState) (string, bool) {
	if c.status != "running" {
		return fmt.Sprintf("container status: %s", safeStatus(c.status)), false
	}
	switch c.health {
	case "unhealthy":
		return "unhealthy (Docker HEALTHCHECK failed)", true
	case "starting":
		return "running (Docker HEALTHCHECK starting)", false
	case "":
		return "running (service check not configured)", false
	case "healthy":
		return "running (Docker HEALTHCHECK passed)", false
	default:
		return "running (Docker HEALTHCHECK status unknown)", false
	}
}

func safeStatus(status string) string {
	switch status {
	case "created", "running", "paused", "restarting", "removing", "exited", "dead":
		return status
	default:
		return "unknown"
	}
}

package main

import (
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
	errMissing = errors.New("container missing")
	errDocker  = errors.New("Docker API unavailable or returned an error")
)

type containerState struct {
	oom                bool
	count              int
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

func (d *dockerEngine) request(ctx context.Context, path string, output any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.base+path, nil)
	if err != nil {
		return errDocker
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
		ID, Name     string
		RestartCount int
		State        *struct {
			Status                                       string
			OOMKilled, Running, Paused, Restarting, Dead bool
			StartedAt                                    time.Time
			Health                                       *struct{ Status string }
		}
	}
	err := d.request(ctx, "/containers/"+url.PathEscape(name)+"/json", &result)
	if err != nil {
		return containerState{}, err
	}
	if result.Name != "/"+name {
		// The inspect route also accepts IDs and prefixes.
		return containerState{}, errMissing
	}
	if len(result.ID) > 128 || result.ID == "" || result.State == nil || result.State.Status == "" {
		return containerState{}, errDocker
	}
	state := containerState{oom: result.State.OOMKilled, count: result.RestartCount, id: result.ID, status: result.State.Status, started: result.State.StartedAt}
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

func diagnosis(c containerState) (string, bool) {
	if c.status != "running" {
		return fmt.Sprintf("Состояние контейнера: %s", safeStatus(c.status)), false
	}
	switch c.health {
	case "unhealthy":
		return "unhealthy (Ошибка Docker HEALTHCHECK)", true
	case "starting":
		return "running (Запуск Docker HEALTHCHECK)", false
	case "":
		return "running (без Docker HEALTHCHECK)", false
	case "healthy":
		return "running (Docker HEALTHCHECK успешен)", false
	default:
		return "running (Неизвестный Docker HEALTHCHECK)", false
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

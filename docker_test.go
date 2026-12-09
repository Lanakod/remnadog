package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestDockerFixture(t *testing.T) {
	for _, tc := range []struct {
		name, execResult string
		wantRestart      bool
	}{
		{name: "invalid config", execResult: `{"Running":false,"ExitCode":1}`},
		{name: "exec timeout", execResult: `{"Running":true,"ExitCode":null}`},
		{name: "valid config", execResult: `{"Running":false,"ExitCode":0}`, wantRestart: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restarted := make(chan struct{}, 1)
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /containers/caddy/json":
					fmt.Fprint(w, `{"Name":"/caddy","Id":"fixture-id","State":{"Status":"running","Running":true,
						"StartedAt":"2020-01-01T00:00:00Z","Health":{"Status":"unhealthy"}}}`)
				case "POST /containers/fixture-id/exec":
					var body struct{ Cmd []string }
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !slices.Equal(body.Cmd,
						[]string{"caddy", "validate", "--config", "/path with spaces/Caddyfile", "--adapter", "caddyfile"}) {
						t.Errorf("unexpected exec command: %v (%v)", body.Cmd, err)
					}
					fmt.Fprint(w, `{"Id":"exec-id"}`)
				case "POST /exec/exec-id/start":
					var body struct{ Detach bool }
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Detach {
						t.Error("expected detached exec without attached output")
					}
				case "GET /exec/exec-id/json":
					fmt.Fprint(w, tc.execResult)
				case "POST /containers/fixture-id/restart":
					restarted <- struct{}{}
					w.WriteHeader(204)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(500)
				}
			}))
			defer mock.Close()
			docker := &dockerEngine{base: mock.URL, client: mock.Client()}
			w := newWatchdog(watchConfig{timeout: 300 * time.Millisecond, cooldown: time.Minute, failures: 2,
				hourlyLimit: 2, stateDir: t.TempDir(), caddyfile: "/path with spaces/Caddyfile",
				services: []service{{name: "caddy", caddy: true, autoRestart: true}}},
				docker, func(string) {})
			w.check(context.Background(), &w.monitors[0])
			w.check(context.Background(), &w.monitors[0])
			if got := len(restarted) == 1; got != tc.wantRestart {
				t.Fatalf("restart called = %v, want %v", got, tc.wantRestart)
			}
		})
	}
}

func TestInspectDistinguishesNameAndAPIError(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/wrong/json":
			fmt.Fprint(w, `{"Name":"/actual","Id":"wrong"}`)
		case "/containers/missing/json":
			w.WriteHeader(404)
		default:
			w.WriteHeader(503)
		}
	}))
	defer mock.Close()
	docker := &dockerEngine{base: mock.URL, client: mock.Client()}
	for name, want := range map[string]error{"wrong": errMissing, "missing": errMissing, "api-down": errDocker} {
		_, err := docker.inspect(context.Background(), name)
		if !errors.Is(err, want) {
			t.Errorf("%s: got %v; want %v", name, err, want)
		}
	}
}

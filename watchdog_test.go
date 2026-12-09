package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeEngine struct {
	container               containerState
	inspectErr, validateErr error
	names, restarts         []string
	validations             int
}

func (f *fakeEngine) inspect(_ context.Context, name string) (containerState, error) {
	f.names = append(f.names, name)
	return f.container, f.inspectErr
}

func (f *fakeEngine) validate(context.Context, string, string) error {
	f.validations++
	return f.validateErr
}

func (f *fakeEngine) restart(_ context.Context, id string) error {
	f.restarts = append(f.restarts, id)
	return nil
}

func TestDiagnosisWithoutHealthcheck(t *testing.T) {
	reason, failed := diagnosis(containerState{status: "running"})
	if failed || reason != "running (service check not configured)" {
		t.Fatalf("diagnosis = %q, failed = %v", reason, failed)
	}
}

func TestWatchdog(t *testing.T) {
	for _, tc := range []struct {
		name, status, health    string
		inspectErr, validateErr error
		caddy                   bool
		wantRestart             int
		wantMessage             string
	}{
		{name: "without HEALTHCHECK", status: "running"},
		{name: "running unhealthy", status: "running", health: "unhealthy", wantRestart: 1},
		{name: "manually stopped", status: "exited", health: "unhealthy", wantMessage: "exited"},
		{name: "Docker unavailable", status: "running", health: "unhealthy", inspectErr: errors.New("unavailable"), wantMessage: "Docker API unavailable"},
		{name: "invalid Caddyfile", status: "running", health: "unhealthy", caddy: true, validateErr: errInvalidCaddyfile, wantMessage: "validation failed"},
		{name: "validation timeout", status: "running", health: "unhealthy", caddy: true, validateErr: context.DeadlineExceeded, wantMessage: "validation timed out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeEngine{container: containerState{id: "original-id", status: tc.status, health: tc.health}, inspectErr: tc.inspectErr, validateErr: tc.validateErr}
			cfg := watchConfig{
				node: "test-node", timeout: time.Second, failures: 3, cooldown: time.Minute, hourlyLimit: 2,
				stateDir: t.TempDir(), services: []service{{name: "target", autoRestart: true, caddy: tc.caddy}},
			}
			var events []string
			w := newWatchdog(cfg, fake, func(message string) { events = append(events, message) })
			for i := 0; i < cfg.failures-1; i++ {
				w.check(context.Background(), &w.monitors[0])
			}
			if len(fake.restarts) != 0 {
				t.Fatal("restart before failure threshold")
			}
			w.check(context.Background(), &w.monitors[0])
			if len(fake.restarts) != tc.wantRestart {
				t.Fatalf("restarts = %v, want %d", fake.restarts, tc.wantRestart)
			}
			if len(fake.restarts) > 0 && fake.restarts[0] != "original-id" {
				t.Fatal("restart did not use inspected ID")
			}
			if !strings.Contains(strings.Join(events, "\n"), tc.wantMessage) {
				t.Fatalf("events = %v, want %q", events, tc.wantMessage)
			}
			if !tc.caddy && fake.validations != 0 {
				t.Fatal("Caddy validation ran with Caddy disabled")
			}
		})
	}
}

func TestBudgetSurvivesProcessRestart(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	if allowed, err := reserveAttempt(dir, "node", now, time.Minute, 2); !allowed || err != nil {
		t.Fatalf("first attempt = %v, %v", allowed, err)
	}
	for _, tc := range []struct {
		offset  time.Duration
		allowed bool
	}{
		{time.Second, false}, {time.Minute, true}, {2 * time.Minute, false}, {time.Hour, true},
	} {
		if allowed, err := reserveAttempt(dir, "node", now.Add(tc.offset), time.Minute, 2); allowed != tc.allowed || err != nil {
			t.Fatalf("offset %v: got %v, %v, want %v", tc.offset, allowed, err, tc.allowed)
		}
	}
}

func TestCaddyDisabledByEmptyName(t *testing.T) {
	t.Setenv("REMNANODE_CONTAINER", "test-node")
	t.Setenv("CADDY_CONTAINER", "")
	t.Setenv("CADDY_PROBE", "invalid probe")
	t.Setenv("CADDY_AUTO_RESTART", "true")
	cfg, err := loadWatchConfig()
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeEngine{container: containerState{id: "node-id", status: "running"}}
	w := newWatchdog(cfg, fake, func(string) {})
	for i := range w.monitors {
		w.check(context.Background(), &w.monitors[i])
	}
	if len(fake.names) != 1 || fake.names[0] != "test-node" || fake.validations != 0 {
		t.Fatalf("unexpected Docker actions: inspections %v, validations %d", fake.names, fake.validations)
	}
}

func TestRestartRechecksStateAndIdentity(t *testing.T) {
	for _, replacement := range []containerState{
		{id: "same", status: "exited"},
		{id: "same", status: "paused"},
		{id: "same", status: "running", health: "healthy"},
		{id: "new", status: "running", health: "unhealthy"},
	} {
		fake := &changingEngine{fakeEngine: fakeEngine{container: containerState{id: "same", status: "running", health: "unhealthy"}}, changed: replacement}
		w := newWatchdog(watchConfig{timeout: time.Second, cooldown: time.Minute, failures: 2,
			hourlyLimit: 2, stateDir: t.TempDir(), services: []service{{name: "target", autoRestart: true}}}, fake, func(string) {})
		w.check(context.Background(), &w.monitors[0])
		w.check(context.Background(), &w.monitors[0])
		if len(fake.restarts) != 0 || len(fake.names) != 4 {
			t.Fatalf("changed to %+v: restarts %v, inspections %v", replacement, fake.restarts, fake.names)
		}
	}
}

type changingEngine struct {
	fakeEngine
	changed containerState
}

func (f *changingEngine) inspect(ctx context.Context, name string) (containerState, error) {
	before, err := f.fakeEngine.inspect(ctx, name)
	if len(f.names) == 4 {
		return f.changed, nil
	}
	return before, err
}

func TestMaintenanceAndInvalidStateSuppressRestart(t *testing.T) {
	for name, file := range map[string]string{"maintenance": "maintenance", "corrupt state": "restarts.json"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, file), []byte("{broken"), 0600); err != nil {
				t.Fatal(err)
			}
			fake := &fakeEngine{container: containerState{id: "node-id", status: "running", health: "unhealthy"}}
			w := newWatchdog(watchConfig{timeout: time.Second, cooldown: time.Minute, failures: 2,
				hourlyLimit: 2, stateDir: dir, services: []service{{name: "target", autoRestart: true}}}, fake, func(string) {})
			w.check(context.Background(), &w.monitors[0])
			w.check(context.Background(), &w.monitors[0])
			if len(fake.restarts) != 0 {
				t.Fatalf("unexpected restart: %v", fake.restarts)
			}
		})
	}
}

func TestRestartAcknowledgementIsNotRecovery(t *testing.T) {
	fake := &fakeEngine{container: containerState{id: "node-id", status: "running", health: "unhealthy"}}
	var events []string
	w := newWatchdog(watchConfig{timeout: time.Second, cooldown: time.Minute, grace: time.Minute, failures: 2,
		hourlyLimit: 2, stateDir: t.TempDir(), services: []service{{name: "target", autoRestart: true}}}, fake, func(message string) {
		events = append(events, message)
	})
	m := &w.monitors[0]
	w.check(context.Background(), m)
	w.check(context.Background(), m)
	fake.container.health = "healthy"
	w.check(context.Background(), m)
	if len(fake.restarts) != 1 || strings.Contains(strings.Join(events, "\n"), "recovery observed") {
		t.Fatalf("unexpected restart or recovery before grace: %v, %v", fake.restarts, events)
	}
	m.recheckAt = time.Now().Add(-time.Second)
	w.check(context.Background(), m)
	w.check(context.Background(), m)
	var recoveries int
	for _, event := range events {
		if strings.Contains(event, "recovery observed") {
			recoveries++
		}
	}
	if recoveries != 1 {
		t.Fatalf("recovery messages = %d, want 1", recoveries)
	}
}

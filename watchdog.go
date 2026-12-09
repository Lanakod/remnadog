package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const localProbeFailed = "running (local probe failed)"

type engine interface {
	inspect(context.Context, string) (containerState, error)
	validate(context.Context, string, string) error
	restart(context.Context, string) error
}

type serviceMonitor struct {
	service
	last                   containerState
	streak                 int
	localFailure           bool
	diagnostic, lastReason string
	incident               bool
	notified               map[string]bool
	recheckAt, validateAt  time.Time
}

type watchdog struct {
	watchConfig
	engine   engine
	notify   func(string)
	monitors []serviceMonitor
	budgetMu sync.Mutex
}

func newWatchdog(cfg watchConfig, docker engine, notify func(string)) *watchdog {
	w := &watchdog{watchConfig: cfg, engine: docker, notify: notify}
	for _, svc := range cfg.services {
		w.monitors = append(w.monitors, serviceMonitor{service: svc})
	}
	return w
}

func (w *watchdog) run(ctx context.Context) {
	var group sync.WaitGroup
	for i := range w.monitors {
		group.Go(func() {
			m := &w.monitors[i]
			for ctx.Err() == nil {
				w.check(ctx, m)
				timer := time.NewTimer(w.interval)
				select {
				case <-ctx.Done():
					timer.Stop()
				case <-timer.C:
				}
			}
		})
	}
	group.Wait()
}

func (w *watchdog) message(m *serviceMonitor, reason, action string) string {
	role := "Remnawave Node"
	if m.caddy {
		role = "Caddy"
	}
	return fmt.Sprintf("[%s] %s (%s) | %s | %s", w.node, role, m.name, reason, action)
}

func (w *watchdog) event(m *serviceMonitor, reason, action string) {
	message := w.message(m, reason, action)
	log.Print(message)
	w.notify(message)
}

func (w *watchdog) once(m *serviceMonitor, reason, action string) {
	if m.notified == nil {
		m.notified = make(map[string]bool)
	}
	if !m.notified[reason] {
		m.notified[reason] = true
		w.event(m, reason, action)
	}
}

func (w *watchdog) maintenance() bool {
	// Permission or filesystem errors also suppress actions.
	_, err := os.Lstat(filepath.Join(w.stateDir, "maintenance"))
	return !errors.Is(err, os.ErrNotExist)
}

func (w *watchdog) inspect(ctx context.Context, name string) (containerState, error) {
	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	return w.engine.inspect(ctx, name)
}

func (w *watchdog) runningDiagnosis(ctx context.Context, m *serviceMonitor, state containerState) (string, bool, bool) {
	reason, failed := diagnosis(state)
	if m.probe != nil {
		ctx, cancel := context.WithTimeout(ctx, w.timeout)
		defer cancel()
		if !probeHealthy(ctx, m.probe) {
			return localProbeFailed, true, false
		}
		if state.health == "" {
			return "running (local probe passed; no Docker HEALTHCHECK)", false, true
		}
	}
	return reason, failed, state.health == "healthy" || state.health == ""
}

func (w *watchdog) check(ctx context.Context, m *serviceMonitor) {
	state, err := w.inspect(ctx, m.name)
	now := time.Now()
	maintenance := w.maintenance()
	var reason string
	var failed, local, recovered bool
	switch {
	case errors.Is(err, errMissing):
		reason, failed = "container missing", true
	case err != nil:
		reason, failed = "Docker API unavailable or returned an error", true
	case state.status != "running":
		reason, _ = diagnosis(state)
		failed = true
	case now.Before(m.recheckAt) || (!state.started.IsZero() && now.Sub(state.started) < w.grace):
		reason = "running (startup grace)"
	default:
		reason, local, recovered = w.runningDiagnosis(ctx, m, state)
		failed = local
	}
	if ctx.Err() != nil {
		return
	}
	diagnostic := reason
	if maintenance {
		diagnostic += " | maintenance: actions suppressed"
	}
	previousReason := m.diagnostic
	if diagnostic != previousReason {
		log.Print(w.message(m, diagnostic, "observed"))
		m.diagnostic = diagnostic
	}

	// Only consecutive failures of the same running process qualify.
	sameProcess := m.last.id == state.id && m.last.status == state.status && m.last.started.Equal(state.started)
	if !sameProcess || m.localFailure != local || (!local && reason != m.lastReason) {
		m.streak = 0
	}
	m.lastReason = reason
	m.last, m.localFailure = state, local

	if !failed {
		m.streak = 0
		if m.incident && recovered {
			w.event(m, reason, "recovery observed")
			m.incident = false
			m.notified = nil
		}
		return
	}
	m.streak = min(m.streak+1, w.failures)
	if m.streak < w.failures {
		return
	}
	m.incident = true
	w.once(m, reason, "failure confirmed")
	if local && m.autoRestart && !maintenance && !now.Before(m.validateAt) {
		w.restore(ctx, m, state)
	}
}

func (w *watchdog) budget(m *serviceMonitor, reserve bool) bool {
	w.budgetMu.Lock()
	allowed, err := restartBudget(w.stateDir, m.name, time.Now(), w.cooldown, w.hourlyLimit, reserve)
	w.budgetMu.Unlock()
	if err != nil {
		w.once(m, errRestartState.Error(), "automatic restart suppressed")
	}
	return allowed
}

func (w *watchdog) stillRunning(ctx context.Context, m *serviceMonitor, expected containerState) (containerState, bool) {
	current, err := w.inspect(ctx, m.name)
	return current, err == nil && current.id == expected.id && current.status == "running" &&
		current.started.Equal(expected.started)
}

func (w *watchdog) restore(ctx context.Context, m *serviceMonitor, state containerState) {
	if !w.budget(m, false) || w.maintenance() {
		return
	}
	if m.caddy {
		if _, ok := w.stillRunning(ctx, m, state); !ok {
			m.streak = 0
			return
		}
		validation, cancel := context.WithTimeout(ctx, w.timeout)
		err := w.engine.validate(validation, state.id, w.caddyfile)
		cancel()
		if err != nil {
			m.validateAt = time.Now().Add(w.cooldown)
			if ctx.Err() != nil {
				return
			}
			summary := "Caddyfile validation could not run"
			switch {
			case errors.Is(err, errInvalidCaddyfile):
				summary = errInvalidCaddyfile.Error()
			case errors.Is(err, context.DeadlineExceeded):
				summary = "Caddyfile validation timed out"
			}
			w.once(m, summary, "Caddy restart refused")
			return
		}
	}
	current, ok := w.stillRunning(ctx, m, state)
	if !ok {
		m.streak = 0
		return
	}
	confirmedReason, failed, _ := w.runningDiagnosis(ctx, m, current)
	if !failed || ctx.Err() != nil || w.maintenance() || !w.budget(m, true) {
		m.streak = 0
		return
	}
	// The final exact-name check happens after the probe and state fsync.
	final, ok := w.stillRunning(ctx, m, state)
	if !ok || (confirmedReason != localProbeFailed && final.health != "unhealthy") || ctx.Err() != nil || w.maintenance() {
		m.streak = 0
		return
	}
	w.event(m, confirmedReason, "attempting automatic restart")
	restart, cancel := context.WithTimeout(ctx, 2*time.Minute)
	err := w.engine.restart(restart, state.id)
	cancel()
	m.recheckAt = time.Now().Add(w.grace)
	m.streak = 0
	if err != nil {
		w.event(m, "restart result unavailable or Docker rejected it", "waiting for recheck")
		return
	}
	w.event(m, "Docker acknowledged restart", "waiting for recheck")
}

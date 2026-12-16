package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"
)

const (
	ok      = "HEALTHY"
	bad     = "DOWN"
	warn    = "DEGRADED"
	unknown = "UNKNOWN"
	start   = "STARTING"
)

type result struct{ level, key, detail string }
type record struct {
	AwaitPrimary           bool
	Scope                  string
	Inspected              time.Time
	Route                  int
	PendingTraffic         string
	Deferred, DownReported bool
	Level, Key, Pending    string
	Hits                   int
	Since, Last, Window    time.Time
	Changes                int
	ID                     string
	Started, RestartWindow time.Time
	Count, Restarts        int
}
type watchdog struct {
	watchConfig
	engine interface {
		inspect(context.Context, string) (containerState, error)
	}
	canSave     func() bool
	notify      func(string)
	deliver     func(string, string) bool
	destination string
	records     map[string]*record
	previous    []byte
	ready       time.Time
	backend     backendHistory
}

func newWatchdog(c watchConfig, d *dockerEngine, f func(string)) *watchdog {
	w := &watchdog{watchConfig: c, engine: d, notify: f, ready: time.Now().Add(c.grace), records: map[string]*record{}}
	fstate, e := os.Open(w.path())
	if e == nil {
		defer fstate.Close()
		b, err := io.ReadAll(io.LimitReader(fstate, 1<<20))
		if err != nil || len(b) >= 1<<20 || json.Unmarshal(b, &w.records) != nil || w.records == nil {
			log.Print("Повреждён файл состояния")
			w.records = map[string]*record{}
		}
	} else if !os.IsNotExist(e) {
		log.Print("Нет доступа к состоянию")
	}
	return w
}

func (w *watchdog) path() string { return filepath.Join(w.stateDir, "monitor.json") }

func (w *watchdog) save() {
	if w.canSave != nil && !w.canSave() {
		return
	}
	b, err := json.Marshal(w.records)
	if err != nil {
		log.Print("Ошибка кодирования состояния")
		return
	}
	if bytes.Equal(b, w.previous) {
		return
	}
	if writeState(w.stateDir, w.path(), w.records) != nil {
		log.Print("Ошибка записи состояния")
		return
	}
	w.previous = b
}

func (r *record) valid(now time.Time) bool {
	if r == nil || r.Route < 0 || r.Route > 7 || r.Hits < 0 || r.Changes < 0 || r.Restarts < 0 || r.Count < 0 {
		return false
	}
	if len(r.PendingTraffic) > 512 || len(r.ID) > 128 || len(r.Key) > 512 || len(r.Pending) > 600 {
		return false
	}
	future := now.Add(time.Minute)
	if r.Last.After(future) || r.Window.After(future) || r.Since.After(future) || r.RestartWindow.After(future) || r.Inspected.After(future) {
		return false
	}
	switch r.Level {
	case start:
		return true
	case bad, warn, unknown:
		if r.Last.IsZero() {
			return false
		}
	case ok:
	default:
		return false
	}
	return !r.Since.IsZero() && !r.Window.IsZero()
}

func (w *watchdog) get(name string) *record {
	r := w.records[name]
	if !r.valid(time.Now()) {
		var scope string
		if r != nil && len(r.Scope) == 64 {
			scope = r.Scope
		}
		r = &record{Level: start, Scope: scope}
		w.records[name] = r
	}
	return r
}

func (w *watchdog) observe(name string, v result, now time.Time) string {
	r := w.get(name)
	if now.Before(w.ready) || v.level == start {
		r.Pending = ""
		r.Hits = 0
		return ""
	}
	changed := r.Level != v.level || r.Key != v.key
	event := v.level
	if changed {
		p := v.level
		// Changing diagnostics must not hide a continuous outage.
		if (r.Level == ok || r.Level == start || r.Level == unknown) && (v.level == bad || v.level == warn) {
			// A continuous incident may alternate between DOWN and DEGRADED.
			p = "unhealthy"
		} else if r.Level == v.level {
			p += "/" + v.key
		}
		if p != r.Pending {
			r.Pending = p
			r.Hits = 0
		}
		r.Hits++
		n := w.failures
		if v.level == ok {
			n = w.recoveries
		}
		if r.Hits < n {
			return ""
		}
		if r.Window.IsZero() || now.Sub(r.Window) > 10*time.Minute {
			r.Window = now
			r.Changes = 0
		}
		r.Changes++
		if v.level == ok && r.Level != start {
			event = "RECOVERED"
			v.detail += fmt.Sprintf("\nПродолжительность: %s", now.Sub(r.Since).Round(time.Second))
		}
		if r.Level == start || r.Level == ok {
			r.Since = now
		}
		r.Level = v.level
		r.Key = v.key
	} else if r.Deferred && now.Sub(r.Last) >= w.cooldown {
		if v.level == ok {
			event = "RECOVERED"
		}
		v.detail += "\nИтог после частых переключений"
	} else if v.level == ok || w.reminder == 0 || now.Sub(r.Last) < max(w.reminder, w.cooldown) {
		r.Pending = ""
		r.Hits = 0
		return ""
	}
	r.Pending = ""
	r.Hits = 0
	if r.Changes >= 4 && now.Sub(r.Window) <= 10*time.Minute {
		v.detail += "\nЧастые переключения"
		if r.Changes > 4 && now.Sub(r.Last) < w.cooldown && name != "TLS" && (v.level != bad || r.DownReported) {
			r.Deferred = true
			return ""
		}
	}
	msg := fmt.Sprintf("ShadowCDN | %s\n%s: %s\n%s\n%s", w.node, name, event, v.detail, now.In(time.FixedZone("MSK", 10800)).Format("02.01.2006 15:04:05 MST"))
	log.Print(msg)
	r.Deferred = false
	r.DownReported = v.level == bad
	if event != ok {
		r.Last = now
		return msg
	}
	return ""
}

func (w *watchdog) container(r *record, s containerState, now time.Time) result {
	if !r.Inspected.IsZero() && now.Sub(r.Inspected) > 5*time.Minute {
		// The delta spans an unknown period. Do not assign it to the last five minutes.
		r.Restarts = 0
		r.Count = s.count
		r.Started = s.started
	}
	if now.Sub(r.Inspected) >= time.Minute || r.Inspected.After(now) {
		r.Inspected = now
	}
	if r.ID != "" && s.id != r.ID {
		r.Restarts = 0

	}
	if now.Sub(r.RestartWindow) > 5*time.Minute {
		r.Restarts = 0
	}
	restarted := r.ID != "" && r.ID == s.id && (s.count > r.Count || !s.started.Equal(r.Started))
	if restarted {
		if r.Restarts == 0 {
			r.RestartWindow = now
		}
		r.Restarts += max(1, s.count-r.Count)
	}
	r.ID = s.id
	r.Count = s.count
	r.Started = s.started
	reason, failed := diagnosis(s)
	switch {
	case s.oom:
		return result{bad, "", "OOMKilled"}
	case s.status == "restarting" && r.Restarts >= 3:
		return result{bad, "loop", "Цикл перезапусков"}
	case s.status != "running":
		return result{bad, "", reason}
	case failed:
		return result{bad, "", reason}
	case r.Restarts >= 3:
		return result{warn, "loop", "Повторные перезапуски за 5 минут"}
	case now.Sub(s.started) < w.grace:
		return result{start, "", ""}
	case s.health != "" && s.health != "healthy":
		return result{unknown, "", reason}

	}
	return result{ok, "", reason}
}

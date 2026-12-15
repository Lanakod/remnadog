package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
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
	notify   func(string)
	records  map[string]*record
	previous []byte
	ready    time.Time
	backend  backendHistory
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
	b, _ := json.Marshal(w.records)
	if bytes.Equal(b, w.previous) {
		return
	}
	if writeState(w.stateDir, w.path(), w.records) != nil {
		log.Print("Ошибка записи состояния")
		return
	}
	w.previous = b
}

func (w *watchdog) get(name string) *record {
	r := w.records[name]
	if r == nil || !(r.Level == ok || r.Level == bad || r.Level == warn || r.Level == unknown || r.Level == start) || r.Hits < 0 || len(r.ID) > 128 || len(r.Key) > 512 || len(r.Pending) > 600 {
		r = &record{Level: start}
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
		if r.Level == v.level {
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
	msg := fmt.Sprintf("ShadowCDN | %s\n%s: %s\n%s\n%s", w.node, name, event, v.detail, now.In(time.FixedZone("MSK", 10800)).Format("02.01.2006 15:04 MST"))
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
	if r.ID != "" && s.id != r.ID {
		log.Print("Смена ID контейнера")
		r.Restarts = 0
		if s.status == "running" && s.health != "unhealthy" {
			r.Hits = 0
		}
	}
	if now.Sub(r.RestartWindow) > 5*time.Minute {
		r.Restarts = 0
	}
	if r.ID == s.id && (s.count > r.Count || !s.started.Equal(r.Started)) {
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
	case r.Restarts > 0:
		return result{warn, "restart", "Обнаружен перезапуск"}
	}
	return result{ok, "", reason}
}

func (w *watchdog) poll(ctx context.Context) {
	// Merge simultaneous DNS container and functional transitions into one delivery.
	var dnsMessages []string
	active := map[string]bool{}
	emit := func(k string, v result) {
		active[k] = true
		if ctx.Err() == nil {
			msg := w.observe(k, v, time.Now())
			if msg == "" {
				return
			}
			if k == "DNS" || k == "Docker adguardhome" || k == "Docker dnsdist" {
				dnsMessages = append(dnsMessages, msg)
			} else {
				w.notify(msg)
			}
		}
	}
	type observation struct {
		name string
		v    result
	}
	results := make(chan observation, 2)
	pending := 0
	if w.sni != "" {
		pending++
		go func() { results <- observation{"TLS", w.tlsCheck(ctx)} }()
	}
	if w.agh != "" || w.dist != "" {
		pending++
		go func() { results <- observation{"DNS", w.dnsCheck(ctx)} }()
	}
	api := result{ok, "", "Docker API отвечает"}
	probes := append([]service{}, w.extra...)
	for _, svc := range w.services {
		if svc.probe != nil {
			probes = append(probes, svc)
		}
		k := "Docker " + svc.name
		active[k] = true
		sub, cancel := context.WithTimeout(ctx, w.timeout)
		s, e := w.engine.inspect(sub, svc.name)
		cancel()
		switch {
		case errors.Is(e, errMissing):
			emit(k, result{bad, "", "Контейнер отсутствует"})
		case e != nil:
			api = result{unknown, "", "Ошибка Docker inspect"}
			emit(k, result{level: start})
		default:
			emit(k, w.container(w.get(k), s, time.Now()))
		}
	}
	if len(w.services) > 0 {
		emit("Docker API", api)
	}
	if w.hysteria > 0 {
		emit("UDP Hysteria2", udpBound(w.hysteria))
	}
	for _, p := range probes {
		sub, cancel := context.WithTimeout(ctx, w.timeout)
		good := probeHealthy(sub, p.probe)
		cancel()
		v := result{ok, "", "Локальная проверка успешна"}
		if !good {
			v = result{bad, "", "Ошибка локальной проверки"}
		}
		emit("Probe "+p.name, v)
	}
	for range pending {
		o := <-results
		emit(o.name, o.v)
	}
	if ctx.Err() != nil {
		return
	}
	if len(dnsMessages) > 0 {
		w.notify(strings.Join(dnsMessages, "\n\n"))
	}
	for k := range w.records {
		if !active[k] {
			delete(w.records, k)
		}
	}
	w.save()
}

func (w *watchdog) run(ctx context.Context) {
	for ctx.Err() == nil {
		w.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(w.interval):
		}
	}
}

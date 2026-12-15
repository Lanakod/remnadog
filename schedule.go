package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"
)

// Producers share no state-machine data. A single consumer orders observations,
// notifications and snapshots. Each producer has at most one outstanding batch.
type reading struct {
	name         string
	value        result
	docker       *containerState
	traffic      string
	route        int
	awaitPrimary bool
}
type job struct {
	scopes map[string]string
	read   func(context.Context) []reading
}

func (w *watchdog) jobs() []job {
	var jobs []job
	scope := func(data ...any) string {
		return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q %q %#v", w.node, w.destination, data))))
	}
	single := func(name, id string, read func(context.Context) reading) {
		jobs = append(jobs, job{map[string]string{name: id}, func(ctx context.Context) []reading { o := read(ctx); o.name = name; return []reading{o} }})
	}
	if w.agh != "" || w.dist != "" {
		single("DNS", scope(w.agh, w.dist, w.metrics, w.tests, w.udp, w.slow), func(ctx context.Context) reading {
			v := w.dnsCheck(ctx)
			return reading{value: v, traffic: w.takeTrafficEvent(), route: w.backend.last, awaitPrimary: w.backend.awaitPrimary}
		})
	}
	if w.sni != "" {
		single("TLS", scope(w.sni, w.tlsAddr, w.cert, w.days), func(ctx context.Context) reading { return reading{value: w.tlsCheck(ctx)} })
	}
	if w.hysteria > 0 {
		single("UDP Hysteria2", scope(w.hysteria), func(context.Context) reading { return reading{value: udpBound(w.hysteria)} })
	}
	probe := func(key string, p service) {
		single(key, scope(p.probe.String()), func(ctx context.Context) reading {
			sub, cancel := context.WithTimeout(ctx, w.timeout)
			defer cancel()
			if probeHealthy(sub, p.probe) {
				return reading{value: result{ok, "", "Локальная проверка успешна"}}
			}
			return reading{value: result{bad, "", "Ошибка локальной проверки"}}
		})
	}
	for _, p := range w.extra {
		probe("Probe:"+p.name, p)
	}
	if len(w.services) > 0 {
		ids := map[string]string{"Docker API": scope(w.socket)}
		for _, svc := range w.services {
			ids["Docker:"+svc.name] = scope(w.socket, svc.name)
			if svc.probe != nil {
				probe("Local:"+svc.name, svc)
			}
		}
		jobs = append(jobs, job{ids, w.inspectBatch})
	}
	return jobs
}

func (w *watchdog) inspectBatch(ctx context.Context) []reading {
	api := result{ok, "", "Docker API отвечает"}
	out := make([]reading, len(w.services))
	var pool sync.WaitGroup
	// Limit concurrent inspect responses even on large nodes.
	workers := min(4, len(w.services))
	for worker := range workers {
		pool.Go(func() {
			for i := worker; i < len(w.services) && ctx.Err() == nil; i += workers {
				svc := w.services[i]
				o := reading{name: "Docker:" + svc.name}
				sub, cancel := context.WithTimeout(ctx, w.timeout)
				state, err := w.engine.inspect(sub, svc.name)
				cancel()
				switch {
				case errors.Is(err, errMissing):
					o.value = result{bad, "", "Контейнер отсутствует"}
				case err != nil:
					o.value = result{level: start}
				default:
					o.docker = &state
				}
				out[i] = o
			}
		})
	}
	pool.Wait()
	for _, o := range out {
		if o.value.level == start {
			api = result{unknown, "", "Ошибка Docker inspect"}
			break
		}
	}
	return append(out, reading{name: "Docker API", value: api})
}

func (w *watchdog) prepare() []job {
	jobs := w.jobs()
	active := make(map[string]*record)
	for _, j := range jobs {
		for key, id := range j.scopes {
			r := w.get(key)
			if r.Scope != id {
				r = &record{Level: start, Scope: id}
			}
			active[key] = r
		}
	}
	w.records = active
	if r := active["DNS"]; r != nil {
		w.backend.last = r.Route
		w.backend.awaitPrimary = r.AwaitPrimary
	}
	return jobs
}

func (w *watchdog) send(key, msg string) bool {
	if w.deliver != nil {
		return w.deliver(key, msg)
	}
	w.notify(msg)
	return true
}

func (w *watchdog) apply(batch []reading) {
	now := time.Now()
	for _, o := range batch {
		r := w.get(o.name)
		prev := *r
		if s := o.docker; s != nil {
			if r.ID != "" && s.id != r.ID {
				log.Printf("%s: смена ID контейнера", o.name)
			}
			o.value = w.container(r, *s, now)
			if r.Restarts > prev.Restarts && prev.Level == ok && r.Restarts < 3 && s.status == "running" && !s.oom && s.health != "unhealthy" && !now.Before(w.ready) {
				msg := fmt.Sprintf("ShadowCDN | %s\n%s: обнаружен перезапуск (%d за 5 мин)", w.node, o.name, r.Restarts) + "\n" + now.UTC().Format(time.RFC3339)
				log.Print(msg)
				w.send(o.name+"/restart", msg)
			}
		}
		msg := w.observe(o.name, o.value, now)
		if msg != "" && !w.send(o.name, msg) {
			*r = prev
		}
		if o.name == "DNS" {
			if o.route == 0 {
				r.PendingTraffic = ""
			}
			r.Route = o.route
			r.AwaitPrimary = o.awaitPrimary
			if o.traffic != "" {
				r.PendingTraffic = o.traffic + "\n" + now.UTC().Format(time.RFC3339)
			}
		}
		if r.PendingTraffic != "" && !now.Before(w.ready) && o.name == "DNS" {
			msg := fmt.Sprintf("ShadowCDN | %s\n%s", w.node, r.PendingTraffic)
			log.Print(msg)
			if w.send("DNS traffic", msg) {
				r.PendingTraffic = ""
			}
		}
	}
	w.save()
}

func (w *watchdog) run(ctx context.Context) {
	batches := make(chan []reading)
	var group sync.WaitGroup
	for _, j := range w.prepare() {
		group.Go(func() {
			for ctx.Err() == nil {
				batch := j.read(ctx)
				select {
				case <-ctx.Done():
					return
				case batches <- batch:
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(w.interval):
				}
			}
		})
	}
	go func() { group.Wait(); close(batches) }()
	for batch := range batches {
		if ctx.Err() == nil {
			w.apply(batch)
		}
	}
}

func (w *watchdog) notificationScopes() map[string]string {
	scopes := map[string]string{}
	for _, j := range w.jobs() {
		for k, v := range j.scopes {
			scopes[k] = v
		}
	}
	for _, svc := range w.services {
		k := "Docker:" + svc.name
		scopes[k+"/restart"] = scopes[k]
	}
	if id, ok := scopes["DNS"]; ok {
		scopes["DNS traffic"] = id
	}
	return scopes
}

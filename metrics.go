package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type sample struct {
	up int
	q  [3]uint64
}
type backendHistory struct {
	awaitPrimary bool
	prev         sample
	valid        bool
	last         int
	window       time.Time
	changes      int
	event        string
	lastEvent    time.Time
	deferred     bool
}

var metric = regexp.MustCompile(`(?m)^dnsdist_server_(status|queries)\{server="(AdGuard-Home|AdGuard-Public-1|AdGuard-Public-2)",address="[^"\n]+"\} ([0-9]+)$`)

func parseMetrics(b []byte) (sample, bool) {
	var m sample
	seen := 0
	for _, row := range metric.FindAllSubmatch(b, 7) {
		i := map[string]int{"AdGuard-Home": 0, "AdGuard-Public-1": 1, "AdGuard-Public-2": 2}[string(row[2])]
		n, e := strconv.ParseUint(string(row[3]), 10, 64)
		if e != nil {
			return m, false
		}
		if string(row[1]) == "status" {
			if n > 1 {
				return m, false
			}
			m.up |= int(n) << i
		} else {
			m.q[i] = n
			i += 3
		}
		if seen&(1<<i) != 0 {
			return m, false
		}
		seen |= 1 << i
	}
	return m, seen == 63
}

func (w *watchdog) metricsRead(ctx context.Context) (sample, bool) {
	if w.metrics == "" {
		return sample{}, false
	}
	req, e := http.NewRequestWithContext(ctx, "GET", "http://"+w.metrics+"/metrics", nil)
	if e != nil {
		return sample{}, false
	}
	req.SetBasicAuth("remnadog", w.password)
	client := http.Client{Timeout: w.timeout, CheckRedirect: rejectRedirect, Transport: &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 32768}}
	resp, e := client.Do(req)
	if e != nil {
		return sample{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return sample{}, false
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if e != nil || len(b) >= 1<<20 {
		return sample{}, false
	}
	return parseMetrics(b)
}

func (w *watchdog) takeTrafficEvent() string {
	event := w.backend.event
	w.backend.event = ""
	return event
}

func trafficNames(mask int) string {
	var used []string
	for i, name := range []string{"AGH", "Public-1", "Public-2"} {
		if mask&(1<<i) != 0 {
			used = append(used, name)
		}
	}
	if len(used) == 0 {
		return unknown
	}
	return strings.Join(used, ",")
}

func (h *backendHistory) traffic(m sample, now time.Time) (string, bool) {
	h.event = ""
	mask := 0
	if h.valid {
		for i, n := range m.q {
			if n < h.prev.q[i] {
				// A counter reset invalidates all deltas and the old flapping window.
				*h = backendHistory{prev: m, valid: true, awaitPrimary: h.awaitPrimary}
				return unknown, false
			}
			if n > h.prev.q[i] {
				mask |= 1 << i
			}
		}
	}
	h.valid = true
	h.prev = m
	if h.window.IsZero() || now.Sub(h.window) >= 10*time.Minute {
		h.window = now
		h.changes = 0
	}
	if mask != 0 && mask != h.last {
		if h.last != 0 {
			h.changes++
		}
		// Mixed intervals prove forwarding to several backends but not the
		// order in which traffic moved. Do not infer a single active server.
		if mask != 1 || h.last != 0 || h.awaitPrimary {
			h.event = "DNS — рост счётчиков запросов: " + trafficNames(mask)
		}
		h.last = mask
	}
	return trafficNames(mask), h.changes >= 3
}

func (w *watchdog) combine(a, d result, m sample, valid bool, now time.Time) result {
	v := result{d.level, d.key, fmt.Sprintf("AGH %s %s\ndnsdist %s %s", a.level, a.detail, d.level, d.detail)}
	if a.level == bad || a.level == warn {
		if v.level == ok {
			v.level = warn
		}
		v.key += "/agh" + a.key
	}
	if !valid {
		// Keep the last evidence across a missed scrape. The next valid
		// sample is compared with the last valid counters, including resets.
		w.backend.event = ""
		v.detail += "\nBackend UNKNOWN"
		if w.metrics != "" && v.level == ok {
			v.level = unknown
		}
		return v
	}
	used, flap := w.backend.traffic(m, now)
	h := &w.backend
	if flap && h.event != "" && now.Sub(h.lastEvent) < w.cooldown {
		h.deferred = true
		h.event = ""
	} else if h.deferred && now.Sub(h.lastEvent) >= w.cooldown && h.event == "" {
		h.event = "DNS — последний наблюдавшийся рост запросов: " + trafficNames(h.last) + "; текущий интервал: " + used
	}
	if h.event != "" {
		h.lastEvent = now
		h.deferred = false
	}
	status := func(bit int) string {
		if m.up&bit != 0 {
			return "UP"
		}
		return bad
	}
	v.detail += fmt.Sprintf("\nPrimary %s, Public-1 %s, Public-2 %s\nРост запросов: %s", status(1), status(2), status(4), used)
	if used == unknown && h.last != 0 {
		v.detail += "\nПоследний наблюдавшийся рост: " + trafficNames(h.last)
	}
	if m.up&1 == 0 || h.last&6 != 0 {
		h.awaitPrimary = true
	} else if used == "AGH" {
		h.awaitPrimary = false
	}
	if h.awaitPrimary && m.up == 7 {
		if used == unknown {
			v.detail += "\nВозврат запросов только на AGH не подтверждён"
		}
		if v.level == ok {
			v.level = warn
		}
		v.key += "/reserve"
	}
	if m.up != 7 || flap {
		if v.level == ok {
			v.level = warn
		}
		v.key += fmt.Sprintf("/%d", m.up)
		if flap {
			v.detail += "\nЧастые переключения backend"
			v.key += "/flap"
		}
	}
	if m.up == 0 {
		v.level = bad
	}
	if d.level == bad {
		v.key = "resolution"
	}
	return v
}

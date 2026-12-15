package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"math/bits"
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
	prev    sample
	valid   bool
	last    int
	window  time.Time
	changes int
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

func (h *backendHistory) traffic(m sample, now time.Time) (string, bool) {
	mask := 0
	names := []string{"AGH", "Public-1", "Public-2"}
	var used []string
	if h.valid {
		for i, n := range m.q {
			if n < h.prev.q[i] {
				mask = 0
				used = nil
				break
			}
			if n > h.prev.q[i] {
				mask |= 1 << i
				used = append(used, names[i])
			}
		}
	}
	h.valid = true
	h.prev = m
	if now.Sub(h.window) > 10*time.Minute {
		h.window = now
		h.changes = 0
	}
	if bits.OnesCount(uint(mask)) == 1 && mask != h.last {
		if h.last != 0 {
			h.changes++
		}
		h.last = mask
		log.Print("DNS: рост запросов ", used)
	}
	if len(used) == 0 {
		return unknown, h.changes >= 3
	}
	return strings.Join(used, ","), h.changes >= 3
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
		w.backend = backendHistory{}
		v.detail += "\nBackend UNKNOWN"
		if w.metrics != "" && v.level == ok {
			v.level = unknown
		}
		return v
	}
	used, flap := w.backend.traffic(m, now)
	status := func(bit int) string {
		if m.up&bit != 0 {
			return "UP"
		}
		return bad
	}
	v.detail += fmt.Sprintf("\nPrimary %s, Public-1 %s, Public-2 %s\nРост запросов: %s", status(1), status(2), status(4), used)
	if strings.Contains(used, "Public-") && m.up == 7 && !strings.HasPrefix(used, "AGH,") {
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

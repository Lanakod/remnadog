package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func testWatch(t *testing.T, notify func(string)) *watchdog {
	c := watchConfig{stateDir: t.TempDir(), failures: 3, interval: 10 * time.Millisecond, timeout: time.Second}
	c.recoveries = 2
	return newWatchdog(c, nil, notify)
}
func TestContinuousIncident(t *testing.T) {
	w := testWatch(t, nil)
	now := time.Now()
	for _, level := range []string{ok, ok, bad, warn} {
		if msg := w.observe("DNS", result{level: level}, now); msg != "" {
			t.Fatal(msg)
		}
	}
	if msg := w.observe("DNS", result{level: bad}, now); !strings.Contains(msg, "DOWN") {
		t.Fatal("lost continuous outage", msg)
	}
	for _, level := range []string{ok, warn, ok} {
		if msg := w.observe("DNS", result{level: level}, now); msg != "" {
			t.Fatal(msg)
		}
	}
	if msg := w.observe("DNS", result{level: ok}, now); !strings.Contains(msg, "RECOVERED") {
		t.Fatal(msg)
	}
}
func TestScopeAndStateValidation(t *testing.T) {
	w := testWatch(t, nil)
	w.dist = "127.0.0.1:1054"
	w.prepare()
	r := w.get("DNS")
	r.Level = bad
	if w.get("DNS").Level != start {
		t.Fatal("malformed record survived")
	}
	for range 3 {
		w.observe("DNS", result{level: bad}, time.Now())
	}
	w.save()
	resumed := newWatchdog(w.watchConfig, nil, nil)
	resumed.prepare()
	if resumed.get("DNS").Level != bad {
		t.Fatal("incident lost")
	}
	resumed.dist = "127.0.0.1:5053"
	resumed.prepare()
	if resumed.get("DNS").Level != start {
		t.Fatal("new DNS inherited stale incident")
	}
	if _, err := os.Stat(w.path()); err != nil {
		t.Fatal(err)
	}
}

type slowEngine struct{ entered chan struct{} }

func (e slowEngine) inspect(ctx context.Context, _ string) (containerState, error) {
	select {
	case e.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return containerState{}, ctx.Err()
}
func TestIndependentScheduler(t *testing.T) {
	messages := make(chan string, 8)
	w := testWatch(t, func(s string) { messages <- s })
	w.timeout = 5 * time.Second
	w.services = []service{{name: "API"}}
	e := slowEngine{make(chan struct{}, 1)}
	w.engine = e
	// A deterministic local connection refusal, without network dependency.
	w.dist = "127.0.0.1:0"
	w.tests = []question{{"test.invalid", "A"}}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); w.run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("workers did not stop")
		}
	}()
	select {
	case <-e.entered:
	case <-time.After(time.Second):
		t.Fatal("inspect not scheduled")
	}
	select {
	case msg := <-messages:
		if !strings.Contains(msg, "DNS: DOWN") {
			t.Fatal(msg)
		}
	case <-time.After(time.Second):
		t.Fatal("DNS stalled behind Docker")
	}
}
func TestNamesAndRestartGap(t *testing.T) {
	w := testWatch(t, nil)
	w.services = []service{{name: "API"}}
	scopes := w.notificationScopes()
	if scopes["Docker:API"] == "" || scopes["Docker API"] == "" {
		t.Fatal(scopes)
	}
	now := time.Now()
	r := record{ID: "x", Inspected: now.Add(-time.Hour)}
	if v := w.container(&r, containerState{id: "x", status: "running", count: 5}, now); v.level != ok {
		t.Fatal(v)
	}
}
func TestTrafficSurvivesGrace(t *testing.T) {
	var got []string
	w := testWatch(t, func(s string) { got = append(got, s) })
	w.dist = "127.0.0.1:1054"
	w.prepare()
	w.ready = time.Now().Add(time.Hour)
	batch := []reading{{name: "DNS", traffic: "Public-2", route: 4, value: result{level: warn}}}
	w.apply(batch)
	if len(got) != 0 {
		t.Fatal(got)
	}
	w.ready = time.Time{}
	batch[0].traffic = ""
	w.apply(batch)
	if len(got) != 1 || !strings.Contains(got[0], "Public-2") {
		t.Fatal(got)
	}
	resumed := newWatchdog(w.watchConfig, nil, nil)
	resumed.prepare()
	if resumed.backend.last != 4 || resumed.get("DNS").PendingTraffic != "" {
		t.Fatal("route state lost")
	}
}
func TestWithoutSocket(t *testing.T) {
	t.Setenv("CONTAINERS", "-")
	t.Setenv("CADDY_CONTAINER", "")
	t.Setenv("CADDY_PROBE", "tcp://127.0.0.1:443")
	c, e := loadWatchConfig()
	if e != nil || len(c.services) != 0 || len(c.extra) != 1 {
		t.Fatal(fmt.Sprint(e))
	}
	t.Setenv("CADDY_PROBE", "")
	if _, e = loadWatchConfig(); e == nil {
		t.Fatal("empty monitoring accepted")
	}
}

func TestUnknownCannotConfirmDown(t *testing.T) {
	w := testWatch(t, nil)
	for _, level := range []string{ok, ok, unknown, unknown, bad, bad} {
		if msg := w.observe("DNS", result{level: level}, time.Now()); msg != "" {
			t.Fatal(msg)
		}
	}
	if w.get("DNS").Level != ok {
		t.Fatal("unknown counted as a failure")
	}
}
func TestRequiresPositiveDNS(t *testing.T) {
	t.Setenv("DNSDIST_DNS", "127.0.0.1:1054")
	t.Setenv("DNS_TESTS", "a.invalid=NXDOMAIN,blocked.test=0.0.0.0")
	if _, err := loadWatchConfig(); err == nil {
		t.Fatal("missing positive test")
	}
}

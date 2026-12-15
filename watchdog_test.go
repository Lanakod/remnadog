package main

import (
	"context"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	dns "golang.org/x/net/dns/dnsmessage"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLifecycle(t *testing.T) {
	var phase atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/containers/node/json" {
			t.Error("unexpected Docker request")
		}
		p := phase.Load()
		id, status := "old", "running"
		if p == 1 {
			status = "exited"
		}
		if p == 2 {
			id = "new"
		}
		if p == 3 {
			w.WriteHeader(503)
			return
		}
		year := 2020
		if p == 4 {
			year = 2021
		}
		fmt.Fprintf(w, `{"Id":"%s","Name":"/node","State":{"Status":"%s","Running":%t,"StartedAt":"%d-01-01T00:00:00Z"}}`, id, status, status == "running", year)
	}))
	defer server.Close()
	c := watchConfig{stateDir: t.TempDir(), timeout: time.Second, failures: 2, services: []service{{name: "node"}}}
	c.recoveries = 2
	var messages []string
	makeWatch := func() *watchdog {
		return newWatchdog(c, &dockerEngine{base: server.URL, client: server.Client()}, func(s string) { messages = append(messages, s) })
	}
	w := makeWatch()
	poll := func(p int32, n int) {
		phase.Store(p)
		for range n {
			w.poll(t.Context())
		}
	}
	poll(0, 2)
	poll(1, 1)
	poll(2, 2)
	if len(messages) != 0 {
		t.Fatal(messages)
	}
	poll(1, 3)
	w = makeWatch()
	poll(1, 2)
	poll(4, 2)
	poll(3, 3)
	if len(messages) != 3 || !strings.Contains(messages[1], "RECOVERED") || !strings.Contains(messages[2], "Docker API: UNKNOWN") {
		t.Fatal(messages)
	}
	if os.WriteFile(w.path(), []byte("{"), 0600) != nil || len(makeWatch().records) != 0 {
		t.Fatal("corrupt state")
	}
}

func TestDNS(t *testing.T) {
	for _, mode := range []string{"NXDOMAIN", "wrongID", "wrongQuestion", "slow", "timeout", "udp"} {
		t.Run(mode, func(t *testing.T) {
			l, e := net.Listen("tcp", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
			}
			defer l.Close()
			u, e := net.ListenPacket("udp", l.Addr().String())
			if e != nil {
				t.Fatal(e)
			}
			defer u.Close()
			answer := func(b []byte) []byte {
				var a dns.Message
				if a.Unpack(b) != nil {
					return nil
				}
				a.Response = true
				a.RCode = dns.RCodeNameError
				switch mode {
				case "wrongID":
					a.ID++
				case "wrongQuestion":
					a.Questions[0].Type = dns.TypeAAAA
				case "slow":
					time.Sleep(15 * time.Millisecond)
				case "timeout":
					time.Sleep(150 * time.Millisecond)
				default:
					if mode == "udp" {
						a.RCode = 0
						a.Answers = []dns.Resource{{Header: dns.ResourceHeader{Name: a.Questions[0].Name, Class: dns.ClassINET}, Body: &dns.AResource{A: [4]byte{1, 2, 3, 4}}}}
					}
				}
				data, _ := a.Pack()
				return data
			}
			go func() {
				c, e := l.Accept()
				if e != nil {
					return
				}
				defer c.Close()
				var n uint16
				binary.Read(c, binary.BigEndian, &n)
				b := make([]byte, n)
				io.ReadFull(c, b)
				b = answer(b)
				c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...))
			}()
			w := watchdog{}
			w.timeout = 100 * time.Millisecond
			w.slow = time.Second
			w.tests = []question{{"test.invalid", "NXDOMAIN"}}
			want := bad
			switch mode {
			case "NXDOMAIN":
				want = ok
			case "slow":
				want = warn
				w.slow = time.Millisecond
			case "udp":
				want = ok
				w.udp = true
				w.tests[0].want = "A"
				go func() {
					b := make([]byte, 512)
					n, a, e := u.ReadFrom(b)
					if e == nil {
						u.WriteTo(answer(b[:n]), a)
					}
				}()
			}
			if v := w.endpoint(t.Context(), l.Addr().String()); v.level != want {
				t.Fatal(v)
			}
		})
	}
}

func TestBackend(t *testing.T) {
	var b strings.Builder
	for i, n := range []string{"AdGuard-Home", "AdGuard-Public-1", "AdGuard-Public-2"} {
		for _, k := range []string{"status", "queries"} {
			fmt.Fprintf(&b, "dnsdist_server_%s{server=%q,address=\"127.0.0.1:%d\"} 1\n", k, n, i)
		}
	}
	m, valid := parseMetrics([]byte(b.String()))
	if !valid || m.up != 7 {
		t.Fatal(m)
	}
	w := watchdog{}
	now := time.Now()
	good := result{level: ok}
	check := func(a string, up int, want string) result {
		m.up = up
		v := w.combine(result{level: a}, good, m, true, now)
		if v.level != want {
			t.Fatal(v)
		}
		return v
	}
	check(bad, 6, warn)
	m.q[1]++
	if !strings.Contains(check(bad, 6, warn).detail, "Рост запросов: Public-1") {
		t.Fatal("no failover")
	}
	check(bad, 0, bad)
	m.q[0]++
	check(ok, 7, ok)
	m.q[1]++
	check(ok, 6, warn)
	m.q[0]++
	if !strings.Contains(check(ok, 7, warn).detail, "Частые") {
		t.Fatal("flap")
	}
	m.q = [3]uint64{}
	if !strings.Contains(check(ok, 7, ok).detail, unknown) {
		t.Fatal("reset")
	}
}

func TestTLS(t *testing.T) {
	s := httptest.NewTLSServer(http.NotFoundHandler())
	defer s.Close()
	w := watchdog{}
	w.timeout = time.Second
	w.sni = "wrong.invalid"
	w.tlsAddr = s.Listener.Addr().String()
	if v := w.tlsCheck(context.Background()); v.key != "hostname" {
		t.Fatal(v)
	}
	c := s.Certificate()
	w.days = []int{30, 7, 1}
	if v := w.certificate(c, c.NotAfter.Add(-48*time.Hour)); v.key != "7" {
		t.Fatal(v)
	}
	if w.certificate(c, c.NotAfter).level != bad {
		t.Fatal("expired")
	}
	w.cert = t.TempDir() + "/fullchain.pem"
	for _, b := range [][]byte{c.Raw, []byte("different")} {
		if err := os.WriteFile(w.cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: b}), 0600); err != nil {
			t.Fatal(err)
		}
		if (w.certificate(c, c.NotAfter.Add(-40*24*time.Hour)).level == ok) != (len(b) == len(c.Raw)) {
			t.Fatal("fingerprint")
		}
	}
}

func TestConfig(t *testing.T) {
	t.Setenv("REMNANODE_CONTAINER", "node")
	t.Setenv("CADDY_CONTAINER", "")
	t.Setenv("CADDY_PROBE", "bad")
	c, e := loadWatchConfig()
	if e != nil || len(c.services) != 1 {
		t.Fatal(e)
	}
	t.Setenv("DNSDIST_DNS", "8.8.8.8:53")
	if _, e = loadWatchConfig(); e == nil {
		t.Fatal("nonlocal")
	}
}

func TestTelegramUnavailable(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	s.Close()
	bot := newTelegram(telegramConfig{})
	bot.base = s.URL
	if code, _ := bot.sendOnce(t.Context(), nil); code != 0 {
		t.Fatal(code)
	}
}

func TestRestartAndOOM(t *testing.T) {
	w := watchdog{}
	r := record{ID: "same"}
	now := time.Now()
	s := containerState{id: "same", status: "running", count: 3}
	if w.container(&r, s, now).key != "loop" {
		t.Fatal("restart loop")
	}
	s.oom = true
	if w.container(&r, s, now).detail != "OOMKilled" {
		t.Fatal("oom")
	}
}

func TestMetricsAuth(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pass, auth := r.BasicAuth()
		if !auth || pass != "fixture" || r.URL.Path != "/metrics" || r.Method != "GET" {
			t.Error("metrics request")
		}
		for _, n := range []string{"AdGuard-Home", "AdGuard-Public-1", "AdGuard-Public-2"} {
			for _, k := range []string{"status", "queries"} {
				fmt.Fprintf(w, "dnsdist_server_%s{server=%q,address=\"local\"} 1\n", k, n)
			}
		}
	}))
	defer s.Close()
	w := watchdog{}
	w.metrics = s.Listener.Addr().String()
	w.password = "fixture"
	w.timeout = time.Second
	if m, ok := w.metricsRead(t.Context()); !ok || m.up != 7 {
		t.Fatal(m)
	}
}

func TestCooldownSummary(t *testing.T) {
	w := watchdog{records: map[string]*record{}}
	w.failures = 1
	w.recoveries = 1
	w.cooldown = time.Minute
	now := time.Now()
	for _, level := range []string{ok, bad, ok, bad} {
		w.observe("DNS", result{level: level}, now)
	}
	if w.observe("DNS", result{level: ok}, now) != "" {
		t.Fatal("expected debounce")
	}
	if !strings.Contains(w.observe("DNS", result{level: ok}, now.Add(time.Minute)), "RECOVERED") {
		t.Fatal("lost recovery")
	}
}

func (w *watchdog) poll(ctx context.Context) {
	for _, j := range w.prepare() {
		w.apply(j.read(ctx))
	}
}

//go:build dnsdistintegration

package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
)

// Start a real TCP and UDP responder at the same address. SERVFAIL causes
// dnsdist's normal backend health checks to mark a backend down.
func serveBackend(t *testing.T, addr string) *atomic.Bool {
	t.Helper()
	var down atomic.Bool
	reply := func(b []byte) []byte {
		var m dns.Message
		if m.Unpack(b) != nil || len(m.Questions) != 1 {
			return nil
		}
		m.Response = true
		m.RecursionAvailable = true
		switch {
		case down.Load():
			m.RCode = dns.RCodeServerFailure
		case m.Questions[0].Name.String() == "shadowcdn-test.invalid.":
			m.RCode = dns.RCodeNameError
		default:
			m.Answers = []dns.Resource{{Header: dns.ResourceHeader{Name: m.Questions[0].Name, Class: dns.ClassINET}, Body: &dns.AResource{A: [4]byte{192, 0, 2, 1}}}}
		}
		out, _ := m.Pack()
		return out
	}
	udp, err := net.ListenPacket("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { udp.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, peer, err := udp.ReadFrom(buf)
			if err != nil {
				return
			}
			udp.WriteTo(reply(buf[:n]), peer)
		}
	}()
	tcp, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tcp.Close() })
	go func() {
		for {
			c, err := tcp.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				for {
					c.SetDeadline(time.Now().Add(10 * time.Second))
					var size uint16
					if binary.Read(c, binary.BigEndian, &size) != nil {
						return
					}
					body := make([]byte, size)
					if _, err := io.ReadFull(c, body); err != nil {
						return
					}
					answer := reply(body)
					if _, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(answer))), answer...)); err != nil {
						return
					}
				}
			}()
		}
	}()
	return &down
}

func TestRealDNSDist(t *testing.T) {
	b, err := os.ReadFile("/dnsdist.conf.example")
	if err != nil {
		t.Fatal(err)
	}
	const pass = "isolated-test-only"
	config := strings.Replace(string(b), `"REPLACE_WITH_SCRYPT_HASH"`, `hashPassword("`+pass+`")`, 1)
	config += "\nsetSecurityPollSuffix('')\nsetLocal('127.0.0.1:1054')\nsetServerPolicy(firstAvailable)\n"
	var down [3]*atomic.Bool
	for i, name := range []string{"AdGuard-Home", "AdGuard-Public-1", "AdGuard-Public-2"} {
		addr := fmt.Sprintf("127.0.0.1:%d", 1055+i)
		down[i] = serveBackend(t, addr)
		config += fmt.Sprintf("newServer({address=%q,name=%q,order=%d,checkInterval=1,maxCheckFailures=2,rise=3})\n", addr, name, i+1)
	}
	file := filepath.Join(t.TempDir(), "dnsdist.conf")
	if err := os.WriteFile(file, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	proc := exec.CommandContext(t.Context(), "/usr/local/bin/dnsdist", "--supervised", "--disable-syslog", "-C", file)
	proc.Stdout = os.Stdout
	proc.Stderr = os.Stderr
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- proc.Wait(); close(done) }()
	defer func() { proc.Process.Kill(); <-done }()
	w := newWatchdog(watchConfig{stateDir: t.TempDir(), failures: 1}, nil, nil)
	w.recoveries = 1
	w.agh = "127.0.0.1:1055"
	w.dist = "127.0.0.1:1054"
	w.metrics = "127.0.0.1:8083"
	w.password = pass
	w.tests = []question{{"example.com", "A"}, {"shadowcdn-test.invalid", "NXDOMAIN"}}
	w.udp = true
	w.slow = time.Second
	w.timeout = time.Second
	q := newOutbox(w.stateDir, "test", newTelegram(telegramConfig{}))
	q.attach(w)
	w.prepare()
	wait := func(mask int) sample {
		t.Helper()
		deadline := time.After(12 * time.Second)
		for {
			s, valid := w.metricsRead(t.Context())
			if valid && s.up == mask {
				return s
			}
			select {
			case err := <-done:
				t.Fatalf("dnsdist exited: %v", err)
			case <-deadline:
				t.Fatalf("expected status mask %d, got %+v (valid=%v)", mask, s, valid)
			case <-time.After(300 * time.Millisecond):
			}
		}
	}
	w.backend.prev = wait(7)
	w.backend.valid = true
	client := http.Client{Timeout: time.Second}
	resp, err := client.Get("http://" + w.metrics + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal("unauthenticated metrics status", resp.StatusCode)
	}
	var notified []string
	check := func(mask int, level, route string) {
		t.Helper()
		wait(mask)
		v := w.dnsCheck(context.Background())
		event := w.takeTrafficEvent()
		t.Log(v.level, v.detail, event)
		w.apply([]reading{{name: "DNS", value: v, traffic: event, route: w.backend.last, awaitPrimary: w.backend.awaitPrimary}})
		batch, _ := q.batch(time.Now().Add(2 * time.Second))
		for _, item := range batch {
			notified = append(notified, item.Message)
		}
		q.complete(batch, true, time.Time{})
		if v.level != level || route != "" && !strings.Contains(v.detail, "Рост запросов: "+route) {
			t.Fatalf("expected %s %s", level, route)
		}
		if route != "" && !strings.Contains(v.detail, "dnsdist HEALTHY") {
			t.Fatal("failed TCP or UDP functional probe", v.detail)
		}
		if route != "" && (route != "AGH" || mask == 1) && !strings.Contains(event, route) {
			t.Fatal("missed traffic event", event)
		}
	}
	check(7, ok, "AGH")
	down[0].Store(true)
	check(6, warn, "Public-1")
	down[1].Store(true)
	check(4, warn, "Public-2")
	down[2].Store(true)
	check(0, bad, "")
	down[0].Store(false)
	check(1, warn, "AGH")
	down[1].Store(false)
	down[2].Store(false)
	// Three switches inside ten minutes intentionally retain the flapping alert.
	check(7, warn, "AGH")
	w.backend.window = time.Now().Add(-11 * time.Minute)
	check(7, ok, "AGH")
	messages := strings.Join(notified, "\n")
	for _, want := range []string{"DNS: DEGRADED", "рост счётчиков запросов: Public-1", "рост счётчиков запросов: Public-2", "DNS: DOWN", "рост счётчиков запросов: AGH", "DNS: RECOVERED"} {
		_, tail, found := strings.Cut(messages, want)
		if !found {
			t.Fatalf("missing ordered notification %q in %v", want, notified)
		}
		messages = tail
	}
}

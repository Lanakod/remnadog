package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
)

func mockDNSTCP(t *testing.T, mode *atomic.Int32) string {
	t.Helper()
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(time.Second))
				var n uint16
				if binary.Read(c, binary.BigEndian, &n) != nil {
					return
				}
				b := make([]byte, n)
				var m dns.Message
				if _, e := io.ReadFull(c, b); e != nil || m.Unpack(b) != nil || len(m.Questions) != 1 {
					return
				}
				name := m.Questions[0].Name
				m.Response = true
				state := mode.Load()
				switch {
				case state == 2:
					m.RCode = dns.RCodeServerFailure
				case name.String() == "negative.invalid." && state != 3:
					m.RCode = dns.RCodeNameError
				default:
					ip := [4]byte{192, 0, 2, 1}
					if name.String() == "filter.test." && state != 1 {
						ip = [4]byte{}
					}
					m.Answers = []dns.Resource{{Header: dns.ResourceHeader{Name: name, Class: dns.ClassINET}, Body: &dns.AResource{A: ip}}}
				}
				answer, e := m.Pack()
				if e == nil {
					c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(answer))), answer...))
				}
			}()
		}
	}()
	t.Cleanup(func() { l.Close(); <-done })
	return l.Addr().String()
}

func TestDNSPolicyAndTraffic(t *testing.T) {
	var agh, dist atomic.Int32
	w := watchdog{}
	w.timeout = time.Second
	w.slow = time.Second
	w.tests = []question{{"filter.test", "0.0.0.0"}, {"negative.invalid", "NXDOMAIN"}, {"positive.test", "A"}}
	w.agh = mockDNSTCP(t, &agh)
	w.dist = mockDNSTCP(t, &dist)
	var stats atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		m := stats.Load().(sample)
		for i, name := range []string{"AdGuard-Home", "AdGuard-Public-1", "AdGuard-Public-2"} {
			for k, v := range map[string]uint64{"queries": m.q[i], "status": uint64(m.up >> i & 1)} {
				fmt.Fprintf(rw, "dnsdist_server_%s{server=%q,address=\"127.0.0.1:%d\"} %d\n", k, name, i, v)
			}
		}
	}))
	defer server.Close()
	w.metrics = server.Listener.Addr().String()
	m := sample{up: 7}
	check := func(level, detail, traffic string) {
		t.Helper()
		stats.Store(m)
		got := w.dnsCheck(t.Context())
		event := w.takeTrafficEvent()
		if got.level != level || !strings.Contains(got.detail, detail) || !strings.Contains(event, traffic) || traffic == "" && event != "" || w.takeTrafficEvent() != "" {
			t.Fatalf("want %s %q %q, got %+v %q", level, detail, traffic, got, event)
		}
	}
	check(ok, unknown, "")
	dist.Store(3)
	check(warn, "negative.invalid", "")
	agh.Store(2)
	dist.Store(1)
	m.up = 6
	check(warn, "filter.test", "")
	m.q[1]++
	check(warn, "filter.test", "Public-1")
	m.q[1]++
	check(warn, "filter.test", "")
	m.q[2]++
	check(warn, "filter.test", "Public-2")
	agh.Store(0)
	dist.Store(0)
	m.up = 7
	check(warn, "не подтверждён", "")
	m.q[0]++
	check(ok, "Primary UP", "AGH")
	m.up = 1
	check(warn, "Public-1 DOWN, Public-2 DOWN", "")
	m.up = 0
	check(bad, "Primary DOWN", "")
	m.up = 7
	dist.Store(2)
	check(bad, "RCODE=2", "")
	dist.Store(0)
	m.q[0]++
	m.q[1]++
	check(warn, "Частые", "AGH,Public-1")
	m.q = [3]uint64{}
	check(warn, "не подтверждён", "")
	m.q[0]++
	check(ok, "Рост запросов: AGH", "AGH")
	if w.backend.changes != 0 || w.backend.last != 1 {
		t.Fatal("counter reset did not clear history")
	}
	server.Close()
	check(unknown, "Backend UNKNOWN", "")
}

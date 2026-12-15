package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
)

type question struct{ domain, want string }

func (q question) positive() bool {
	if q.want == "A" {
		return true
	}
	ip := net.ParseIP(q.want)
	return ip != nil && !ip.IsUnspecified()
}

func (q question) query(ctx context.Context, network, addr string) string {
	c, e := (&net.Dialer{}).DialContext(ctx, network, addr)
	if e != nil {
		return "connect"
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)
	var id [2]byte
	rand.Read(id[:])
	name, _ := dns.NewName(q.domain + ".")
	m := dns.Message{Header: dns.Header{ID: binary.BigEndian.Uint16(id[:]), RecursionDesired: true}, Questions: []dns.Question{{Name: name, Type: dns.TypeA, Class: dns.ClassINET}}}
	b, e := m.Pack()
	if e != nil {
		return "pack"
	}
	if network == "tcp" {
		b = append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...)
	}
	if _, e = c.Write(b); e != nil {
		return "write"
	}
	if network == "tcp" {
		if _, e = io.ReadFull(c, id[:]); e != nil {
			return "timeout/EOF"
		}
		b = make([]byte, binary.BigEndian.Uint16(id[:]))
		_, e = io.ReadFull(c, b)
	} else {
		b = make([]byte, 65535)
		var n int
		n, e = c.Read(b)
		b = b[:n]
	}
	if e != nil {
		return "timeout/read"
	}
	var a dns.Message
	if a.Unpack(b) != nil || !a.Response || a.Truncated || a.OpCode != 0 || a.ID != m.ID || len(a.Questions) != 1 {
		return "invalid"
	}
	x := a.Questions[0]
	if x.Type != dns.TypeA || x.Class != dns.ClassINET || !strings.EqualFold(x.Name.String(), name.String()) {
		return "question"
	}
	if q.want == "NXDOMAIN" && a.RCode == dns.RCodeNameError {
		return ""
	}
	if q.want == "NXDOMAIN" || a.RCode != dns.RCodeSuccess {
		return fmt.Sprintf("RCODE=%d", a.RCode)
	}
	owner := name.String()
	for range 16 {
		next := ""
		for _, rr := range a.Answers {
			if rr.Header.Class != dns.ClassINET || !strings.EqualFold(rr.Header.Name.String(), owner) {
				continue
			}
			switch r := rr.Body.(type) {
			case *dns.CNAMEResource:
				next = r.CNAME.String()
			case *dns.AResource:
				ip := net.IP(r.A[:])
				if q.want == "A" && !ip.IsUnspecified() || ip.Equal(net.ParseIP(q.want)) {
					return ""
				}
			}
		}
		if next == "" {
			break
		}
		owner = next
	}
	return "нет ожидаемой A"
}

func (w *watchdog) endpoint(ctx context.Context, addr string) result {
	if addr == "" {
		return result{unknown, "", "выключен"}
	}
	networks := []string{"tcp"}
	if w.udp {
		networks = append(networks, "udp")
	}
	var peak time.Duration
	v := result{ok, "", ""}
	for _, network := range networks {
		// An unspecified IPv4 or NXDOMAIN is a policy expectation. A public
		// fallback can resolve names correctly without enforcing local rules.
		var positive, resolved, passed int
		var firstError, resolutionError string
		for _, q := range w.tests {
			sub, cancel := context.WithTimeout(ctx, w.timeout)
			t := time.Now()
			err := q.query(sub, network, addr)
			cancel()
			peak = max(peak, time.Since(t))
			if q.positive() {
				positive++
			}
			if err == "" {
				passed++
				if q.positive() {
					resolved++
				}
				continue
			}
			detail := fmt.Sprintf("%s %s (ожидается %s): %s", network, q.domain, q.want, err)
			if firstError == "" {
				firstError = detail
			}
			if q.positive() && resolutionError == "" {
				resolutionError = detail
			}
			if ctx.Err() != nil {
				break
			}
		}
		if firstError == "" {
			continue
		}
		if resolutionError != "" {
			firstError = resolutionError
		}
		if network == "tcp" && (passed == 0 || positive > 0 && resolved == 0) {
			return result{bad, "", firstError}
		}
		v.level = warn
		if network == "udp" {
			v.key += "/udp"
		} else if positive > resolved {
			v.key = "partial"
		} else {
			v.key = "policy"
		}
		v.detail += firstError + "; "
	}
	if peak >= w.slow {
		v.level = warn
		v.key += "/slow"
	}
	v.detail += peak.Round(time.Millisecond).String()
	return v
}

func (w *watchdog) dnsCheck(ctx context.Context) result {
	ch := make(chan result, 1)
	go func() { ch <- w.endpoint(ctx, w.agh) }()
	d := w.endpoint(ctx, w.dist)
	a := <-ch
	if w.dist == "" {
		return a
	}
	m, valid := w.metricsRead(ctx)
	return w.combine(a, d, m, valid, time.Now())
}

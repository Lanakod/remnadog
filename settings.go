package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type settings struct {
	hysteria                                         int
	extra                                            []service
	recoveries                                       int
	reminder, slow                                   time.Duration
	agh, dist, metrics, password, sni, tlsAddr, cert string
	udp                                              bool
	days                                             []int
	tests                                            []question
}

func loopback(s string) bool {
	h, p, e := net.SplitHostPort(s)
	n, err := strconv.ParseUint(p, 10, 16)
	return e == nil && err == nil && n > 0 && net.ParseIP(h).IsLoopback()
}

func (c *watchConfig) configure() error {
	for _, key := range []string{"REMNANODE_AUTO_RESTART", "CADDY_AUTO_RESTART"} {
		if env(key, "false") != "false" {
			log.Printf("%s ignored: monitoring only", key)
		}
	}
	var err error
	if env("HYSTERIA2_PORT", "") != "" {
		c.hysteria, err = positiveInt("HYSTERIA2_PORT", "", 1)
		if err != nil || c.hysteria > 65535 {
			return fmt.Errorf("invalid HYSTERIA2_PORT")
		}
	}
	c.recoveries, err = positiveInt("RECOVERY_THRESHOLD", "2", 1)
	if err != nil {
		return err
	}
	c.reminder, err = time.ParseDuration(env("REMINDER_INTERVAL", "0s"))
	if err != nil || c.reminder < 0 {
		return fmt.Errorf("invalid REMINDER_INTERVAL")
	}
	if c.interval < time.Second || c.timeout > time.Minute {
		return fmt.Errorf("POLL_INTERVAL >=1s, CHECK_TIMEOUT <=1m required")
	}
	for _, key := range []string{"VLESS", "GRACE", "NODE_API", "CADDY_TCP", "AGH_WEB"} {
		if a := env(key+"_ADDR", ""); a != "" {
			if !loopback(a) {
				return fmt.Errorf("invalid %s_ADDR", key)
			}
			u, _ := parseProbe("tcp://" + a)
			if u == nil {
				return fmt.Errorf("invalid %s_ADDR", key)
			}
			c.extra = append(c.extra, service{name: key, probe: u})
		}
	}
	c.sni = env("TLS_SNI", "")
	c.cert = env("TLS_FULLCHAIN", "")
	c.tlsAddr = env("TLS_ADDR", "127.0.0.1:443")
	if !loopback(c.tlsAddr) || c.cert != "" && (!filepath.IsAbs(c.cert) || c.sni == "") || c.sni != "" && !validDomain(c.sni) {
		return fmt.Errorf("invalid TLS_ADDR, TLS_SNI or TLS_FULLCHAIN")
	}
	prev := 36501
	for _, s := range strings.Split(env("TLS_DAYS", "30,14,7,3,1"), ",") {
		n, e := strconv.Atoi(s)
		if e != nil || n < 1 || n >= prev {
			return fmt.Errorf("invalid descending TLS_DAYS")
		}
		prev = n
		c.days = append(c.days, n)
	}
	c.agh = env("AGH_DNS", "")
	c.dist = env("DNSDIST_DNS", "")
	c.metrics = env("DNSDIST_METRICS", "")
	for _, s := range []string{c.agh, c.dist, c.metrics} {
		if s != "" && !loopback(s) {
			return fmt.Errorf("DNS endpoints must be loopback host:port")
		}
	}
	if c.metrics != "" {
		b, e := os.ReadFile(env("DNSDIST_PASSWORD_FILE", ""))
		c.password = strings.TrimSpace(string(b))
		if e != nil || c.password == "" || c.dist == "" {
			return fmt.Errorf("DNSDIST_METRICS requires DNSDIST_DNS and readable DNSDIST_PASSWORD_FILE")
		}
	}
	c.udp, err = strconv.ParseBool(env("DNS_UDP", "false"))
	if err != nil {
		return fmt.Errorf("invalid DNS_UDP")
	}
	c.slow, err = time.ParseDuration(env("DNS_SLOW", "500ms"))
	if err != nil || c.slow <= 0 {
		return fmt.Errorf("invalid DNS_SLOW")
	}
	positive := false
	for _, s := range strings.Split(env("DNS_TESTS", "example.com=A,shadowcdn-test.invalid=NXDOMAIN"), ",") {
		d, w, _ := strings.Cut(s, "=")
		if !validDomain(d) || len(c.tests) >= 6 || !(w == "NXDOMAIN" || w == "A" || net.ParseIP(w).To4() != nil) {
			return fmt.Errorf("invalid DNS_TESTS")
		}
		positive = positive || (question{d, w}).positive()
		c.tests = append(c.tests, question{d, w})
	}
	if !positive && (c.dist != "" || c.agh != "") {
		return fmt.Errorf("DNS_TESTS requires a positive A check")
	}
	return nil
}

func validDomain(d string) bool {
	if len(d) > 253 {
		return false
	}
	for _, s := range strings.Split(d, ".") {
		if len(s) > 63 || !containerName.MatchString(s) || strings.Contains(s, "_") || strings.HasSuffix(s, "-") {
			return false
		}
	}
	return true
}

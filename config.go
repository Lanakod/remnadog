package main

import (
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
)

type service struct {
	name  string
	probe *url.URL
}

type watchConfig struct {
	settings
	node, socket, stateDir             string
	services                           []service
	interval, timeout, grace, cooldown time.Duration
	failures                           int
}

type telegramConfig struct {
	token, chat string
	thread      int
	proxy       *url.URL
}

const telegramSecretLimit = 4 << 10

var containerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
var tokenPattern = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)

func env(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func nodeName() string {
	name := []rune(env("NODE_NAME", "remnadog"))
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, string(name[:min(120, len(name))]))
}

func loadWatchConfig() (watchConfig, error) {
	cfg := watchConfig{
		node:     nodeName(),
		socket:   env("DOCKER_SOCKET", "/var/run/docker.sock"),
		stateDir: env("STATE_DIR", "/state"),
	}
	for _, entry := range []struct {
		key, value string
		dest       *time.Duration
		allowZero  bool
	}{
		{"POLL_INTERVAL", "30s", &cfg.interval, false},
		{"CHECK_TIMEOUT", "5s", &cfg.timeout, false},
		{"STARTUP_GRACE", "60s", &cfg.grace, true},
		{"TELEGRAM_COOLDOWN", "5m", &cfg.cooldown, true},
	} {
		value, err := time.ParseDuration(env(entry.key, entry.value))
		if err != nil || value < 0 || (value == 0 && !entry.allowZero) {
			return cfg, fmt.Errorf("invalid duration in %s", entry.key)
		}
		*entry.dest = value
	}
	var err error
	cfg.failures, err = positiveInt("FAILURE_THRESHOLD", "3", 1)
	if err != nil {
		return cfg, err
	}
	if !filepath.IsAbs(cfg.stateDir) || !filepath.IsAbs(cfg.socket) {
		return cfg, fmt.Errorf("STATE_DIR and DOCKER_SOCKET must be absolute")
	}
	list := env("CONTAINERS", "")
	if list == "" && env("REMNANODE_CONTAINER", "") == "" {
		list = "remnanode,caddy,adguardhome,dnsdist"
	}
	for _, prefix := range []string{"REMNANODE", "CADDY"} {
		name := env(prefix+"_CONTAINER", "")
		if name == "" && prefix == "REMNANODE" {
			name = "remnanode"
		}
		if name == "" && list != "" && prefix == "CADDY" {
			name = "caddy"
		}
		if name == "" {
			continue
		}
		if !containerName.MatchString(name) || len(name) > 255 {
			return cfg, fmt.Errorf("invalid %s_CONTAINER", prefix)
		}
		var probe *url.URL
		if raw := env(prefix+"_PROBE", ""); raw != "" {
			probe, err = parseProbe(raw)
			if err != nil {
				return cfg, fmt.Errorf("invalid URL in %s_PROBE", prefix)
			}
		}
		if list == "" {
			cfg.services = append(cfg.services, service{name: name, probe: probe})
		} else if probe != nil {
			cfg.extra = append(cfg.extra, service{name: prefix, probe: probe})
		}
	}
	if list != "" && list != "-" {
		for _, name := range strings.Split(list, ",") {
			cfg.services = append(cfg.services, service{name: strings.TrimSpace(name)})
		}
	}
	seen := map[string]bool{}
	for _, v := range cfg.services {
		if seen[v.name] || !containerName.MatchString(v.name) || len(v.name) > 255 || len(cfg.services) > 32 {
			return cfg, fmt.Errorf("invalid or duplicate container name")
		}
		seen[v.name] = true
	}
	if err = cfg.configure(); err != nil {
		return cfg, err
	}
	if len(cfg.services)+len(cfg.extra) == 0 && cfg.sni == "" && cfg.agh == "" && cfg.dist == "" && cfg.hysteria == 0 {
		return cfg, fmt.Errorf("no monitoring checks enabled")
	}
	return cfg, nil
}

func positiveInt(key, fallback string, minimum int) (int, error) {
	value, err := strconv.Atoi(env(key, fallback))
	if err != nil || value < minimum {
		return 0, fmt.Errorf("%s must be an integer >= %d", key, minimum)
	}
	return value, nil
}

func parseProbe(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("invalid probe URL")
	}
	switch u.Scheme {
	case "http", "https":
	case "tcp":
		if _, _, err := net.SplitHostPort(u.Host); err != nil || u.Port() == "" || u.Path != "" || u.RawQuery != "" {
			return nil, fmt.Errorf("TCP probe requires host and port")
		}
	default:
		return nil, fmt.Errorf("invalid probe scheme")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return nil, fmt.Errorf("invalid probe port")
		}
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && !localIP(ip) {
		return nil, fmt.Errorf("probe address must be local")
	}
	return u, nil
}

func loadTelegramConfig() (telegramConfig, error) {
	cfg := telegramConfig{token: env("TELEGRAM_BOT_TOKEN", ""), chat: env("TELEGRAM_CHAT_ID", "")}
	var err error
	if path := env("TELEGRAM_BOT_TOKEN_FILE", ""); path != "" {
		if cfg.token != "" {
			return cfg, fmt.Errorf("set only one Telegram token source")
		}
		cfg.token, err = readTelegramSecret("TELEGRAM_BOT_TOKEN_FILE", path)
		if err != nil {
			return cfg, err
		}
	}
	proxyURL := env("TELEGRAM_PROXY_URL", "")
	if path := env("TELEGRAM_PROXY_URL_FILE", ""); path != "" {
		if proxyURL != "" {
			return cfg, fmt.Errorf("set only one of TELEGRAM_PROXY_URL and TELEGRAM_PROXY_URL_FILE")
		}
		proxyURL, err = readTelegramSecret("TELEGRAM_PROXY_URL_FILE", path)
		if err != nil {
			return cfg, err
		}
	}
	if proxyURL != "" {
		cfg.proxy, err = parseTelegramProxy(proxyURL)
		if err != nil {
			return cfg, err
		}
	}
	if env("TELEGRAM_MESSAGE_THREAD_ID", "") != "" {
		cfg.thread, err = positiveInt("TELEGRAM_MESSAGE_THREAD_ID", "", 1)
		if err != nil {
			return cfg, err
		}
	}
	if cfg.token == "" && cfg.chat == "" && cfg.thread == 0 && cfg.proxy == nil {
		return cfg, nil
	}
	if !tokenPattern.MatchString(cfg.token) || cfg.chat == "" {
		return cfg, fmt.Errorf("Telegram requires a valid bot token and TELEGRAM_CHAT_ID")
	}
	return cfg, nil
}

func readTelegramSecret(key, path string) (string, error) {
	// Nonblocking open allows inspection of a FIFO without waiting for a writer.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("cannot read %s", key)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s must refer to a regular file", key)
	}
	data, err := io.ReadAll(io.LimitReader(f, telegramSecretLimit+1))
	if err != nil {
		return "", fmt.Errorf("cannot read %s", key)
	}
	if len(data) > telegramSecretLimit {
		return "", fmt.Errorf("%s exceeds the %d-byte limit", key, telegramSecretLimit)
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return "", fmt.Errorf("%s is empty", key)
	}
	return value, nil
}

func parseTelegramProxy(raw string) (*url.URL, error) {
	invalid := fmt.Errorf("invalid Telegram proxy URL in TELEGRAM_PROXY_URL or TELEGRAM_PROXY_URL_FILE")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "socks5" && u.Scheme != "socks5h") || u.Opaque != "" ||
		u.Path != "" || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return nil, invalid
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil || host == "" {
		return nil, invalid
	}
	ip, ipErr := netip.ParseAddr(host)
	if strings.HasPrefix(u.Host, "[") {
		if ipErr != nil || !ip.Is6() {
			return nil, invalid
		}
	} else if ipErr != nil {
		looksLikeIPv4 := strings.Contains(host, ".") && strings.Trim(host, "0123456789.") == ""
		if looksLikeIPv4 || !validDomain(strings.TrimSuffix(host, ".")) {
			return nil, invalid
		}
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return nil, invalid
	}
	if u.User != nil {
		user := u.User.Username()
		password, _ := u.User.Password()
		if len(user) == 0 || len(user) > 255 || len(password) == 0 || len(password) > 255 {
			return nil, invalid
		}
	}
	return u, nil
}

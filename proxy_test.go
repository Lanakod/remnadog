package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestParseTelegramProxy(t *testing.T) {
	for _, raw := range []string{
		"socks5://proxy:1", "socks5h://127.0.0.1:65535", "socks5://[2001:db8::1]:1080", "socks5://proxy.example.:1080",
		"socks5h://[fe80::1%25eth0]:1080", "socks5h://user%40realm:pass%3Aword%23@proxy:1080",
		"socks5://" + strings.Repeat("%61", 255) + ":" + strings.Repeat("%62", 255) + "@proxy:1080",
	} {
		if _, err := parseTelegramProxy(raw); err != nil {
			t.Errorf("valid URL rejected: %v", err)
		}
	}
	u, err := parseTelegramProxy("socks5h://user%40realm:pass%3Aword%23@proxy:1080")
	if err != nil {
		t.Fatal(err)
	}
	if password, _ := u.User.Password(); u.User.Username() != "user@realm" || password != "pass:word#" {
		t.Fatal("SOCKS credentials were not decoded")
	}
	for _, tc := range []struct{ name, raw string }{
		{"HTTP", "http://proxy:1080"},
		{"no authority", "socks5:proxy:1080"},
		{"empty host", "socks5://:1080"},
		{"root domain", "socks5://.:1080"},
		{"empty DNS label", "socks5://bad..host:1080"},
		{"invalid DNS label", "socks5://host!:1080"},
		{"malformed IPv4", "socks5://127.0.0.256:1080"},
		{"no port", "socks5://proxy"},
		{"zero port", "socks5://proxy:0"},
		{"port overflow", "socks5://proxy:65536"},
		{"invalid port", "socks5://proxy:abc"},
		{"unbracketed IPv6", "socks5://2001:db8::1:1080"},
		{"bracketed hostname", "socks5://[proxy]:1080"},
		{"path", "socks5://proxy:1080/"},
		{"query", "socks5://proxy:1080?key=value"},
		{"empty query", "socks5://proxy:1080?"},
		{"fragment", "socks5://proxy:1080#tag"},
		{"empty fragment", "socks5://proxy:1080#"},
		{"no password", "socks5://user@proxy:1080"},
		{"empty password", "socks5://user:@proxy:1080"},
		{"empty username", "socks5://:pass@proxy:1080"},
		{"long username", "socks5://" + strings.Repeat("%61", 256) + ":pass@proxy:1080"},
		{"long password", "socks5://user:" + strings.Repeat("%C3%A9", 128) + "@proxy:1080"},
		{"invalid escape", "socks5://user:fixture-secret%01%xy@proxy:1080"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseTelegramProxy(tc.raw); err == nil || !strings.Contains(err.Error(), "TELEGRAM_PROXY_URL") || strings.Contains(err.Error(), "fixture-secret") {
				t.Fatal("expected a redacted Telegram proxy configuration error")
			}
		})
	}
}

func TestLoadTelegramProxyConfig(t *testing.T) {
	for _, key := range []string{
		"TELEGRAM_BOT_TOKEN", "TELEGRAM_BOT_TOKEN_FILE", "TELEGRAM_CHAT_ID", "TELEGRAM_MESSAGE_THREAD_ID",
		"TELEGRAM_PROXY_URL", "TELEGRAM_PROXY_URL_FILE",
	} {
		t.Setenv(key, "")
	}
	if cfg, err := loadTelegramConfig(); err != nil || cfg.proxy != nil {
		t.Fatal("unset Telegram proxy must be disabled")
	}
	t.Run("environment", func(t *testing.T) {
		t.Setenv("TELEGRAM_PROXY_URL", "  socks5h://proxy:1080 ")
		t.Setenv("TELEGRAM_BOT_TOKEN", "123:fixture-token")
		t.Setenv("TELEGRAM_CHAT_ID", "1")
		cfg, err := loadTelegramConfig()
		if err != nil || cfg.proxy == nil || cfg.proxy.Host != "proxy:1080" {
			t.Fatal("valid proxy environment value must load")
		}
	})
	t.Run("proxy only", func(t *testing.T) {
		t.Setenv("TELEGRAM_PROXY_URL", "socks5://proxy:1080")
		if _, err := loadTelegramConfig(); err == nil {
			t.Fatal("proxy requires a Telegram bot token and chat ID")
		}
	})
	t.Run("invalid while disabled", func(t *testing.T) {
		t.Setenv("TELEGRAM_PROXY_URL", "http://user:fixture-secret@proxy:1080")
		if _, err := loadTelegramConfig(); err == nil || strings.Contains(err.Error(), "fixture-secret") {
			t.Fatal("invalid proxy must be rejected even when Telegram is disabled")
		}
	})
	t.Run("files", func(t *testing.T) {
		dir := t.TempDir()
		proxyPath, tokenPath := filepath.Join(dir, "proxy"), filepath.Join(dir, "token")
		if err := os.WriteFile(proxyPath, []byte(" socks5://proxy:1080\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tokenPath, []byte(" 123:fixture-token\n"), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TELEGRAM_PROXY_URL_FILE", proxyPath)
		t.Setenv("TELEGRAM_BOT_TOKEN_FILE", tokenPath)
		t.Setenv("TELEGRAM_CHAT_ID", "1")
		cfg, err := loadTelegramConfig()
		if err != nil || cfg.proxy == nil || cfg.proxy.Host != "proxy:1080" || cfg.token != "123:fixture-token" {
			t.Fatal("Telegram secret files must be read and trimmed")
		}
		t.Setenv("TELEGRAM_PROXY_URL", "socks5://other-proxy:1080")
		if _, err := loadTelegramConfig(); err == nil {
			t.Fatal("multiple proxy sources must be rejected")
		}
	})
}

func TestTelegramSecretFileBounds(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readTelegramSecret("TELEGRAM_PROXY_URL_FILE", fifo); err == nil {
		t.Fatal("FIFO must be rejected without a writer")
	}
	if _, err := readTelegramSecret("TELEGRAM_PROXY_URL_FILE", dir); err == nil {
		t.Fatal("directory must be rejected")
	}
	path := filepath.Join(dir, "fixture-secret-path")
	if _, err := readTelegramSecret("TELEGRAM_PROXY_URL_FILE", path); err == nil || strings.Contains(err.Error(), "fixture-secret-path") {
		t.Fatal("expected a redacted missing-file error")
	}
	for _, tc := range []struct {
		contents string
		ok       bool
	}{
		{" \t\n", false},
		{strings.Repeat("a", telegramSecretLimit), true},
		{strings.Repeat(" ", telegramSecretLimit) + "a", false},
	} {
		if err := os.WriteFile(path, []byte(tc.contents), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readTelegramSecret("TELEGRAM_BOT_TOKEN_FILE", path); (err == nil) != tc.ok {
			t.Errorf("unexpected result for a %d-byte secret file: %v", len(tc.contents), err)
		}
	}
}

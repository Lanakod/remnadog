package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLocalProbe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ready":
			w.WriteHeader(http.StatusNoContent)
		case "/redirect":
			http.Redirect(w, r, "/ready", http.StatusFound)
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for endpoint, want := range map[string]bool{
		server.URL + "/ready":                                true,
		server.URL + "/redirect":                             false,
		server.URL + "/down":                                 false,
		"tcp://" + strings.TrimPrefix(server.URL, "http://"): true,
	} {
		target, err := parseProbe(endpoint)
		if err != nil {
			t.Fatal(err)
		}
		if got := probeHealthy(ctx, target); got != want {
			t.Errorf("%s: healthy = %v, want %v", endpoint, got, want)
		}
	}
	if _, err := parseProbe("https://8.8.8.8/"); err == nil {
		t.Error("public address accepted as a local probe")
	}
}

package main

import (
	"context"

	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"

	"testing"
)

func TestInspectDistinguishesNameAndAPIError(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/wrong/json":
			fmt.Fprint(w, `{"Name":"/actual","Id":"wrong"}`)
		case "/containers/missing/json":
			w.WriteHeader(404)
		default:
			w.WriteHeader(503)
		}
	}))
	defer mock.Close()
	docker := &dockerEngine{base: mock.URL, client: mock.Client()}
	for name, want := range map[string]error{"wrong": errMissing, "missing": errMissing, "api-down": errDocker} {
		_, err := docker.inspect(context.Background(), name)
		if !errors.Is(err, want) {
			t.Errorf("%s: got %v; want %v", name, err, want)
		}
	}
}

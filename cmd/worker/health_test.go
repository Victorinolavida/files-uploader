package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	"files-uploader/internal/health"
)

func TestHealthServer(t *testing.T) {
	ok := health.Check{Name: "ok", Run: func(context.Context) error { return nil }}
	broken := health.Check{Name: "broken", Run: func(context.Context) error { return errors.New("broken") }}
	listener, stopped, err := startHealthServer("127.0.0.1:0", []health.Check{ok}, []health.Check{broken})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	for path, want := range map[string]int{
		"/livez":   http.StatusOK,
		"/healthz": http.StatusServiceUnavailable,
	} {
		resp, err := client.Get("http://" + listener.Addr().String() + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("GET %s = %d, want %d", path, resp.StatusCode, want)
		}
	}

	listener.Close()
	select {
	case err := <-stopped:
		if err == nil {
			t.Error("expected the reason the server stopped")
		}
	case <-time.After(5 * time.Second):
		t.Error("the end of the server was not reported")
	}
}

func TestHealthServerPortInUse(t *testing.T) {
	used, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer used.Close()

	listener, _, err := startHealthServer(used.Addr().String(), nil, nil)
	if err == nil {
		listener.Close()
		t.Fatal("expected an error")
	}
}

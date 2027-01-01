package main

import (
	"net"
	"net/http"
	"time"

	"files-uploader/internal/health"
)

// startHealthServer serves the Kubernetes probes in the background. It fails
// right away when the port can't be opened. If the server stops later, the
// reason is sent to the channel.
func startHealthServer(addr string, live, ready []health.Check) (net.Listener, <-chan error, error) {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, err
	}

	mux := http.NewServeMux()
	health.Register(mux, live, ready)
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	return listener, stopped, nil
}

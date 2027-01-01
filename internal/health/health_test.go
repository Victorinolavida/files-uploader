package health

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"files-uploader/internal/testutil"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/redis/go-redis/v9"
)

const (
	okBody          = `{"status":"ok"}`
	unavailableBody = `{"status":"unavailable"}`
)

func expect(t *testing.T, h http.Handler, path string, code int, body string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != code || rec.Body.String() != body {
		t.Errorf("GET %s = %d %s, want %d %s", path, rec.Code, rec.Body, code, body)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("GET %s Content-Type = %q", path, got)
	}
}

// captureLog returns what is logged during the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	out, previous := &bytes.Buffer{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(out, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return out
}

func TestFailedCheckIsLoggedButNotSent(t *testing.T) {
	logs := captureLog(t)
	mux := http.NewServeMux()
	Register(mux, nil, []Check{
		{"fine", func(context.Context) error { return nil }},
		{"redis", func(context.Context) error { return errors.New("dial tcp 10.0.0.7:6379: refused") }},
	})

	expect(t, mux, "/healthz", http.StatusServiceUnavailable, unavailableBody)
	expect(t, mux, "/livez", http.StatusOK, okBody)
	if !strings.Contains(logs.String(), "check=redis") || !strings.Contains(logs.String(), "10.0.0.7") {
		t.Errorf("the reason is not in the log: %s", logs)
	}
	if strings.Contains(logs.String(), "check=fine") {
		t.Errorf("a passing check was logged as failed: %s", logs)
	}
}

func TestCheckThatIgnoresTheDeadline(t *testing.T) {
	captureLog(t)
	release := make(chan struct{})
	defer close(release)
	h := handler(20*time.Millisecond, []Check{
		{"stuck", func(context.Context) error { <-release; return nil }},
	})

	start := time.Now()
	expect(t, h, "/healthz", http.StatusServiceUnavailable, unavailableBody)
	if took := time.Since(start); took > time.Second {
		t.Errorf("took %s, want about 20ms", took)
	}
}

func TestHeartbeat(t *testing.T) {
	captureLog(t)
	beat := NewHeartbeat()
	h := handler(time.Second, []Check{beat.Check("loop", time.Minute)})
	expect(t, h, "/livez", http.StatusOK, okBody)

	old := time.Now().Add(-2 * time.Minute)
	beat.last.Store(&old)
	expect(t, h, "/livez", http.StatusServiceUnavailable, unavailableBody)

	beat.Beat()
	expect(t, h, "/livez", http.StatusOK, okBody)
}

// closedAddr returns an address where nothing listens.
func closedAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func TestDependencies(t *testing.T) {
	run := func(t *testing.T, checks []Check, name string) error {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, check := range checks {
			if check.Name == name {
				return check.Run(ctx)
			}
		}
		t.Fatalf("no check named %s", name)
		return nil
	}

	status := http.StatusOK
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.Method + " " + r.URL.Path
		w.WriteHeader(status)
	}))
	defer server.Close()
	storage := s3.New(s3.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(server.URL),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider("user", "pass", ""),
	})
	database := testutil.NewDB(t)
	rdb := redis.NewClient(&redis.Options{Addr: closedAddr(t), MaxRetries: -1})
	defer rdb.Close()
	checks := Dependencies(database.DB, rdb, storage, "bucket")

	if err := run(t, checks, "database"); err != nil {
		t.Errorf("database: %v", err)
	}
	if err := run(t, checks, "storage"); err != nil || path != "HEAD /bucket" {
		t.Errorf("storage: err = %v, request = %s", err, path)
	}
	if err := run(t, checks, "redis"); err == nil {
		t.Error("redis: expected an error when it is down")
	}

	status = http.StatusNotFound
	if err := run(t, checks, "storage"); err == nil {
		t.Error("storage: expected an error when the bucket is missing")
	}
	database.Close()
	if err := run(t, checks, "database"); err == nil {
		t.Error("database: expected an error when it is closed")
	}
}

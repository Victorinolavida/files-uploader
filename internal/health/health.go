// Package health has the endpoints Kubernetes probes in the API and the worker.
//
// GET /livez tells if the process itself works. It must not check Redis, MinIO
// or the database: a failure restarts the pod, and that does not fix them.
//
// GET /healthz tells if the app can do its job right now, dependencies included.
package health

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/redis/go-redis/v9"
)

// checkTimeout is for all the checks of one request together. Keep it shorter
// than timeoutSeconds in the Kubernetes probes.
const checkTimeout = 2 * time.Second

// Check is something that must work for an endpoint to answer 200.
type Check struct {
	Name string
	Run  func(context.Context) error
}

// Register adds GET /livez and GET /healthz to the mux. An endpoint without
// checks always answers 200.
func Register(mux *http.ServeMux, live, ready []Check) {
	mux.Handle("GET /livez", handler(checkTimeout, live))
	mux.Handle("GET /healthz", handler(checkTimeout, ready))
}

// Dependencies are the checks for /healthz, the same for the API and the worker.
func Dependencies(db *sql.DB, rdb *redis.Client, storage *s3.Client, bucket string) []Check {
	return []Check{
		{"database", func(ctx context.Context) error {
			// A ping does not read the file, this does.
			var tables int
			return db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master").Scan(&tables)
		}},
		{"redis", func(ctx context.Context) error {
			return rdb.Ping(ctx).Err()
		}},
		{"storage", func(ctx context.Context) error {
			_, err := storage.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(bucket)},
				func(o *s3.Options) { o.RetryMaxAttempts = 1 }) // the next probe is the retry
			return err
		}},
	}
}

// handler runs the checks at the same time. The API is public, so the response
// never says what failed: that goes to the log.
func handler(timeout time.Duration, checks []Check) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()

		results := make([]chan error, len(checks))
		for i, check := range checks {
			results[i] = make(chan error, 1)
			go func() { results[i] <- check.Run(ctx) }()
		}

		code, body := http.StatusOK, `{"status":"ok"}`
		for i, check := range checks {
			var err error
			select {
			case err = <-results[i]:
			case <-ctx.Done(): // go-redis, for one, can ignore the deadline
				err = ctx.Err()
			}
			if err != nil {
				slog.Error("health check failed", slog.String("path", r.URL.Path),
					slog.String("check", check.Name), slog.Any("error", err))
				code, body = http.StatusServiceUnavailable, `{"status":"unavailable"}`
			}
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		w.Write([]byte(body))
	})
}

// Heartbeat tells if a loop is still turning over.
type Heartbeat struct {
	last atomic.Pointer[time.Time]
}

// NewHeartbeat returns a heartbeat that counts from now.
func NewHeartbeat() *Heartbeat {
	h := &Heartbeat{}
	h.Beat()
	return h
}

// Beat must be called by the loop on every turn.
func (h *Heartbeat) Beat() {
	now := time.Now()
	h.last.Store(&now)
}

// Check fails when the last beat is older than limit.
func (h *Heartbeat) Check(name string, limit time.Duration) Check {
	return Check{name, func(context.Context) error {
		if age := time.Since(*h.last.Load()); age > limit {
			return fmt.Errorf("last heartbeat was %s ago, the limit is %s", age.Round(time.Millisecond), limit)
		}
		return nil
	}}
}

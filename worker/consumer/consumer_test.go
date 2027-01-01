package consumer

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"files-uploader/internal/health"
	"files-uploader/internal/models"
	"files-uploader/internal/service"
	"files-uploader/internal/testutil"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/redis/go-redis/v9"
)

// fakeFiles only processes uploads, any other call panics.
type fakeFiles struct {
	service.FileService
	process func(ctx context.Context, key string) (*models.File, error)
}

func (f fakeFiles) ProcessUpload(ctx context.Context, key string) (*models.File, error) {
	return f.process(ctx, key)
}

// fakeRedis knows just enough of the protocol for the consumer: BLMOVE hands
// out the messages sent to the channel.
func fakeRedis(t *testing.T, messages <-chan string) (addr string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		listener.Close()
		wg.Wait() // newClient closes the connections before this
	})

	wg.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				for {
					command, err := readCommand(r)
					if err != nil {
						return
					}
					reply := "-ERR unknown command\r\n"
					switch command {
					case "PING":
						reply = "+PONG\r\n"
					case "LREM":
						reply = ":1\r\n"
					case "BLMOVE":
						select {
						case msg := <-messages:
							reply = fmt.Sprintf("$%d\r\n%s\r\n", len(msg), msg)
						case <-time.After(10 * time.Millisecond): // 5s in the real one
							reply = "$-1\r\n"
						}
					}
					if _, err := io.WriteString(conn, reply); err != nil {
						return
					}
				}
			})
		}
	})
	return listener.Addr().String()
}

// readCommand reads a command and its arguments, and returns only its name.
func readCommand(r *bufio.Reader) (string, error) {
	length := func() (int, error) { // of an array (*2) or a string ($4)
		line, err := r.ReadString('\n')
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(strings.TrimSpace(line[1:]))
	}

	count, err := length()
	if err != nil {
		return "", err
	}
	var name string
	for i := range count {
		size, err := length()
		if err != nil {
			return "", err
		}
		arg := make([]byte, size+len("\r\n"))
		if _, err := io.ReadFull(r, arg); err != nil {
			return "", err
		}
		if i == 0 {
			name = strings.ToUpper(string(arg[:size]))
		}
	}
	return name, nil
}

func newClient(t *testing.T, addr string) *redis.Client {
	t.Helper()
	rdb := redis.NewClient(&redis.Options{Addr: addr, Protocol: 2, MaxRetries: -1, DialerRetries: 1})
	t.Cleanup(func() { rdb.Close() })
	return rdb
}

// start runs the consumer until the test ends and returns its endpoints, with a
// database and a storage that work.
func start(t *testing.T, w *Consumer) http.Handler {
	t.Helper()
	bucket := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(bucket.Close)
	storage := s3.New(s3.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(bucket.URL),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider("user", "pass", ""),
	})
	mux := http.NewServeMux()
	health.Register(mux, []health.Check{w.Alive()},
		health.Dependencies(testutil.NewDB(t).DB, w.rdb, storage, "bucket"))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("Run = %v, want context.Canceled", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("the loop did not end")
		}
	})
	return mux
}

func get(h http.Handler, path string) int {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
	}
}

func event(keys ...string) string {
	records := make([]string, len(keys))
	for i, key := range keys {
		records[i] = fmt.Sprintf(`{"s3":{"object":{"key":%q}}}`, key)
	}
	return `[{"Event":[` + strings.Join(records, ",") + `]}]`
}

func TestLivezFollowsTheLoop(t *testing.T) {
	t.Parallel()
	messages := make(chan string, 1)
	release := make(chan struct{})
	files := fakeFiles{process: func(ctx context.Context, _ string) (*models.File, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, nil
	}}
	w := NewConsumer(newClient(t, fakeRedis(t, messages)), files)
	w.staleAfter = 300 * time.Millisecond
	begin := time.Now()
	h := start(t, w)

	// The first beat is too old by then, so it takes a loop that turns.
	waitFor(t, "livez 200 while idle", func() bool {
		return time.Since(begin) > w.staleAfter && get(h, "/livez") == http.StatusOK
	})
	waitFor(t, "healthz 200", func() bool { return get(h, "/healthz") == http.StatusOK })

	messages <- event("stuck")
	waitFor(t, "livez 503 while stuck", func() bool { return get(h, "/livez") == http.StatusServiceUnavailable })
	if code := get(h, "/healthz"); code != http.StatusOK {
		t.Errorf("healthz = %d while stuck, want 200", code)
	}

	close(release)
	waitFor(t, "livez 200 after the job", func() bool { return get(h, "/livez") == http.StatusOK })
}

func TestEachFileHasItsOwnBeat(t *testing.T) {
	t.Parallel()
	messages := make(chan string, 1)
	alive := make(chan error, 2)
	var w *Consumer
	w = NewConsumer(newClient(t, fakeRedis(t, messages)), fakeFiles{
		process: func(ctx context.Context, _ string) (*models.File, error) {
			check := w.Alive()
			alive <- check.Run(ctx)
			for check.Run(ctx) == nil && ctx.Err() == nil { // a slow file
				time.Sleep(5 * time.Millisecond)
			}
			return nil, nil
		},
	})
	w.staleAfter = 300 * time.Millisecond
	start(t, w)

	messages <- event("one", "two")
	for _, name := range []string{"first", "second"} {
		select {
		case err := <-alive:
			if err != nil {
				t.Errorf("no beat before the %s file: %v", name, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the %s file was not processed", name)
		}
	}
}

func TestRedisDownDoesNotFailLivez(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener.Close() // nothing listens there now

	w := NewConsumer(newClient(t, listener.Addr().String()), fakeFiles{})
	w.staleAfter = 2 * time.Second // a turn takes 1s when Redis is down
	begin := time.Now()
	h := start(t, w)

	waitFor(t, "livez 200 with Redis down", func() bool {
		return time.Since(begin) > w.staleAfter && get(h, "/livez") == http.StatusOK
	})
	if code := get(h, "/healthz"); code != http.StatusServiceUnavailable {
		t.Errorf("healthz = %d with Redis down, want 503", code)
	}
}

// Package testutil has helpers shared by the tests.
package testutil

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"files-uploader/internal/cookie"
	"files-uploader/internal/db"
	"files-uploader/internal/jwt"

	"github.com/uptrace/bun"
)

const secret = "test-secret-that-is-at-least-32-bytes"

// NewDB returns a temporary SQLite database with all the migrations applied.
func NewDB(t *testing.T) *bun.DB {
	t.Helper()

	database := db.NewDB("sqlite:" + filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() { database.Close() })

	_, file, _, _ := runtime.Caller(0)
	pattern := filepath.Join(filepath.Dir(file), "..", "..", "db", "migrations", "*.sql")
	paths, err := filepath.Glob(pattern) // sorted, so in migration order
	if err != nil || len(paths) == 0 {
		t.Fatalf("no migrations found in %s: %v", pattern, err)
	}
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(content), "-- migrate:down")
		if _, err := database.DB.Exec(up); err != nil {
			t.Fatalf("migration %s: %v", filepath.Base(path), err)
		}
	}
	return database
}

func NewTokenService(t *testing.T) *jwt.TokenService {
	t.Helper()
	serv, err := jwt.NewService(jwt.Config{
		Secret: secret, Issuer: "test", Audience: "test", TTL: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	return serv
}

func CookieConfig() cookie.Config {
	return cookie.Config{
		Name: "session", CSRFName: "csrf_token", Path: "/", TTL: time.Hour, Secret: secret,
	}
}

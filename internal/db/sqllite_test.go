package db

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNewDBUsesDatabaseURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom.db")
	database := NewDB("sqlite:" + path)
	defer database.Close()

	if _, err := database.Exec("CREATE TABLE t (id int)"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database was not created at DATABASE_URL: %v", err)
	}
}

// The API and the worker write to the same file. A write must wait while the
// other process holds the lock instead of failing with SQLITE_BUSY.
func TestNewDBWaitsForLock(t *testing.T) {
	ctx := context.Background()
	url := "sqlite:" + filepath.Join(t.TempDir(), "shared.db")
	api, worker := NewDB(url), NewDB(url)
	defer api.Close()
	defer worker.Close()

	if _, err := api.Exec("CREATE TABLE t (id int)"); err != nil {
		t.Fatal(err)
	}
	conn, err := api.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 1)
	go func() {
		_, err := worker.Exec("INSERT INTO t VALUES (1)")
		result <- err
	}()

	select {
	case err := <-result:
		t.Fatalf("write finished while the database was locked: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatalf("write failed after the lock was released: %v", err)
	}
}

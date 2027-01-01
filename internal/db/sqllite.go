package db

import (
	"database/sql"
	"log"
	"strings"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/extra/bundebug"

	_ "modernc.org/sqlite"
)

const defaultPath = "./local.db"

// NewDB opens the SQLite database at databaseURL, which uses the same format
// as dbmate, e.g. "sqlite:./local.db" or "sqlite:/data/local.db".
func NewDB(databaseURL string) *bun.DB {
	path := strings.TrimPrefix(databaseURL, "sqlite:")
	if path == "" {
		path = defaultPath
	}

	// The API and the worker write to the same file. Wait for the other one to
	// finish instead of failing right away with SQLITE_BUSY.
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	path += separator + "_pragma=busy_timeout(5000)"

	sqlDB, err := sql.Open("sqlite", path)
	if err != nil {
		log.Fatal(err)
	}

	db := bun.NewDB(
		sqlDB,
		sqlitedialect.New(),
	).WithQueryHook(
		bundebug.NewQueryHook(
			bundebug.WithVerbose(true),
			bundebug.FromEnv("BUNDEBUG"),
		),
	)

	return db
}

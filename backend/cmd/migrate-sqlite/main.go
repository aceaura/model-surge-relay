// Command migrate-sqlite performs an explicit, offline, one-way migration.
// It is intentionally not called by cmd/server.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/internal/sqlitemigrate"
)

func main() {
	sqlitePath := flag.String("sqlite", "", "path to a stopped Relay SQLite database or consistent backup")
	backupPath := flag.String("backup", "", "optional new path for a consistent read-only SQLite backup")
	pgDSN := flag.String("pg-dsn", os.Getenv("MSR_PG_DSN"), "target PostgreSQL DSN (or MSR_PG_DSN)")
	redisAddr := flag.String("redis-addr", os.Getenv("MSR_REDIS_ADDR"), "optional Redis address for post-commit invalidation")
	redisDB := flag.Int("redis-db", 0, "optional Redis logical database")
	flag.Parse()
	if *sqlitePath == "" || *pgDSN == "" {
		fmt.Fprintln(os.Stderr, "-sqlite and -pg-dsn (or MSR_PG_DSN) are required; stop the old Relay and back up PostgreSQL first")
		os.Exit(2)
	}
	ctx := context.Background()
	source := *sqlitePath
	if *backupPath != "" {
		if err := sqlitemigrate.Backup(ctx, source, *backupPath); err != nil {
			fatal(err)
		}
		source = *backupPath
	}
	var backend cache.Backend
	if *redisAddr != "" {
		backend = cache.NewRedisWithOptions(*redisAddr, os.Getenv("MSR_REDIS_PASSWORD"), *redisDB)
		defer cache.Close(backend)
	}
	result, err := sqlitemigrate.Migrate(ctx, source, *pgDSN, cache.New(backend, 5*time.Minute))
	if err != nil {
		fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "migration failed:", err)
	os.Exit(1)
}

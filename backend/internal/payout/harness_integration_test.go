//go:build integration

package payout_test

import (
	"context"
	"database/sql"
	"log"
	"os"
	"os/exec"
	"testing"
	"time"

	_ "github.com/lib/pq"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/repository"
)

var (
	testDB  *sql.DB
	testDSN string
)

func TestMain(m *testing.M) {
	ctx := context.Background()
	if err := timezone.Init("UTC"); err != nil {
		log.Printf("timezone: %v", err)
		os.Exit(1)
	}
	if err := exec.CommandContext(ctx, "docker", "info").Run(); err != nil {
		if os.Getenv("CI") != "" {
			log.Printf("docker is not available (CI=true); failing integration tests")
			os.Exit(1)
		}
		log.Printf("docker is not available; skipping payout integration tests")
		os.Exit(0)
	}
	pg, err := tcpostgres.Run(ctx, "postgres:18.1-alpine3.23",
		tcpostgres.WithDatabase("payout_test"), tcpostgres.WithUsername("postgres"), tcpostgres.WithPassword("postgres"),
		tcpostgres.BasicWaitStrategies())
	if err != nil {
		log.Printf("postgres container: %v", err)
		os.Exit(1)
	}
	dsn, err := pg.ConnectionString(ctx, "sslmode=disable", "TimeZone=UTC")
	if err != nil {
		log.Printf("dsn: %v", err)
		_ = pg.Terminate(ctx)
		os.Exit(1)
	}
	testDSN = dsn
	for i := 0; i < 60; i++ {
		testDB, err = sql.Open("postgres", dsn)
		if err == nil && testDB.PingContext(ctx) == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		log.Printf("open: %v", err)
		_ = pg.Terminate(ctx)
		os.Exit(1)
	}
	testDB.SetMaxOpenConns(20)
	if err := repository.ApplyMigrations(ctx, testDB); err != nil {
		log.Printf("migrations: %v", err)
		_ = pg.Terminate(ctx)
		os.Exit(1)
	}
	code := m.Run()
	_ = testDB.Close()
	_ = pg.Terminate(ctx)
	os.Exit(code)
}

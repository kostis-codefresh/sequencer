package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// pinger is what the readiness probe needs from the database. *pgxpool.Pool
// satisfies it; the tests use a fake.
type pinger interface {
	Ping(ctx context.Context) error
}

// openDB parses url and creates a pool. It does not connect: connections are
// opened on first use, so the app starts even when the database is down.
func openDB(url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	return pgxpool.NewWithConfig(context.Background(), cfg)
}

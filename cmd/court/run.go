/*
Copyright 2026 Pedro Cozinheiro.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"context"
	"fmt"
	"os"

	"github.com/ghdrope/court/internal/court"
	"github.com/ghdrope/court/internal/health"
	"github.com/ghdrope/court/internal/incident"
	"github.com/ghdrope/court/internal/suit"

	docket "github.com/ghdrope/court/internal/docket"

	"github.com/ghdrope/court/pkg/env"
	"github.com/ghdrope/court/pkg/github"
	"github.com/ghdrope/court/pkg/postgres"
	redispkg "github.com/ghdrope/court/pkg/redis"

	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// runCourt bootstraps and runs the Court worker process.
//
// It wires together all dependencies:
//
//   - configuration (env vars)
//   - persistence (PostgreSQL)
//   - event bus (Redis)
//   - external API clients (integrated VCSs)
//   - services and event bus consumers
//
// The function blocks until the provided context is cancelled.
func runCourt(cmdCtx context.Context) error {

	logger := zap.L().With(zap.String("service", "court"))

	// ---------------------------
	// CONFIGURATION
	// ---------------------------
	// All configuration is strictly required at startup.
	// Missing values cause immediate failure.
	databaseURL, err := env.Require("DATABASE_URL")
	if err != nil {
		return err
	}
	redisAddress, err := env.Require("REDIS_ADDR")
	if err != nil {
		return err
	}
	ghToken, err := env.Require("GITHUB_TOKEN")
	if err != nil {
		return err
	}
	healthAddr := env.Get("HEALTH_ADDR", ":8081")

	logger.Info("configuration loaded")

	// ---------------------------
	// POSTGRESQL
	// ---------------------------
	// PostgreSQL is the source of persistence for suits.
	db, err := postgres.Open(postgres.DefaultConfig(databaseURL))
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			logger.Error("failed to close database", zap.Error(err))
		}
	}()

	// Ensure database is reachable before starting controllers
	if err := db.PingWithRetry(cmdCtx); err != nil {
		return fmt.Errorf("database not ready: %w", err)
	}

	// Initialize persistence schemas. Officer does the same at startup, so
	// the lock makes sure only one of them creates the tables at a time.
	suitRepo := suit.NewRepository(db.DB)
	incidentRepo := incident.NewRepository(db.DB)
	if err := db.WithLock(cmdCtx, postgres.SchemaLockKey, func(ctx context.Context) error {
		if err := suitRepo.InitSchema(ctx); err != nil {
			return fmt.Errorf("init suit schema: %w", err)
		}
		if err := incidentRepo.InitSchema(ctx); err != nil {
			return fmt.Errorf("init incident schema: %w", err)
		}
		return nil
	}); err != nil {
		return err
	}

	// ---------------------------
	// REDIS
	// ---------------------------
	// Redis is used for lifecycle events signals consume.
	rdb := goredis.NewClient(&goredis.Options{
		Addr: redisAddress,
	})

	hostname, _ := os.Hostname()
	consumerName := fmt.Sprintf("court-%s", hostname)

	// Event bus: incident creation events and suit close requests. A
	// message whose handler fails is retried, then dead-lettered.
	streamConfig := func(stream string) redispkg.Config {
		cfg := redispkg.DefaultConfig(stream, docket.CourtGroup, consumerName)
		cfg.Logger = logger
		return cfg
	}
	incidentStreamClient := redispkg.NewStreamClient(rdb, streamConfig(docket.IncidentCreatedStream))
	closeStreamClient := redispkg.NewStreamClient(rdb, streamConfig(docket.SuitCloseRequestedStream))

	// ---------------------------
	// VCS EXTERNAL CLIENTS
	// ---------------------------
	// GitHub
	vcsClient := github.NewClient(ghToken)

	// ---------------------------
	// SERVICES
	// ---------------------------
	// Court service
	svc := court.New(
		suitRepo,
		vcsClient,
		logger,
	)

	// ---------------------------
	// CONSUMERS
	// ---------------------------
	// Each consumer runs independently and processes a single event stream.

	incidentConsumer := docket.NewIncidentCreatedConsumer(
		incidentStreamClient,
		incidentRepo,
		logger,
	)

	closeConsumer := docket.NewSuitCloseConsumer(
		closeStreamClient,
		logger,
	)

	logger.Info("court worker started",
		zap.String("redis", redisAddress),
		zap.String("consumer", consumerName),
	)

	// ---------------------------
	// CONCURRENT EXECUTION
	// ---------------------------
	// Consumers run independently and are expected to run indefinitely
	// until the context is cancelled.
	//
	// If a consumer or the health server fails, the others are stopped and
	// the error is returned, so the deferred cleanup (database, log flush)
	// still runs.
	ctx, cancel := context.WithCancel(cmdCtx)
	defer cancel()

	errs := make(chan error, 3)
	run := func(name string, start func(context.Context, *court.Service) error) {
		if err := start(ctx, svc); err != nil {
			errs <- fmt.Errorf("%s: %w", name, err)
			return
		}
		errs <- nil
	}
	go run("incident consumer", incidentConsumer.Start)
	go run("close consumer", closeConsumer.Start)

	// Liveness and readiness probes (database and Redis reachable)
	probes := health.Handler(map[string]health.Check{
		"database": db.PingContext,
		"redis":    func(ctx context.Context) error { return rdb.Ping(ctx).Err() },
	})
	go func() {
		if err := health.Serve(ctx, healthAddr, probes); err != nil {
			errs <- err
			return
		}
		errs <- nil
	}()

	// Blocks 'til context cancellation or a failure of one of the goroutines
	err = <-errs
	cancel()
	for range 2 {
		if otherErr := <-errs; err == nil {
			err = otherErr
		}
	}

	// Consumers stop with a context error on shutdown: that's not a failure.
	if cmdCtx.Err() != nil {
		return nil
	}
	return err
}

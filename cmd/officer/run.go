package main

import (
	"context"
	"fmt"
	"net/http"

	"github.com/ghdrope/court/internal/incident"
	"github.com/ghdrope/court/internal/officer"
	"github.com/ghdrope/court/internal/suit"
	"github.com/ghdrope/court/pkg/env"
	"github.com/ghdrope/court/pkg/postgres"

	"github.com/redis/go-redis/v9"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// runOfficer is the main application for the Officer runtime.
//
// It wires together all dependencies:
//
//   - configuration (env vars)
//   - persistence (PostgreSQL)
//   - event bus (Redis)
//   - K8s client + controller manager
//   - services and reconcilers
//
// The function is long-lived and blocks until the
// controller manager exits (via context cancellation).
func runOfficer(ctx context.Context) error {

	logger := ctrl.Log.WithName("officer")
	logger.Info("starting officer")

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
	clusterName, err := env.Require("CLUSTER_NAME")
	if err != nil {
		return err
	}
	// Namespace Court is installed in (its own pods are never reported)
	systemNamespace := env.Get("COURT_NAMESPACE", officer.DefaultSystemNamespace)
	healthAddr := env.Get("HEALTH_ADDR", ":8081")

	logger.Info("configuration loaded",
		"cluster", clusterName,
	)

	// ---------------------------
	// POSTGRESQL
	// ---------------------------
	// PostgreSQL is the source of persistence for incidents and suits.
	db, err := postgres.Open(postgres.DefaultConfig(databaseURL))
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			logger.Error(err, "failed to close database")
		}
	}()

	// Ensure database is reachable before starting controllers
	if err := db.PingWithRetry(ctx); err != nil {
		return fmt.Errorf("database not ready: %w", err)
	}

	// Initialize persistence schemas. Court does the same at startup, so the
	// lock makes sure only one of them creates the tables at a time.
	incidentRepo := incident.NewRepository(db.DB)
	suitRepo := suit.NewRepository(db.DB)
	if err := db.WithLock(ctx, postgres.SchemaLockKey, func(ctx context.Context) error {
		if err := incidentRepo.InitSchema(ctx); err != nil {
			return fmt.Errorf("init incident schema: %w", err)
		}
		if err := suitRepo.InitSchema(ctx); err != nil {
			return fmt.Errorf("init suit schema: %w", err)
		}
		return nil
	}); err != nil {
		return err
	}

	// ---------------------------
	// REDIS
	// ---------------------------
	// Redis is used for lifecycle events signals.
	rdb := redis.NewClient(&redis.Options{
		Addr: redisAddress,
	})

	// ---------------------------
	// SERVICES
	// ---------------------------
	// Officer service
	svc := officer.New(
		incidentRepo,
		suitRepo,
		rdb,
		logger,
	)

	// Manages lifecycle transitions for Suits.
	suitManager := &officer.SuitLifecycleManager{
		Log: logger.WithName("suit-lifecycle"),
		RDB: rdb,
	}

	// ---------------------------
	// K8S RUNTIME
	// ---------------------------
	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	config := ctrl.GetConfigOrDie()

	// Controller manager is the runtime orchestrator for reconcilers.
	mgr, err := ctrl.NewManager(config, ctrl.Options{
		Scheme:                 scheme,
		HealthProbeBindAddress: healthAddr,
	})
	if err != nil {
		return fmt.Errorf("create controller manager: %w", err)
	}
	logger.Info("controller manager initialized")

	// Liveness: the process is up. Readiness: it can reach its dependencies.
	if err := mgr.AddHealthzCheck("ping", healthz.Ping); err != nil {
		return fmt.Errorf("add health check: %w", err)
	}
	if err := mgr.AddReadyzCheck("database", func(req *http.Request) error {
		return db.PingContext(req.Context())
	}); err != nil {
		return fmt.Errorf("add database readiness check: %w", err)
	}
	if err := mgr.AddReadyzCheck("redis", func(req *http.Request) error {
		return rdb.Ping(req.Context()).Err()
	}); err != nil {
		return fmt.Errorf("add redis readiness check: %w", err)
	}

	kubeClient, err := kubernetes.NewForConfig(config)
	if err != nil {
		return fmt.Errorf("create kubernetes client: %w", err)
	}

	// ---------------------------
	// RECONCILER
	// ---------------------------
	// PodReconciler translates K8s state into events.
	reconciler := &officer.PodReconciler{
		Client:          mgr.GetClient(),
		KubeClient:      kubeClient,
		Log:             log.Log.WithName("reconciler"),
		Service:         svc,
		SuitRepo:        suitRepo,
		SuitManager:     suitManager,
		Cluster:         clusterName,
		SystemNamespace: systemNamespace,
	}

	if err := ctrl.NewControllerManagedBy(mgr).
		For(&v1.Pod{}).
		Complete(reconciler); err != nil {
		return fmt.Errorf("register controller: %w", err)
	}

	logger.Info("controller registered")

	// Open suits are checked against the cluster at startup (pods may have
	// changed while Officer was down) and then periodically.
	if err := mgr.Add(manager.RunnableFunc(reconciler.RunSuitReconciliation)); err != nil {
		return fmt.Errorf("register suit reconciliation: %w", err)
	}

	// ---------------------------
	// START CONTROLLER LOOP
	// ---------------------------
	logger.Info("starting controller manager loop")

	// Blocks 'til context cancellation
	return mgr.Start(ctx)
}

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
	"os"

	"github.com/ghdrope/court/pkg/utils"
	"go.uber.org/zap"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlzap "sigs.k8s.io/controller-runtime/pkg/log/zap"
)

// main bootstraps the Officer process.
//
// Responsibilities:
//   - initialize logging
//   - install OS signal handling for graceful shutdown
//   - delegate execution to the CLI root command
//
// The process exits with status 1 if any fatal error occurs during runtime.
func main() {
	os.Exit(run())
}

// run is main without os.Exit, so the deferred calls (log flush) always run
// before the process exits.
func run() int {
	// ctx is cancelled on SIGINT/SIGTERM to ensure graceful shutdown of controllers
	ctx := ctrl.SetupSignalHandler()

	logger, err := zap.NewProduction()
	if err != nil {
		panic(err)
	}
	defer func() {
		_ = logger.Sync()
	}()

	// Set global logger
	zap.ReplaceGlobals(logger)

	if utils.IsDebug() {
		zap.L().Info("🐛 DEBUG MODE ENABLED")
	}

	// Align controller-runtime logging with zap config
	ctrl.SetLogger(ctrlzap.New(ctrlzap.UseDevMode(false)))

	if err := Execute(ctx); err != nil {
		zap.L().Error("fatal error during execution", zap.Error(err))
		return 1
	}

	zap.L().Info("shutdown complete")
	return 0
}

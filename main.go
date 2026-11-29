package main

import (
	"context"
	"io"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/alex0esc/ceres/internal/app"
	"github.com/alex0esc/ceres/internal/constants"
)

// initLogging writes to stderr and to the log file in parallel.
func initLogging() {
	if err := os.MkdirAll(filepath.Dir(constants.LogFilePath), 0755); err != nil {
		log.Fatalf("failed to create log directory: %v", err)
	}

	f, err := os.OpenFile(constants.LogFilePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		log.Fatalf("failed to open log file: %v", err)
	}

	log.SetFlags(log.LstdFlags | log.Lshortfile)
	log.SetOutput(io.MultiWriter(f, os.Stderr))
}

func main() {
	initLogging()

	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt,    // Ctrl+C
		syscall.SIGTERM, // e.g. docker compose down
	)
	defer stop()

	if err := app.Start(); err != nil {
		log.Fatalf("could not start app: %v", err)
	}
	slog.Info("App started successfully!")

	<-ctx.Done()
	slog.Info("Received shutdown signal")
	app.Shutdown()
}

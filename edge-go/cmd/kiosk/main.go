package main

import (
	"flag"
	"log/slog"
	"os"

	"github.com/smart-print-kiosk/edge/internal/config"
	"github.com/smart-print-kiosk/edge/internal/server"
)

func main() {
	mode := flag.String("mode", "production", "Runtime mode: production | simulator")
	configPath := flag.String("config", "/etc/kiosk/config.yaml", "Path to config file")
	flag.Parse()

	// Structured JSON logger — no plain text in production
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	cfg, err := config.Load(*configPath)
	if err != nil {
		slog.Error("Failed to load config", "error", err)
		os.Exit(1)
	}

	// GUARD: Refuse to run with production keys in dev mode
	if cfg.Env == "dev" && cfg.IsProductionKey() {
		slog.Error("STARTUP_BLOCKED: Production key found in dev environment. Set ENV=production or use sandbox keys.")
		os.Exit(1)
	}

	slog.Info("Starting Smart Print Kiosk edge",
		"kiosk_id", cfg.KioskID,
		"mode", *mode,
		"env", cfg.Env,
	)

	app := server.New(cfg, *mode, server.Options{})
	if err := app.Run(); err != nil {
		slog.Error("Kiosk exited with error", "error", err)
		os.Exit(1)
	}
}

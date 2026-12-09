package config

import (
	"fmt"
	"os"
	"strings"
)

// Config holds all runtime configuration for the edge device.
// Values are loaded from environment variables or a YAML file.
type Config struct {
	KioskID        string
	Env            string // "dev" | "staging" | "production"
	MQTTUrl        string
	MQTTPassword   string
	SigningKey     string // Ed25519 private key (PEM)
	CloudPublicKey string
	DBPath         string // Path to SQLite database file
	TmpfsRoot      string // Root directory for temporary job files
	PrinterName    string
	CloudAPIURL    string // cloud base URL for payment intents (W2-1)
	KioskAPIKey    string // shared secret for the intent API (W2-1) // CUPS printer name
}

// Load reads configuration from environment variables.
// The configPath YAML file is used as a fallback for non-secret values.
func Load(configPath string) (*Config, error) {
	cfg := &Config{
		KioskID:        getEnv("KIOSK_ID", "K001"),
		Env:            getEnv("ENV", "dev"),
		MQTTUrl:        getEnv("MQTT_URL", "mqtt://localhost:1883"),
		MQTTPassword:   os.Getenv("MQTT_PASSWORD"),
		SigningKey:     os.Getenv("SIGNING_PRIVATE_KEY"),
		CloudPublicKey: os.Getenv("CLOUD_PUBLIC_KEY"),
		DBPath:         getEnv("DB_PATH", "/var/lib/kiosk/ledger.db"),
		TmpfsRoot:      getEnv("TMPFS_ROOT", "/kiosk-tmp"),
		PrinterName:    getEnv("PRINTER_NAME", ""),
		CloudAPIURL:    getEnv("CLOUD_API_URL", "http://localhost:8000"),
		KioskAPIKey:    os.Getenv("KIOSK_API_KEY"),
	}

	if cfg.KioskID == "" {
		return nil, fmt.Errorf("KIOSK_ID is required")
	}

	return cfg, nil
}

// IsProductionKey returns true if any configured key looks like a live/production key.
// Used by the startup guard to prevent accidental live key usage in dev.
func (c *Config) IsProductionKey() bool {
	return strings.Contains(os.Getenv("RAZORPAY_KEY_ID"), "live") ||
		strings.Contains(os.Getenv("CASHFREE_ENV"), "production")
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

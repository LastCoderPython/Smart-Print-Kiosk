package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"net/http"
	"os"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/smart-print-kiosk/cloud/internal/api"
	"github.com/smart-print-kiosk/cloud/internal/db"
	"github.com/smart-print-kiosk/cloud/internal/outbox"
	"github.com/smart-print-kiosk/cloud/internal/providers"
	"github.com/smart-print-kiosk/cloud/internal/signing"
)

func main() {
	env := getenv("ENV", "dev")
	isProd := env == "production" || env == "staging"

	// 1. Init Database
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://kiosk:kiosk@localhost:5432/kiosk?sslmode=disable"
	}

	database, err := db.NewPostgresDB(dsn)
	if err != nil {
		slog.Error("Failed to connect to database", "error", err)
		os.Exit(1)
	}
	slog.Info("Connected to PostgreSQL")

	// 2. Init MQTT Client
	mqttURL := os.Getenv("MQTT_URL")
	if mqttURL == "" {
		mqttURL = "tcp://localhost:1883"
	}
	mqttPassword := os.Getenv("MQTT_PASSWORD")
	// With mutual TLS (MQTT_CA_CERT/MQTT_CLIENT_CERT/MQTT_CLIENT_KEY), the
	// client certificate IS the credential — the broker derives identity from
	// the cert CN and no password exists. The password guard only applies to
	// plaintext deployments.
	mqttTLS := os.Getenv("MQTT_CA_CERT") != "" || os.Getenv("MQTT_CLIENT_CERT") != "" || os.Getenv("MQTT_CLIENT_KEY") != ""
	if mqttPassword == "" && !mqttTLS {
		if isProd {
			slog.Error("MQTT_PASSWORD (or MQTT mTLS certs) is required when ENV=production|staging")
			os.Exit(1)
		}
		mqttPassword = "cloud-secret-pass" // matches infra/mosquitto/passwd dev credentials
	}

	opts := mqtt.NewClientOptions().AddBroker(mqttURL).SetClientID("cloud-backend-worker")
	opts.SetUsername("cloud-backend")
	opts.SetPassword(mqttPassword)
	if tlsConf := loadMQTTTLS(); tlsConf != nil {
		opts.SetTLSConfig(tlsConf)
	}

	mqttClient := mqtt.NewClient(opts)
	if token := mqttClient.Connect(); token.Wait() && token.Error() != nil {
		slog.Error("Failed to connect to MQTT broker", "error", token.Error())
		os.Exit(1)
	}
	slog.Info("Connected to MQTT Broker")

	// 3. Start Outbox Worker (transactional outbox → MQTT)
	worker := outbox.NewWorker(database, mqttClient)
	go worker.Start(context.Background())

	// 4. Signing key for cloud→kiosk envelopes
	priv, err := signing.LoadPrivateKey(env)
	if err != nil {
		slog.Error("Signing key setup failed", "error", err)
		os.Exit(1)
	}

	// 5. Payment provider adapter (D3: fake default; razorpay post-KYC)
	provider := selectProvider()

	// 6. API keys (shared secrets until Wave 3 per-kiosk certs)
	kioskKey := os.Getenv("KIOSK_API_KEY")
	if kioskKey == "" {
		if isProd {
			slog.Error("KIOSK_API_KEY is required when ENV=production|staging")
			os.Exit(1)
		}
		kioskKey = "dev-kiosk-key"
	}
	adminKey := os.Getenv("ADMIN_API_KEY")
	if adminKey == "" {
		if isProd {
			slog.Error("ADMIN_API_KEY is required when ENV=production|staging")
			os.Exit(1)
		}
		adminKey = "dev-admin-key"
	}

	// 7. HTTP API
	secretKey := os.Getenv("RAZORPAY_WEBHOOK_SECRET")
	if secretKey == "" {
		if isProd {
			slog.Error("RAZORPAY_WEBHOOK_SECRET is required when ENV=production|staging")
			os.Exit(1)
		}
		secretKey = "test_secret" // matches cmd/fake-provider default
	}

	webhookHandler := api.NewWebhookHandler(database, secretKey, priv, provider)
	intentsHandler := api.NewIntentsHandler(database, provider, kioskKey, adminKey, priv)

	mux := http.NewServeMux()
	mux.HandleFunc("/webhooks/razorpay", webhookHandler.HandleRazorpay)
	mux.HandleFunc("/payments/intent", intentsHandler.HandleCreateIntent)
	mux.HandleFunc("/admin/refund", intentsHandler.HandleRefund)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "8000"
	}

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second, // Slowloris guard
	}

	slog.Info("Starting cloud API server", "port", port, "env", env, "provider", provider.Name())
	if err := srv.ListenAndServe(); err != nil {
		slog.Error("Server failed", "error", err)
		os.Exit(1)
	}
}

// selectProvider picks the payment provider adapter (W2-5: Razorpay is a
// stub until KYC completes; the fake adapter is the dev default).
func selectProvider() providers.Adapter {
	if os.Getenv("PROVIDER") == "razorpay" {
		return &providers.RazorpayAdapter{
			KeyID:     os.Getenv("RAZORPAY_KEY_ID"),
			KeySecret: os.Getenv("RAZORPAY_KEY_SECRET"),
		}
	}
	return providers.FakeAdapter{}
}

// loadMQTTTLS builds the mutual-TLS config from MQTT_CA_CERT /
// MQTT_CLIENT_CERT / MQTT_CLIENT_KEY (production broker, ssl://…). All three
// must be set together; none set → nil (plaintext dev broker).
func loadMQTTTLS() *tls.Config {
	ca, cert, key := os.Getenv("MQTT_CA_CERT"), os.Getenv("MQTT_CLIENT_CERT"), os.Getenv("MQTT_CLIENT_KEY")
	if ca == "" && cert == "" && key == "" {
		return nil
	}
	if ca == "" || cert == "" || key == "" {
		slog.Error("MQTT_CA_CERT, MQTT_CLIENT_CERT and MQTT_CLIENT_KEY must be set together")
		os.Exit(1)
	}
	caPEM, err := os.ReadFile(ca)
	if err != nil {
		slog.Error("read MQTT_CA_CERT failed", "path", ca, "error", err)
		os.Exit(1)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		slog.Error("MQTT_CA_CERT is not a valid CA certificate", "path", ca)
		os.Exit(1)
	}
	kp, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		slog.Error("load MQTT client keypair failed", "cert", cert, "error", err)
		os.Exit(1)
	}
	return &tls.Config{RootCAs: pool, Certificates: []tls.Certificate{kp}}
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

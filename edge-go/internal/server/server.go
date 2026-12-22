package server

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/smart-print-kiosk/edge/internal/api"
	"github.com/smart-print-kiosk/edge/internal/config"
	"github.com/smart-print-kiosk/edge/internal/contracts"
	"github.com/smart-print-kiosk/edge/internal/ledger"
	edgeMqtt "github.com/smart-print-kiosk/edge/internal/mqtt"
	"github.com/smart-print-kiosk/edge/internal/network"
	"github.com/smart-print-kiosk/edge/internal/pipeline"
	"github.com/smart-print-kiosk/edge/internal/print"
	"github.com/smart-print-kiosk/edge/internal/simulator"
	"github.com/smart-print-kiosk/edge/internal/statemachine"
)

// devCloudPublicKeyB64 is the public half of cloud-go's shared development
// signing key (signing.DevPublicKeyB64). Used ONLY when ENV=dev and
// CLOUD_PUBLIC_KEY is unset. Production refuses to start without a real key.
const devCloudPublicKeyB64 = "qlKBGBTHH1yC9xuIMN9v71DfgDQRLq2RGdBeoTObklg="

// devMQTTPassword matches the shared dev credentials in infra/mosquitto/passwd.
const devMQTTPassword = "kiosk-secret-pass"

// devKioskAPIKey matches cloud-go's dev KIOSK_API_KEY fallback.
const devKioskAPIKey = "dev-kiosk-key"

// Options injects collaborators so tests run the REAL wiring with fakes.
// Nil fields fall back to mode-appropriate production defaults.
type Options struct {
	LedgerPath        string
	TmpfsRoot         string
	Printer           print.Printer
	PageCounter       pipeline.PageCounter
	PaymentClient     PaymentClient
	Network           network.NetworkManager
	PricePerPagePaise  int64
	PaymentTTL         time.Duration
	PrintPollInterval  time.Duration
	TerminalDisplayTTL time.Duration
	Pipeline           *pipeline.Pipeline
}

type App struct {
	cfg               *config.Config
	mode              string
	ledger            *ledger.Ledger
	sm                *statemachine.JobStateMachine
	net               network.NetworkManager
	printer           print.Printer
	pageCounter       pipeline.PageCounter
	paymentClient     PaymentClient
	pipeline          *pipeline.Pipeline
	tmpRoot           string
	dbPathOverride    string
	pricePerPage       int64
	paymentTTL         time.Duration
	printPollInterval  time.Duration
	terminalDisplayTTL time.Duration

	// ledgerTampered latches at boot when the hash chain fails verification
	// with a tamper signature. FULL LOCKDOWN (W1-1): payments AND uploads
	// are refused until an operator intervenes (W1-2).
	ledgerTampered bool

	// ledgerMu serializes ledger writes (SQLite is single-writer).
	ledgerMu sync.Mutex

	// mu guards the jobs map and every job's fields.
	mu   sync.Mutex
	jobs map[string]*job

	lastSeq map[string]int64 // kioskID → highest accepted envelope seq

	mqttClient *edgeMqtt.Client
}

func New(cfg *config.Config, mode string, opts Options) *App {
	a := &App{
		cfg:               cfg,
		mode:              mode,
		sm:                &statemachine.JobStateMachine{},
		jobs:              make(map[string]*job),
		lastSeq:           make(map[string]int64),
		printPollInterval:  opts.PrintPollInterval,
		paymentTTL:         opts.PaymentTTL,
		pricePerPage:       opts.PricePerPagePaise,
		terminalDisplayTTL: opts.TerminalDisplayTTL,
	}
	if a.pricePerPage <= 0 {
		a.pricePerPage = 200 // ₹2/page default (D13)
	}
	if a.paymentTTL <= 0 {
		a.paymentTTL = 5 * time.Minute // W2-3
	}
	if a.printPollInterval <= 0 {
		a.printPollInterval = 200 * time.Millisecond
	}
	if a.terminalDisplayTTL <= 0 {
		// How long a finished job stays on the kiosk screen ("Printing
		// Complete", "We're sorry", …) before the screen returns to idle.
		a.terminalDisplayTTL = 10 * time.Second
	}
	a.tmpRoot = opts.TmpfsRoot
	if a.tmpRoot == "" {
		a.tmpRoot = defaultTmpfsRoot(cfg)
	}
	a.dbPathOverride = opts.LedgerPath
	a.pipeline = opts.Pipeline
	if a.pipeline == nil {
		a.pipeline = pipeline.NewPipeline(a.tmpRoot)
	}
	a.printer = opts.Printer
	a.pageCounter = opts.PageCounter
	a.paymentClient = opts.PaymentClient
	a.net = opts.Network
	return a
}

func defaultTmpfsRoot(cfg *config.Config) string {
	if cfg != nil && cfg.TmpfsRoot != "" {
		return cfg.TmpfsRoot
	}
	return "/kiosk-tmp"
}

func (a *App) Run() error {
	slog.Info("Starting Edge Server", "kiosk_id", a.cfg.KioskID, "mode", a.mode, "env", a.cfg.Env)

	// 1. Ledger + boot verification (W1-1/W1-2)
	l, err := a.initLedger()
	if err != nil {
		return err
	}
	a.ledger = l

	// 2. Replay watermark restored from disk (T3)
	seqs, err := l.LoadAcceptedSeqs()
	if err != nil {
		return fmt.Errorf("load accepted seqs: %w", err)
	}
	a.mu.Lock()
	a.lastSeq = seqs
	a.mu.Unlock()
	slog.Info("Replay watermark restored", "kiosks", len(seqs))

	// 3. Collaborators (defaults per mode; injected via Options in tests)
	if a.net == nil {
		if a.mode == "simulator" || a.mode == "demo" {
			a.net = simulator.NewFakeNetwork()
			slog.Info("Network manager: simulator (FakeNetwork, lenient IP resolution)")
		} else {
			a.net = network.NewHostapdManager("wlan0")
			slog.Info("Network manager: hostapd + dnsmasq leases (wlan0)")
		}
	}
	if a.printer == nil {
		if a.mode == "simulator" {
			a.printer = simulator.NewFakePrinter(50 * time.Millisecond)
		} else {
			// "demo" and "production": the real CUPS print path (held jobs,
			// release, lpstat progress) — validated by T-BENCH.
			a.printer = print.NewCUPSPrinter(a.cfg.PrinterName)
			if a.mode == "demo" {
				slog.Info("DEMO MODE: real printer via CUPS, simulated Wi-Fi AP")
			}
		}
	}
	if a.pageCounter == nil {
		a.pageCounter = pipeline.PDFInfoCounter{}
	}
	if a.paymentClient == nil {
		url := a.cfg.CloudAPIURL
		if url == "" {
			url = "http://localhost:8000" // dev default: cloud on this host
		}
		key := a.cfg.KioskAPIKey
		if key == "" {
			if a.cfg.Env == "production" || a.cfg.Env == "staging" {
				return errors.New("KIOSK_API_KEY is required when ENV=production|staging")
			}
			slog.Warn("KIOSK_API_KEY unset — using shared DEV key. Never do this in production.")
			key = devKioskAPIKey
		}
		a.paymentClient = NewHTTPPaymentClient(url, key)
	}

	// 4. Boot privacy wipe (T4b) + crash recovery for in-flight jobs
	if n, err := a.pipeline.WipeAll(); err != nil {
		return fmt.Errorf("boot wipe: %w", err)
	} else if n > 0 {
		slog.Info("Wiped stale tmpfs entries from previous run", "count", n)
	}
	if err := a.recoverJobsAtBoot(); err != nil {
		return fmt.Errorf("boot recovery: %w", err)
	}

	// 5. Cloud public key (verifies payment envelopes)
	pubKey, err := a.cloudPublicKey()
	if err != nil {
		return err
	}

	// 6. MQTT — cloud connection. A failure here is logged, not fatal.
	mqttPassword := a.cfg.MQTTPassword
	if mqttPassword == "" {
		// With mutual TLS configured, the client certificate IS the credential
		// (broker derives identity from the cert CN) — no password exists.
		mqttTLS := os.Getenv("MQTT_CA_CERT") != "" || os.Getenv("MQTT_CLIENT_CERT") != "" || os.Getenv("MQTT_CLIENT_KEY") != ""
		if !mqttTLS {
			if a.cfg.Env == "production" || a.cfg.Env == "staging" {
				return errors.New("MQTT_PASSWORD (or MQTT mTLS certs) is required when ENV=production|staging")
			}
			slog.Warn("MQTT_PASSWORD unset — using shared DEV credential. Never do this in production.")
			mqttPassword = devMQTTPassword
		}
	}
	mqttClient, err := edgeMqtt.NewClient(a.mqttBrokerURL(), a.cfg.KioskID, mqttPassword, a.mqttTLSConfig(), pubKey, a.handleCloudMessage)
	if err != nil {
		slog.Error("MQTT connection failed (will retry on restart)", "error", err)
	}
	a.mqttClient = mqttClient

	// 7. HTTP server
	srv := &http.Server{
		Addr:              ":8081",
		Handler:           a.routes(),
		ReadHeaderTimeout: 10 * time.Second, // Slowloris guard
	}

	slog.Info("Kiosk API listening on :8081", "ledger_status", a.ledgerStatus())
	return srv.ListenAndServe()
}

// routes builds the HTTP mux (also used by integration tests).
func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/session/file", a.gateWhenTampered(api.NewUploadHandler(a.net, a, a.tmpRoot)))
	mux.HandleFunc("/api/state", a.handleGetState)
	mux.HandleFunc("/api/jobs/cancel", a.handleCancel)
	return mux
}

// recoverJobsAtBoot rebuilds the job view from the ledger and resolves any
// in-flight job left over from a crash: the tmpfs files are gone (wiped),
// so nothing can continue. Pre-payment jobs → EXPIRED; post-payment jobs →
// FAILED (admin refunds — P14-lite; full chaos recovery is Wave 5).
func (a *App) recoverJobsAtBoot() error {
	rows, err := a.ledger.AllJobs()
	if err != nil {
		return err
	}
	for _, jr := range rows {
		if jr.State.IsTerminal() {
			continue // history only; not shown as active
		}
		a.jobs[jr.JobID] = &job{
			state:       jr.State,
			amountPaise: jr.AmountPaise,
			pages:       jr.Pages,
		}
		slog.Warn("Recovering in-flight job from reboot", "job_id", jr.JobID, "state", jr.State)

		switch jr.State {
		case contracts.JobCreated, contracts.JobUploaded, contracts.JobPriced, contracts.JobAwaitingPayment:
			a.expireJob(jr.JobID, "kiosk rebooted before payment")
		case contracts.JobPaid, contracts.JobReleased, contracts.JobPrinting:
			a.failJob(jr.JobID, "PRINT_INTERRUPTED", errors.New("kiosk rebooted mid-print"))
		}
	}
	return nil
}

// initLedger opens (or re-opens after archiving) the ledger and enforces the
// boot chain verification with the hybrid recovery policy (W1-2).
func (a *App) initLedger() (*ledger.Ledger, error) {
	dbPath := a.ledgerPath()

	l, err := ledger.NewLedger(dbPath)
	if err != nil {
		return nil, fmt.Errorf("init ledger: %w", err)
	}

	err = l.VerifyChain()
	if err == nil {
		return l, nil
	}

	var ce *ledger.ChainError
	if errors.As(err, &ce) && ce.Code == ledger.ErrPreV1Format.Code {
		slog.Warn("Ledger uses the legacy hash format — archiving and starting fresh", "detail", ce.Msg)
		archive := dbPath + ".pre-v1-" + time.Now().UTC().Format("20060102T150405Z")
		if cerr := l.Close(); cerr != nil {
			return nil, fmt.Errorf("close legacy ledger: %w", cerr)
		}
		if rerr := os.Rename(dbPath, archive); rerr != nil {
			return nil, fmt.Errorf("archive legacy ledger: %w", rerr)
		}
		os.Remove(dbPath + "-wal")
		os.Remove(dbPath + "-shm")
		fresh, nerr := ledger.NewLedger(dbPath)
		if nerr != nil {
			return nil, fmt.Errorf("re-init ledger after archive: %w", nerr)
		}
		return fresh, nil
	}

	a.ledgerTampered = true
	slog.Error("LEDGER TAMPERED — KIOSK LOCKED DOWN. Payments and uploads refused until operator intervention.",
		"detail", err, "ledger_path", dbPath)
	a.publishAlarm("ledger_tampered", err.Error())
	return l, nil
}

// publishAlarm sends a best-effort kiosk→cloud alarm on a topic the broker
// ACL already permits (kiosk/<id>/#). Cloud-side consumption lands with the
// admin dashboard (Wave 5.4); the local CRITICAL log is authoritative today.
func (a *App) publishAlarm(reason, detail string) {
	payload, _ := json.Marshal(map[string]interface{}{
		"type":   "kiosk.alarm",
		"kiosk":  a.cfg.KioskID,
		"reason": reason,
		"detail": detail,
		"ts":     time.Now().UTC().Format(time.RFC3339),
	})
	topic := fmt.Sprintf("kiosk/%s/alarm", a.cfg.KioskID)
	if err := a.mqttClient.Publish(topic, payload); err != nil {
		slog.Error("Alarm publish failed (logged locally instead)", "topic", topic, "error", err)
	} else {
		slog.Info("Alarm published", "topic", topic, "reason", reason)
	}
}

// gateWhenTampered refuses uploads while the ledger is locked down (W1-1).
func (a *App) gateWhenTampered(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		tampered := a.ledgerTampered
		a.mu.Unlock()
		if tampered {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			json.NewEncoder(w).Encode(map[string]string{
				"error":   string(contracts.ErrLedgerTampered),
				"message": "This kiosk is locked down. Please use another kiosk or contact support.",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) ledgerStatus() string {
	if a.ledgerTampered {
		return "TAMPERED"
	}
	return "OK"
}

// ledgerPath resolves the SQLite ledger location.
func (a *App) ledgerPath() string {
	if a.dbPathOverride != "" {
		return a.dbPathOverride
	}
	if p := os.Getenv("DB_PATH"); p != "" {
		return p
	}
	if a.cfg.Env == "production" || a.cfg.Env == "staging" {
		return "/var/lib/kiosk/ledger.db"
	}
	return filepath.Join(os.TempDir(), "kiosk-ledger.db")
}

// cloudPublicKey resolves the Ed25519 key used to verify cloud envelopes.
func (a *App) cloudPublicKey() (ed25519.PublicKey, error) {
	if b64 := os.Getenv("CLOUD_PUBLIC_KEY"); b64 != "" {
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("CLOUD_PUBLIC_KEY must be a base64 %d-byte Ed25519 public key", ed25519.PublicKeySize)
		}
		return ed25519.PublicKey(raw), nil
	}
	if a.cfg.Env == "production" || a.cfg.Env == "staging" {
		return nil, errors.New("CLOUD_PUBLIC_KEY is required when ENV=production|staging")
	}
	slog.Warn("CLOUD_PUBLIC_KEY unset — using the shared DEV key. Acceptable only for local development.")
	raw, err := base64.StdEncoding.DecodeString(devCloudPublicKeyB64)
	if err != nil {
		return nil, fmt.Errorf("decode dev public key: %w", err)
	}
	return ed25519.PublicKey(raw), nil
}

// mqttTLSConfig builds the mutual-TLS config from MQTT_CA_CERT /
// MQTT_CLIENT_CERT / MQTT_CLIENT_KEY (production broker). All three must be
// set together; none set → plaintext dev broker.
func (a *App) mqttTLSConfig() *tls.Config {
	ca := os.Getenv("MQTT_CA_CERT")
	cert := os.Getenv("MQTT_CLIENT_CERT")
	key := os.Getenv("MQTT_CLIENT_KEY")
	if ca == "" && cert == "" && key == "" {
		return nil
	}
	if ca == "" || cert == "" || key == "" {
		slog.Error("MQTT_CA_CERT, MQTT_CLIENT_CERT and MQTT_CLIENT_KEY must be set together — refusing to start without full mTLS config")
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

// mqttBrokerURL normalizes the configured broker URL to a paho scheme.
func (a *App) mqttBrokerURL() string {
	u := a.cfg.MQTTUrl
	if u == "" {
		return "tcp://localhost:1883"
	}
	switch {
	case strings.HasPrefix(u, "mqtt://"):
		return "tcp://" + strings.TrimPrefix(u, "mqtt://")
	case strings.HasPrefix(u, "mqtts://"):
		return "ssl://" + strings.TrimPrefix(u, "mqtts://")
	default:
		return u
	}
}

// handleCloudMessage glues MQTT → envelope validation → state machine → ledger.
// Called by the MQTT client after the Ed25519 signature has been verified.
// Envelope types (Wave 2): payment.confirmed, payment.late, payment.refunded.
func (a *App) handleCloudMessage(ctx context.Context, env *contracts.Envelope) error {
	slog.Info("Processing verified cloud message", "type", env.Type, "id", env.ID, "kiosk", env.Kiosk, "seq", env.Seq)

	a.mu.Lock()
	defer a.mu.Unlock()

	if a.ledgerTampered {
		slog.Error("Message rejected: kiosk is in LEDGER TAMPERED lockdown", "id", env.ID)
		return errors.New(string(contracts.ErrLedgerTampered))
	}

	if err := contracts.ValidateEnvelope(env, time.Now().UTC(), a.lastSeq[env.Kiosk]); err != nil {
		slog.Warn("Envelope rejected", "id", env.ID, "error", err)
		return err
	}

	body, _ := env.Body.(map[string]interface{})
	jobID, _ := body["job_ref"].(string)
	amount := contracts.Paise(0)
	if f, ok := body["amount_paise"].(float64); ok {
		amount = contracts.Paise(f)
	}

	// The seq is consumed only when its event is durably stored (T3):
	// validation passed, so persist the watermark alongside the transition.
	accepted := func() {
		a.lastSeq[env.Kiosk] = env.Seq
	}

	switch env.Type {
	case "payment.confirmed":
		j := a.jobs[jobID]
		if j == nil {
			slog.Warn("PAY_UNKNOWN: payment for unknown job", "job_id", jobID, "id", env.ID)
			return fmt.Errorf("%s: job %s", contracts.ErrPayUnknown, jobID)
		}
		ev := ledger.LedgerEvent{
			Type:        contracts.EvtPaymentAccepted,
			JobID:       jobID,
			AmountPaise: amount,
			PaymentRef:  paymentRefOf(body),
			Body:        env.Body,
		}
		newState, err := a.sm.Transition(j.state, ev)
		if err != nil {
			return fmt.Errorf("state transition rejected: %w", err)
		}
		a.ledgerMu.Lock()
		if err := a.ledger.AppendWithSeq(ev, newState, env.Kiosk, env.Seq); err != nil {
			a.ledgerMu.Unlock()
			return fmt.Errorf("failed to append to ledger: %w", err)
		}
		a.ledgerMu.Unlock()
		accepted()
		j.state = newState
		j.amountPaise = int64(amount)
		slog.Info("Job transitioned", "job_id", jobID, "new_state", newState, "amount_paise", amount)
		if newState == contracts.StatePaid {
			slog.Info(">>> PAYMENT RECEIVED. RELEASING PRINT <<<", "job_id", jobID)
			go a.printJob(jobID)
		}
		return nil

	case "payment.late":
		j := a.jobs[jobID]
		if j == nil {
			slog.Warn("Late payment for unknown job", "job_id", jobID)
			return fmt.Errorf("%s: job %s", contracts.ErrJobNotFound, jobID)
		}
		ev := ledger.LedgerEvent{
			Type:        contracts.EvtLateCreditStored,
			JobID:       jobID,
			AmountPaise: amount,
			PaymentRef:  paymentRefOf(body),
			Body:        env.Body,
		}
		newState, err := a.sm.Transition(j.state, ev)
		if err != nil {
			return fmt.Errorf("late payment transition rejected (job not EXPIRED): %w", err)
		}
		a.ledgerMu.Lock()
		if err := a.ledger.AppendWithSeq(ev, newState, env.Kiosk, env.Seq); err != nil {
			a.ledgerMu.Unlock()
			return err
		}
		a.ledgerMu.Unlock()
		accepted()
		j.state = newState
		j.hidden = false
		a.scheduleJobClear(jobID, newState)
		slog.Warn("Late payment stored as credit (never prints)", "job_id", jobID, "amount_paise", amount)
		return nil

	case "payment.refunded":
		j := a.jobs[jobID]
		if j == nil {
			return fmt.Errorf("%s: job %s", contracts.ErrJobNotFound, jobID)
		}
		ev := ledger.LedgerEvent{
			Type:       contracts.EvtRefundIssued,
			JobID:      jobID,
			PaymentRef: paymentRefOf(body),
			Body:       env.Body,
		}
		newState, err := a.sm.Transition(j.state, ev)
		if err != nil {
			return fmt.Errorf("refund transition rejected: %w", err)
		}
		a.ledgerMu.Lock()
		if err := a.ledger.AppendWithSeq(ev, newState, env.Kiosk, env.Seq); err != nil {
			a.ledgerMu.Unlock()
			return err
		}
		a.ledgerMu.Unlock()
		accepted()
		j.state = newState
		j.hidden = false
		a.scheduleJobClear(jobID, newState)
		slog.Info("Job refunded", "job_id", jobID)
		go a.refundCleanup(jobID)
		return nil

	default:
		slog.Info("Ignoring unhandled message type", "type", env.Type)
		return nil
	}
}

// refundCleanup cancels any parked/printing job and wipes files after refund.
func (a *App) refundCleanup(jobID string) {
	a.cancelHeld(jobID)
	a.wipeSession(jobID)
}

func paymentRefOf(body map[string]interface{}) string {
	if body == nil {
		return ""
	}
	if ref, ok := body["payment_ref"].(string); ok {
		return ref
	}
	if ref, ok := body["intent_id"].(string); ok {
		return ref
	}
	return ""
}

// handleGetState returns the live job view for the kiosk touchscreen UI.
func (a *App) handleGetState(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	type jobView struct {
		State       contracts.JobState `json:"state"`
		AmountPaise int64              `json:"amount_paise,omitempty"`
		Pages       int                `json:"pages,omitempty"`
		SheetsDone  int                `json:"sheets_done,omitempty"`
		QRPayload   string             `json:"qr_payload,omitempty"`
		ExpiresAt   string             `json:"expires_at,omitempty"`
	}
	view := make(map[string]jobView, len(a.jobs))
	for id, j := range a.jobs {
		if j.hidden {
			continue // finished/expired — screen returned to idle
		}
		v := jobView{State: j.state, AmountPaise: j.amountPaise, Pages: j.pages, SheetsDone: j.sheetsDone}
		if j.state == contracts.JobAwaitingPayment {
			v.QRPayload = j.qrPayload
			v.ExpiresAt = j.expiresAt.UTC().Format(time.RFC3339)
		}
		view[id] = v
	}
	status := a.ledgerStatus()
	a.mu.Unlock()

	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"kiosk_id":      a.cfg.KioskID,
		"active_jobs":   view,
		"ledger_status": status,
	})
}

// handleCancel serves POST /api/jobs/cancel {"job_id": "..."} (W2-8).
func (a *App) handleCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		JobID string `json:"job_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.JobID == "" {
		http.Error(w, `{"error":"MSG_MALFORMED"}`, http.StatusBadRequest)
		return
	}
	if err := a.cancelJob(req.JobID); err != nil {
		http.Error(w, `{"error":"INVALID_STATE","message":"job cannot be cancelled in its current state"}`, http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusOK)
}

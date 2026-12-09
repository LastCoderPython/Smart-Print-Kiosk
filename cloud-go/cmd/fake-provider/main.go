package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"
)

type WebhookRequest struct {
	TargetURL   string `json:"target_url"`
	KioskID     string `json:"kiosk_id"`
	JobID       string `json:"job_id"`
	AmountPaise int    `json:"amount_paise"`
	Secret      string `json:"secret"`
}

func main() {
	http.HandleFunc("/simulate/payment", handleSimulatePayment)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8002"
	}

	slog.Info("Fake Payment Provider running", "port", port)
	if err := http.ListenAndServe(":"+port, nil); err != nil {
		slog.Error("Server failed", "error", err)
		os.Exit(1)
	}
}

func handleSimulatePayment(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req WebhookRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}

	if req.TargetURL == "" {
		req.TargetURL = "http://localhost:8000/webhooks/razorpay"
	}
	if req.KioskID == "" {
		req.KioskID = "K001"
	}
	if req.JobID == "" {
		req.JobID = "J-DEV-001" // the edge bootstraps unknown jobs as CREATED
	}
	if req.AmountPaise == 0 {
		req.AmountPaise = 1000 // 10 Rupees default
	}
	if req.Secret == "" {
		req.Secret = "test_secret"
	}

	// 1. Build Mock Razorpay Payload
	paymentID := fmt.Sprintf("pay_%d", time.Now().UnixNano())
	payload := map[string]interface{}{
		"event": "qr_code.credited",
		"payload": map[string]interface{}{
			"payment": map[string]interface{}{
				"entity": map[string]interface{}{
					"id":     paymentID,
					"amount": req.AmountPaise,
					"status": "captured",
					"notes": map[string]interface{}{
						"kiosk_id": req.KioskID,
						"job_id":   req.JobID,
					},
				},
			},
		},
	}

	body, _ := json.Marshal(payload)

	// 2. Generate HMAC Signature
	mac := hmac.New(sha256.New, []byte(req.Secret))
	mac.Write(body)
	signature := hex.EncodeToString(mac.Sum(nil))

	// 3. Send Webhook
	client := &http.Client{Timeout: 5 * time.Second}
	httpReq, _ := http.NewRequest(http.MethodPost, req.TargetURL, bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Razorpay-Signature", signature)
	httpReq.Header.Set("X-Razorpay-Event-Id", fmt.Sprintf("ev_%d", time.Now().UnixNano()))

	slog.Info("Sending mock webhook", "target", req.TargetURL, "kiosk", req.KioskID)

	resp, err := client.Do(httpReq)
	if err != nil {
		slog.Error("Failed to send webhook", "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		slog.Warn("Webhook rejected by cloud", "status", resp.StatusCode)
		http.Error(w, fmt.Sprintf("Cloud returned %d", resp.StatusCode), http.StatusBadGateway)
		return
	}

	slog.Info("Webhook accepted by cloud")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status":"success"}`))
}

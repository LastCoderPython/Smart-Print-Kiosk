package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// PaymentIntent is what the cloud returns when the kiosk asks for a QR.
type PaymentIntent struct {
	IntentID    string    `json:"intent_id"`
	JobRef      string    `json:"job_ref"`
	QRPayload   string    `json:"qr_payload"`
	AmountPaise int64     `json:"amount_paise"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// PaymentClient asks the cloud for payment intents (W2-1: HTTP + shared
// key). Injectable so tests never need the real cloud.
type PaymentClient interface {
	CreateIntent(kioskID, jobRef string, amountPaise int64) (PaymentIntent, error)
}

// HTTPPaymentClient is the production client against CLOUD_API_URL.
type HTTPPaymentClient struct {
	BaseURL string
	APIKey  string
	Client  *http.Client
}

// NewHTTPPaymentClient builds a client for the given cloud base URL.
func NewHTTPPaymentClient(baseURL, apiKey string) *HTTPPaymentClient {
	return &HTTPPaymentClient{
		BaseURL: baseURL,
		APIKey:  apiKey,
		Client:  &http.Client{Timeout: 10 * time.Second},
	}
}

// CreateIntent POSTs to the cloud's /payments/intent with the kiosk key.
func (c *HTTPPaymentClient) CreateIntent(kioskID, jobRef string, amountPaise int64) (PaymentIntent, error) {
	body, err := json.Marshal(map[string]interface{}{
		"kiosk_id":     kioskID,
		"job_ref":      jobRef,
		"amount_paise": amountPaise,
	})
	if err != nil {
		return PaymentIntent{}, err
	}

	req, err := http.NewRequest(http.MethodPost, c.BaseURL+"/payments/intent", bytes.NewReader(body))
	if err != nil {
		return PaymentIntent{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Kiosk-Key", c.APIKey)

	resp, err := c.Client.Do(req)
	if err != nil {
		return PaymentIntent{}, fmt.Errorf("payment intent request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return PaymentIntent{}, fmt.Errorf("payment intent: cloud returned %d", resp.StatusCode)
	}

	var intent PaymentIntent
	if err := json.NewDecoder(resp.Body).Decode(&intent); err != nil {
		return PaymentIntent{}, fmt.Errorf("decode intent: %w", err)
	}
	if intent.QRPayload == "" || intent.IntentID == "" {
		return PaymentIntent{}, fmt.Errorf("intent response incomplete: %+v", intent)
	}
	return intent, nil
}

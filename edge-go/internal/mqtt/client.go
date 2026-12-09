package mqtt

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/smart-print-kiosk/edge/internal/contracts"
)

// MessageHandler is called when a valid, verified message is received.
type MessageHandler func(ctx context.Context, env *contracts.Envelope) error

// Client is the edge's MQTT connection to the broker.
type Client struct {
	client    paho.Client
	kioskID   string
	publicKey ed25519.PublicKey
	onMessage MessageHandler
}

// NewClient connects to the broker. password comes from configuration
// (MQTT_PASSWORD; dev fallback lives in the caller, never here). tlsConf
// enables mutual TLS against the production broker (ssl://…): when set, the
// client presents its kiosk certificate and verifies the broker CA.
func NewClient(brokerURL, kioskID, password string, tlsConf *tls.Config, pubKey ed25519.PublicKey, handler MessageHandler) (*Client, error) {
	opts := paho.NewClientOptions().AddBroker(brokerURL).SetClientID("kiosk-edge-" + kioskID)
	opts.SetUsername(kioskID)
	opts.SetPassword(password)
	if tlsConf != nil {
		opts.SetTLSConfig(tlsConf)
	}

	opts.SetOnConnectHandler(func(c paho.Client) {
		slog.Info("Connected to MQTT broker", "kiosk", kioskID)

		topic := fmt.Sprintf("kiosk/%s/#", kioskID)
		if token := c.Subscribe(topic, 1, nil); token.Wait() && token.Error() != nil {
			slog.Error("Failed to subscribe", "topic", topic, "error", token.Error())
		} else {
			slog.Info("Subscribed to inbox", "topic", topic)
		}
	})

	opts.SetConnectionLostHandler(func(c paho.Client, err error) {
		slog.Warn("MQTT connection lost", "error", err)
	})

	c := &Client{
		kioskID:   kioskID,
		publicKey: pubKey,
		onMessage: handler,
	}

	opts.SetDefaultPublishHandler(c.handlePublish)
	c.client = paho.NewClient(opts)

	if token := c.client.Connect(); token.Wait() && token.Error() != nil {
		return nil, fmt.Errorf("mqtt connect: %w", token.Error())
	}

	return c, nil
}

// Publish sends a raw payload (best-effort, QoS 1). Used for kiosk→cloud
// alarms; delivery failure is the caller's problem to log, not retry on.
func (c *Client) Publish(topic string, payload []byte) error {
	if c == nil || c.client == nil || !c.client.IsConnected() {
		return fmt.Errorf("publish %s: not connected", topic)
	}
	token := c.client.Publish(topic, 1, false, payload)
	if !token.WaitTimeout(5*time.Second) || token.Error() != nil {
		return fmt.Errorf("publish %s: %v", topic, token.Error())
	}
	return nil
}

func (c *Client) handlePublish(client paho.Client, msg paho.Message) {
	slog.Info("Received MQTT message", "topic", msg.Topic())

	var env contracts.Envelope
	if err := json.Unmarshal(msg.Payload(), &env); err != nil {
		slog.Error("Failed to parse envelope", "error", err)
		return
	}

	// ALWAYS verify the Ed25519 signature before trusting the cloud message
	if err := contracts.Verify(&env, c.publicKey); err != nil {
		slog.Error("CRITICAL: Invalid envelope signature. Dropping message.", "error", err, "id", env.ID)
		return
	}

	// Pass to the core business logic handler
	ctx := context.Background()
	if err := c.onMessage(ctx, &env); err != nil {
		slog.Error("Failed to process message", "id", env.ID, "error", err)
	}
}

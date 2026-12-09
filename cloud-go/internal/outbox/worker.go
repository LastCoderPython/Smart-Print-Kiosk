package outbox

import (
	"context"
	"log/slog"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/smart-print-kiosk/cloud/internal/db"
)

// Worker polls the outbox_messages table and publishes to MQTT.
type Worker struct {
	db     *db.PostgresDB
	client mqtt.Client
}

func NewWorker(database *db.PostgresDB, mqttClient mqtt.Client) *Worker {
	return &Worker{
		db:     database,
		client: mqttClient,
	}
}

// Start begins polling in the background until ctx is canceled.
func (w *Worker) Start(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			slog.Info("Outbox worker stopping")
			return
		case <-ticker.C:
			w.processBatch(ctx)
		}
	}
}

func (w *Worker) processBatch(ctx context.Context) {
	msgs, err := w.db.FetchUnsentMessages(ctx, 50)
	if err != nil {
		slog.Error("Failed to fetch outbox messages", "error", err)
		return
	}

	for _, msg := range msgs {
		token := w.client.Publish(msg.Topic, 1, false, msg.PayloadJSON)
		token.WaitTimeout(5 * time.Second)
		if token.Error() != nil {
			slog.Error("MQTT publish failed", "topic", msg.Topic, "error", token.Error())
			continue
		}

		if err := w.db.MarkMessageSent(ctx, msg.ID); err != nil {
			slog.Error("Failed to mark message as sent", "id", msg.ID, "error", err)
		} else {
			slog.Info("Outbox message delivered via MQTT", "id", msg.ID, "topic", msg.Topic)
		}
	}
}

#!/bin/bash
set -e

echo "========================================="
echo "Starting Smart Print Kiosk E2E Simulation"
echo "========================================="

# 1. Start the Docker Stack (Postgres + MQTT)
echo "Starting infrastructure..."
docker compose -f infra/docker-compose.yml up -d postgres mosquitto
sleep 3 # wait for DB

# 2. Start Cloud Backend (Background)
echo "Starting Cloud Backend..."
go run ./cloud-go/cmd/server/main.go &
CLOUD_PID=$!
sleep 2

# 3. Start Edge Server (Background)
echo "Starting Edge Server..."
export KIOSK_ID="K001"
export CLOUD_MQTT_URL="tcp://localhost:1883"
go run ./edge-go/cmd/kiosk/main.go &
EDGE_PID=$!
sleep 2

# 4. Trigger Fake Payment
echo "Triggering mock Razorpay Webhook..."
curl -X POST http://localhost:8002/simulate/payment \
  -H "Content-Type: application/json" \
  -d '{"target_url":"http://localhost:8000/webhooks/razorpay", "kiosk_id":"K001", "job_id":"J-E2E-001", "amount_paise": 500}'

echo ""
echo "Waiting for MQTT delivery and State Machine transition..."
sleep 3

# 5. Verify Ledger State
echo "Verifying Ledger State..."
# The ledger should now have a payment.confirmed event and transition to PAID
sqlite3 /tmp/kiosk-ledger.db "SELECT * FROM ledger_events;"
sqlite3 /tmp/kiosk-ledger.db "SELECT * FROM jobs;"

# Cleanup
echo "Cleaning up..."
kill $CLOUD_PID
kill $EDGE_PID
docker compose -f infra/docker-compose.yml down

echo "E2E Simulation Complete!"

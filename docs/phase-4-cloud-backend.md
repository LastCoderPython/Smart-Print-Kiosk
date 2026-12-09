# Phase 4: Cloud Backend & Payment Webhooks (Go)

**Status:** ✅ Complete  
**Risk Level:** Medium (External API dependencies)  
**Estimated Duration:** 3–5 days  
**Goal:** Build the Go cloud backend that receives payment webhooks, validates signatures, and queues confirmed payment messages to the Pi via MQTT using a Transactional Outbox. (Pivoted from Python to Go for extreme memory efficiency).

---

## What Was Built (Implementation Log)

| File | Description |
|---|---|
| [cloud-go/internal/db/schema.sql](../cloud-go/internal/db/schema.sql) | PostgreSQL schema for `payment_events` and `outbox_messages` |
| [cloud-go/internal/db/postgres.go](../cloud-go/internal/db/postgres.go) | Transactional Outbox implementation (atomic DB+Outbox writes) |
| [cloud-go/internal/api/webhooks.go](../cloud-go/internal/api/webhooks.go) | Razorpay Webhook handler, HMAC signature verification, JSON parsing |
| [cloud-go/internal/outbox/worker.go](../cloud-go/internal/outbox/worker.go) | Background goroutine polling Postgres and publishing to MQTT |
| [cloud-go/cmd/server/main.go](../cloud-go/cmd/server/main.go) | HTTP Server (`net/http`) binding DB, MQTT, and API routes |
| [cloud-go/Dockerfile](../cloud-go/Dockerfile) | Multi-stage Docker build for ultra-small Go binary |
| [infra/docker-compose.yml](../infra/docker-compose.yml) | Updated to route to the new compiled Go cloud service |

---

## 4.1 Architecture Overview (The "Full Go" Pivot)

```
Phone (UPI App) → Razorpay/Cashfree → Webhook → Cloud Go Server
                                                       ↓
                                              PostgreSQL (Transactional Outbox)
                                                       ↓
                                              Outbox Worker (Goroutine)
                                                       ↓
                                              Mosquitto MQTT
                                                       ↓
                                              Raspberry Pi Go Edge
```

The **Transactional Outbox** guarantees that a confirmed payment is NEVER recorded in the database without a message being queued for the kiosk — even if the MQTT broker is temporarily down.

By writing this in Go instead of Python, the service boots instantly and runs continuously within ~20MB of RAM, making it perfectly viable for deployment on free-tier cloud services.

## 4.2 Webhook Security & Idempotency

- **Security:** HMAC-SHA256 signatures are verified *before* the JSON payload is unmarshalled, preventing malicious payloads from being processed.
- **Idempotency:** Webhooks use `ON CONFLICT (provider_event_id) DO NOTHING` in PostgreSQL. If Razorpay sends the same webhook three times, the Cloud Backend returns `200 OK` for all of them but only writes to the MQTT outbox *once*.

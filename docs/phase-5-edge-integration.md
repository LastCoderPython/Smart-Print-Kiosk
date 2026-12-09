# Phase 5: Edge Integration & Kiosk UI (Go + React)

**Status:** ✅ Complete  
**Risk Level:** Low  
**Estimated Duration:** 2–3 days  
**Goal:** Connect the Edge Pi to the Cloud via MQTT, securely verify incoming payment events, glue them to the State Machine, and build the physical display UI for the kiosk.

---

## What Was Built (Implementation Log)

| File | Description |
|---|---|
| [edge-go/internal/mqtt/client.go](../edge-go/internal/mqtt/client.go) | MQTT client that connects to the cloud and rigorously enforces Ed25519 signature verification on all incoming envelopes. |
| [edge-go/internal/server/server.go](../edge-go/internal/server/server.go) | The main Edge application loop. Receives verified MQTT events, transitions the State Machine (`PENDING` -> `PAID`), and persists to the Ledger. Also exposes the `/api/state` endpoint. |
| [ui-react/kiosk-ui/src/App.tsx](../ui-react/kiosk-ui/src/App.tsx) | The physical Kiosk UI (1080p). Polls the edge server and displays dynamic states (Idle, Awaiting Payment, Printing). |
| [ui-react/kiosk-ui/src/App.css](../ui-react/kiosk-ui/src/App.css) | High-end visual design featuring glassmorphism, animated background blobs, and CSS transitions (Pulse, Slide Up). |

---

## 5.1 The Glue (Edge Server)

The `edge-go/internal/server/server.go` acts as the grand orchestrator for the entire physical kiosk. It links the three core pillars built in previous phases:
1. **The Cloud Connection:** Listens to Mosquitto MQTT for incoming envelopes.
2. **The Rules Engine:** Feeds payloads into the `statemachine` to determine if a transition is valid.
3. **The Audit Log:** Appends the final state change to the SQLite `ledger`.

### Security Boundary
The Edge NEVER trusts the Cloud implicitly. 
If an attacker manages to hack the cloud server and sends a fake `payment.confirmed` MQTT message to a specific kiosk, the Edge device will instantly drop the message because it lacks the correct Ed25519 cryptographic signature. The Edge only trusts the math, not the network.

---

## 5.2 Kiosk Display Interface (React)

The physical kiosk requires a screen (via HDMI) to guide the user.

**Features built:**
- **Zero-Interaction Polling:** The UI simply polls `http://localhost:8081/api/state` every 1.5 seconds. There is no complex websocket logic required on the frontend.
- **Dynamic UX:** When a user uploads a file from their phone (Phase 2), the kiosk screen instantly transitions from "Ready to Print" to "Awaiting Payment" and displays the UPI QR code.
- **Aesthetics First:** Implemented a modern "dark mode glass" aesthetic using CSS variables, blurred backdrops, and subtle floating background blobs to make the hardware feel premium.

# Phase 5: The Handshake & End-to-End Integration

**Status:** Not Started  
**Risk Level:** Medium  
**Estimated Duration:** 5–6 days  
**Goal:** Wire the Go Edge to the Python Cloud securely via MQTT, build both React UIs, and execute a complete end-to-end simulation — no real hardware, no real money.

---

## 5.1 Architecture Overview

This phase connects all the components built in Phases 1–4 into a single working system for the first time.

```
[Phone → Captive Portal Upload]
         ↓ (local Wi-Fi, tmpfs)
[Go Edge: Pipeline + State Machine + Ledger]
         ↑ (MQTT over TLS, signed envelope)
[Mosquitto Broker]
         ↑
[Python Cloud: Webhook → Outbox → MQTT Publisher]
         ↑
[Fake Provider: wh_replay simulating Razorpay/Cashfree]
```

---

## 5.2 MQTT Secure Sync (Go Edge)

### 5.2.1 Topic Structure

```
kiosk/{kiosk_id}/payment      → Cloud publishes, Edge subscribes (payment confirmations)
kiosk/{kiosk_id}/config       → Cloud publishes, Edge subscribes (OTA config)
kiosk/{kiosk_id}/status       → Edge publishes, Cloud subscribes (heartbeat, job events)
kiosk/{kiosk_id}/ledger       → Edge publishes, Cloud subscribes (ledger sync batches)
cloud/broadcast               → Cloud publishes, all kiosks subscribe (kill switch, alerts)
```

### 5.2.2 Message Security (Go)

Every message received on the Edge via MQTT is validated before any action is taken:

File: `edge-go/internal/sync/subscriber.go`

```go
package sync

import (
    "encoding/json"
    "time"
)

type Envelope struct {
    V      int             `json:"v"`
    ID     string          `json:"id"`       // UUIDv7
    Seq    int64           `json:"seq"`
    TS     time.Time       `json:"ts"`
    Exp    time.Time       `json:"exp"`
    Kiosk  string          `json:"kiosk"`
    Type   string          `json:"type"`
    Body   json.RawMessage `json:"body"`
    Sig    string          `json:"sig"`      // Ed25519 base64
}

// ValidateAndProcess validates an incoming MQTT envelope from the cloud.
// Returns an error if validation fails. Never acts on invalid messages.
func (s *Subscriber) ValidateAndProcess(raw []byte) error {
    var env Envelope
    if err := json.Unmarshal(raw, &env); err != nil {
        return fmt.Errorf("MQTT_PARSE_ERROR: %w", err)
    }

    // 1. Check message expiry
    if time.Now().UTC().After(env.Exp) {
        return fmt.Errorf("MSG_EXPIRED: message expired at %s", env.Exp)
    }

    // 2. Verify Ed25519 signature over canonical JSON of all fields except "sig"
    if err := s.signingService.Verify(env); err != nil {
        return fmt.Errorf("SIG_INVALID: %w", err)
    }

    // 3. Check sequence number (must be monotonically increasing)
    if env.Seq <= s.lastSeq {
        return fmt.Errorf("MSG_REPLAY: seq %d already seen (last=%d)", env.Seq, s.lastSeq)
    }
    s.lastSeq = env.Seq

    // 4. Route to appropriate handler
    switch env.Type {
    case "payment.confirmed":
        return s.handlePaymentConfirmed(env)
    case "config.update":
        return s.handleConfigUpdate(env)
    default:
        s.logger.Warn("unknown MQTT message type", "type", env.Type)
    }
    return nil
}
```

### 5.2.3 Polling Fallback (Offline Safety)

If the MQTT broker is unreachable, the Go Edge falls back to HTTP polling:

```go
// SyncAgent manages both MQTT and fallback HTTP polling.
type SyncAgent struct {
    mqtt           *MQTTClient
    pollingFallback *HTTPPoller
    linkState      string   // "online" | "degraded" | "offline"
}

func (s *SyncAgent) Start() {
    go s.mqtt.Run(func(err error) {
        // MQTT connection failed — switch to polling
        s.linkState = "degraded"
        s.pollingFallback.Start()
    })
}
```

---

## 5.3 Kiosk UI (React/Vite)

The kiosk touchscreen UI is driven entirely by Server-Sent Events (SSE) from the local Go API. It never holds state — the Go state machine is the single source of truth.

### 5.3.1 SSE State Stream

File: `edge-go/internal/api/sse.go`

The Go server broadcasts state changes to the Kiosk UI via SSE:

```go
func SSEHandler(w http.ResponseWriter, r *http.Request) {
    w.Header().Set("Content-Type", "text/event-stream")
    w.Header().Set("Cache-Control", "no-cache")
    w.Header().Set("Connection", "keep-alive")

    // Send initial state immediately
    sendEvent(w, "state", currentState)

    // Subscribe to state change notifications
    ch := stateChangeChannel.Subscribe()
    defer stateChangeChannel.Unsubscribe(ch)

    for {
        select {
        case state := <-ch:
            sendEvent(w, "state", state)
        case <-r.Context().Done():
            return
        }
    }
}
```

### 5.3.2 Kiosk Screen States

The UI renders one of these screens based on the SSE `state` field:

| State | Screen |
|---|---|
| `IDLE` | Home screen. "Scan QR to upload your file." + QR code for Wi-Fi credentials |
| `UPLOADING` | Animated progress: "Connecting... / Reading document... / Generating preview..." |
| `PRICED` | Preview thumbnails + price breakdown + options (copies, duplex) |
| `AWAITING_PAYMENT` | Large UPI QR code + countdown timer + amount |
| `PAID` | "Payment received! Press to Print" button (large, bottom 40% of screen) |
| `PRINTING` | Live progress: "Printing page 3 of 10..." |
| `COMPLETED` | "Done! Thank you." Auto-resets to IDLE in 5 seconds. |
| `FAILED` | Empathetic error: "The printer ran out of paper. 5/10 pages printed. ₹10 refunded." |

### 5.3.3 Idle Timeout & Session Reset

```typescript
// KioskUI.tsx
useEffect(() => {
  let idleTimer: NodeJS.Timeout;
  
  const resetTimer = () => {
    clearTimeout(idleTimer);
    if (state !== 'IDLE' && state !== 'PRINTING') {
      idleTimer = setTimeout(() => {
        // Show 10-second warning countdown
        setShowIdleWarning(true);
        setTimeout(() => {
          // Cancel session and reset
          api.cancelSession();
        }, 10_000);
      }, 60_000); // 60s idle threshold
    }
  };

  window.addEventListener('touchstart', resetTimer);
  window.addEventListener('click', resetTimer);
  return () => window.removeEventListener('touchstart', resetTimer);
}, [state]);
```

---

## 5.4 Phone Upload UI (React/Vite)

This is the React app served by the Pi's Go server inside the captive portal popup.

### Key Design Constraints
- **Must work in a captive portal WebView** — no PWA, no Service Workers, no WebSockets (use XHR/Fetch).
- **Must work on Safari iOS and Chrome Android** in an in-app browser with no access to native features.
- **Bundle size must be < 200KB** — the app is served over local Wi-Fi but the captive portal window may be throttled.

### 5.4.1 Upload State Machine (UI)

```
IDLE → FILE_SELECTED → UPLOADING → UPLOAD_COMPLETE
                                        ↓
                              [Captive Portal closes]
                              [User sees Kiosk screen transition]
```

### 5.4.2 Reassuring Loading States

```typescript
const CONVERSION_STATES = [
  { delay: 0,     message: "Connecting securely..." },
  { delay: 1500,  message: "Reading document..." },
  { delay: 4000,  message: "Generating preview..." },
  { delay: 12000, message: "Almost ready..." },
];

// Cycle through states during conversion
function ConversionProgress() {
  const [messageIndex, setMessageIndex] = useState(0);

  useEffect(() => {
    CONVERSION_STATES.forEach(({ delay, message }, i) => {
      setTimeout(() => setMessageIndex(i), delay);
    });
  }, []);

  return <p>{CONVERSION_STATES[messageIndex].message}</p>;
}
```

---

## 5.5 The End-to-End Simulation (Walking Skeleton Demo)

This is the milestone demo for Phase 5. No real hardware. No real money.

### Setup
1. `docker compose up` — Postgres, Mosquitto, Cloud Backend, Fake Provider
2. `go run ./cmd/kiosk --simulator` — Go Edge with all hardware mocked (FakePrinter, FakeNetwork)

### Steps to Execute Demo

```bash
# Terminal 1: Start the full local stack
docker compose up

# Terminal 2: Start Go Edge in simulator mode
cd edge-go && go run ./cmd/kiosk --mode=simulator

# Terminal 3: Simulate a phone connecting (skip real Wi-Fi for now)
curl -X POST http://localhost:8080/session/file \
    -F "file=@test_document.pdf" \
    -F "mac_address=AA:BB:CC:DD:EE:FF"
# Expected: Job moves to PRICED state. Kiosk UI shows price.

# Terminal 4: Simulate payment via wh_replay
python tools/wh_replay/main.py \
    --provider razorpay \
    --event qr_code.credited \
    --job J-20261007-K001-001 \
    --amount-paise 1000 \
    --target http://localhost:8000/webhooks/razorpay
# Expected:
#  1. Cloud API receives webhook, writes to outbox.
#  2. Outbox worker publishes to MQTT.
#  3. Go Edge receives MQTT message, validates signature.
#  4. Job transitions AWAITING_PAYMENT → PAID.
#  5. Kiosk UI shows "Press to Print" button.

# Terminal 5: Simulate user pressing "Print"
curl -X POST http://localhost:8080/session/release
# Expected:
#  1. FakePrinter simulates printing (1s per page).
#  2. Progress events stream to Kiosk UI.
#  3. Job completes, COMPLETED event written to ledger.
#  4. Tmpfs wiped.
```

---

## 5.6 Phase 5 Acceptance Criteria

- [ ] **Full end-to-end simulator demo runs without errors** (all steps above complete cleanly).
- [ ] Tampered MQTT signature is rejected by Go Edge. No state change.
- [ ] Kill MQTT broker mid-flow → Cloud writes to outbox → Restart broker → Go Edge receives message, processes it.
- [ ] Idle timeout: Phone upload UI left idle for 60s → Warning shown → Session cancelled.
- [ ] Kiosk UI shows empathetic error when `FakePrinter` simulates a jam on page 5 of 10.
- [ ] Kiosk UI bundle size for phone-ui is under 200KB gzipped.

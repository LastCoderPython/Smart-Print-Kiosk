package contracts

import (
	"fmt"
	"time"
)

// envelopeError carries a stable ErrorCode for rejected envelopes so logs and
// the kiosk UI can classify failures without string matching.
type envelopeError struct {
	code ErrorCode
	msg  string
}

func (e *envelopeError) Error() string { return fmt.Sprintf("%s: %s", e.code, e.msg) }

// EnvelopeErrorCode extracts the ErrorCode from a ValidateEnvelope error, or
// false if the error is not an envelope rejection.
func EnvelopeErrorCode(err error) (ErrorCode, bool) {
	if e, ok := err.(*envelopeError); ok {
		return e.code, true
	}
	return "", false
}

// ValidateEnvelope enforces the envelope rules a signature cannot express:
// schema version, required fields, mandatory expiry, freshness, and strictly
// increasing sequence numbers per publisher (replay protection).
//
// The Ed25519 signature itself is verified separately by the MQTT client
// before the envelope reaches business logic; this function runs after that.
func ValidateEnvelope(env *Envelope, now time.Time, lastSeq int64) error {
	if env.V != 1 || env.ID == "" || env.Kiosk == "" {
		return &envelopeError{
			code: ErrMsgMalformed,
			msg:  fmt.Sprintf("bad header fields (v=%d id=%q kiosk=%q)", env.V, env.ID, env.Kiosk),
		}
	}
	if env.Exp.IsZero() {
		return &envelopeError{
			code: ErrMsgMalformed,
			msg:  "missing exp — expiry timestamp is mandatory",
		}
	}
	if now.After(env.Exp) {
		return &envelopeError{
			code: ErrMsgExpired,
			msg:  fmt.Sprintf("expired at %s (now %s)", env.Exp.Format(time.RFC3339), now.Format(time.RFC3339)),
		}
	}
	if env.Seq <= 0 {
		return &envelopeError{
			code: ErrMsgMalformed,
			msg:  fmt.Sprintf("seq=%d must be positive", env.Seq),
		}
	}
	if env.Seq <= lastSeq {
		return &envelopeError{
			code: ErrMsgReplay,
			msg:  fmt.Sprintf("seq=%d not greater than last accepted seq=%d (replay or reorder)", env.Seq, lastSeq),
		}
	}
	return nil
}

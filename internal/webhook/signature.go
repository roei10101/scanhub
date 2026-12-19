package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

// SignatureHeader carries the signature of a callback body.
const SignatureHeader = "Scanhub-Signature"

// ErrBadSignature is returned by Verify for a missing, malformed,
// stale or wrong signature.
var ErrBadSignature = errors.New("webhook signature does not verify")

// Sign returns the SignatureHeader value for body sent at t:
//
//	t=<unix seconds>,v1=<hex HMAC-SHA256 of "<unix seconds>.<body>">
//
// The timestamp is part of the signed message, so a receiver that
// rejects old timestamps cannot be fed a recorded delivery later. The
// version prefix leaves room to rotate the scheme without breaking
// receivers that check v1.
//
// Each extra secret adds one more v1 signature over the same message.
// Signing with the new and the previous secret during a rotation keeps
// receivers working whichever of the two they have configured.
func Sign(secret []byte, t time.Time, body []byte, extra ...[]byte) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	var b strings.Builder
	b.WriteString("t=" + ts)
	for _, s := range append([][]byte{secret}, extra...) {
		b.WriteString(",v1=" + hex.EncodeToString(mac(s, ts, body)))
	}
	return b.String()
}

// Verify checks a SignatureHeader value against body. Signatures older
// or newer than tolerance relative to now are rejected.
func Verify(secret []byte, header string, body []byte, now time.Time, tolerance time.Duration) error {
	var ts string
	var sigs [][]byte
	for part := range strings.SplitSeq(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			return ErrBadSignature
		}
		switch k {
		case "t":
			ts = v
		case "v1":
			sig, err := hex.DecodeString(v)
			if err != nil {
				return ErrBadSignature
			}
			sigs = append(sigs, sig)
		}
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || len(sigs) == 0 {
		return ErrBadSignature
	}
	if d := now.Sub(time.Unix(sec, 0)); d > tolerance || d < -tolerance {
		return ErrBadSignature
	}
	want := mac(secret, ts, body)
	for _, sig := range sigs {
		if hmac.Equal(sig, want) {
			return nil
		}
	}
	return ErrBadSignature
}

func mac(secret []byte, ts string, body []byte) []byte {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(ts))
	h.Write([]byte{'.'})
	h.Write(body)
	return h.Sum(nil)
}

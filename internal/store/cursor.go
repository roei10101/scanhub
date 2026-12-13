package store

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

// ErrBadCursor is returned for a pagination cursor that was not issued
// by ListScans.
var ErrBadCursor = errors.New("invalid cursor")

type cursorKey struct {
	CreatedAt time.Time `json:"t"`
	ID        uuid.UUID `json:"id"`
}

// Cursors are opaque to clients. Encoding the key as base64 JSON keeps
// them URL-safe and lets the format change without an API change.
func encodeCursor(k cursorKey) string {
	b, _ := json.Marshal(k)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (*cursorKey, error) {
	if s == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, ErrBadCursor
	}
	var k cursorKey
	if err := json.Unmarshal(b, &k); err != nil || k.ID == uuid.Nil || k.CreatedAt.IsZero() {
		return nil, ErrBadCursor
	}
	return &k, nil
}

// Package webhook delivers signed notifications to callback URLs that
// clients attach to their scans.
//
// Deliveries are at least once while the sending process is alive: a
// lost response leads to a retry, so receivers should deduplicate on
// the DeliveryHeader. A delivery that is still being retried when the
// process exits is lost; the scan's state in the API stays the source
// of truth.
package webhook

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// Headers sent with every delivery besides SignatureHeader.
const (
	EventHeader    = "Scanhub-Event"
	DeliveryHeader = "Scanhub-Delivery"
)

// Event is the JSON body of a delivery.
type Event struct {
	// ID identifies the delivery and stays the same across retries.
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	CreatedAt time.Time `json:"created_at"`
	Data      any       `json:"data"`
}

// NewEvent returns an event of the given type with a fresh ID.
func NewEvent(typ string, data any) Event {
	return Event{ID: uuid.NewString(), Type: typ, CreatedAt: time.Now().UTC(), Data: data}
}

// Sender posts events to callback URLs.
type Sender struct {
	// Secret signs every delivery; see Sign.
	Secret []byte
	// PreviousSecret, when set, adds a second signature so receivers
	// still configured with the old secret keep verifying while a
	// rotation rolls out.
	PreviousSecret []byte
	// Client sends the requests. Nil means NewClient(false).
	Client *http.Client
	// Attempts is how many times one event is tried. Zero means 3.
	Attempts int
	// Backoff is the wait before the first retry; it doubles after
	// each further failure. Zero means one second.
	Backoff time.Duration
	// Timeout bounds one attempt. Zero means 10 seconds.
	Timeout time.Duration
}

// permanentError marks a failure that retrying will not change.
type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Send delivers ev to url, retrying network errors, timeouts, 408, 429
// and 5xx responses. Any other non-2xx answer, including a redirect,
// ends the delivery at once.
func (s *Sender) Send(ctx context.Context, url string, ev Event) error {
	body, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("encode event: %w", err)
	}
	attempts := cmp.Or(s.Attempts, 3)
	wait := cmp.Or(s.Backoff, time.Second)
	for i := 1; ; i++ {
		err = s.attempt(ctx, url, ev, body)
		var perm permanentError
		if err == nil || errors.As(err, &perm) || i == attempts {
			return err
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return errors.Join(err, ctx.Err())
		case <-t.C:
		}
		wait *= 2
	}
}

func (s *Sender) attempt(ctx context.Context, url string, ev Event, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(s.Timeout, 10*time.Second))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return permanentError{err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "scanhub-webhook/1")
	req.Header.Set(EventHeader, ev.Type)
	req.Header.Set(DeliveryHeader, ev.ID)
	// Signed per attempt so a retry carries a fresh timestamp.
	var extra [][]byte
	if len(s.PreviousSecret) > 0 {
		extra = append(extra, s.PreviousSecret)
	}
	req.Header.Set(SignatureHeader, Sign(s.Secret, time.Now(), body, extra...))

	client := s.Client
	if client == nil {
		client = defaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ErrForbiddenAddress) {
			return permanentError{err}
		}
		return err
	}
	// Drain a little so the connection can be reused; receivers have
	// nothing to tell us in the body.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	_ = resp.Body.Close()

	switch c := resp.StatusCode; {
	case c >= 200 && c < 300:
		return nil
	case c == http.StatusRequestTimeout || c == http.StatusTooManyRequests || c >= 500:
		return fmt.Errorf("callback answered %d", c)
	default:
		return permanentError{fmt.Errorf("callback answered %d", c)}
	}
}

var defaultClient = NewClient(false)

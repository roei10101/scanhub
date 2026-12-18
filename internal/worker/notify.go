package worker

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/roei10101/scanhub/internal/store"
	"github.com/roei10101/scanhub/internal/webhook"
)

// Notifier delivers callback events; *webhook.Sender is the real one.
type Notifier interface {
	Send(ctx context.Context, url string, ev webhook.Event) error
}

// EventScanFinished is sent when a scan succeeds or fails for good.
// Canceled scans send nothing: the client canceled them itself.
const EventScanFinished = "scan.finished"

// FinishedScan is the data of a scan.finished event. The result is left
// out on purpose: it can be large, and the receiver should fetch it
// from the API with the owner's credentials rather than trust a body
// that merely claims to come from scanhub.
type FinishedScan struct {
	ID         string       `json:"id"`
	Kind       store.Kind   `json:"kind"`
	Status     store.Status `json:"status"`
	Error      string       `json:"error,omitempty"`
	Attempts   int          `json:"attempts"`
	FinishedAt time.Time    `json:"finished_at"`
}

// notify sends the scan.finished callback of scan in the background, if
// it has one. Delivery and its retries must not hold up the next job;
// Run waits for pending deliveries before it returns.
func (w *Worker) notify(ctx context.Context, scan store.Scan, status store.Status, errMsg string) {
	if w.Notifier == nil || scan.CallbackURL == "" {
		return
	}
	ev := webhook.NewEvent(EventScanFinished, FinishedScan{
		ID: scan.ID.String(), Kind: scan.Kind, Status: status, Error: errMsg,
		Attempts: scan.Attempts, FinishedAt: time.Now().UTC(),
	})
	log := w.Log.With("scan_id", scan.ID, "delivery", ev.ID)
	ctx = context.WithoutCancel(ctx)
	w.notifying.Go(func() {
		err := w.Notifier.Send(ctx, scan.CallbackURL, ev)
		w.Metrics.CallbackSent(err == nil)
		if err != nil {
			// The URL is the client's; log the host only, as paths and
			// query strings often carry tokens.
			log.Warn("callback not delivered", "host", hostOf(scan.CallbackURL), "err", withoutURL(err))
			return
		}
		log.Info("callback delivered")
	})
}

// WaitCallbacks blocks until callbacks started so far have finished.
func (w *Worker) WaitCallbacks() { w.notifying.Wait() }

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

// withoutURL drops the request URL that net/http puts in its errors.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return errors.New(ue.Op + ": " + ue.Err.Error())
	}
	return err
}

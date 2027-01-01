package worker

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/metrics"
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

// CallbackInterval is how often a worker looks for callbacks that another
// worker left behind or that were postponed. Its own are first sent as soon as their scans finish.
const CallbackInterval = 15 * time.Second

const (
	// callbackLease is how long a claimed callback stays with a worker. A
	// delivery takes 33 seconds at most: three attempts of ten seconds and
	// the waits between them.
	callbackLease = 2 * time.Minute
	// callbackBatch bounds how many deliveries one look starts.
	callbackBatch = 20
)

// A callback whose receiver is down is tried again after as long as has
// passed since its scan finished, within these bounds. The waits double
// that way without a stored counter.
const (
	callbackMinDelay = time.Minute
	callbackMaxDelay = 4 * time.Hour
	// callbackWindow is how long after its scan finished a callback may
	// still be tried again.
	callbackWindow = 24 * time.Hour
)

// callbackDelay returns how long to wait before the next try of a callback
// whose scan finished age ago, or false when it is time to give up.
func callbackDelay(age time.Duration) (time.Duration, bool) {
	delay := min(max(age, callbackMinDelay), callbackMaxDelay)
	return delay, age+delay <= callbackWindow
}

// callbackLoop sends due callbacks at once and then every
// CallbackInterval, until ctx is canceled.
func (w *Worker) callbackLoop(ctx context.Context) {
	for ctx.Err() == nil {
		w.sendCallbacks(ctx)
		sleep(ctx, CallbackInterval)
	}
}

// sendCallbacks starts the delivery of every callback that is due,
// whichever worker finished the scan. Deliveries and their retries run in
// the background so that they do not hold up the next job; Run waits for
// them before it returns.
func (w *Worker) sendCallbacks(ctx context.Context) {
	if w.Notifier == nil {
		return
	}
	due, err := w.Store.ClaimCallbacks(ctx, callbackLease, callbackBatch)
	if err != nil {
		if ctx.Err() == nil {
			w.Log.Error("looking for due callbacks failed", "err", err)
		}
		return
	}
	for _, c := range due {
		w.notifying.Go(func() { w.deliver(context.WithoutCancel(ctx), c) })
	}
}

func (w *Worker) deliver(ctx context.Context, c store.Callback) {
	ev := finishedEvent(c)
	log := w.Log.With("scan_id", c.ScanID, "delivery", ev.ID)
	if err := w.Notifier.Send(ctx, c.URL, ev); err != nil {
		// The URL is the client's; log the host only, as paths and
		// query strings often carry tokens.
		log = log.With("host", hostOf(c.URL), "err", withoutURL(err))
		delay, again := callbackDelay(time.Since(c.FinishedAt))
		if again && !webhook.IsPermanent(err) {
			w.Metrics.CallbackSent(metrics.CallbackPostponed)
			log.Warn("callback not delivered, trying again later", "delay", delay)
			if err := w.Store.PostponeCallback(ctx, c.ScanID, delay); err != nil {
				// The claim runs out by itself, which only makes the
				// next try come at another time.
				log.Error("callback could not be postponed", "store_err", err)
			}
			return
		}
		w.Metrics.CallbackSent(metrics.CallbackFailed)
		log.Warn("callback given up")
	} else {
		w.Metrics.CallbackSent(metrics.CallbackDelivered)
		log.Info("callback delivered")
	}
	if err := w.Store.FinishCallback(ctx, c.ScanID); err != nil {
		log.Error("callback will be sent again, its end could not be stored", "err", err)
	}
}

// finishedEvent builds the event only from what is stored, so that a
// callback sent again by another worker is the same event to its receiver.
// A scan finishes once, which is why its ID can determine the event's.
func finishedEvent(c store.Callback) webhook.Event {
	finished := c.FinishedAt.UTC()
	return webhook.Event{
		ID:        uuid.NewSHA1(c.ScanID, []byte(EventScanFinished)).String(),
		Type:      EventScanFinished,
		CreatedAt: finished,
		Data: FinishedScan{
			ID: c.ScanID.String(), Kind: c.Kind, Status: c.Status, Error: c.Error,
			Attempts: c.Attempts, FinishedAt: finished,
		},
	}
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

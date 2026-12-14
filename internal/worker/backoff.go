package worker

import (
	"math/rand/v2"
	"time"
)

// Backoff is an exponential retry schedule with jitter.
//
// The delay before retry n (counting from 1) doubles from Base up to
// Max (a Max below Base means no growth), and the actual wait is picked at random from the upper half of
// that value. Jitter spreads out retries of scans that failed together,
// for example when a model endpoint went down, while the lower bound
// still guarantees the endpoint some time to recover.
type Backoff struct {
	Base time.Duration
	Max  time.Duration
}

// Delay returns how long to wait before retry number attempt.
func (b Backoff) Delay(attempt int) time.Duration {
	if b.Base <= 0 {
		return 0
	}
	ceiling := max(b.Max, b.Base)
	d := b.Base
	for i := 1; i < attempt && d < ceiling; i++ {
		d *= 2
	}
	d = min(d, ceiling)
	half := d / 2
	return half + rand.N(d-half+1) //nolint:gosec // jitter, not security
}

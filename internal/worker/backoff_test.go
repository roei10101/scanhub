package worker

import (
	"testing"
	"time"
)

func TestBackoffDelayBounds(t *testing.T) {
	b := Backoff{Base: time.Second, Max: 10 * time.Second}
	tests := []struct {
		attempt  int
		min, max time.Duration
	}{
		{1, 500 * time.Millisecond, time.Second},
		{2, time.Second, 2 * time.Second},
		{3, 2 * time.Second, 4 * time.Second},
		{4, 4 * time.Second, 8 * time.Second},
		{5, 5 * time.Second, 10 * time.Second}, // capped
		{50, 5 * time.Second, 10 * time.Second},
	}
	for _, tt := range tests {
		for range 200 {
			d := b.Delay(tt.attempt)
			if d < tt.min || d > tt.max {
				t.Fatalf("attempt %d: delay %v outside [%v, %v]", tt.attempt, d, tt.min, tt.max)
			}
		}
	}
}

func TestBackoffZeroMeansNoWait(t *testing.T) {
	if d := (Backoff{}).Delay(3); d != 0 {
		t.Errorf("zero Backoff waited %v", d)
	}
}

func TestBackoffWithoutMaxDoesNotGrow(t *testing.T) {
	b := Backoff{Base: time.Second}
	if d := b.Delay(100); d < 500*time.Millisecond || d > time.Second {
		t.Errorf("delay %v, want within Base", d)
	}
}

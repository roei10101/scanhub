package worker

import (
	"context"
	"testing"

	"github.com/roei10101/scanhub/internal/store"
)

func TestResetScan(t *testing.T) {
	st := newFakeStore()
	ctx := context.Background()

	running := st.add(store.KindToolsentry, store.StatusRunning)
	if err := resetScan(ctx, st, running.String()); err != nil {
		t.Fatal(err)
	}
	if got := st.get(running); got.Status != store.StatusQueued {
		t.Errorf("running scan is %s after reset, want queued", got.Status)
	}

	done := st.add(store.KindToolsentry, store.StatusSucceeded)
	if err := resetScan(ctx, st, done.String()); err != nil {
		t.Errorf("finished scan: %v, want nil so the job can move on", err)
	}
	if err := resetScan(ctx, st, "not-a-uuid"); err != nil {
		t.Errorf("malformed id: %v", err)
	}
}

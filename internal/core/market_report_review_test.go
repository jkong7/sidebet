package core

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestReportedPreservesReasons(t *testing.T) {
	f := setup(t)
	m := f.market(t, nil)
	reason := "duplicate | please merge"
	if _, err := f.s.Report(f.ctx, m.ID, f.bob.ID, reason); err != nil {
		t.Fatal(err)
	}
	list, err := f.s.Reported(f.ctx, f.g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Reports != 1 || !slices.Equal(list[0].Reasons, []string{reason}) {
		t.Fatalf("got %+v, want one report with reason %q", list, reason)
	}
}

func TestCreateMarketRejectsDeadlineInCurrentMillisecond(t *testing.T) {
	f := setup(t)
	_, err := f.s.CreateMarket(f.ctx, f.g.ID, f.alice.ID, NewMarket{
		Question: "Will it rain?",
		ClosesAt: f.now.Add(time.Microsecond),
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("got %v, want ErrInvalidInput for deadline stored in the current millisecond", err)
	}
}

func TestCreateMarketRejectsDeadlineWhileWaitingForConnection(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	conn, err := f.s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	var expired atomic.Bool
	f.s.Now = func() time.Time {
		if expired.Load() {
			return f.now.Add(time.Minute)
		}
		return f.now
	}
	waitCount := f.s.db.Stats().WaitCount
	result := make(chan error, 1)
	go func() {
		_, err := f.s.CreateMarket(ctx, f.g.ID, f.alice.ID, NewMarket{
			Question: "Will it rain?",
			ClosesAt: f.now.Add(time.Minute),
		})
		result <- err
	}()

	// The only connection stays occupied until CreateMarket has queued.
	for f.s.db.Stats().WaitCount == waitCount {
		select {
		case <-ctx.Done():
			t.Fatal("CreateMarket did not queue for the database connection")
		default:
			runtime.Gosched()
		}
	}
	expired.Store(true)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("got %v, want ErrInvalidInput after deadline passed in the queue", err)
	}
}

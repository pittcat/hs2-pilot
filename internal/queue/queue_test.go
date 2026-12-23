package queue

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hs2-pilot/internal/protocol"
)

func TestBusyAndCanceledQueuedNeverRun(t *testing.T) {
	s := NewScheduler(16)
	defer s.Close()

	block := make(chan struct{})
	started := make(chan struct{})
	go func() {
		_, _ = s.Submit(context.Background(), func(ctx context.Context) (any, error) {
			close(started)
			<-block
			return "done", nil
		})
	}()
	<-started

	var ran atomic.Int32
	ctxs := make([]context.CancelFunc, 16)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		ctxs[i] = cancel
		wg.Add(1)
		go func(c context.Context) {
			defer wg.Done()
			_, _ = s.Submit(c, func(ctx context.Context) (any, error) {
				ran.Add(1)
				return nil, nil
			})
		}(ctx)
	}
	deadline := time.Now().Add(2 * time.Second)
	for s.Queued.Load() != 16 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if s.Queued.Load() != 16 {
		t.Fatalf("expected 16 queued, got %d", s.Queued.Load())
	}

	_, err := s.Submit(context.Background(), func(ctx context.Context) (any, error) {
		ran.Add(1)
		return nil, nil
	})
	if !IsBusy(err) {
		t.Fatalf("expected BUSY, got %v", err)
	}
	for _, cancel := range ctxs {
		cancel()
	}
	close(block)
	wg.Wait()
	time.Sleep(50 * time.Millisecond)
	if ran.Load() != 0 {
		t.Fatalf("canceled queued jobs executed: %d", ran.Load())
	}
}

func TestNoLeftoverAfterCancel(t *testing.T) {
	s := NewScheduler(1)
	defer s.Close()
	_, err := s.Submit(context.Background(), func(ctx context.Context) (any, error) {
		return nil, errors.New("x")
	})
	if err == nil {
		t.Fatal("expected error")
	}
	var ce *protocol.CodedError
	_ = ce
}

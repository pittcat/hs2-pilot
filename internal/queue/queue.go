package queue

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"hs2-pilot/internal/protocol"
)

type job struct {
	ctx context.Context
	fn  func(context.Context) (any, error)
	out chan jobResult
}

type jobResult struct {
	val any
	err error
}

type Scheduler struct {
	jobs      chan job
	stopCh    chan struct{}
	stopOnce  sync.Once
	wg        sync.WaitGroup
	Queued    atomic.Int64
	Active    atomic.Int64
	Completed atomic.Uint64
	Rejected  atomic.Uint64
	Canceled  atomic.Uint64
}

func NewScheduler(queueCap int) *Scheduler {
	if queueCap <= 0 {
		queueCap = 16
	}
	s := &Scheduler{jobs: make(chan job, queueCap), stopCh: make(chan struct{})}
	s.wg.Add(1)
	go s.loop()
	return s
}

func (s *Scheduler) loop() {
	defer s.wg.Done()
	for {
		select {
		case <-s.stopCh:
			return
		case j := <-s.jobs:
			s.Queued.Add(-1)
			if j.ctx.Err() != nil {
				s.Canceled.Add(1)
				continue
			}
			s.Active.Store(1)
			val, err := safeRun(j.ctx, j.fn)
			s.Active.Store(0)
			s.Completed.Add(1)
			j.out <- jobResult{val: val, err: err}
		}
	}
}

func safeRun(ctx context.Context, fn func(context.Context) (any, error)) (val any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = protocol.E("INTERNAL_ERROR", "internal operation panic", "")
		}
	}()
	return fn(ctx)
}

func (s *Scheduler) Submit(ctx context.Context, fn func(context.Context) (any, error)) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, protocol.E("CANCELED", "request canceled before execution", "")
	}
	out := make(chan jobResult, 1)
	j := job{ctx: ctx, fn: fn, out: out}
	select {
	case <-s.stopCh:
		return nil, protocol.E("SERVICE_STOPPING", "service is stopping", "restart service")
	case <-ctx.Done():
		s.Canceled.Add(1)
		return nil, protocol.E("CANCELED", "request canceled", "")
	case s.jobs <- j:
		s.Queued.Add(1)
	default:
		s.Rejected.Add(1)
		return nil, protocol.E("BUSY", "request queue is full (max 16)", "retry after a short delay")
	}
	select {
	case r := <-out:
		return r.val, r.err
	case <-ctx.Done():
		s.Canceled.Add(1)
		return nil, protocol.E("CANCELED", "request canceled", "if this was a write, read back state before retrying")
	case <-s.stopCh:
		return nil, protocol.E("SERVICE_STOPPING", "service is stopping", "")
	}
}

func (s *Scheduler) Close() {
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.wg.Wait()
}

func IsBusy(err error) bool {
	var ce *protocol.CodedError
	return errors.As(err, &ce) && ce.Code == "BUSY"
}

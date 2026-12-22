package queue

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestSchedulerFIFOAndCancel(t *testing.T) {
	sched := New(10, 5*time.Second, nil)

	l1, err := sched.Acquire(context.Background(), "s1", "Asokwa", "172.21.40.1", nil)
	if err != nil {
		t.Fatalf("Acquire l1: %v", err)
	}
	if !sched.SetPhase(l1.Token, "download") {
		t.Fatalf("SetPhase failed for valid token")
	}

	var pos2 atomic.Int32
	queued2 := make(chan struct{}, 1)
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan error, 1)
	go func() {
		_, err := sched.Acquire(ctx2, "s2", "Tamale", "172.21.5.2", func(pos, _ int) {
			pos2.Store(int32(pos))
			select {
			case queued2 <- struct{}{}:
			default:
			}
		})
		done2 <- err
	}()
	<-queued2

	var pos3 atomic.Int32
	queued3 := make(chan struct{}, 1)
	got3 := make(chan *Lease, 1)
	go func() {
		l3, err := sched.Acquire(context.Background(), "s3", "Wa", "172.21.9.3", func(pos, _ int) {
			pos3.Store(int32(pos))
			select {
			case queued3 <- struct{}{}:
			default:
			}
		})
		if err == nil {
			got3 <- l3
		}
	}()
	<-queued3

	if pos2.Load() != 1 || pos3.Load() != 2 {
		t.Fatalf("expected queue positions 1 and 2, got %d and %d", pos2.Load(), pos3.Load())
	}

	// Cancel waiter #2 -> waiter #3 should shift to position 1!
	cancel2()
	<-done2
	time.Sleep(20 * time.Millisecond)
	if pos3.Load() != 1 {
		t.Fatalf("expected s3 shifted to position 1, got %d", pos3.Load())
	}

	// Release l1 -> s3 should immediately acquire the lease
	l1.Release()
	select {
	case l3 := <-got3:
		l3.Release()
	case <-time.After(time.Second):
		t.Fatalf("s3 did not acquire lease after l1 release")
	}
}

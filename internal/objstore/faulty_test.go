// Story: the fault-injecting wrapper does exactly what a test asks of it.
//
// What these tests prove: FailNext fails the next n matching calls without reaching the
// inner store and then lets calls through; LoseResponses performs the inner write and
// returns an infrastructure error instead of its answer; a Before barrier holds real
// goroutines (and only matching ones) until released, counts arrivals, and gives up when
// the caller's context ends; an After barrier holds a call whose write is already durable;
// Reset releases everything.
// How they probe: Faulty over Memory, with goroutines blocked at barriers and observed
// through WaitArrived and the inner store.
// What they do not prove: that a real network fails this way (the S3 adapter's retry is
// exercised against SeaweedFS in s3_test.go).
package objstore_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
)

func TestFaultyFailNext(t *testing.T) {
	ctx := context.Background()
	inner := objstore.NewMemory("")
	f := objstore.NewFaulty(inner)
	f.FailNext(objstore.OpPut, objstore.KeyPrefix("jobs/"), 2)
	// Two injected failures, then success; a non-matching key is never affected.
	for i := range 2 {
		err := f.Put(ctx, "jobs/x", []byte("v"))
		if !errors.Is(err, objstore.ErrInjected) || !errors.Is(err, domain.ErrInfrastructure) {
			t.Fatalf("call %d: %v; want ErrInjected", i, err)
		}
		if _, err := inner.Head(ctx, "jobs/x"); !errors.Is(err, objstore.ErrNotFound) {
			t.Fatalf("call %d reached the inner store", i)
		}
	}
	if err := f.Put(ctx, "other", []byte("v")); err != nil {
		t.Fatalf("non-matching key: %v", err)
	}
	if err := f.Put(ctx, "jobs/x", []byte("v")); err != nil {
		t.Fatalf("third call: %v; want success", err)
	}
}

func TestFaultyLoseResponse(t *testing.T) {
	ctx := context.Background()
	inner := objstore.NewMemory("")
	f := objstore.NewFaulty(inner)
	f.LoseResponses(objstore.OpCreateIfAbsent, objstore.AnyKey, 1)
	err := f.CreateIfAbsent(ctx, "k", []byte("v"))
	if !errors.Is(err, objstore.ErrLostResponse) || !errors.Is(err, domain.ErrInfrastructure) {
		t.Fatalf("got %v; want ErrLostResponse", err)
	}
	if b, _, err := inner.Get(ctx, "k", 10); err != nil || string(b) != "v" {
		t.Fatalf("inner store = %q, %v; want the write to have happened", b, err)
	}
	// The rule was for one call only.
	if err := f.CreateIfAbsent(ctx, "k", []byte("v")); !errors.Is(err, objstore.ErrExists) {
		t.Fatalf("second call: %v; want the inner answer ErrExists", err)
	}
}

func TestFaultyBeforeBarrier(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	inner := objstore.NewMemory("")
	f := objstore.NewFaulty(inner)
	b := f.Hold(objstore.OpPut, objstore.Before, objstore.KeyIs("held"))
	done := make(chan error, 3)
	for range 3 {
		go func() { done <- f.Put(ctx, "held", []byte("v")) }()
	}
	if err := b.WaitArrived(ctx, 3); err != nil {
		t.Fatal(err)
	}
	// Held calls have not reached the store; other keys pass freely.
	if _, err := inner.Head(ctx, "held"); !errors.Is(err, objstore.ErrNotFound) {
		t.Fatalf("held call reached the store: %v", err)
	}
	if err := f.Put(ctx, "free", []byte("v")); err != nil {
		t.Fatalf("unmatched key: %v", err)
	}
	select {
	case err := <-done:
		t.Fatalf("a held call returned before release: %v", err)
	default:
	}
	b.Release()
	for range 3 {
		if err := <-done; err != nil {
			t.Fatalf("released call: %v", err)
		}
	}
	if b.Arrived() != 3 {
		t.Fatalf("arrived = %d; want 3", b.Arrived())
	}
}

func TestFaultyAfterBarrierWriteIsDurable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	inner := objstore.NewMemory("")
	f := objstore.NewFaulty(inner)
	b := f.Hold(objstore.OpCreateIfAbsent, objstore.After, objstore.AnyKey)
	done := make(chan error, 1)
	go func() { done <- f.CreateIfAbsent(ctx, "k", []byte("v")) }()
	if err := b.WaitArrived(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := inner.Head(ctx, "k"); err != nil {
		t.Fatalf("write held at After is not visible: %v", err)
	}
	f.Reset()
	if err := <-done; err != nil {
		t.Fatalf("after Reset: %v", err)
	}
}

func TestFaultyBarrierHonoursContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := objstore.NewFaulty(objstore.NewMemory(""))
	b := f.Hold(objstore.OpGet, objstore.Before, objstore.AnyKey)
	done := make(chan error, 1)
	go func() { _, _, err := f.Get(ctx, "k", 1); done <- err }()
	wctx, wcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer wcancel()
	if err := b.WaitArrived(wctx, 1); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) || !errors.Is(err, domain.ErrInfrastructure) {
		t.Fatalf("got %v; want a cancelled infrastructure error", err)
	}
	// WaitArrived itself gives up with its context.
	short, scancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer scancel()
	if err := b.WaitArrived(short, 2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitArrived: %v; want deadline exceeded", err)
	}
}

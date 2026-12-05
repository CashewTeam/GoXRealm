//go:build !headless_bridge

package desktop

import (
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

type fakePointerLockBackend struct {
	supported bool

	mu              sync.Mutex
	lockCalls       int
	unlockCalls     int
	emergencyCalls  int
	onDeltaCallback func(dx, dy float64)
}

func (f *fakePointerLockBackend) Supported() bool { return f.supported }

func (f *fakePointerLockBackend) Lock(_ *mygo.Window, onDelta func(dx, dy float64)) error {
	f.mu.Lock()
	f.lockCalls++
	f.onDeltaCallback = onDelta
	f.mu.Unlock()
	return nil
}

func (f *fakePointerLockBackend) Unlock() {
	f.mu.Lock()
	f.unlockCalls++
	f.onDeltaCallback = nil
	f.mu.Unlock()
}

func (f *fakePointerLockBackend) EmergencyUnlock() {
	f.mu.Lock()
	f.emergencyCalls++
	f.mu.Unlock()
}

func TestNativePointerLockManagerUnsupported(t *testing.T) {
	backend := &fakePointerLockBackend{supported: false}
	mgr := newNativePointerLockManagerWithBackend(backend, nil, nil)
	defer mgr.Close()

	if mgr.Supported() {
		t.Fatalf("expected Supported() == false")
	}
	locked, err := mgr.Lock(nil)
	if err != nil || locked {
		t.Fatalf("Lock() = (%v, %v), want (false, nil)", locked, err)
	}
	if backend.lockCalls != 0 {
		t.Fatalf("expected 0 backend lock calls, got %d", backend.lockCalls)
	}
}

func TestNativePointerLockManagerCoalesceAndLifecycle(t *testing.T) {
	backend := &fakePointerLockBackend{supported: true}

	var mu sync.Mutex
	var deltas [][2]float64
	var lockEvents []bool

	mgr := newNativePointerLockManagerWithBackend(
		backend,
		func(dx, dy float64) {
			mu.Lock()
			deltas = append(deltas, [2]float64{dx, dy})
			mu.Unlock()
		},
		func(locked bool) {
			mu.Lock()
			lockEvents = append(lockEvents, locked)
			mu.Unlock()
		},
	)
	defer mgr.Close()

	locked, err := mgr.Lock(nil)
	if err != nil || !locked || !mgr.IsLocked() {
		t.Fatalf("Lock() failed: locked=%v err=%v isLocked=%v", locked, err, mgr.IsLocked())
	}
	// Idempotent second Lock
	locked2, err := mgr.Lock(nil)
	if err != nil || !locked2 || backend.lockCalls != 1 {
		t.Fatalf("expected idempotent Lock, lockCalls=%d err=%v", backend.lockCalls, err)
	}

	// Emit rapid deltas and verify coalesced sum is delivered
	mgr.recordDelta(1.5, -2.0)
	mgr.recordDelta(2.5, 3.0)

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(deltas)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	mu.Lock()
	var sumX, sumY float64
	for _, d := range deltas {
		sumX += d[0]
		sumY += d[1]
	}
	mu.Unlock()
	if sumX != 4.0 || sumY != 1.0 {
		t.Fatalf("expected coalesced delta sum (4.0, 1.0), got (%v, %v)", sumX, sumY)
	}

	// Forced unlock with notify=true emits lockEvents=[false]
	mgr.Unlock(true)
	if mgr.IsLocked() || backend.unlockCalls != 1 {
		t.Fatalf("expected unlocked after Unlock(true), isLocked=%v unlockCalls=%d", mgr.IsLocked(), backend.unlockCalls)
	}
	// Idempotent second Unlock
	mgr.Unlock(true)
	if backend.unlockCalls != 1 {
		t.Fatalf("expected idempotent Unlock, got %d calls", backend.unlockCalls)
	}

	mu.Lock()
	if len(lockEvents) != 1 || lockEvents[0] != false {
		mu.Unlock()
		t.Fatalf("expected lockEvents=[false], got %+v", lockEvents)
	}
	mu.Unlock()
}

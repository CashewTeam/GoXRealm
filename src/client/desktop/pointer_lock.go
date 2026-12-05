//go:build !headless_bridge

package desktop

import (
	"sync"
	"time"

	"github.com/egoist/mygo"
)

const nativePointerFlushInterval = 8 * time.Millisecond // ~125Hz coalescing for high-polling-rate mice

type nativePointerLockBackend interface {
	Supported() bool
	Lock(win *mygo.Window, onDelta func(dx, dy float64)) error
	Unlock()
	EmergencyUnlock()
}

// nativePointerLockManager bridges platform-native cursor lock (on macOS where WKWebView
// lacks Web Pointer Lock) into the desktop WebUI via coalesced relative deltas.
type nativePointerLockManager struct {
	backend      nativePointerLockBackend
	onDeltaEmit  func(dx, dy float64)
	onLockChange func(locked bool)

	winMu sync.Mutex
	win   *mygo.Window

	mu        sync.Mutex
	locked    bool
	pendingDX float64
	pendingDY float64

	flushCh  chan struct{}
	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

func newNativePointerLockManager(onDelta func(dx, dy float64), onLockChange func(locked bool)) *nativePointerLockManager {
	return newNativePointerLockManagerWithBackend(newPlatformPointerLockBackend(), onDelta, onLockChange)
}

func newNativePointerLockManagerWithBackend(
	backend nativePointerLockBackend,
	onDelta func(dx, dy float64),
	onLockChange func(locked bool),
) *nativePointerLockManager {
	m := &nativePointerLockManager{
		backend:      backend,
		onDeltaEmit:  onDelta,
		onLockChange: onLockChange,
		flushCh:      make(chan struct{}, 1),
		stopCh:       make(chan struct{}),
	}
	if backend != nil && backend.Supported() {
		m.wg.Add(1)
		go m.flushLoop()
	}
	return m
}

func (m *nativePointerLockManager) Supported() bool {
	return m != nil && m.backend != nil && m.backend.Supported()
}

func (m *nativePointerLockManager) IsLocked() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	locked := m.locked
	m.mu.Unlock()
	return locked
}

func (m *nativePointerLockManager) SetWindow(win *mygo.Window) {
	if m == nil {
		return
	}
	m.winMu.Lock()
	m.win = win
	m.winMu.Unlock()
}

func (m *nativePointerLockManager) LockBoundWindow() (bool, error) {
	if !m.Supported() {
		return false, nil
	}
	m.winMu.Lock()
	win := m.win
	m.winMu.Unlock()
	if win == nil {
		return false, errPointerLockWindowNotReady
	}
	return m.Lock(win)
}

func (b *localBridge) SetWindow(w *mygo.Window) {
	if b.pointerLock != nil {
		b.pointerLock.SetWindow(w)
	}
	if w != nil && b.pointerLock != nil && b.pointerLock.Supported() {
		w.OnBlur(func() {
			b.releaseNativePointerLock(true)
		})
		w.OnHide(func() {
			b.releaseNativePointerLock(true)
		})
		w.OnMinimize(func() {
			b.releaseNativePointerLock(true)
		})
		w.OnClose(func(_ *mygo.CloseEvent) {
			b.releaseNativePointerLock(false)
		})
		w.OnClosed(func() {
			b.releaseNativePointerLock(false)
		})
	}
}

func (m *nativePointerLockManager) Lock(win *mygo.Window) (bool, error) {
	if !m.Supported() {
		return false, nil
	}
	m.mu.Lock()
	if m.locked {
		m.mu.Unlock()
		return true, nil
	}
	m.pendingDX = 0
	m.pendingDY = 0
	m.mu.Unlock()

	if err := m.backend.Lock(win, m.recordDelta); err != nil {
		return false, err
	}

	m.mu.Lock()
	m.locked = true
	m.mu.Unlock()
	return true, nil
}

func (m *nativePointerLockManager) Unlock(notify bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	wasLocked := m.locked
	m.locked = false
	m.pendingDX = 0
	m.pendingDY = 0
	m.mu.Unlock()

	if !wasLocked {
		return
	}
	if m.backend != nil {
		m.backend.Unlock()
	}
	if notify && m.onLockChange != nil {
		m.onLockChange(false)
	}
}

func (m *nativePointerLockManager) Close() {
	if m == nil {
		return
	}
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
	m.Unlock(false)
	if m.backend != nil {
		m.backend.EmergencyUnlock()
	}
	m.wg.Wait()
}

func (m *nativePointerLockManager) recordDelta(dx, dy float64) {
	if dx == 0 && dy == 0 {
		return
	}
	m.mu.Lock()
	if !m.locked {
		m.mu.Unlock()
		return
	}
	m.pendingDX += dx
	m.pendingDY += dy
	m.mu.Unlock()

	select {
	case m.flushCh <- struct{}{}:
	default:
	}
}

func (m *nativePointerLockManager) flushLoop() {
	defer m.wg.Done()
	ticker := time.NewTicker(nativePointerFlushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCh:
			return
		case <-m.flushCh:
			m.flushPending()
		case <-ticker.C:
			m.flushPending()
		}
	}
}

func (m *nativePointerLockManager) flushPending() {
	m.mu.Lock()
	if !m.locked || (m.pendingDX == 0 && m.pendingDY == 0) {
		m.mu.Unlock()
		return
	}
	dx := m.pendingDX
	dy := m.pendingDY
	m.pendingDX = 0
	m.pendingDY = 0
	m.mu.Unlock()

	if m.onDeltaEmit != nil {
		m.onDeltaEmit(dx, dy)
	}
}

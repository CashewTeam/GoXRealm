//go:build headless_bridge

package desktop

type nativePointerLockManager struct{}

func newNativePointerLockManager(_ func(dx, dy float64), _ func(locked bool)) *nativePointerLockManager {
	return &nativePointerLockManager{}
}

func (m *nativePointerLockManager) Supported() bool { return false }

func (m *nativePointerLockManager) IsLocked() bool { return false }

func (m *nativePointerLockManager) LockBoundWindow() (bool, error) { return false, nil }

func (m *nativePointerLockManager) Unlock(_ bool) {}

func (m *nativePointerLockManager) Close() {}

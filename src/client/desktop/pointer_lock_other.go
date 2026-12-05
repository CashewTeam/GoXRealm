//go:build !darwin && !headless_bridge

package desktop

import "github.com/egoist/mygo"

type noopPointerLockBackend struct{}

func newPlatformPointerLockBackend() nativePointerLockBackend {
	return noopPointerLockBackend{}
}

func (noopPointerLockBackend) Supported() bool { return false }

func (noopPointerLockBackend) Lock(_ *mygo.Window, _ func(dx, dy float64)) error {
	return nil
}

func (noopPointerLockBackend) Unlock() {}

func (noopPointerLockBackend) EmergencyUnlock() {}

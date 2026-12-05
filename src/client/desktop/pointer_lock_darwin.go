//go:build darwin && !headless_bridge

package desktop

import (
	"errors"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

type cgPoint struct {
	X, Y float64
}

var (
	darwinPtrOnce sync.Once
	darwinPtrOK   bool
	darwinPtrErr  error

	cgAssociateMouse func(connected uint32) int32
	cgWarpMouse      func(point cgPoint) int32
	msgSendFloat64   func(id objc.ID, sel objc.SEL) float64

	clsNSCursor objc.Class
	clsNSEvent  objc.Class

	selHide         objc.SEL
	selUnhide       objc.SEL
	selAddMonitor   objc.SEL
	selRemoveMon    objc.SEL
	selDeltaX       objc.SEL
	selDeltaY       objc.SEL
	selRetain       objc.SEL
	selRelease      objc.SEL
)

func initDarwinPointerLock() bool {
	darwinPtrOnce.Do(func() {
		cgLib, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			darwinPtrErr = err
			return
		}
		// Ensure AppKit is loaded before looking up NSCursor / NSEvent.
		if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err != nil {
			darwinPtrErr = err
			return
		}
		objcLib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			darwinPtrErr = err
			return
		}
		msgSendSym, err := purego.Dlsym(objcLib, "objc_msgSend")
		if err != nil {
			darwinPtrErr = err
			return
		}

		purego.RegisterLibFunc(&cgAssociateMouse, cgLib, "CGAssociateMouseAndMouseCursorPosition")
		purego.RegisterLibFunc(&cgWarpMouse, cgLib, "CGWarpMouseCursorPosition")
		purego.RegisterFunc(&msgSendFloat64, msgSendSym)

		clsNSCursor = objc.GetClass("NSCursor")
		clsNSEvent = objc.GetClass("NSEvent")
		if clsNSCursor == 0 || clsNSEvent == 0 {
			darwinPtrErr = errors.New("darwin: NSCursor or NSEvent class unavailable")
			return
		}

		selHide = objc.RegisterName("hide")
		selUnhide = objc.RegisterName("unhide")
		selAddMonitor = objc.RegisterName("addLocalMonitorForEventsMatchingMask:handler:")
		selRemoveMon = objc.RegisterName("removeMonitor:")
		selDeltaX = objc.RegisterName("deltaX")
		selDeltaY = objc.RegisterName("deltaY")
		selRetain = objc.RegisterName("retain")
		selRelease = objc.RegisterName("release")

		darwinPtrOK = true
	})
	return darwinPtrOK
}

type darwinPointerLockBackend struct {
	mu           sync.Mutex
	active       bool
	cursorHidden bool
	monitor      objc.ID
	block        objc.Block
}

func newPlatformPointerLockBackend() nativePointerLockBackend {
	return &darwinPointerLockBackend{}
}

func (d *darwinPointerLockBackend) Supported() bool {
	return initDarwinPointerLock()
}

func (d *darwinPointerLockBackend) Lock(win *mygo.Window, onDelta func(dx, dy float64)) error {
	if !initDarwinPointerLock() {
		if darwinPtrErr != nil {
			return darwinPtrErr
		}
		return errors.New("darwin pointer lock unavailable")
	}

	// Read window bounds and cursor position before dispatching onto the main thread
	// to avoid re-entrant RunOnMain deadlocks.
	var warpTo *cgPoint
	if win != nil {
		bounds := win.Bounds()
		if bounds.Width > 0 && bounds.Height > 0 {
			cur := mygo.Screen.CursorScreenPoint()
			if cur.X < bounds.X || cur.X >= bounds.X+bounds.Width || cur.Y < bounds.Y || cur.Y >= bounds.Y+bounds.Height {
				warpTo = &cgPoint{
					X: float64(bounds.X + bounds.Width/2),
					Y: float64(bounds.Y + bounds.Height/2),
				}
			}
		}
	}

	var lockErr error
	mygo.RunOnMain(func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.active {
			return
		}
		if warpTo != nil {
			_ = cgWarpMouse(*warpTo)
		}

		// NSEventMaskMouseMoved (1<<5) | LeftMouseDragged (1<<6) | RightMouseDragged (1<<7) | OtherMouseDragged (1<<27)
		const mask = uintptr((1 << 5) | (1 << 6) | (1 << 7) | (1 << 27))
		blk := objc.NewBlock(func(_ objc.Block, ev objc.ID) objc.ID {
			if ev == 0 {
				return 0
			}
			dx := msgSendFloat64(ev, selDeltaX)
			dy := msgSendFloat64(ev, selDeltaY)
			if dx != 0 || dy != 0 {
				onDelta(dx, dy)
			}
			// Swallow pointer-move events while locked so WKWebView does not emit hover/drag artifacts.
			return 0
		})
		mon := objc.ID(clsNSEvent).Send(selAddMonitor, mask, uintptr(blk))
		if mon == 0 {
			blk.Release()
			lockErr = errors.New("darwin: failed to install NSEvent local monitor")
			return
		}
		mon.Send(selRetain)
		d.monitor = mon
		d.block = blk

		_ = cgAssociateMouse(0)
		objc.ID(clsNSCursor).Send(selHide)
		d.cursorHidden = true
		d.active = true
	})
	return lockErr
}

func (d *darwinPointerLockBackend) Unlock() {
	if !initDarwinPointerLock() {
		return
	}
	mygo.RunOnMain(func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.monitor != 0 {
			objc.ID(clsNSEvent).Send(selRemoveMon, uintptr(d.monitor))
			d.monitor.Send(selRelease)
			d.monitor = 0
		}
		if d.block != 0 {
			d.block.Release()
			d.block = 0
		}
		_ = cgAssociateMouse(1)
		if d.cursorHidden {
			objc.ID(clsNSCursor).Send(selUnhide)
			d.cursorHidden = false
		}
		d.active = false
	})
}

// EmergencyUnlock re-associates the hardware mouse cursor directly without relying on
// mygo.RunOnMain, making it safe to call during process teardown after App.Run exits.
func (d *darwinPointerLockBackend) EmergencyUnlock() {
	if !initDarwinPointerLock() {
		return
	}
	d.mu.Lock()
	active := d.active
	d.active = false
	d.mu.Unlock()
	if active || cgAssociateMouse != nil {
		_ = cgAssociateMouse(1)
	}
}

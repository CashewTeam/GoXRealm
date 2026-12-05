import { describe, expect, test } from "bun:test";
import { formatMicCaptureError } from "../audio/VoiceManager";
import {
  detectPointerLockSupport,
  isCameraToggleKey,
  normalizeWheelZoomDelta,
  shouldDisablePointerLockOnFailure,
  shouldPreventInWorldKeyDefault,
} from "./cameraInput";

describe("cameraInput cross-platform helpers", () => {
  test("detectPointerLockSupport checks requestPointerLock availability", () => {
    expect(detectPointerLockSupport(null)).toBe(false);
    expect(detectPointerLockSupport({})).toBe(false);
    expect(detectPointerLockSupport({ requestPointerLock: () => {} })).toBe(true);
  });

  test("shouldDisablePointerLockOnFailure respects post-Escape cooldown", () => {
    // Failure within 1.5s of Escape unlock is treated as Chromium cooldown, not unsupported.
    expect(shouldDisablePointerLockOnFailure(2000, 1200, 1)).toBe(false);
    // Failure outside cooldown (or with no recent unlock) switches cleanly to drag-look fallback.
    expect(shouldDisablePointerLockOnFailure(3500, 1200, 1)).toBe(true);
    expect(shouldDisablePointerLockOnFailure(1000, 0, 1)).toBe(true);
    expect(shouldDisablePointerLockOnFailure(1000, 0, 0)).toBe(false);
  });

  test("normalizeWheelZoomDelta normalizes pixel, line, page, clamped, and pinch events", () => {
    expect(normalizeWheelZoomDelta({ deltaY: 50, deltaMode: 0 })).toBeCloseTo(0.2, 6);
    expect(normalizeWheelZoomDelta({ deltaY: 3, deltaMode: 1 })).toBeCloseTo(3 * 16 * 0.004, 6);
    expect(normalizeWheelZoomDelta({ deltaY: 2, deltaMode: 2 })).toBeCloseTo(120 * 0.004, 6);
    expect(normalizeWheelZoomDelta({ deltaY: -500, deltaMode: 0 })).toBeCloseTo(-120 * 0.004, 6);
    // Trackpad pinch gesture sets ctrlKey=true
    expect(normalizeWheelZoomDelta({ deltaY: 10, deltaMode: 0, ctrlKey: true })).toBeCloseTo(0.12, 6);
  });

  test("isCameraToggleKey accepts F5 and F cleanly", () => {
    expect(isCameraToggleKey({ code: "F5" }, false)).toBe(true);
    expect(isCameraToggleKey({ code: "F5" }, true)).toBe(true);
    expect(isCameraToggleKey({ code: "F5", repeat: true }, false)).toBe(false);

    expect(isCameraToggleKey({ code: "KeyF" }, false)).toBe(true);
    expect(isCameraToggleKey({ code: "KeyF" }, true)).toBe(false);
    expect(isCameraToggleKey({ code: "KeyF", metaKey: true }, false)).toBe(false);
    expect(isCameraToggleKey({ code: "KeyF", ctrlKey: true }, false)).toBe(false);
    expect(isCameraToggleKey({ code: "KeyF", altKey: true }, false)).toBe(false);
    expect(isCameraToggleKey({ code: "KeyF", repeat: true }, false)).toBe(false);
  });

  test("formatMicCaptureError maps DOMException names to clear messages", () => {
    const denied = Object.assign(new Error("Permission denied"), { name: "NotAllowedError" });
    expect(formatMicCaptureError(denied).message).toContain("麦克风权限被拒绝");

    const missing = Object.assign(new Error("No device"), { name: "NotFoundError" });
    expect(formatMicCaptureError(missing).message).toContain("未检测到可用的麦克风设备");

    const busy = Object.assign(new Error("In use"), { name: "NotReadableError" });
    expect(formatMicCaptureError(busy).message).toContain("正被其他应用占用");

    const sec = Object.assign(new Error("Insecure"), { name: "SecurityError" });
    expect(formatMicCaptureError(sec).message).toContain("AudioWorklet");
  });

  test("shouldPreventInWorldKeyDefault suppresses macOS key beeps safely", () => {
    expect(
      shouldPreventInWorldKeyDefault(
        { code: "KeyW", repeat: true },
        { inWorld: true, operationActive: false, typingInInput: false }
      )
    ).toBe(true);
    expect(
      shouldPreventInWorldKeyDefault(
        { code: "Space" },
        { inWorld: true, operationActive: true, typingInInput: false }
      )
    ).toBe(true);
    expect(
      shouldPreventInWorldKeyDefault(
        { code: "KeyQ" },
        { inWorld: true, operationActive: true, typingInInput: false }
      )
    ).toBe(true);
    expect(
      shouldPreventInWorldKeyDefault(
        { code: "KeyQ" },
        { inWorld: true, operationActive: false, typingInInput: false }
      )
    ).toBe(false);

    // Keep text inputs, IME composition, lobby, and Cmd/Ctrl/Alt shortcuts intact
    expect(
      shouldPreventInWorldKeyDefault(
        { code: "KeyW" },
        { inWorld: true, operationActive: true, typingInInput: true }
      )
    ).toBe(false);
    expect(
      shouldPreventInWorldKeyDefault(
        { code: "KeyW", isComposing: true },
        { inWorld: true, operationActive: true, typingInInput: false }
      )
    ).toBe(false);
    expect(
      shouldPreventInWorldKeyDefault(
        { code: "KeyW" },
        { inWorld: false, operationActive: false, typingInInput: false }
      )
    ).toBe(false);
    expect(
      shouldPreventInWorldKeyDefault(
        { code: "KeyQ", metaKey: true },
        { inWorld: true, operationActive: true, typingInInput: false }
      )
    ).toBe(false);
    expect(
      shouldPreventInWorldKeyDefault(
        { code: "F5" },
        { inWorld: false, operationActive: false, typingInInput: true }
      )
    ).toBe(true);
  });
});

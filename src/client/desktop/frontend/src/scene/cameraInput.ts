export interface PointerLockElementLike {
  requestPointerLock?: unknown;
}

export interface WheelZoomEventLike {
  deltaY: number;
  deltaMode?: number;
  ctrlKey?: boolean;
}

export interface CameraKeyEventLike {
  code: string;
  repeat?: boolean;
  ctrlKey?: boolean;
  metaKey?: boolean;
  altKey?: boolean;
  isComposing?: boolean;
}

const IN_WORLD_GAME_KEY_CODES = new Set([
  "KeyW",
  "KeyA",
  "KeyS",
  "KeyD",
  "ArrowUp",
  "ArrowDown",
  "ArrowLeft",
  "ArrowRight",
  "Space",
  "KeyC",
  "KeyZ",
  "KeyF",
  "KeyR",
  "KeyV",
  "ShiftLeft",
  "ShiftRight",
]);

const ESCAPE_COOLDOWN_GUARD_MS = 1500;

/**
 * Checks whether the current WebView / browser canvas exposes the Pointer Lock API.
 */
export function detectPointerLockSupport(el: PointerLockElementLike | null | undefined): boolean {
  return Boolean(el && typeof el.requestPointerLock === "function");
}

/**
 * Determines whether a failed Pointer Lock request should permanently switch the viewport
 * into drag-look fallback mode rather than retrying on future input.
 * Failures inside the ~1.25s post-Escape Chromium cooldown are treated as transient.
 */
export function shouldDisablePointerLockOnFailure(
  nowMs: number,
  lastUnlockAtMs: number,
  consecutiveFailures: number
): boolean {
  if (lastUnlockAtMs > 0 && nowMs - lastUnlockAtMs >= 0 && nowMs - lastUnlockAtMs < ESCAPE_COOLDOWN_GUARD_MS) {
    return false;
  }
  return consecutiveFailures >= 1;
}

/**
 * Normalizes mouse wheel and trackpad scroll / pinch events into a bounded third-person
 * camera distance delta across Windows precision touchpads and macOS trackpads.
 */
export function normalizeWheelZoomDelta(ev: WheelZoomEventLike): number {
  let px = Number.isFinite(ev.deltaY) ? ev.deltaY : 0;
  if (ev.deltaMode === 1) {
    px *= 16;
  } else if (ev.deltaMode === 2) {
    px *= 120;
  }
  const clamped = Math.max(-120, Math.min(120, px));
  const scale = ev.ctrlKey ? 0.012 : 0.004;
  return clamped * scale;
}

/**
 * Supports both F5 (classic desktop) and F (laptop / MacBook-friendly without Fn)
 * to toggle between third-person and first-person camera modes.
 */
export function isCameraToggleKey(e: CameraKeyEventLike, typingInInput: boolean): boolean {
  if (e.repeat) {
    return false;
  }
  if (e.code === "F5") {
    return true;
  }
  if (e.code === "KeyF") {
    return !typingInInput && !e.ctrlKey && !e.metaKey && !e.altKey;
  }
  return false;
}

/**
 * Determines whether keydown should call preventDefault() to suppress macOS WKWebView
 * system alert beeps (NSBeep) during in-world controls, without blocking text inputs,
 * IME composition, or system Cmd/Ctrl/Alt shortcuts.
 */
export function shouldPreventInWorldKeyDefault(
  e: CameraKeyEventLike,
  opts: { inWorld: boolean; operationActive: boolean; typingInInput: boolean }
): boolean {
  if (e.code === "F5") {
    return true;
  }
  if (!opts.inWorld || opts.typingInInput || e.isComposing) {
    return false;
  }
  if (e.metaKey || e.ctrlKey || e.altKey) {
    return false;
  }
  if (opts.operationActive) {
    return true;
  }
  return IN_WORLD_GAME_KEY_CODES.has(e.code);
}

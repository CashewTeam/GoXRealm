import { describe, expect, test } from "bun:test";
import {
  computePhotoBubbleLayout,
  PHOTO_BUBBLE_DURATION_MS,
  PHOTO_BUBBLE_MAX_PHOTO_HEIGHT_PX,
  PHOTO_BUBBLE_MAX_PHOTO_WIDTH_PX,
} from "./photoBubble";

describe("photoBubble overhead layout", () => {
  test("defaults to 20 second display duration", () => {
    expect(PHOTO_BUBBLE_DURATION_MS).toBe(20_000);
  });

  test("preserves 4:3 photo aspect ratio cleanly within bounds", () => {
    const layout = computePhotoBubbleLayout(800, 600);
    expect(layout.photoWidth).toBe(PHOTO_BUBBLE_MAX_PHOTO_WIDTH_PX);
    expect(layout.photoHeight).toBe(PHOTO_BUBBLE_MAX_PHOTO_HEIGHT_PX);
    expect(layout.worldWidth / layout.worldHeight).toBeCloseTo(
      layout.canvasWidth / layout.canvasHeight,
      5
    );
    expect(layout.durationMs).toBe(20_000);
  });

  test("scales portrait photo by height cap without distortion", () => {
    const layout = computePhotoBubbleLayout(600, 1200);
    expect(layout.photoHeight).toBe(PHOTO_BUBBLE_MAX_PHOTO_HEIGHT_PX);
    expect(layout.photoWidth).toBe(210);
  });
});

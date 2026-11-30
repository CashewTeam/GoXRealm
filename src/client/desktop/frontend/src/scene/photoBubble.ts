import * as THREE from "three";

export const PHOTO_BUBBLE_DURATION_MS = 20_000;
export const PHOTO_BUBBLE_MAX_PHOTO_WIDTH_PX = 560;
export const PHOTO_BUBBLE_MAX_PHOTO_HEIGHT_PX = 420;
export const PHOTO_BUBBLE_PAD_X = 16;
export const PHOTO_BUBBLE_PAD_TOP = 16;
export const PHOTO_BUBBLE_HEADER_HEIGHT = 34;
export const PHOTO_BUBBLE_PAD_BOTTOM = 16;
export const PHOTO_BUBBLE_OUTER_MARGIN = 12;
export const PHOTO_BUBBLE_TAIL_HEIGHT = 18;
export const PHOTO_BUBBLE_TAIL_HALF_WIDTH = 14;
export const PHOTO_BUBBLE_WORLD_UNITS_PER_PX = 0.0024;

export interface PhotoBubbleLayout {
  photoWidth: number;
  photoHeight: number;
  boxWidth: number;
  boxHeight: number;
  canvasWidth: number;
  canvasHeight: number;
  worldWidth: number;
  worldHeight: number;
  durationMs: number;
}

function roundUpEven(n: number): number {
  const ceil = Math.ceil(n);
  return ceil % 2 === 0 ? ceil : ceil + 1;
}

/**
 * Computes pixel and proportional Three.js world dimensions for an overhead photo card
 * while preserving the captured photo's natural aspect ratio.
 */
export function computePhotoBubbleLayout(
  imgWidth: number,
  imgHeight: number,
  durationMs = PHOTO_BUBBLE_DURATION_MS
): PhotoBubbleLayout {
  const safeW = Number.isFinite(imgWidth) && imgWidth > 0 ? imgWidth : PHOTO_BUBBLE_MAX_PHOTO_WIDTH_PX;
  const safeH = Number.isFinite(imgHeight) && imgHeight > 0 ? imgHeight : PHOTO_BUBBLE_MAX_PHOTO_HEIGHT_PX;

  const scale = Math.min(
    PHOTO_BUBBLE_MAX_PHOTO_WIDTH_PX / safeW,
    PHOTO_BUBBLE_MAX_PHOTO_HEIGHT_PX / safeH,
    1
  );
  const upscale =
    safeW < 280 && safeH < 210
      ? Math.min(280 / safeW, 210 / safeH)
      : 1;
  const effScale = scale * (scale < 1 ? 1 : upscale);

  const photoWidth = Math.max(180, Math.round(safeW * effScale));
  const photoHeight = Math.max(120, Math.round(safeH * effScale));

  const boxWidth = photoWidth + PHOTO_BUBBLE_PAD_X * 2;
  const boxHeight =
    PHOTO_BUBBLE_PAD_TOP +
    PHOTO_BUBBLE_HEADER_HEIGHT +
    photoHeight +
    PHOTO_BUBBLE_PAD_BOTTOM;
  const canvasWidth = roundUpEven(boxWidth + PHOTO_BUBBLE_OUTER_MARGIN * 2);
  const canvasHeight = roundUpEven(
    boxHeight + PHOTO_BUBBLE_TAIL_HEIGHT + PHOTO_BUBBLE_OUTER_MARGIN * 2
  );

  const worldWidth = canvasWidth * PHOTO_BUBBLE_WORLD_UNITS_PER_PX;
  const worldHeight = canvasHeight * PHOTO_BUBBLE_WORLD_UNITS_PER_PX;

  return {
    photoWidth,
    photoHeight,
    boxWidth,
    boxHeight,
    canvasWidth,
    canvasHeight,
    worldWidth,
    worldHeight,
    durationMs,
  };
}

export function createPhotoBubbleSpriteFromImage(
  img: CanvasImageSource & { naturalWidth?: number; width?: number; naturalHeight?: number; height?: number },
  senderName: string,
  durationMs = PHOTO_BUBBLE_DURATION_MS
): { sprite: THREE.Sprite; worldHeight: number; durationMs: number } {
  const rawW = img.naturalWidth || img.width || PHOTO_BUBBLE_MAX_PHOTO_WIDTH_PX;
  const rawH = img.naturalHeight || img.height || PHOTO_BUBBLE_MAX_PHOTO_HEIGHT_PX;
  const layout = computePhotoBubbleLayout(rawW, rawH, durationMs);

  const canvas = document.createElement("canvas");
  canvas.width = layout.canvasWidth;
  canvas.height = layout.canvasHeight;
  const ctx = canvas.getContext("2d")!;

  const boxX = (layout.canvasWidth - layout.boxWidth) / 2;
  const boxY = PHOTO_BUBBLE_OUTER_MARGIN;
  const cardRadius = 20;
  const tailCenterX = layout.canvasWidth / 2;
  const tailTopY = boxY + layout.boxHeight - 1;
  const tailTipY = boxY + layout.boxHeight + PHOTO_BUBBLE_TAIL_HEIGHT;

  // Dark translucent glass frame
  ctx.beginPath();
  ctx.roundRect(boxX, boxY, layout.boxWidth, layout.boxHeight, cardRadius);
  ctx.fillStyle = "rgba(15, 23, 42, 0.92)";
  ctx.fill();
  ctx.lineWidth = 2.5;
  ctx.strokeStyle = "rgba(51, 230, 255, 0.72)";
  ctx.stroke();

  // Bottom pointer tail
  ctx.beginPath();
  ctx.moveTo(tailCenterX - PHOTO_BUBBLE_TAIL_HALF_WIDTH, tailTopY);
  ctx.lineTo(tailCenterX + PHOTO_BUBBLE_TAIL_HALF_WIDTH, tailTopY);
  ctx.lineTo(tailCenterX, tailTipY);
  ctx.closePath();
  ctx.fillStyle = "rgba(15, 23, 42, 0.92)";
  ctx.fill();

  // Header caption: camera glyph + sender name
  const title = `📷 ${(senderName || "Player").slice(0, 18)} 的现场视角`;
  ctx.fillStyle = "#a5f3fc";
  ctx.font = "600 20px 'Segoe UI', 'Microsoft YaHei', sans-serif";
  ctx.textAlign = "left";
  ctx.textBaseline = "middle";
  ctx.fillText(title, boxX + PHOTO_BUBBLE_PAD_X, boxY + PHOTO_BUBBLE_PAD_TOP + 12);

  // Rounded clipped photo content
  const photoX = boxX + PHOTO_BUBBLE_PAD_X;
  const photoY = boxY + PHOTO_BUBBLE_PAD_TOP + PHOTO_BUBBLE_HEADER_HEIGHT;
  ctx.save();
  ctx.beginPath();
  ctx.roundRect(photoX, photoY, layout.photoWidth, layout.photoHeight, 12);
  ctx.clip();
  ctx.drawImage(img, photoX, photoY, layout.photoWidth, layout.photoHeight);
  ctx.restore();

  ctx.beginPath();
  ctx.roundRect(photoX, photoY, layout.photoWidth, layout.photoHeight, 12);
  ctx.lineWidth = 1.5;
  ctx.strokeStyle = "rgba(255, 255, 255, 0.22)";
  ctx.stroke();

  const tex = new THREE.CanvasTexture(canvas);
  tex.colorSpace = THREE.SRGBColorSpace;
  tex.minFilter = THREE.LinearFilter;
  tex.magFilter = THREE.LinearFilter;
  tex.generateMipmaps = false;

  const mat = new THREE.SpriteMaterial({ map: tex, transparent: true, depthTest: false });
  const sprite = new THREE.Sprite(mat);
  sprite.center.set(0.5, 0);
  sprite.scale.set(layout.worldWidth, layout.worldHeight, 1);
  sprite.renderOrder = 10;

  return { sprite, worldHeight: layout.worldHeight, durationMs: layout.durationMs };
}

export function loadPhotoBubbleSprite(
  dataUrl: string,
  senderName: string,
  durationMs = PHOTO_BUBBLE_DURATION_MS
): Promise<{ sprite: THREE.Sprite; worldHeight: number; durationMs: number }> {
  return new Promise((resolve, reject) => {
    const img = new Image();
    img.onload = () => {
      try {
        resolve(createPhotoBubbleSpriteFromImage(img, senderName, durationMs));
      } catch (err) {
        reject(err);
      }
    };
    img.onerror = () => reject(new Error("Failed to decode overhead photo image"));
    img.src = dataUrl;
  });
}

import * as THREE from "three";

export const CHAT_BUBBLE_FONT = "600 28px 'Segoe UI', 'Microsoft YaHei', sans-serif";
export const CHAT_BUBBLE_FONT_SIZE = 28;
export const CHAT_BUBBLE_LINE_HEIGHT = 38;
export const CHAT_BUBBLE_PAD_X = 28;
export const CHAT_BUBBLE_PAD_Y = 18;
export const CHAT_BUBBLE_OUTER_MARGIN = 12;
export const CHAT_BUBBLE_TAIL_HEIGHT = 16;
export const CHAT_BUBBLE_TAIL_HALF_WIDTH = 12;
export const CHAT_BUBBLE_MIN_BOX_WIDTH = 136;
export const CHAT_BUBBLE_MAX_BOX_WIDTH = 656;
export const CHAT_BUBBLE_MAX_TEXT_WIDTH = CHAT_BUBBLE_MAX_BOX_WIDTH - CHAT_BUBBLE_PAD_X * 2;
export const CHAT_BUBBLE_MAX_LINES = 6;
export const CHAT_BUBBLE_WORLD_UNITS_PER_PX = 0.0036;

export interface ChatBubbleLayout {
  lines: string[];
  maxLineWidth: number;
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

function clampLineWithEllipsis(
  line: string,
  maxTextWidth: number,
  measureWidth: (s: string) => number
): string {
  const chars = Array.from(line);
  while (chars.length > 0 && measureWidth(chars.join("") + "…") > maxTextWidth) {
    chars.pop();
  }
  return chars.length > 0 ? chars.join("") + "…" : "…";
}

function isWordBoundaryToken(ch: string): boolean {
  return ch === " " || ch === "\t";
}

function isAsciiWordChar(ch: string): boolean {
  return /^[A-Za-z0-9_'.,!?;:/\\-]$/.test(ch);
}

/**
 * Wraps arbitrary chat text (CJK, Latin sentences, unbroken tokens, explicit newlines)
 * cleanly within `maxTextWidth`, capping output to `maxLines` with trailing ellipsis on overflow.
 */
export function wrapChatBubbleLines(
  rawText: string,
  maxTextWidth: number,
  measureWidth: (s: string) => number,
  maxLines = CHAT_BUBBLE_MAX_LINES
): string[] {
  const normalized = rawText.replace(/\r\n?/g, "\n").trim();
  if (!normalized) return [""];

  const paragraphs = normalized.split("\n");
  const allLines: string[] = [];
  let overflowed = false;

  for (let pIdx = 0; pIdx < paragraphs.length; pIdx++) {
    const para = paragraphs[pIdx];
    if (para === "") {
      if (allLines.length < maxLines) {
        allLines.push("");
      } else {
        overflowed = true;
      }
      continue;
    }

    const chars = Array.from(para);
    let current = "";

    for (let i = 0; i < chars.length; i++) {
      const ch = chars[i];
      if (current === "" && isWordBoundaryToken(ch)) {
        continue;
      }
      const candidate = current + ch;
      if (measureWidth(candidate) <= maxTextWidth || current === "") {
        current = candidate;
        continue;
      }

      // Prefer wrapping at the last space for multi-word Latin sentences without chopping words mid-way.
      let lineToPush = current;
      let nextLineStart = ch;
      if (isAsciiWordChar(ch)) {
        const lastSpaceIdx = current.lastIndexOf(" ");
        if (lastSpaceIdx > 0) {
          const prefix = current.slice(0, lastSpaceIdx).trimEnd();
          const carry = current.slice(lastSpaceIdx + 1);
          if (prefix.length > 0 && measureWidth(carry + ch) <= maxTextWidth) {
            lineToPush = prefix;
            nextLineStart = carry + ch;
          }
        }
      }

      if (allLines.length < maxLines) {
        allLines.push(lineToPush.trimEnd());
        current = isWordBoundaryToken(nextLineStart) ? "" : nextLineStart;
      } else {
        overflowed = true;
        break;
      }
    }

    if (overflowed) break;

    if (current.trimEnd().length > 0) {
      if (allLines.length < maxLines) {
        allLines.push(current.trimEnd());
      } else {
        overflowed = true;
        break;
      }
    }
  }

  if (allLines.length === 0) {
    return [""];
  }

  if (overflowed) {
    const lastIdx = allLines.length - 1;
    allLines[lastIdx] = clampLineWithEllipsis(allLines[lastIdx], maxTextWidth, measureWidth);
  }

  return allLines;
}

/**
 * Computes bubble canvas pixel dimensions and matching 1:1 aspect-ratio Three.js world dimensions
 * so single-line or multi-line chat bubbles never suffer vertical or horizontal sprite stretching.
 */
export function computeChatBubbleLayout(
  text: string,
  measureWidth: (s: string) => number
): ChatBubbleLayout {
  const lines = wrapChatBubbleLines(text, CHAT_BUBBLE_MAX_TEXT_WIDTH, measureWidth, CHAT_BUBBLE_MAX_LINES);
  let maxLineWidth = 0;
  for (const line of lines) {
    maxLineWidth = Math.max(maxLineWidth, measureWidth(line));
  }

  const boxWidth = Math.min(
    CHAT_BUBBLE_MAX_BOX_WIDTH,
    Math.max(CHAT_BUBBLE_MIN_BOX_WIDTH, Math.ceil(maxLineWidth) + CHAT_BUBBLE_PAD_X * 2)
  );
  const boxHeight = lines.length * CHAT_BUBBLE_LINE_HEIGHT + CHAT_BUBBLE_PAD_Y * 2;
  const canvasWidth = roundUpEven(boxWidth + CHAT_BUBBLE_OUTER_MARGIN * 2);
  const canvasHeight = roundUpEven(boxHeight + CHAT_BUBBLE_TAIL_HEIGHT + CHAT_BUBBLE_OUTER_MARGIN * 2);

  const worldWidth = canvasWidth * CHAT_BUBBLE_WORLD_UNITS_PER_PX;
  const worldHeight = canvasHeight * CHAT_BUBBLE_WORLD_UNITS_PER_PX;
  const trimmedLen = text.trim().length;
  const durationMs = Math.min(12000, Math.max(5200, 5200 + Math.max(0, trimmedLen - 20) * 65));

  return {
    lines,
    maxLineWidth,
    boxWidth,
    boxHeight,
    canvasWidth,
    canvasHeight,
    worldWidth,
    worldHeight,
    durationMs,
  };
}

export function createChatBubbleSprite(text: string): { sprite: THREE.Sprite; durationMs: number } {
  const canvas = document.createElement("canvas");
  const ctx = canvas.getContext("2d")!;
  ctx.font = CHAT_BUBBLE_FONT;

  const layout = computeChatBubbleLayout(text, (s) => ctx.measureText(s).width);

  canvas.width = layout.canvasWidth;
  canvas.height = layout.canvasHeight;
  // Resizing a canvas resets its 2D context state; re-apply font & typography settings explicitly.
  ctx.font = CHAT_BUBBLE_FONT;

  const boxX = (layout.canvasWidth - layout.boxWidth) / 2;
  const boxY = CHAT_BUBBLE_OUTER_MARGIN;
  const radius = 18;
  const tailCenterX = layout.canvasWidth / 2;
  const tailTopY = boxY + layout.boxHeight - 1;
  const tailTipY = boxY + layout.boxHeight + CHAT_BUBBLE_TAIL_HEIGHT;

  // Draw bubble pill + bottom pointer as one clean silhouette path
  ctx.beginPath();
  ctx.roundRect(boxX, boxY, layout.boxWidth, layout.boxHeight, radius);
  ctx.fillStyle = "rgba(255, 255, 255, 0.96)";
  ctx.fill();
  ctx.lineWidth = 2;
  ctx.strokeStyle = "rgba(15, 23, 42, 0.14)";
  ctx.stroke();

  ctx.beginPath();
  ctx.moveTo(tailCenterX - CHAT_BUBBLE_TAIL_HALF_WIDTH, tailTopY);
  ctx.lineTo(tailCenterX + CHAT_BUBBLE_TAIL_HALF_WIDTH, tailTopY);
  ctx.lineTo(tailCenterX, tailTipY);
  ctx.closePath();
  ctx.fillStyle = "rgba(255, 255, 255, 0.96)";
  ctx.fill();

  ctx.fillStyle = "#111827";
  ctx.textBaseline = "middle";
  const isSingleLine = layout.lines.length === 1;
  ctx.textAlign = isSingleLine ? "center" : "left";
  const textX = isSingleLine ? layout.canvasWidth / 2 : boxX + CHAT_BUBBLE_PAD_X;
  const firstLineCenterY = boxY + CHAT_BUBBLE_PAD_Y + CHAT_BUBBLE_LINE_HEIGHT / 2;

  for (let i = 0; i < layout.lines.length; i++) {
    ctx.fillText(layout.lines[i], textX, firstLineCenterY + i * CHAT_BUBBLE_LINE_HEIGHT);
  }

  const tex = new THREE.CanvasTexture(canvas);
  tex.colorSpace = THREE.SRGBColorSpace;
  tex.minFilter = THREE.LinearFilter;
  tex.magFilter = THREE.LinearFilter;
  tex.generateMipmaps = false;

  const mat = new THREE.SpriteMaterial({ map: tex, transparent: true, depthTest: false });
  const sprite = new THREE.Sprite(mat);
  // Bottom-center pivot ensures multi-line bubbles expand upward without overlapping NameTag
  sprite.center.set(0.5, 0);
  sprite.scale.set(layout.worldWidth, layout.worldHeight, 1);
  sprite.renderOrder = 2;
  return { sprite, durationMs: layout.durationMs };
}

export interface ThinkingBubbleHandle {
  sprite: THREE.Sprite;
  drawDots: (dotCount: number) => void;
  dispose: () => void;
}

export function formatThinkingBubbleText(baseText = "思考中", dotCount = 3): { label: string; dots: string } {
  const clean = baseText.trim().replace(/[.。…]+$/, "") || "思考中";
  const clamped = ((Math.max(1, Math.floor(dotCount)) - 1) % 3) + 1;
  return { label: clean, dots: ".".repeat(clamped) };
}

export function createThinkingBubbleSprite(baseText = "思考中"): ThinkingBubbleHandle {
  const canvas = document.createElement("canvas");
  const ctx = canvas.getContext("2d")!;
  ctx.font = CHAT_BUBBLE_FONT;

  const { label } = formatThinkingBubbleText(baseText, 3);
  const fullDisplay = `${label}...`;
  const iconWidth = 34;
  const maxTextWidth = Math.ceil(ctx.measureText(fullDisplay).width) + iconWidth;
  const boxWidth = Math.min(
    CHAT_BUBBLE_MAX_BOX_WIDTH,
    Math.max(180, maxTextWidth + CHAT_BUBBLE_PAD_X * 2)
  );
  const boxHeight = CHAT_BUBBLE_LINE_HEIGHT + CHAT_BUBBLE_PAD_Y * 2;
  const canvasWidth = roundUpEven(boxWidth + CHAT_BUBBLE_OUTER_MARGIN * 2);
  const canvasHeight = roundUpEven(boxHeight + CHAT_BUBBLE_TAIL_HEIGHT + CHAT_BUBBLE_OUTER_MARGIN * 2);

  canvas.width = canvasWidth;
  canvas.height = canvasHeight;

  const tex = new THREE.CanvasTexture(canvas);
  tex.colorSpace = THREE.SRGBColorSpace;
  tex.minFilter = THREE.LinearFilter;
  tex.magFilter = THREE.LinearFilter;
  tex.generateMipmaps = false;

  const boxX = (canvasWidth - boxWidth) / 2;
  const boxY = CHAT_BUBBLE_OUTER_MARGIN;
  const radius = 18;
  const tailCenterX = canvasWidth / 2;
  const tailTopY = boxY + boxHeight - 1;
  const tailTipY = boxY + boxHeight + CHAT_BUBBLE_TAIL_HEIGHT;
  const centerY = boxY + boxHeight / 2;

  const drawDots = (dotCount: number) => {
    const { dots } = formatThinkingBubbleText(label, dotCount);
    ctx.clearRect(0, 0, canvasWidth, canvasHeight);

    ctx.beginPath();
    ctx.roundRect(boxX, boxY, boxWidth, boxHeight, radius);
    ctx.fillStyle = "rgba(15, 23, 42, 0.92)";
    ctx.fill();
    ctx.lineWidth = 2.5;
    ctx.strokeStyle = "rgba(56, 189, 248, 0.85)";
    ctx.stroke();

    ctx.beginPath();
    ctx.moveTo(tailCenterX - CHAT_BUBBLE_TAIL_HALF_WIDTH, tailTopY);
    ctx.lineTo(tailCenterX + CHAT_BUBBLE_TAIL_HALF_WIDTH, tailTopY);
    ctx.lineTo(tailCenterX, tailTipY);
    ctx.closePath();
    ctx.fillStyle = "rgba(15, 23, 42, 0.92)";
    ctx.fill();

    // Cyan indicator dot on the left of the thinking label.
    const dotX = boxX + CHAT_BUBBLE_PAD_X + 8;
    ctx.beginPath();
    ctx.arc(dotX, centerY, 7, 0, Math.PI * 2);
    ctx.fillStyle = "#38bdf8";
    ctx.fill();

    ctx.font = CHAT_BUBBLE_FONT;
    ctx.fillStyle = "#e0f2fe";
    ctx.textBaseline = "middle";
    ctx.textAlign = "left";
    const labelX = boxX + CHAT_BUBBLE_PAD_X + iconWidth;
    ctx.fillText(label, labelX, centerY);

    ctx.fillStyle = "#38bdf8";
    const dotsX = labelX + ctx.measureText(label).width + 2;
    ctx.fillText(dots, dotsX, centerY);

    tex.needsUpdate = true;
  };

  drawDots(1);

  const mat = new THREE.SpriteMaterial({ map: tex, transparent: true, depthTest: false });
  const sprite = new THREE.Sprite(mat);
  sprite.center.set(0.5, 0);
  sprite.scale.set(
    canvasWidth * CHAT_BUBBLE_WORLD_UNITS_PER_PX,
    canvasHeight * CHAT_BUBBLE_WORLD_UNITS_PER_PX,
    1
  );
  sprite.renderOrder = 2;

  return {
    sprite,
    drawDots,
    dispose: () => {
      tex.dispose();
      mat.dispose();
    },
  };
}

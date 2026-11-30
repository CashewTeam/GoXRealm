import { describe, expect, test } from "bun:test";
import {
  CHAT_BUBBLE_MAX_TEXT_WIDTH,
  computeChatBubbleLayout,
  formatThinkingBubbleText,
  wrapChatBubbleLines,
} from "./chatBubble";

// Deterministic mock glyph metric: wide CJK = 28px, ASCII = 15px, space = 8px
function mockMeasureWidth(text: string): number {
  let width = 0;
  for (const ch of text) {
    if (ch === " ") {
      width += 8;
    } else if (ch.charCodeAt(0) <= 0x7f) {
      width += 15;
    } else {
      width += 28;
    }
  }
  return width;
}

describe("chatBubble multi-line wrap and 1:1 aspect ratio layout", () => {
  test("wraps long Chinese message into multiple lines without premature 36-char truncation", () => {
    const longZh =
      "这是一段超过三十六个字的完整中文测试消息，用来验证玩家头顶聊天气泡能够自动换行完整显示而不会被截断或者产生纵向拉伸变形。";
    const layout = computeChatBubbleLayout(longZh, mockMeasureWidth);

    expect(layout.lines.length).toBeGreaterThan(2);
    expect(layout.lines.length).toBeLessThanOrEqual(6);
    expect(layout.lines.join("")).toBe(longZh);
    for (const line of layout.lines) {
      expect(mockMeasureWidth(line)).toBeLessThanOrEqual(CHAT_BUBBLE_MAX_TEXT_WIDTH);
    }
  });

  test("wraps English words on space boundaries and splits overly long unbroken tokens safely", () => {
    const english =
      "Hello everyone in VRMLanServer! This sentence has multiple words so it should break cleanly at word boundaries instead of chopping words randomly.";
    const lines = wrapChatBubbleLines(english, 320, mockMeasureWidth);
    expect(lines.length).toBeGreaterThan(1);
    for (const line of lines) {
      expect(mockMeasureWidth(line)).toBeLessThanOrEqual(320);
    }

    const unbrokenToken = "A".repeat(80);
    const tokenLines = wrapChatBubbleLines(unbrokenToken, 320, mockMeasureWidth);
    expect(tokenLines.length).toBeGreaterThan(1);
    for (const line of tokenLines) {
      expect(mockMeasureWidth(line)).toBeLessThanOrEqual(320);
    }
  });

  test("caps at maxLines (6) with trailing ellipsis while keeping width within limit", () => {
    const huge = "测试多行溢出换行文本。".repeat(25);
    const lines = wrapChatBubbleLines(huge, CHAT_BUBBLE_MAX_TEXT_WIDTH, mockMeasureWidth, 6);
    expect(lines.length).toBe(6);
    expect(lines[5].endsWith("…")).toBe(true);
    for (const line of lines) {
      expect(mockMeasureWidth(line)).toBeLessThanOrEqual(CHAT_BUBBLE_MAX_TEXT_WIDTH);
    }
  });

  test("preserves exact 1:1 pixel-to-world aspect ratio across 1-line and multi-line bubbles", () => {
    const shortLayout = computeChatBubbleLayout("你好", mockMeasureWidth);
    const multiLayout = computeChatBubbleLayout(
      "第一行比较长一点的文本用来扩展气泡宽度\n第二行测试多行高度\n第三行继续测试比例一致性",
      mockMeasureWidth
    );

    const shortCanvasRatio = shortLayout.canvasWidth / shortLayout.canvasHeight;
    const shortWorldRatio = shortLayout.worldWidth / shortLayout.worldHeight;
    expect(Math.abs(shortWorldRatio - shortCanvasRatio)).toBeLessThan(1e-6);

    const multiCanvasRatio = multiLayout.canvasWidth / multiLayout.canvasHeight;
    const multiWorldRatio = multiLayout.worldWidth / multiLayout.worldHeight;
    expect(Math.abs(multiWorldRatio - multiCanvasRatio)).toBeLessThan(1e-6);

    expect(multiLayout.canvasHeight).toBeGreaterThan(shortLayout.canvasHeight);
    expect(multiLayout.worldHeight).toBeGreaterThan(shortLayout.worldHeight);
    expect(shortLayout.durationMs).toBe(5200);
    expect(multiLayout.durationMs).toBeGreaterThan(5200);
  });

  test("formats thinking bubble base label and cycles animated dots", () => {
    expect(formatThinkingBubbleText("", 1)).toEqual({ label: "思考中", dots: "." });
    expect(formatThinkingBubbleText("思考中...", 2)).toEqual({ label: "思考中", dots: ".." });
    expect(formatThinkingBubbleText("正在整理", 3)).toEqual({ label: "正在整理", dots: "..." });
    expect(formatThinkingBubbleText("思考中", 4)).toEqual({ label: "思考中", dots: "." });
  });
});

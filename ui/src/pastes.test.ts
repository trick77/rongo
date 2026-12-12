import { describe, it, expect } from "vitest";
import {
  PASTE_CHAR_THRESHOLD,
  PASTE_LINE_THRESHOLD,
  MAX_QUESTION_BYTES,
  byteLength,
  fold,
  shouldCollapse,
  stagePaste,
  strip,
} from "./pastes";

describe("shouldCollapse", () => {
  it("leaves a paragraph inline and folds a wall", () => {
    expect(shouldCollapse("a".repeat(PASTE_CHAR_THRESHOLD))).toBe(false);
    expect(shouldCollapse("a".repeat(PASTE_CHAR_THRESHOLD + 1))).toBe(true);
  });

  it("folds on lines as well as on length", () => {
    expect(
      shouldCollapse(Array(PASTE_LINE_THRESHOLD).fill("x").join("\n")),
    ).toBe(false);
    expect(
      shouldCollapse(
        Array(PASTE_LINE_THRESHOLD + 1)
          .fill("x")
          .join("\n"),
      ),
    ).toBe(true);
  });
});

describe("byteLength", () => {
  it("measures UTF-8 bytes, which is what the server counts", () => {
    expect(byteLength("ä")).toBe(2);
    expect(byteLength("a")).toBe(1);
    expect(MAX_QUESTION_BYTES).toBe(32768);
  });
});

describe("stagePaste", () => {
  it("trims the block and counts its lines", () => {
    expect(stagePaste("  panic: boom\nmain.go:12\n\n")).toEqual({
      text: "panic: boom\nmain.go:12",
      lines: 2,
    });
  });
});

describe("fold and strip", () => {
  const trace = { text: "panic: boom\nmain.go:12", lines: 2 };
  const log = { text: "[info] started\n[warn] slow", lines: 2 };

  it("joins the typed text and the pastes with a blank line", () => {
    expect(fold("Why? ", [trace])).toBe("Why?\n\npanic: boom\nmain.go:12");
  });

  it("strips what fold joined, in order", () => {
    const q = fold("Why?", [trace, log]);
    expect(strip(q, [trace, log])).toEqual({
      typed: "Why?",
      matched: [true, true],
    });
  });

  it("leaves a block inline when it is not where fold put it", () => {
    // Never drawn twice: a block that does not match the tail stays in the
    // prose and gets no chip.
    expect(strip("Why?\n\npanic: boom\nmain.go:12", [log])).toEqual({
      typed: "Why?\n\npanic: boom\nmain.go:12",
      matched: [false],
    });
  });
});

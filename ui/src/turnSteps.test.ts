import { describe, it, expect } from "vitest";
import { withStep, type Turn } from "./turns";

const turn = (): Turn => ({ steps: [] }) as unknown as Turn;

describe("withStep", () => {
  it("puts the steps on the browser's clock from the least delayed arrival", () => {
    // The first event came 4s late, the second on time (arrival equals its
    // server time plus a clock offset of 100ms): the offset is the smaller one.
    let t = withStep(turn(), "understanding", 5_000, 1_000);
    t = withStep(t, "searching", 71_100, 71_000);
    expect(t.steps[0].at).toBe(1_100);
    expect(t.steps[1].at).toBe(71_100);
  });
});

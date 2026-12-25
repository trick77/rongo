import { describe, it, expect } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import PasteChip from "./PasteChip";

const trace = "panic: boom\nmain.go:12\nmain.go:30";

describe("PasteChip", () => {
  it("opens the text under the chip on a click, and closes it again", async () => {
    render(<PasteChip text={trace} lines={3} />);
    const user = userEvent.setup();

    await user.click(
      screen.getByRole("button", { name: "Pasted text · 3 lines" }),
    );

    expect(
      screen
        .getByRole("button", { name: "Pasted text · 3 lines" })
        .getAttribute("aria-expanded"),
    ).toBe("true");
    expect(screen.getByText(trace, { collapseWhitespace: false }).tagName).toBe(
      "PRE",
    );

    await user.click(
      screen.getByRole("button", { name: "Pasted text · 3 lines" }),
    );
    expect(screen.queryByText(trace, { collapseWhitespace: false })).toBeNull();
  });
});

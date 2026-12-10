import { describe, it, expect, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";

import MemoryProposal from "./MemoryProposal";
import type { TurnProposal } from "../turns";

const offer: TurnProposal = {
  text: "Never draw flowchart diagrams.",
  scope: "shop",
  replaced: ["Always draw one."],
  removed: [],
  alone: true,
  scopeDropped: "",
};

describe("MemoryProposal", () => {
  it("asks in ochre, names the rule and where it holds, and offers both answers", () => {
    const onRemember = vi.fn();
    const onDecline = vi.fn();
    render(
      <MemoryProposal
        proposal={offer}
        busy={false}
        onRemember={onRemember}
        onDecline={onDecline}
      />,
    );
    const title = screen.getByText("Remember this rule?");
    expect(title.className).toContain("text-ochre");
    expect(title.closest(".border-ochre")).toBeTruthy();
    expect(screen.getByText("shop")).toBeTruthy();
    expect(screen.getByText(/replaces "Always draw one\."/)).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Remember" }));
    fireEvent.click(screen.getByRole("button", { name: "No" }));
    expect(onRemember).toHaveBeenCalledOnce();
    expect(onDecline).toHaveBeenCalledOnce();
  });

  it("says before the reader decides that an unindexed scope holds everywhere", () => {
    render(
      <MemoryProposal
        proposal={{ ...offer, scope: "", scopeDropped: "warehouse" }}
        busy={false}
        onRemember={() => {}}
        onDecline={() => {}}
      />,
    );
    expect(
      screen.getByText(
        "warehouse is not indexed, so it would apply everywhere",
      ),
    ).toBeTruthy();
  });

  it("asks about forgetting when the turn only forgets", () => {
    render(
      <MemoryProposal
        proposal={{
          ...offer,
          text: "",
          replaced: [],
          removed: ["Keep it short."],
        }}
        busy={false}
        onRemember={() => {}}
        onDecline={() => {}}
      />,
    );
    expect(screen.getByText("Forget this rule?")).toBeTruthy();
    expect(screen.getByText(/Forgets "Keep it short\."/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Forget" })).toBeTruthy();
  });

  it("folds under its chevron, and locks while a turn runs", () => {
    render(
      <MemoryProposal
        proposal={{ ...offer, error: "Memory is full." }}
        busy
        onRemember={() => {}}
        onDecline={() => {}}
      />,
    );
    expect(screen.getByRole("alert").textContent).toBe("Memory is full.");
    expect(
      (screen.getByRole("button", { name: "Remember" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: /Remember this rule/ }));
    expect(screen.queryByRole("button", { name: "Remember" })).toBeNull();
  });
});

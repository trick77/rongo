import { describe, it, expect, vi, afterEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";

import MemoryChip from "./MemoryChip";
import type { TurnMemory } from "../turns";

afterEach(() => vi.unstubAllGlobals());

const kept: TurnMemory = {
  id: 7,
  text: "Never draw flowchart diagrams.",
  scope: "",
  replaced: [],
  removed: [],
  scopeDropped: "",
};

describe("MemoryChip", () => {
  it("says what was remembered, with a way back", () => {
    render(<MemoryChip memory={kept} />);
    expect(screen.getByText("Remembered")).toBeTruthy();
    expect(screen.getByText("Never draw flowchart diagrams.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Undo" })).toBeTruthy();
  });

  it("undo deletes the rule and says so, once", async () => {
    const mock = vi.fn(async () => ({ ok: true, status: 204 }));
    vi.stubGlobal("fetch", mock);
    render(<MemoryChip memory={kept} />);

    fireEvent.click(screen.getByRole("button", { name: "Undo" }));

    await screen.findByText("Forgotten");
    expect(mock).toHaveBeenCalledWith("/api/memory/7", { method: "DELETE" });
    expect(screen.queryByRole("button", { name: "Undo" })).toBeNull();
  });

  it("keeps the rule when the server refuses", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({ ok: false, status: 500 })),
    );
    render(<MemoryChip memory={kept} />);

    fireEvent.click(screen.getByRole("button", { name: "Undo" }));

    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Undo" })).toBeTruthy(),
    );
    expect(screen.queryByText("Forgotten")).toBeNull();
  });

  it("read-only shows the rule and no undo", () => {
    render(<MemoryChip memory={kept} readOnly />);
    expect(screen.getByText("Never draw flowchart diagrams.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Undo" })).toBeNull();
  });
});

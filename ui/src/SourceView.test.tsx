import { describe, it, expect, vi, afterEach } from "vitest";
import { serve } from "./__tests__/helpers";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import SourceView from "./SourceView";

const source = {
  marker: 2,
  repo: "peeq",
  branch: "master",
  path: "backend/internal/sched/sched.go",
  start_line: 3,
  end_line: 4,
  sha: "0123abcdef",
};

afterEach(() => vi.unstubAllGlobals());

describe("SourceView", () => {
  it("asks for the file at the cited commit and marks the cited lines", async () => {
    const fetchMock = serve(200, {
      repo: "peeq",
      branch: "master",
      path: source.path,
      sha: "0123abcdef",
      content:
        "package sched\n\nfunc One() {}\nfunc Two() {}\nfunc Three() {}\n",
    });

    render(<SourceView source={source} onClose={() => {}} />);

    // A code line is split into coloured spans, so it is found by its number.
    await waitFor(() =>
      expect(document.querySelector('[data-line="3"]')).not.toBeNull(),
    );
    const url = String((fetchMock.mock.calls[0] as unknown[])[0]);
    expect(url).toContain("repo=peeq");
    expect(url).toContain("path=backend%2Finternal%2Fsched%2Fsched.go");
    expect(url).toContain("sha=0123abcdef");

    const hits = document.querySelectorAll("[data-hit]");
    expect(Array.from(hits).map((h) => h.getAttribute("data-line"))).toEqual([
      "3",
      "4",
    ]);
    // The trailing newline is not a sixth, empty line.
    expect(document.querySelectorAll("[data-line]").length).toBe(5);
    // Coloured by the file's language, the line text itself unchanged.
    expect(
      document.querySelector('[data-line="3"] .hljs-keyword')?.textContent,
    ).toBe("func");
    expect(document.querySelector('[data-line="3"]')?.textContent).toBe(
      "3func One() {}",
    );
    const dialog = screen.getByRole("dialog");
    expect(dialog.textContent).toContain("sched.go");
    expect(dialog.textContent).toContain("0123abc");
    expect(dialog.textContent).toContain("lines 3–4");
  });

  // The viewer used to open on the tails of long lines now and then, header
  // and line numbers scrolled out of sight to the left: scrollIntoView's
  // inline default of "nearest" leaves a sheet that is already scrolled
  // sideways alone. The scroll asks for the left edge outright, and the
  // sheet's one grid column is pinned so nothing inside can widen it.
  it("opens at the left edge of the cited lines", async () => {
    serve(200, {
      content: "package sched\n\nfunc One() {}\nfunc Two() {}\n",
      sha: "0123abcdef",
      branch: "master",
    });
    // jsdom has no scrollIntoView; the stub goes away again so the other
    // tests keep exercising the guard.
    const scrollIntoView = vi.fn();
    Element.prototype.scrollIntoView = scrollIntoView;
    try {
      render(<SourceView source={source} onClose={() => {}} />);
      await waitFor(() => expect(scrollIntoView).toHaveBeenCalledTimes(1));

      expect(scrollIntoView).toHaveBeenCalledWith({
        block: "start",
        inline: "start",
      });
      expect(screen.getByRole("dialog").className).toContain(
        "grid-cols-[minmax(0,1fr)]",
      );
    } finally {
      delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView;
    }
  });

  it("shows the server's reason when the file cannot be shown", async () => {
    serve(404, "This file is not in Rongo's checkout at the cited commit.");

    render(<SourceView source={source} onClose={() => {}} />);

    await waitFor(() => {
      expect(screen.getByRole("alert").textContent).toContain(
        "not in Rongo's checkout",
      );
    });
  });

  it("keeps Tab inside the dialog", async () => {
    serve(200, { content: "x\n", sha: "0123abcdef", branch: "master" });
    const user = userEvent.setup();

    render(<SourceView source={source} onClose={() => {}} />);
    await screen.findByText("x");

    await user.tab();
    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: "Close" }),
    );
    await user.tab({ shift: true });
    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: "Close" }),
    );
  });

  it("closes on a tap beside the dialog, not on one inside it", async () => {
    // On the click, not on the press: closing on the pointerdown would take
    // the overlay away before the click, which then lands on the citation row
    // under the scrim and opens the viewer again.
    serve(200, { content: "x\n", sha: "0123abcdef", branch: "master" });
    const onClose = vi.fn();

    render(<SourceView source={source} onClose={onClose} />);
    const dialog = screen.getByRole("dialog");
    const scrim = dialog.parentElement!;

    fireEvent.pointerDown(dialog);
    fireEvent.click(dialog);
    expect(onClose).not.toHaveBeenCalled();

    fireEvent.pointerDown(scrim);
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.click(scrim);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("takes a drag across the edge for a drag, not a cancel", async () => {
    // Selecting a line of code and letting go over the scrim, and the same
    // gesture the other way round. The click of either lands on the scrim,
    // because that is what the press and the release have in common.
    serve(200, { content: "x\n", sha: "0123abcdef", branch: "master" });
    const onClose = vi.fn();

    render(<SourceView source={source} onClose={onClose} />);
    const dialog = screen.getByRole("dialog");
    const scrim = dialog.parentElement!;

    fireEvent.pointerDown(dialog);
    fireEvent.pointerUp(scrim);
    fireEvent.click(scrim);
    expect(onClose).not.toHaveBeenCalled();

    fireEvent.pointerDown(scrim);
    fireEvent.pointerUp(dialog);
    fireEvent.click(scrim);
    expect(onClose).not.toHaveBeenCalled();
  });
});

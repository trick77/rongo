import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { strict } from "./__tests__/helpers";
import ThreadView from "./ThreadView";
import { freshTurn, type Audience, type Citation, type Turn } from "./turns";

// jsdom lays nothing out, so the few measures the margin is built from are
// given here: a column with room for it, markers at fixed heights, and notes
// 40px tall.
const markerTop: Record<string, number> = { "1": 100, "2": 110, "3": 400 };
let columnWidth = 1000;

beforeEach(() => {
  columnWidth = 1000;
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      disconnect() {}
    },
  );
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(
    () => columnWidth,
  );
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(40);
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(
    function (this: Element) {
      const marker = this.getAttribute("data-marker");
      return { top: marker ? markerTop[marker] : 0 } as DOMRect;
    },
  );
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const file = (marker: number, path: string): Citation => ({
  marker,
  repo: "billing-core",
  branch: "main",
  path,
  start_line: 2,
  end_line: 3,
  sha: "0123abcdef",
});

function answered(audience: Audience, citations: Citation[]): Turn {
  return {
    ...freshTurn("Which invoices are skipped?", audience, "en"),
    text: "Planned ones [1], paid ones [2].\n\nThe rest is dunned [3].",
    done: true,
    live: false,
    messageId: 7,
    citations,
  };
}

const three = [
  file(1, "src/Scheduler.java"),
  file(2, "src/Invoice.java"),
  file(3, "src/Dunning.java"),
];

const view = (turn: Turn, onOpenSource = vi.fn(), endpoint?: string) => {
  strict(
    <ThreadView
      turns={[turn]}
      onOpenSource={onOpenSource}
      sourceEndpoint={endpoint}
      threadKey="t"
    />,
  );
  return onOpenSource;
};

const margin = () => screen.queryByRole("complementary", { name: "Sources" });
const noteTop = (n: number) =>
  margin()!.querySelector<HTMLElement>(`[data-note="${n}"]`)!.style.top;

describe("sources in the margin", () => {
  it("stand at the height of their markers, pushed down where two are close", () => {
    view(answered("dev", three));

    expect(noteTop(1)).toBe("94px");
    // Its marker is 10px below the first, the note above is 40px tall.
    expect(noteTop(2)).toBe("148px");
    expect(noteTop(3)).toBe("394px");
  });

  it("put a source whose marker is not in the text last", () => {
    view(answered("dev", [file(9, "src/Lost.java"), ...three]));

    expect(noteTop(9)).toBe("448px");
    const names = within(margin()!)
      .getAllByRole("button")
      .map((b) => b.textContent);
    expect(names[3]).toContain("Lost.java");
  });

  it("are a Developer's unasked, and an Analyst's on request", async () => {
    view(answered("ba", three));
    expect(margin()).toBeNull();
    expect(document.querySelector("[data-marker]")).toBeNull();

    await userEvent.click(
      screen.getByRole("button", { name: "3 sources in billing-core" }),
    );
    expect(margin()).toBeTruthy();
    expect(document.querySelectorAll("[data-marker]")).toHaveLength(3);

    await userEvent.click(screen.getByRole("button", { name: "Hide sources" }));
    expect(margin()).toBeNull();
  });

  it("give way to the list where the column has no room", async () => {
    columnWidth = 600;
    const open = view(answered("dev", three));
    expect(margin()).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: /^3 sources/ }));
    const list = screen.getByRole("list", { name: "Sources" });
    await userEvent.click(within(list).getAllByRole("button")[1]);
    expect(open).toHaveBeenCalledWith(three[1]);
  });

  it("light up under their marker", () => {
    view(answered("dev", three));
    const note = within(margin()!).getAllByRole("button")[0];
    const marker = document.querySelector('[data-marker="1"]')!;

    fireEvent.mouseEnter(marker);
    expect(note.className).toContain(" bg-active");
    fireEvent.mouseLeave(marker);
    expect(note.className).not.toContain(" bg-active");
  });

  it("unfold the cited lines, read from the page's own endpoint", async () => {
    const fetched = vi.fn(async (_url: string) => ({
      ok: true,
      status: 200,
      json: async () => ({ content: "one\ntwo\nthree\nfour\n", sha: "0123" }),
    }));
    vi.stubGlobal("fetch", fetched);
    const open = view(answered("dev", three), vi.fn(), "/api/shares/x/source");

    const note = within(margin()!).getAllByRole("button")[0];
    await userEvent.click(note);
    expect(await screen.findByText("two")).toBeTruthy();
    expect(screen.getByText("three")).toBeTruthy();
    expect(screen.queryByText("one")).toBeNull();
    expect(screen.queryByText("four")).toBeNull();
    expect(fetched.mock.calls[0][0]).toMatch(/^\/api\/shares\/x\/source\?/);

    await userEvent.click(
      screen.getByRole("button", { name: "Open the whole file" }),
    );
    expect(open).toHaveBeenCalledWith(three[0]);
  });

  it("say so when the cited lines are gone, and when the file cannot be read", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({
        ok: true,
        status: 200,
        json: async () => ({ content: "one\n" }),
      })),
    );
    view(answered("dev", three));
    const [first, second] = within(margin()!).getAllByRole("button");
    await userEvent.click(first);
    expect(await screen.findByText(/no longer has these lines/)).toBeTruthy();

    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        throw new TypeError("offline");
      }),
    );
    await userEvent.click(second);
    expect((await screen.findByRole("alert")).textContent).toBe(
      "The connection was lost.",
    );
  });

  it("open a commit where its diff is, having no lines to unfold", async () => {
    const commit: Citation = {
      ...file(1, ""),
      kind: "commit",
      subject: "Skip planned invoices",
      committed_at: "2026-09-17T10:00:00Z",
    };
    const open = view(answered("dev", [commit]));

    const note = within(margin()!).getByRole("button");
    expect(note.textContent).toContain("billing-core, 0123abc, 2026-09-17");
    await userEvent.click(note);
    expect(open).toHaveBeenCalledWith(commit);
  });
});

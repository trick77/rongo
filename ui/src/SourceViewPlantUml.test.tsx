import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

// The engine stands in as in plantuml.test.ts; the drawing itself is checked
// in a browser.
const renderToString = vi.fn();
vi.mock("@plantuml/core", () => ({ renderToString }));
vi.mock("@plantuml/core/themes.js", () => ({}));

import SourceView from "./SourceView";

const source = {
  marker: 1,
  repo: "shop",
  branch: "main",
  path: "doc/Order.puml",
  start_line: 2,
  end_line: 2,
  sha: "0123abcdef",
};

function serve(content: string) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => ({
      ok: true,
      status: 200,
      json: async () => ({ content, sha: "0123abcdef", branch: "main" }),
    })),
  );
}

beforeEach(() => {
  (globalThis as Record<string, unknown>).Viz = {};
  renderToString.mockReset();
});
afterEach(() => vi.unstubAllGlobals());

describe("SourceView on a PlantUML file", () => {
  it("opens as the picture, and the source with the cited lines is one click away", async () => {
    serve("@startuml\nUser -> Api : order\n@enduml\n");
    renderToString.mockImplementation((_l: string[], ok: (s: string) => void) =>
      ok('<svg xmlns="http://www.w3.org/2000/svg"><text>order</text></svg>'),
    );
    const user = userEvent.setup();

    render(<SourceView source={source} onClose={() => {}} />);

    const picture = await screen.findByRole("img", { name: "Diagram" });
    expect(picture.querySelector("svg text")?.textContent).toBe("order");
    expect(document.querySelector("[data-line]")).toBeNull();
    expect(
      screen
        .getByRole("button", { name: "Diagram" })
        .getAttribute("aria-pressed"),
    ).toBe("true");

    await user.click(screen.getByRole("button", { name: "Source" }));

    expect(screen.queryByRole("img", { name: "Diagram" })).toBeNull();
    const hits = document.querySelectorAll("[data-hit]");
    expect(Array.from(hits).map((h) => h.getAttribute("data-line"))).toEqual([
      "2",
    ]);
  });

  it("offers the source when the engine fails", async () => {
    serve("@startuml\nbroken engine\n@enduml\n");
    renderToString.mockImplementation(
      (_l: string[], _ok: unknown, fail: (m: string) => void) =>
        fail("no canvas"),
    );
    const user = userEvent.setup();

    render(<SourceView source={source} onClose={() => {}} />);

    expect((await screen.findByRole("alert")).textContent).toContain(
      "no canvas",
    );
    await user.click(screen.getByRole("button", { name: "Show the source" }));
    await waitFor(() =>
      expect(document.querySelector('[data-line="2"]')).not.toBeNull(),
    );
  });

  describe("downloads", () => {
    let saved: { name: string; blob: Blob }[];
    beforeEach(() => {
      saved = [];
      let blob: Blob | null = null;
      Object.defineProperty(URL, "createObjectURL", {
        value: (b: Blob) => ((blob = b), "blob:x"),
        configurable: true,
      });
      Object.defineProperty(URL, "revokeObjectURL", {
        value: () => {},
        configurable: true,
      });
      vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(
        function (this: HTMLAnchorElement) {
          saved.push({ name: this.download, blob: blob as unknown as Blob });
        },
      );
    });
    afterEach(() => vi.restoreAllMocks());

    it("takes each picture away as an SVG on white, named after the file", async () => {
      // Text of its own: drawings are kept per text for the session.
      serve("@startuml\nSave -> A\n@enduml\n@startuml\nC -> D\n@enduml\n");
      renderToString.mockImplementation(
        (l: string[], ok: (s: string) => void) =>
          ok(
            `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 20"><text>${l[1]}</text></svg>`,
          ),
      );
      const user = userEvent.setup();

      render(<SourceView source={source} onClose={() => {}} />);
      await screen.findByRole("img", { name: "Diagram 1 of 2" });
      await user.click(
        screen.getByRole("button", { name: "Diagram 1 of 2: download SVG" }),
      );
      await user.click(
        screen.getByRole("button", { name: "Diagram 2 of 2: download SVG" }),
      );

      expect(saved.map((s) => s.name)).toEqual(["Order.svg", "Order-2.svg"]);
      const text = await saved[1].blob.text();
      expect(text).toContain(
        '<rect x="0" y="0" width="40" height="20" fill="#FFFFFF"/>',
      );
      expect(text).toContain("C -&gt; D");
    });
  });
});

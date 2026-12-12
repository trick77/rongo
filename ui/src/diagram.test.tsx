import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, fireEvent, waitFor } from "@testing-library/react";

// The drawing is the package's (@trick77/diagram, tested there): what is
// under test here is rongo's side of it, the legacy JSON fence, the card's
// wiring and the full view in rongo's overlay. draw stands in for the
// package's: it answers with an own drawing, a renderer drawing or a
// refusal, by the source.
const draw = vi.fn(async (src: string) => {
  if (src.includes("bad")) return { error: "Parse error on line 1" };
  if (src.includes("themeCSS")) return { error: "unsafe: a url()" };
  if (src.startsWith("classDiagram"))
    return { svg: '<svg data-by="renderer"><g class="drawn"></g></svg>' };
  return {
    svg: '<svg viewBox="0 0 300 120" width="300"><g class="drawn"></g></svg>',
    own: true as const,
  };
});
// Hoisted: diagram.tsx calls it as it is imported.
const { configure } = vi.hoisted(() => ({ configure: vi.fn() }));
vi.mock("@trick77/diagram/mermaid", async (original) => ({
  ...(await original<typeof import("@trick77/diagram/mermaid")>()),
  draw: (src: string) => draw(src),
  configure: (o: unknown) => configure(o),
}));

import { unsafeSource } from "@trick77/diagram/mermaid";
import Diagram, {
  diagramSource,
  parseDiagram,
  type FlowSpec,
  type SequenceSpec,
} from "./diagram";

// Read at import, before beforeEach clears the mocks.
const configured = configure.mock.calls.slice();

beforeEach(() => {
  draw.mockClear();
});

describe("the package's drawing", () => {
  it("names every drawing rongo's, so its ids stay apart from the page's", () => {
    expect(configured).toEqual([[{ ids: "rongo-diagram" }]]);
  });
});

describe("parseDiagram", () => {
  it("accepts a flow and a sequence, defaulting kind", () => {
    const f = parseDiagram(
      JSON.stringify({
        type: "flow",
        nodes: [{ id: "a", label: "x" }],
        edges: [],
      }),
    );
    expect(f).toEqual({
      type: "flow",
      nodes: [{ id: "a", label: "x", kind: "step" }],
      edges: [],
    });
    const s = parseDiagram(
      JSON.stringify({
        type: "sequence",
        actors: [{ id: "u", label: "UI" }],
        steps: [{ from: "u", to: "u", label: "tick" }],
      }),
    );
    expect(s?.type).toBe("sequence");
    expect((s as SequenceSpec).steps[0]).toEqual({
      from: "u",
      to: "u",
      label: "tick",
      kind: "call",
    });
  });

  it("returns null only when there is nothing to draw", () => {
    const bad = [
      "{not json",
      '"a string"',
      '{"type":"pie","nodes":[],"edges":[]}',
      '{"type":"flow","nodes":[],"edges":[]}',
      '{"type":"flow","nodes":[{"id":"a","label":5}],"edges":[]}',
      '{"type":"sequence","actors":[],"steps":[]}',
    ];
    for (const b of bad) expect(parseDiagram(b), b).toBeNull();
  });

  it("drops the element it cannot read and draws the rest", () => {
    const unknownKind = parseDiagram(
      '{"type":"flow","nodes":[{"id":"a","label":"x","kind":"blob"}],"edges":[]}',
    ) as FlowSpec;
    expect(unknownKind.nodes[0].kind).toBe("step");

    const dupe = parseDiagram(
      '{"type":"flow","nodes":[{"id":"a","label":"x"},{"id":"a","label":"y"}],"edges":[]}',
    ) as FlowSpec;
    expect(dupe.nodes).toHaveLength(1);
    expect(dupe.nodes[0].label).toBe("x");

    const danglingEdge = parseDiagram(
      '{"type":"flow","nodes":[{"id":"a","label":"x"}],"edges":[{"from":"a","to":"zz"}]}',
    ) as FlowSpec;
    expect(danglingEdge.nodes).toHaveLength(1);
    expect(danglingEdge.edges).toHaveLength(0);

    const shout = parseDiagram(
      '{"type":"sequence","actors":[{"id":"u","label":"UI"}],"steps":[{"from":"u","to":"u","label":"x","kind":"shout"}]}',
    ) as SequenceSpec;
    expect(shout.steps[0].kind).toBe("call");

    const danglingStep = parseDiagram(
      '{"type":"sequence","actors":[{"id":"u","label":"UI"}],"steps":[{"from":"u","to":"v","label":"x"}]}',
    ) as SequenceSpec;
    expect(danglingStep.actors).toHaveLength(1);
    expect(danglingStep.steps).toHaveLength(0);
  });
});

describe("diagramSource", () => {
  it("converts the older JSON spec whatever the fence says", () => {
    const body = '{"type":"flow","nodes":[{"id":"a","label":"x"}],"edges":[]}';
    for (const tag of ["diagram", "json", ""]) {
      expect(diagramSource(tag, body), tag).toBe('flowchart TD\n    a["x"]');
    }
  });

  it("hands the renderer a stored spec its gate lets through", () => {
    // A URL or a backslash in one stored label must not cost the picture.
    const body =
      '{"type":"flow","nodes":[{"id":"a","label":"GET https://api/x"},{"id":"b","label":"C:\\\\conf"}],"edges":[{"from":"a","to":"b"}]}';
    expect(unsafeSource(diagramSource("diagram", body)!)).toBeNull();
  });

  it("leaves code alone", () => {
    expect(diagramSource("json", '{"type":"config"}')).toBeNull();
    expect(diagramSource("go", "func main() {}")).toBeNull();
    // A spec the parser rejects is handed on, so the card can say it broke.
    expect(diagramSource("json", '{"type":"flow","nodes":[]}')).toBe(
      '{"type":"flow","nodes":[]}',
    );
  });
});

describe("Diagram", () => {
  it("says a picture is on its way, then draws it", async () => {
    const { container, getByText } = render(
      <Diagram src={"sequenceDiagram\n A->>B: hi"} />,
    );
    expect(getByText("Drawing the diagram…")).toBeTruthy();
    await waitFor(() =>
      expect(container.querySelector("svg .drawn")).toBeTruthy(),
    );
    expect(
      container.querySelector('[role="img"]')?.getAttribute("aria-label"),
    ).toBe("Sequence diagram");
  });

  it("says so when the renderer refuses the source, and keeps the source", async () => {
    const { getByText, container } = render(
      <Diagram src={"flowchart LR\n bad["} />,
    );
    await waitFor(() =>
      expect(getByText("Diagram could not be drawn")).toBeTruthy(),
    );
    expect(container.querySelector("details pre code")?.textContent).toBe(
      "flowchart LR\n bad[",
    );
    expect(container.querySelector("svg")).toBeNull();
  });

  it("says why: a parse error and a refused source read apart", async () => {
    // A source the renderer could make fetch is refused on purpose; read
    // as a parse error it would look like a model's mistake.
    const broken = render(<Diagram src={"flowchart LR\n bad["} />);
    expect(await broken.findByText("Parse error on line 1")).toBeTruthy();
    const refused = render(
      <Diagram src={'%%{init: {"themeCSS": "x"}}%%\npie\n "a" : 1'} />,
    );
    expect(await refused.findByText("unsafe: a url()")).toBeTruthy();
  });

  it("opens the full view on the button and closes it again", async () => {
    const { getByLabelText, queryByRole } = render(
      <Diagram src={"sequenceDiagram\n A->>B: y"} />,
    );
    await waitFor(() =>
      expect(getByLabelText("Sequence diagram: full view")).toBeTruthy(),
    );
    expect(queryByRole("dialog")).toBeNull();
    fireEvent.click(getByLabelText("Sequence diagram: full view"));
    expect(queryByRole("dialog")).toBeTruthy();
    expect(queryByRole("dialog")?.querySelector("svg .drawn")).toBeTruthy();
    fireEvent.click(getByLabelText("Close"));
    expect(queryByRole("dialog")).toBeNull();
  });
});

/** What saving() replaced, put back after every test whatever it asserted:
 * a failed expectation must not leave the next test a stubbed URL or a
 * mocked click. */
const restores: (() => void)[] = [];
afterEach(async () => {
  // The package revokes the URL on a timer after the click: let it run
  // against the stub before the stub goes.
  await new Promise((resolve) => setTimeout(resolve, 0));
  while (restores.length > 0) restores.pop()!();
});

/** saving catches a download's file name. */
function saving(): { name: string } {
  const out = { name: "" };
  for (const key of ["createObjectURL", "revokeObjectURL"] as const) {
    const was = Object.getOwnPropertyDescriptor(URL, key);
    Object.defineProperty(URL, key, {
      configurable: true,
      value: key === "createObjectURL" ? () => "blob:x" : () => {},
    });
    restores.push(() => {
      if (was) Object.defineProperty(URL, key, was);
      else delete (URL as unknown as Record<string, unknown>)[key];
    });
  }
  const click = vi
    .spyOn(HTMLAnchorElement.prototype, "click")
    .mockImplementation(function (this: HTMLAnchorElement) {
      out.name = this.download;
    });
  restores.push(() => click.mockRestore());
  return out;
}

/** The full view as rongo opens it: the package's sheet in rongo's overlay,
 * whose keyboard and scrim are rongo's to keep. */
describe("the full view", () => {
  async function view() {
    const r = render(
      <Diagram
        src={
          "sequenceDiagram\n  Ask->>httpapi: POST /api/ask\n  httpapi-->>Ask: stream"
        }
      />,
    );
    fireEvent.click(await r.findByLabelText("Sequence diagram: full view"));
    return r;
  }

  it("closes on Escape", async () => {
    const { queryByRole } = await view();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(queryByRole("dialog")).toBeNull();
  });

  it("keeps Tab inside, so it cannot reach the chips behind the scrim", async () => {
    // Those chips are focusable groups; Enter on one would open SourceView
    // under this dialog, two z-30 overlays deep.
    const { getByRole, getByLabelText, getByText } = await view();
    const dialog = getByRole("dialog");
    const close = getByLabelText("Close");
    expect(document.activeElement).toBe(close);
    fireEvent.keyDown(document, { key: "Tab" });
    expect(dialog.contains(document.activeElement)).toBe(true);
    expect(document.activeElement).toBe(getByText("Download SVG"));
    fireEvent.keyDown(document, { key: "Tab", shiftKey: true });
    expect(dialog.contains(document.activeElement)).toBe(true);
  });

  it("downloads the picture it is showing", async () => {
    const saved = saving();
    const { getByText } = await view();
    fireEvent.click(getByText("Download SVG"));
    expect(saved.name).toBe("rongo-sequence-diagram.svg");
  });
});

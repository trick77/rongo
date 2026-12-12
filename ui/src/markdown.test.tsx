import { describe, it, expect, vi } from "vitest";
import { render, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

// The diagram renderer measures text, which jsdom cannot; see diagram.test.tsx.
vi.mock("mermaid", () => ({
  default: {
    initialize: vi.fn(),
    parse: async (src: string) => {
      if (
        !/^(flowchart|sequenceDiagram|stateDiagram-v2|erDiagram)\b/.test(
          src.trim(),
        )
      ) {
        throw new Error("Parse error");
      }
    },
    render: async (id: string, src: string) => ({
      svg: `<svg id="${id}"><g class="drawn">${src.length}</g></svg>`,
    }),
  },
}));

import Markdown, { splitIntoSegments, stripMarkers } from "./markdown";

describe("Markdown", () => {
  it("turns # into a heading rather than rendering the character itself", () => {
    const { container } = render(
      <Markdown text={"# The mechanism\n\nA paragraph."} />,
    );
    expect(container.querySelector("h2")?.textContent).toBe("The mechanism");
    expect(container.textContent).not.toContain("#");
  });

  it("renders **bold** and `code` as markup", () => {
    const { container } = render(
      <Markdown text={"The **job** calls `SendTeaser`."} />,
    );
    expect(container.querySelector("strong")?.textContent).toBe("job");
    expect(container.querySelector("code")?.textContent).toBe("SendTeaser");
    expect(container.textContent).toBe("The job calls SendTeaser.");
  });

  describe("tables", () => {
    const table = [
      "| Field | Meaning |",
      "| --- | --- |",
      "| id | the row |",
      "| kind | the part |",
    ].join("\n");

    it("renders a pipe table as a table, not a paragraph full of pipes", () => {
      const { container } = render(<Markdown text={table} />);
      expect(container.querySelectorAll("table")).toHaveLength(1);
      expect(container.querySelectorAll("thead th")).toHaveLength(2);
      expect(container.querySelectorAll("tbody tr")).toHaveLength(2);
      expect(container.querySelector("thead th")?.textContent).toBe("Field");
      expect(container.querySelector("tbody td")?.textContent).toBe("id");
      expect(container.textContent).not.toContain("|");
      expect(container.textContent).not.toContain("---");
    });

    it("leaves a header row whose separator has not arrived as text", () => {
      // Half-written markup is the normal case while an answer streams, and
      // this one also guards the paragraph loop: a line the table branch will
      // not take yet has to stay something the paragraph branch consumes, or
      // renderMarkdown never advances.
      const { container } = render(<Markdown text={"| Field | Meaning |"} />);
      expect(container.querySelector("table")).toBeNull();
      expect(container.textContent).toBe("| Field | Meaning |");
    });

    it("keeps a pipe inside inline code in one cell", () => {
      const src =
        "| Command | Note |\n| --- | --- |\n| `ps | grep go` | one cell |";
      const { container } = render(<Markdown text={src} />);
      const cells = container.querySelectorAll("tbody td");
      expect(cells).toHaveLength(2);
      expect(cells[0].querySelector("code")?.textContent).toBe("ps | grep go");
    });

    it("never blanks a row while it streams in", () => {
      const row = "| `ps | grep go` | one cell |";
      const src = "| Command | Note |\n| --- | --- |\n" + row;
      for (let n = 1; n <= row.length; n++) {
        const { container } = render(
          <Markdown text={src.slice(0, src.length - row.length + n)} />,
        );
        const body = container.querySelector("tbody tr");
        if (body) expect(body.textContent?.trim()).not.toBe("");
      }
    });
  });

  describe("code block colouring", () => {
    it("colours a fence by its language tag, text unchanged", () => {
      const { container } = render(
        <Markdown text={"```go\nfunc main() {}\n```"} />,
      );
      expect(
        container.querySelector("pre code .hljs-keyword")?.textContent,
      ).toBe("func");
      expect(container.querySelector("pre code")?.textContent).toBe(
        "func main() {}",
      );
    });

    it("does not open a blank line at the end of a fence still arriving", () => {
      // The newline the last line was written with is not content yet. Kept,
      // the block ends on an empty line that the next token closes again, and
      // the code block jumps by a line on every fence that streams.
      const { container } = render(
        <Markdown text={"```go\nfunc main() {}\n"} />,
      );
      expect(container.querySelector("pre code")?.textContent).toBe(
        "func main() {}",
      );
    });
  });

  it("renders bullet points as a list", () => {
    const { container } = render(<Markdown text={"- one\n- two\n"} />);
    expect(container.querySelectorAll("li").length).toBe(2);
    expect(container.querySelectorAll("li")[1].textContent).toBe("two");
  });

  // The named attack. Every claim in an answer carries a marker; a renderer
  // that treats brackets as syntax — link parsing, "tidy up stray brackets" —
  // deletes the evidence trail while looking like it worked.
  describe("citation markers", () => {
    it("are styled as superscripts, never consumed", () => {
      const { container } = render(<Markdown text={"A job [1] runs."} />);
      expect(container.querySelector("sup")?.textContent).toBe("[1]");
      expect(container.textContent).toBe("A job [1] runs.");
    });

    it("open their source on click, once a source is known to back them", async () => {
      // Hover only points at the pane, and a tablet has no hover and no
      // pane; a chip that cannot be tapped leaves the reader no way to a
      // source but a collapsed list under the answer.
      const onOpen = vi.fn();
      const { container } = render(
        <Markdown
          text={"Real [12], invented [7]."}
          backed={new Set([12])}
          onMarkerOpen={onOpen}
        />,
      );
      const buttons = container.querySelectorAll("sup button");
      expect(buttons.length).toBe(1);
      await userEvent.click(buttons[0]);
      expect(onOpen).toHaveBeenCalledWith(12);
      expect(container.textContent).toBe("Real [12], invented [7].");
    });

    it("are only drawn as citations once a source is known to back them", () => {
      // The backend drops an invented marker from the citation list, never
      // from the text. A chip for [7] with no row 7 would look checkable.
      const { container } = render(
        <Markdown text={"Real [1], invented [7]."} backed={new Set([1])} />,
      );
      const sups = container.querySelectorAll("sup");
      expect(sups.length).toBe(1);
      expect(sups[0].textContent).toBe("[1]");
      expect(container.textContent).toBe("Real [1], invented [7].");
    });

    it("draw one chip per number of a grouped marker", () => {
      // A claim resting on several sources comes out as [1, 2]. One chip
      // per number keeps every source reachable, and each chip is a whole
      // marker on its own, so a copy reads "[1], [12]".
      const { container } = render(
        <Markdown text={"Compared on poll [1, 12]."} />,
      );
      const sups = container.querySelectorAll("sup");
      expect(sups.length).toBe(2);
      expect(sups[0].textContent).toBe("[1]");
      expect(sups[1].textContent).toBe("[12]");
      expect(container.textContent).toBe("Compared on poll [1], [12].");
    });
  });

  // An Analyst reads an explanation, not a list of files: the markers keep
  // the model honest and stay in the text, but are not drawn.
  describe("citation markers, hidden", () => {
    it("are not drawn, and take the space before them along", () => {
      const { container } = render(
        <Markdown
          text={"A job [1] runs, then stops [2]."}
          backed={new Set([1, 2])}
          hideMarkers
        />,
      );
      expect(container.querySelector("sup")).toBeNull();
      expect(container.textContent).toBe("A job runs, then stops.");
    });

    it("leave a number no source backs as written, once the citations are known", () => {
      // "[200, 201]" is a list of status codes, not a citation; before the
      // citations arrive there is no telling, so it is held back until then.
      const text = "Returns one of [200, 201].";
      const streaming = render(<Markdown text={text} hideMarkers />);
      expect(streaming.container.textContent).toBe("Returns one of.");
      streaming.unmount();
      const done = render(
        <Markdown text={text} backed={new Set([1])} hideMarkers />,
      );
      expect(done.container.textContent).toBe(text);
    });

    it("leave code alone", () => {
      const { container } = render(
        <Markdown
          text={"Read `arr[1]` here [2].\n\n```go\nx := arr[1]\n```"}
          hideMarkers
        />,
      );
      expect(container.querySelector("p code")?.textContent).toBe("arr[1]");
      expect(container.querySelector("p")?.textContent).toBe(
        "Read arr[1] here.",
      );
      expect(container.querySelector("pre code")?.textContent).toBe(
        "x := arr[1]",
      );
    });

    it("hold back a marker still being written while streaming", () => {
      // Without it "[1" flashes on screen until its bracket arrives.
      for (const tail of ["[", "[1", "[1, ", "[12, 3"]) {
        const { container, unmount } = render(
          <Markdown text={"A job " + tail} hideMarkers />,
        );
        expect(container.textContent).toBe("A job");
        unmount();
      }
    });
  });

  describe("stripMarkers", () => {
    it("removes markers from prose and keeps code as written", () => {
      expect(
        stripMarkers(
          "[1] Head.\n\nA job [1, 2] runs [3].\n\n- [4] item `a[1]`\n\n```go\nx := a[1]\n```\n",
        ),
      ).toBe(
        "Head.\n\nA job runs.\n\n- item `a[1]`\n\n```go\nx := a[1]\n```\n",
      );
    });

    it("never glues the words on either side of a marker together", () => {
      expect(stripMarkers("in Cart [1]and stored, A[2]B")).toBe(
        "in Cart and stored, A B",
      );
    });

    it("strips only markers a source backs, when told which", () => {
      expect(stripMarkers("Codes [200, 201] per [1, 7].", new Set([1]))).toBe(
        "Codes [200, 201] per.",
      );
    });
  });

  // The answer is re-rendered on every streamed token, so half-written markup
  // is the normal case here, not an edge case.
  describe("while streaming", () => {
    it("does not swallow a code block that is still open", () => {
      const { container } = render(
        <Markdown text={"Text.\n\n```go\nfunc main() {"} />,
      );
      expect(container.querySelector("pre code")?.textContent).toBe(
        "func main() {",
      );
      expect(
        container.querySelector("pre code .hljs-keyword")?.textContent,
      ).toBe("func");
      expect(container.textContent).toContain("Text.");
    });

    it("shows a half-typed **bold as text instead of swallowing the rest", () => {
      const { container } = render(<Markdown text={"The **job calls"} />);
      expect(container.textContent).toBe("The **job calls");
    });
  });

  // Newly arrived text appears once, dim to full, as ../loom's sidebar-less
  // answer does. The split is the visible unit of that fade.
  describe("the streaming fade", () => {
    it("keeps every character of the text it splits", () => {
      const src = "The  job\nruns, and then it stops.";
      expect(splitIntoSegments(src).join("")).toBe(src);
    });

    it("leaves code and citation chips out of the fade", () => {
      // A chip or a link that re-faded on every token would flicker, and a
      // segment span inside a highlighted block would fight the grammar.
      const { container } = render(
        <Markdown
          text={"Calls `Send` [1] here.\n\n```go\nx := 1\n```"}
          backed={new Set([1])}
          fade
        />,
      );
      expect(container.querySelectorAll(".stream-seg").length).toBeGreaterThan(
        0,
      );
      expect(container.querySelector("code .stream-seg")).toBeNull();
      expect(container.querySelector("pre .stream-seg")).toBeNull();
      expect(container.querySelector("sup .stream-seg")).toBeNull();
      expect(container.querySelector("sup")?.textContent).toBe("[1]");
    });

    it("does not fade bold, which the reader has already seen unbolded", () => {
      // Until the closing ** arrives the words are on screen as the literal
      // text they came as. The <strong> that replaces them is a new element,
      // so segments inside it would mount and start their fade at that
      // moment, dropping a phrase the reader has read back to a fifth of its
      // brightness. Confirmed in the browser before this was written.
      const { container, rerender } = render(
        <Markdown text={"The job **runs fast"} fade />,
      );
      expect(container.textContent).toBe("The job **runs fast");
      rerender(<Markdown text={"The job **runs fast** now."} fade />);
      expect(container.querySelector("strong")?.textContent).toBe("runs fast");
      expect(container.querySelector("strong .stream-seg")).toBeNull();
      expect(container.textContent).toBe("The job runs fast now.");
    });

    it("keeps the segments already on screen when more text arrives", () => {
      // The whole answer re-renders on every token. If a settled segment
      // remounted, its fade would restart and the finished text would
      // flicker for the whole length of the answer.
      const { container, rerender } = render(
        <Markdown text={"The job runs, and then"} fade />,
      );
      const first = container.querySelector(".stream-seg");
      expect(first).not.toBeNull();
      rerender(
        <Markdown
          text={"The job runs, and then it stops. A second sentence."}
          fade
        />,
      );
      expect(container.querySelector(".stream-seg")).toBe(first);
      expect(container.querySelectorAll(".stream-seg").length).toBeGreaterThan(
        2,
      );
    });
  });

  // The one fence that is not code. It is drawn, not shown, but only when it
  // is complete; the older JSON spec draws through the same door.
  describe("diagram fence", () => {
    const spec = JSON.stringify({
      type: "flow",
      nodes: [
        { id: "a", label: "Answer()", kind: "start", src: [1] },
        { id: "b", label: "stored", kind: "end", src: [2] },
      ],
      edges: [{ from: "a", to: "b" }],
    });
    const mermaid = 'flowchart LR\n  a["Answer()"] --> b["stored"]';

    it("is drawn as SVG, not shown as text", async () => {
      const { container } = render(
        <Markdown
          text={"Before.\n\n```mermaid\n" + mermaid + "\n```\n\nAfter."}
        />,
      );
      await waitFor(() =>
        expect(container.querySelector("svg .drawn")).toBeTruthy(),
      );
      expect(container.querySelector("pre")).toBeNull();
      expect(container.textContent).not.toContain("flowchart");
      expect(container.textContent).toContain("Before.");
      expect(container.textContent).toContain("After.");
    });

    it("says so when a block meant to be a diagram did not draw", async () => {
      // For three releases this looked like an ordinary code block and the
      // reader could not tell whether the model or the renderer had slipped.
      const { container } = render(
        <Markdown text={'```diagram\n{"type":"flow","nodes":[{"id"\n```'} />,
      );
      await waitFor(() =>
        expect(container.textContent).toContain("Diagram could not be drawn"),
      );
      expect(container.querySelector("svg")).toBeNull();
      expect(container.querySelector("pre code")?.textContent).toBe(
        '{"type":"flow","nodes":[{"id"',
      );
    });

    it("promises the picture while the fence is still open", () => {
      const { container } = render(
        <Markdown text={"```diagram\n" + spec.slice(0, 40)} />,
      );
      expect(container.textContent).toContain("Drawing the diagram");
      expect(container.querySelector("svg")).toBeNull();
      expect(container.querySelector("pre")).toBeNull();
    });

    it("shows a fence left open by a finished turn as text, not a promise", () => {
      // A cut stream keeps its partial text, and a stored answer re-renders
      // it: a placeholder there would wait for a diagram that never comes.
      const { container } = render(
        <Markdown
          text={"```diagram\n" + spec.slice(0, 40)}
          backed={new Set()}
        />,
      );
      expect(container.textContent).not.toContain("Drawing the diagram");
      expect(container.querySelector("pre code")?.textContent).toBe(
        spec.slice(0, 40),
      );
    });
  });
});

import { describe, it, expect } from "vitest";
import { unsafeSource } from "@trick77/diagram/mermaid";
import { toMermaid, mermaidize, toDrawing } from "./diagramExport";
import type { FlowSpec, SequenceSpec } from "./diagram";

const seq: SequenceSpec = {
  type: "sequence",
  actors: [
    { id: "repos.yaml", label: "repos.yaml" },
    { id: "repos-yaml", label: "Startup" },
    { id: "idx", label: "Indexer" },
  ],
  steps: [
    {
      from: "repos.yaml",
      to: "repos-yaml",
      label: "Load repository list",
      kind: "call",
    },
    {
      from: "repos-yaml",
      to: "idx",
      label: "Sync specs",
      kind: "async",
    },
    {
      from: "idx",
      to: "idx",
      label: "Keyword indexing",
      kind: "call",
    },
    {
      from: "idx",
      to: "repos-yaml",
      label: "Store files",
      kind: "return",
    },
  ],
};

const flow: FlowSpec = {
  type: "flow",
  nodes: [
    { id: "a", label: "Answer()", kind: "start" },
    { id: "b", label: 'sources "empty"?', kind: "decision" },
    { id: "c", label: "NothingFound", kind: "end" },
    { id: "d", label: "Stream to the model", kind: "step" },
  ],
  edges: [
    { from: "a", to: "b" },
    { from: "b", to: "c", label: "yes [3]" },
    { from: "b", to: "d", label: "no" },
  ],
};

describe("toMermaid", () => {
  it("keeps ids apart when sanitizing collides them", () => {
    const out = toMermaid(seq);
    // "repos.yaml" and "repos-yaml" both sanitize to repos_yaml.
    expect(out).toContain("participant repos_yaml as repos.yaml");
    expect(out).toContain("participant repos_yaml_2 as Startup");
    expect(out).toContain("repos_yaml->>repos_yaml_2: Load repository list");
  });

  it("carries no markers, drawn or copied", () => {
    expect(toMermaid(seq)).not.toMatch(/\[\d+\]/);
    // Node lines only: the fixture's edge label "yes [3]" is the model's
    // own text, not a marker toMermaid added.
    const nodes = toMermaid(flow)
      .split("\n")
      .filter((l) => !l.includes("-->"));
    expect(nodes.join("\n")).not.toMatch(/\[\d+\]/);
  });

  it("renames an id mermaid reads as syntax", () => {
    // "end" is the flow spec's own node kind, so it is what a model writes.
    // Left alone it closes a block in a sequence and fails to parse in a
    // flowchart, taking the picture with it.
    const out = toMermaid({
      type: "flow",
      nodes: [
        { id: "start", label: "Begin", kind: "start" },
        { id: "end", label: "Done", kind: "end" },
      ],
      edges: [{ from: "start", to: "end" }],
    });
    expect(out).toContain('end_(["Done"])');
    expect(out).toContain("start --> end_");
    expect(out).not.toMatch(/^\s+end\(/m);
  });

  it("writes a flow with the kind in the node shape", () => {
    const out = toMermaid(flow);
    expect(out.split("\n")[0]).toBe("flowchart TD");
    expect(out).toContain('a(["Answer()"])');
    expect(out).toContain('d["Stream to the model"]');
    expect(out).toContain("{");
  });

  it("escapes a quote inside a label rather than ending it early", () => {
    expect(toMermaid(flow)).toContain("#quot;empty#quot;");
  });

  it("quotes an edge label so a marker survives the parser", () => {
    expect(toMermaid(flow)).toContain("a --> b");
    expect(toMermaid(flow)).toContain('b -->|"yes [3]"| c');
  });
});

describe("mermaidize", () => {
  const body = JSON.stringify({
    type: "sequence",
    actors: [{ id: "ui", label: "Ask.tsx" }],
    steps: [{ from: "ui", to: "ui", label: "render", kind: "call" }],
  });

  it("replaces a diagram fence with a mermaid one", () => {
    const out = mermaidize(
      `Before [1].\n\n\`\`\`diagram\n${body}\n\`\`\`\n\nAfter.`,
    );
    expect(out).toContain("```mermaid");
    expect(out).toContain("sequenceDiagram");
    expect(out).not.toContain("```diagram");
    expect(out).not.toContain('"actors"');
    expect(out).toContain("Before [1].");
    expect(out).toContain("After.");
  });
});

describe("toDrawing", () => {
  // A stored spec has no size cap, so a large one goes to the renderer,
  // whose gate refuses a source naming a URL, a `//`, a backslash or a
  // loading attribute anywhere: one such label would cost the whole
  // picture. The drawing breaks those characters up; the reader sees the
  // same text.
  const risky: FlowSpec = {
    type: "flow",
    nodes: [
      { id: "a", label: "GET https://api/x", kind: "start" },
      { id: "b", label: "C:\\conf", kind: "step" },
      { id: "c", label: "set href and src=x, url(y)", kind: "step" },
      { id: "d", label: "//comment", kind: "end" },
    ],
    edges: [
      { from: "a", to: "b", label: "javascript:void" },
      { from: "b", to: "c" },
      { from: "c", to: "d" },
    ],
  };

  it("writes nothing the renderer's gate refuses", () => {
    expect(unsafeSource(toMermaid(risky))).not.toBeNull();
    expect(unsafeSource(toDrawing(risky))).toBeNull();
    const seq: SequenceSpec = {
      type: "sequence",
      actors: [
        { id: "c", label: "Client" },
        { id: "s", label: "https://api" },
      ],
      steps: [{ from: "c", to: "s", label: "GET //x\\y", kind: "call" }],
    };
    expect(unsafeSource(toDrawing(seq))).toBeNull();
  });

  it("reads the same, invisible joints aside", () => {
    const visible = toDrawing(risky).replace(/\u200b/g, "");
    expect(visible).toContain("GET https://api/x");
    expect(visible).toContain("C:\u29f5conf");
    expect(visible).toContain("set href and src=x, url(y)");
  });

  it("leaves the clipboard's text as the model wrote it", () => {
    const body = JSON.stringify(risky);
    const out = mermaidize("```diagram\n" + body + "\n```");
    expect(out).toContain("GET https://api/x");
    expect(out).toContain("C:\\conf");
    expect(out).not.toContain("\u200b");
  });
});

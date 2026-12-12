package ask

import (
	"strings"
	"testing"
)

// A diagram fence is a code fence to the renumberer: nothing in it is a
// marker, and nothing in it is rewritten. The picture cites through the
// sentence that introduces it, and that sentence renumbers as prose does.

// renumbered runs the whole answer through the renumberer in one go.
func renumbered(t *testing.T, sources int, text string) (string, *renumberer) {
	t.Helper()
	rn := newRenumberer(sources)
	out := rn.feed(text) + rn.flush()
	return out, rn
}

const kafkaMap = "flowchart LR\n" +
	"  subgraph Ereignis\n" +
	"    e1[\"Policenantrag eingegangen\"]\n" +
	"    e2[\"Nachreichung eingegangen\"]\n" +
	"  end\n" +
	"  subgraph Topic\n" +
	"    t1[\"Benachrichtigung\"]\n" +
	"    t2[\"Arbeitsunfähigkeit\"]\n" +
	"  end\n" +
	"  e1 --> t1\n" +
	"  e2 --> t1\n" +
	"  e2 -->|\"nur mit Zeiträumen\"| t2\n"

func TestRenumber_aDiagramFenceIsLeftExactlyAsItCame(t *testing.T) {
	text := "Die Zuordnung steht im Code [7][3].\n\n```mermaid\n" + kafkaMap + "```\n\nDanach [7]."

	out, rn := renumbered(t, 9, text)

	if !strings.Contains(out, "```mermaid\n"+kafkaMap+"```") {
		t.Errorf("out = %q, want the fence byte for byte as it came", out)
	}
	if !strings.HasPrefix(out, "Die Zuordnung steht im Code [1][2].") || !strings.HasSuffix(out, "Danach [1].") {
		t.Errorf("out = %q, want the prose around it renumbered", out)
	}
	if len(rn.order) != 2 {
		t.Errorf("order = %v, want the two prose sources and nothing from the fence", rn.order)
	}
}

func TestRenumber_aNumberInADiagramLabelIsNotACitation(t *testing.T) {
	// A label may hold anything: an index expression, a step number, a
	// marker the model wrote against the prompt. None of it is a claim.
	text := "```mermaid\nflowchart TD\n  a[\"parts[2]\"] --> b[\"Schritt [1]\"]\n```"

	out, rn := renumbered(t, 2, text)

	if out != text {
		t.Errorf("out = %q, want %q", out, text)
	}
	if len(rn.order) != 0 {
		t.Errorf("order = %v, want nothing cited", rn.order)
	}
}

func TestRenumber_aDiagramSplitAcrossTokensIsStillOneFence(t *testing.T) {
	text := "Sequenz [4].\n```mermaid\nsequenceDiagram\n  A->>B: call [4]\n  B-->>A: ok\n```\nEnde [2]."
	want := "Sequenz [1].\n```mermaid\nsequenceDiagram\n  A->>B: call [4]\n  B-->>A: ok\n```\nEnde [2]."

	for _, size := range []int{1, 2, 3, 5, 7, 11} {
		rn := newRenumberer(5)
		var out strings.Builder
		for i := 0; i < len(text); i += size {
			end := i + size
			if end > len(text) {
				end = len(text)
			}
			out.WriteString(rn.feed(text[i:end]))
		}
		out.WriteString(rn.flush())
		if out.String() != want {
			t.Errorf("token size %d: out = %q, want %q", size, out.String(), want)
		}
	}
}

func TestRenumber_aSameLineTripleBacktickSpanIsNotAFence(t *testing.T) {
	// Reading the rest of the line as an info string would leave the fence
	// open over the whole answer, and every marker after it would reach the
	// reader as the prompt's number with no citation behind it.
	out, rn := renumbered(t, 9, "see ```foo``` and [3]. More prose [5].\n")

	if !strings.Contains(out, "and [1].") || !strings.Contains(out, "prose [2].") {
		t.Errorf("out = %q, want the markers after the span renumbered", out)
	}
	if len(rn.order) != 2 {
		t.Errorf("order = %v, want both markers cited", rn.order)
	}
}

// DiagramKind is what the answers harness counts: the diagram type the fence
// names, under the browser's reading of a fence (markdown.tsx fenceRe,
// @trick77/diagram's diagramKind).
func TestDiagramKind_readsTheTypeOffTheFence(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"flowchart": {"Lead.\n```mermaid\n" + kafkaMap + "```\nMore.", "flowchart"},
		"sequence":  {"```mermaid\nsequenceDiagram\n  A->>B: x\n```", "sequenceDiagram"},
		// A directive or a comment before the type is skipped.
		"directive": {"```mermaid\n%%{init: {}}%%\n\nflowchart TD\n  a\n```", "flowchart"},
		// So is YAML front matter, which the browser reads past too.
		"front matter": {"```mermaid\n---\ntitle: Order\n---\nflowchart LR\n  a\n```", "flowchart"},
		// The older tag still opens a diagram.
		"diagram tag": {"```diagram\nflowchart TD\n  a\n```", "flowchart"},
		// A code fence before the diagram is skipped, not mistaken for it.
		"after code": {"```go\nx := 1\n```\n```mermaid\nerDiagram\n  A\n```", "erDiagram"},
		"prose":      {"Just prose [1].", ""},
		// The older JSON spec: the browser converts it, but the harness
		// counts the shape the model wrote, and it wrote none.
		"legacy json": {"```diagram\n{\"type\":\"flow\",\"nodes\":[]}\n```", ""},
		"unclosed":    {"```mermaid\nflowchart TD\n  a", ""},
	} {
		if got := DiagramKind(tc.text); got != tc.want {
			t.Errorf("%s: DiagramKind = %q, want %q", name, got, tc.want)
		}
	}
}

// DiagramShape is what the harness tallies where the kind alone does not
// tell two pictures apart: a swimlane and a trigger-to-target mapping are
// both a flowchart LR with subgraphs.
func TestDiagramShape_tellsASwimlaneFromAMapping(t *testing.T) {
	fence := func(body string) string { return "Lead [1].\n\n```mermaid\n" + body + "```\nMore." }
	lanes := "flowchart LR\n" +
		"  subgraph a[\"Sales\"]\n    s1[\"Take order\"] --> s2{\"Credit ok?\"}\n  end\n" +
		"  subgraph b[\"Warehouse\"]\n    w1[\"Pack\"]\n  end\n" +
		"  s2 -->|\"yes\"| w1\n  w1 --> s1\n"
	for name, tc := range map[string]struct{ text, want string }{
		"lanes":   {fence(lanes), "swimlane"},
		"mapping": {fence(kafkaMap), "flowchart"},
		// Top-down is a flow with zones, never lanes.
		"td zones": {fence(strings.Replace(lanes, "flowchart LR", "flowchart TD", 1)), "flowchart"},
		// A step outside every role is not a lane picture.
		"loose step": {fence(lanes + "  x[\"Loose\"] --> s1\n"), "flowchart"},
		"sequence":   {fence("sequenceDiagram\n  A->>B: x\n"), "sequenceDiagram"},
	} {
		if got := DiagramShape(tc.text); got != tc.want {
			t.Errorf("%s: DiagramShape = %q, want %q", name, got, tc.want)
		}
	}
}

// The tally reads the corpus as the browser draws it: ui/src/corpus.test.ts
// asserts the same files' shapes off the renderer's parse.
func TestDiagramShape_agreesWithTheBrowserOnTheCorpus(t *testing.T) {
	want := map[string]string{
		"eval-swimlane-checkout-en.txt": "swimlane",
		"mapping-lr.txt":                "flowchart",
		"eval-class-payment-en.txt":     "classDiagram",
	}
	for name, text := range corpus(t) {
		got := DiagramShape(text)
		if w, ok := want[name]; ok {
			if got != w {
				t.Errorf("%s: DiagramShape = %q, want %q", name, got, w)
			}
			continue
		}
		if got == "swimlane" {
			t.Errorf("%s: DiagramShape = swimlane, but the browser draws no lanes there", name)
		}
	}
}

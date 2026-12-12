package ask

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/trick77/rongo/internal/memory"
	"github.com/trick77/rongo/internal/retrieve"
)

const flowchartDirective = `{"intent":"memory","terms":[],"code_terms":[],"repos":[],
  "memory":"Never draw flowchart diagrams.","memory_marker":"nie wieder","memory_scope":"","memory_replaces":["3"],"memory_removes":[]}`

func withMemory(rows ...memory.Row) context.Context {
	return memory.With(context.Background(), memory.NewHolder(rows))
}

// TestUnderstand_asksForAMemoryOnlyWhenTheDeploymentKeepsOne: the prompt
// gains the memory fields with a holder on the context and is byte for byte
// the old one without — that is what keeps the eval baseline comparable.
func TestUnderstand_asksForAMemoryOnlyWhenTheDeploymentKeepsOne(t *testing.T) {
	c, _, prompt := modelUpstream(t, appleTVReply)
	if _, err := NewUnderstander(c).Understand(context.Background(), "How?", Thread{}, nil); err != nil {
		t.Fatalf("Understand: %v", err)
	}
	if strings.Contains(*prompt, "memory") {
		t.Fatalf("memory off, yet the prompt asks for one:\n%s", *prompt)
	}
	if !strings.Contains(*prompt, `"release" or "rework"`) {
		t.Fatalf("the intent line changed with memory off:\n%s", *prompt)
	}

	c, _, prompt = modelUpstream(t, appleTVReply)
	if _, err := NewUnderstander(c).Understand(withMemory(memory.Row{ID: 7, Text: "Keep it short."}), "How?", Thread{}, nil); err != nil {
		t.Fatalf("Understand: %v", err)
	}
	for _, want := range []string{`"rework" or "memory"`, "memory_replaces", "[7] Keep it short.", `"memory" is the intent`} {
		if !strings.Contains(*prompt, want) {
			t.Errorf("memory on, prompt lacks %q:\n%s", want, *prompt)
		}
	}
	if strings.Index(*prompt, "Question: How?") > strings.Index(*prompt, "[7] Keep it short.") {
		t.Errorf("the saved rules must follow the question, not precede it:\n%s", *prompt)
	}
}

// proposals is an OnProposal that records what it was offered.
func proposals(got *[]memory.Proposal) func(memory.Proposal) (memory.Proposal, error) {
	return func(p memory.Proposal) (memory.Proposal, error) {
		*got = append(*got, p)
		return p, nil
	}
}

// refuseProposal is an OnProposal for a turn that must offer nothing.
func refuseProposal(t *testing.T) func(memory.Proposal) (memory.Proposal, error) {
	return func(p memory.Proposal) (memory.Proposal, error) {
		t.Fatalf("offered %+v", p)
		return p, nil
	}
}

// failProposal is an OnProposal whose store refused the offer.
func failProposal(memory.Proposal) (memory.Proposal, error) {
	return memory.Proposal{}, errors.New("disk")
}

// TestPipeline_aDirectiveAloneIsProposedNotKept: rongo never keeps a rule on
// its own. A turn that was only the instruction asks the reader, templated:
// no search, no model call, and the rule is not in force until they say so.
func TestPipeline_aDirectiveAloneIsProposedNotKept(t *testing.T) {
	db := gatherDB(t)
	c, up := twoStep(t, flowchartDirective, "never")
	p := newTestPipeline(t, withUpstream(c), withDB(db))
	var got []memory.Proposal
	var steps []string
	details := map[string]map[string]any{}
	ev := Events{
		OnStatus:   func(s string) { steps = append(steps, s) },
		OnDetail:   func(s string, d map[string]any) { details[s] = d },
		OnProposal: proposals(&got),
	}
	holder := memory.NewHolder([]memory.Row{{ID: 3, Text: "Always draw one."}})

	answer, clar, err := p.Run(memory.With(context.Background(), holder), "Zeig mir nie wieder Flowcharts.", AudienceBA, LanguageDE, Thread{}, ev)
	if err != nil || clar != nil {
		t.Fatalf("Run: %v %v", err, clar)
	}

	if len(got) != 1 {
		t.Fatalf("%d proposals, want one", len(got))
	}
	if g := got[0]; g.Text != "Never draw flowchart diagrams." || g.Marker != "nie wieder" || !g.Alone ||
		len(g.Replaces) != 1 || g.Replaced[0] != "Always draw one." {
		t.Fatalf("proposal = %+v", g)
	}
	if up.streams != 0 {
		t.Fatalf("%d answer calls, want none for a turn that was only a rule", up.streams)
	}
	if answer.Scope.Intent != IntentMemory || len(answer.Sources) != 0 {
		t.Fatalf("answer = %+v", answer)
	}
	if !strings.Contains(answer.Text, `"Never draw flowchart diagrams"`) || !strings.Contains(answer.Text, `"Always draw one"`) {
		t.Fatalf("text = %q", answer.Text)
	}
	if strings.Join(steps, ",") != "understanding,proposing" {
		t.Fatalf("steps = %v", steps)
	}
	if d := details["proposing"]; d["memory"] != "Never draw flowchart diagrams." || d["marker"] != "nie wieder" {
		t.Fatalf("proposing detail = %v", d)
	}
	// Nothing is kept yet: the holder is what the reader had.
	if rows := holder.Rows(); len(rows) != 1 || rows[0].ID != 3 {
		t.Fatalf("holder rows = %+v", rows)
	}
}

// TestPipeline_aDirectiveBesideAQuestionIsOfferedUnderTheAnswer: the question
// is answered as it stands, under the rules the reader HAS; the new one is a
// card under the answer, in force from the next turn if they keep it.
func TestPipeline_aDirectiveBesideAQuestionIsOfferedUnderTheAnswer(t *testing.T) {
	db := gatherDB(t)
	hitID := seedChunk(t, db, "a.go", 0, 1, 10, "f", "func f() {}")
	reply := `{"intent":"how","terms":["t"],"code_terms":["f"],"repos":[],"memory":"Never draw flowchart diagrams.","memory_marker":"never"}`
	c, up := twoStep(t, reply, "So [1].")
	p := newTestPipeline(t, withUpstream(c),
		withDB(db), withSearch(&fakeSearch{hits: []retrieve.Hit{hitFor(t, db, hitID)}}))
	var got []memory.Proposal
	ev := Events{OnProposal: proposals(&got)}

	answer, _, err := p.Run(withMemory(), "How does f work, and never show me flowcharts again?", AudienceBA, LanguageEN, Thread{}, ev)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if up.streams != 1 || answer.Scope.Intent != "how" {
		t.Fatalf("streams = %d, intent = %q: the question must still be answered", up.streams, answer.Scope.Intent)
	}
	if len(got) != 1 || got[0].Alone || got[0].Text != "Never draw flowchart diagrams." {
		t.Fatalf("proposals = %+v", got)
	}
	if strings.Contains(up.system, "Never draw flowchart diagrams.") || answer.Memories != 0 {
		t.Fatalf("a rule not yet kept reached the prompt (Memories = %d):\n%s", answer.Memories, up.system)
	}
}

// TestPipeline_aRuleWithoutTheReadersWordForItIsNotOffered is the incident:
// "zeichne ein diagramm des ablaufs" asked for THIS answer drawn, and the
// understanding filed it as a standing rule anyway. A rule is offered only on
// a marker quoted from the question; without one the turn is a rework.
func TestPipeline_aRuleWithoutTheReadersWordForItIsNotOffered(t *testing.T) {
	for name, reply := range map[string]string{
		"no marker": `{"intent":"rework","terms":[],"code_terms":[],"repos":[],"memory":"Draw a diagram for the answer."}`,
		"a marker the question does not hold": `{"intent":"rework","terms":[],"code_terms":[],"repos":[],
			"memory":"Draw a diagram for the answer.","memory_marker":"ab jetzt"}`,
		"a rule alone, invented": `{"intent":"memory","terms":[],"code_terms":[],"repos":[],
			"memory":"Draw a diagram for the answer.","memory_marker":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			c, up := twoStep(t, reply, "So [1].")
			p := reworkPipeline(t, c)

			answer, _, err := p.Run(withMemory(), "zeichne ein diagramm des ablaufs", AudienceBA, LanguageDE, reworkThread(), Events{OnProposal: refuseProposal(t)})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			// What is left is a request for the previous answer drawn.
			if answer.Scope.Intent != IntentRework || up.streams != 1 {
				t.Errorf("intent = %q, streams = %d; want the previous answer reworked", answer.Scope.Intent, up.streams)
			}
		})
	}
}

// TestPipeline_aRuleAloneOnAParaphrasedMarkerIsSearchedAnew: the model's
// marker is not the question's words, so nothing is offered. The turn is a
// correction ("Doch das ist in den quellen!") that wants a new search; a
// rework would restate the disputed answer from its own sources. Only an
// EMPTY marker reads as a request about this answer's form.
func TestPipeline_aRuleAloneOnAParaphrasedMarkerIsSearchedAnew(t *testing.T) {
	reply := `{"intent":"memory","terms":[],"code_terms":[],"repos":[],
		"memory":"Treat the sources as authoritative.","memory_marker":"from now on"}`
	c, _ := twoStep(t, reply, "x")
	var searched []string
	p := newTestPipeline(t, withUpstream(c), withSearcher(func(q retrieve.Query) ([]retrieve.Hit, error) {
		searched = append(searched, q.Texts...)
		return nil, nil
	}))

	answer, _, err := p.Run(withMemory(), "Doch das ist in den quellen!", AudienceBA, LanguageDE, reworkThread(), Events{OnProposal: refuseProposal(t)})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if answer.Scope.Intent != "" {
		t.Errorf("intent = %q, want an ordinary question", answer.Scope.Intent)
	}
	if !slices.Contains(searched, "How is a playback grant issued?") {
		t.Errorf("searched %q, want the previous question among the lanes", searched)
	}
}

// TestPipeline_aCorrectionIsAskedAboutNeverKept is the second incident: "Doch
// das ist in den quellen!" came back as a rule alone, on a marker quoted from
// the question, and was saved. Now the reader is asked; a word list judging
// which quote "lasts" missed real rules ("Von jetzt an, sprich mich mit
// Grossmeister Jan an") as often as it stopped corrections.
func TestPipeline_aCorrectionIsAskedAboutNeverKept(t *testing.T) {
	for question, reply := range map[string]string{
		"Doch das ist in den quellen!": `{"intent":"memory","terms":[],"code_terms":[],"repos":[],
			"memory":"Treat the sources as authoritative.","memory_marker":"in den quellen"}`,
		"Von jetzt an, sprich mich mit Grossmeister Jan an": `{"intent":"memory","terms":[],"code_terms":[],"repos":[],
			"memory":"Address the reader as Grossmeister Jan.","memory_marker":"Von jetzt an"}`,
	} {
		t.Run(question, func(t *testing.T) {
			c, up := twoStep(t, reply, "x")
			p := newTestPipeline(t, withUpstream(c), withSearcher(func(retrieve.Query) ([]retrieve.Hit, error) {
				t.Fatal("a turn that was only the instruction searched")
				return nil, nil
			}))
			var got []memory.Proposal
			answer, _, err := p.Run(withMemory(), question, AudienceBA, LanguageDE, reworkThread(), Events{OnProposal: proposals(&got)})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(got) != 1 || !got[0].Alone || answer.Scope.Intent != IntentMemory || up.streams != 0 {
				t.Fatalf("proposals = %+v, intent = %q, streams = %d", got, answer.Scope.Intent, up.streams)
			}
		})
	}
}

// TestKeptRule_readsTheMarkerTheWayTheReaderTypedIt: the prompt's own
// examples are patterns ("don't ... anymore"), a reader types a curly
// apostrophe, and a model quotes back either. The words must be the
// question's, in its order; spelling and spacing are not the test. Whether
// the words say the rule lasts is the reader's call on the card, not a list's.
func TestKeptRule_readsTheMarkerTheWayTheReaderTypedIt(t *testing.T) {
	rule := "Do not mention the library lerb-chooser-ui."
	for _, c := range []struct {
		question, marker string
		kept             bool
	}{
		{"don’t mention lerb-chooser-ui anymore", "don't ... anymore", true},
		{"don't  mention it\nanymore", "don't mention it anymore", true},
		{"anymore, don't mention it", "don't ... anymore", false},
		{"mention lerb-chooser-ui", "...", false},
		{"never mention lerb-chooser-ui.", "never", true},
		// A marker is whole words: a fragment inside one is not the reader
		// saying anything.
		{"zeichne ein diagramm des ablaufs", "ab", false},
		// A script written without spaces has no word boundary to ask for.
		{"以后都不要提这个", "以后都", true},
	} {
		got := Understanding{Memory: rule, MemoryMarker: c.marker}.KeptRule(c.question)
		if (got != "") != c.kept {
			t.Errorf("%q with marker %q: kept %q, want kept: %v", c.question, c.marker, got, c.kept)
		}
	}
}

// TestPipeline_forgettingNeedsNoMarker:"show flowcharts again" lasts by
// nature and carries no "from now on"; the gate is on adding a rule, never
// on dropping one. It is offered like any other change.
func TestPipeline_forgettingNeedsNoMarker(t *testing.T) {
	reply := `{"intent":"memory","terms":[],"code_terms":[],"repos":[],"memory":"","memory_removes":[3]}`
	c := twoStepUpstream(t, reply)
	p := newTestPipeline(t, withUpstream(c))
	var got []memory.Proposal

	answer, _, err := p.Run(withMemory(memory.Row{ID: 3, Text: "Never draw flowchart diagrams."}), "Zeig wieder Flowcharts.", AudienceBA, LanguageDE, Thread{}, Events{OnProposal: proposals(&got)})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got) != 1 || len(got[0].Removes) != 1 || got[0].Removes[0] != 3 || got[0].Removed[0] != "Never draw flowchart diagrams." {
		t.Fatalf("proposals = %+v, want the rule offered for forgetting", got)
	}
	if !strings.Contains(answer.Text, `"Never draw flowchart diagrams"`) {
		t.Fatalf("text = %q", answer.Text)
	}
}

func TestPipeline_aProposalThatCouldNotBeStoredBesideAQuestionIsATraceLine(t *testing.T) {
	db := gatherDB(t)
	hitID := seedChunk(t, db, "a.go", 0, 1, 10, "f", "func f() {}")
	reply := `{"intent":"how","terms":["t"],"code_terms":["f"],"repos":[],"memory":"Never draw flowchart diagrams.","memory_marker":"never"}`
	c, up := twoStep(t, reply, "So [1].")
	p := newTestPipeline(t, withUpstream(c),
		withDB(db), withSearch(&fakeSearch{hits: []retrieve.Hit{hitFor(t, db, hitID)}}))
	var detail map[string]any
	ev := Events{
		OnDetail: func(s string, d map[string]any) {
			if s == "proposing" {
				detail = d
			}
		},
		OnProposal: failProposal,
	}

	answer, _, err := p.Run(withMemory(), "How does f work, and never show me flowcharts again?", AudienceBA, LanguageEN, Thread{}, ev)
	if err != nil {
		t.Fatalf("the question died of an aside: %v", err)
	}
	if up.streams != 1 || !strings.Contains(answer.Text, "So [1].") {
		t.Fatalf("streams = %d, text = %q", up.streams, answer.Text)
	}
	if detail["refused"] != "failed" {
		t.Fatalf("detail = %v, want the trace to say the rule was not offered", detail)
	}
}

func TestAnswer_theReadersRulesCloseThePromptAheadOfTheLanguage(t *testing.T) {
	c, prompt, _ := streamUpstream(t, "So [1].")
	rows := []memory.Row{{ID: 1, Text: "Never draw flowchart diagrams.", ScopeLive: true}}
	got, err := NewAnswerer(c).Answer(withMemory(rows...), "How?", AudienceBA, LanguageDE, twoSources(), Scope{}, FollowUp{}, func(string) {})
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	block := strings.Index(*prompt, "Standing instructions from the reader")
	rule := strings.Index(*prompt, "- Never draw flowchart diagrams.")
	diagram := strings.LastIndex(*prompt, "```mermaid")
	closing := strings.LastIndex(*prompt, "German")
	if block < 0 || rule < block || block < diagram || closing < rule {
		t.Fatalf("block=%d rule=%d diagram=%d closing=%d:\n%s", block, rule, diagram, closing, *prompt)
	}
	if got.Memories != 1 {
		t.Fatalf("Memories = %d", got.Memories)
	}
}

func TestAnswer_aScopedRuleFollowsTheTurnsRepositories(t *testing.T) {
	// A rule scoped to a project of one: the store resolves members from
	// the index, and a row built here without them is a rule of a project
	// this turn is not about.
	c, prompt, _ := streamUpstream(t, "So [1].")
	rows := []memory.Row{{ID: 1, Text: "Skip the tests.", Scope: "shop", ScopeLive: true}}
	if _, err := NewAnswerer(c).Answer(withMemory(rows...), "How?", AudienceBA, LanguageEN, twoSources(), Scope{Known: []string{"peeq"}}, FollowUp{}, func(string) {}); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if strings.Contains(*prompt, "Skip the tests") {
		t.Fatalf("a rule of another project reached the prompt:\n%s", *prompt)
	}
}

func TestProposalAnswer_everyLanguageHasEveryLine(t *testing.T) {
	p := memory.Proposal{
		Text:     "Never draw flowchart diagrams.",
		Scope:    "shop",
		Replaced: []string{"Always draw one."},
		Removed:  []string{"Keep it short."},
	}
	for _, lang := range []Language{LanguageEN, LanguageDE, LanguageFR, LanguageIT} {
		dropped := ProposalAnswer(lang, memory.Proposal{Text: "Skip the tests.", ScopeDropped: "warehouse"})
		if !strings.Contains(dropped, `"warehouse"`) || strings.Contains(dropped, "ß") {
			t.Errorf("%s: dropped = %q", lang, dropped)
		}
		text := ProposalAnswer(lang, p)
		for _, want := range []string{`"Never draw flowchart diagrams"`, `"Always draw one"`, `"Keep it short"`, "shop"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: %q lacks %q", lang, text, want)
			}
		}
		if strings.Contains(text, "ß") {
			t.Errorf("%s: %q is not Swiss", lang, text)
		}
		if full := MemoryFull(lang); !strings.Contains(full, "40") || strings.Contains(full, "ß") {
			t.Errorf("%s: full = %q", lang, full)
		}
		// Forgetting alone asks about forgetting, not about keeping.
		forget := ProposalAnswer(lang, memory.Proposal{Removed: []string{"Keep it short."}})
		if !strings.Contains(forget, `"Keep it short"`) || forget == text {
			t.Errorf("%s: forget = %q", lang, forget)
		}
	}
	if got := ProposalAnswer(LanguageEN, memory.Proposal{Removed: []string{"Keep it short."}}); got != `Should I forget "Keep it short"?` {
		t.Fatalf("forget only = %q", got)
	}
}

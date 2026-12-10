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

func TestUnderstand_readsTheMemoryFieldsToleratingStringIds(t *testing.T) {
	c, _, _ := modelUpstream(t, flowchartDirective)
	got, err := NewUnderstander(c).Understand(withMemory(), "Zeig mir nie wieder Flowcharts.", Thread{}, nil)
	if err != nil {
		t.Fatalf("Understand: %v", err)
	}
	if got.Intent != IntentMemory || got.Memory != "Never draw flowchart diagrams." {
		t.Fatalf("got %+v", got)
	}
	d := got.Directive()
	if len(d.Replaces) != 1 || d.Replaces[0] != 3 || len(d.Removes) != 0 {
		t.Fatalf("directive = %+v", d)
	}
	// Garbage in the id lists costs the ids, never the understanding.
	c, _, _ = modelUpstream(t, `{"intent":"how","terms":["t"],"code_terms":["c"],"repos":[],"memory_replaces":"nope","memory_removes":[{"id":1}]}`)
	got, err = NewUnderstander(c).Understand(withMemory(), "How?", Thread{}, nil)
	if err != nil || got.Intent != "how" || len(got.MemoryReplaces) != 0 || len(got.MemoryRemoves) != 0 {
		t.Fatalf("got %+v, %v", got, err)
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

// TestPipeline_theAnswerSaysWhereTheOfferedRuleWouldHold: the caller resolves
// the scope against the index before the reader decides; the templated
// answer reads the resolved offer, so a scope the index lacks is said now,
// not discovered after Remember.
func TestPipeline_theAnswerSaysWhereTheOfferedRuleWouldHold(t *testing.T) {
	reply := `{"intent":"memory","terms":[],"code_terms":[],"repos":[],
		"memory":"Skip the tests.","memory_marker":"ab jetzt","memory_scope":"warehouse"}`
	c := twoStepUpstream(t, reply)
	p := newTestPipeline(t, withUpstream(c))
	ev := Events{OnProposal: func(pr memory.Proposal) (memory.Proposal, error) {
		if pr.Scope != "warehouse" {
			t.Fatalf("the model's scope did not reach the caller: %+v", pr)
		}
		pr.Scope, pr.ScopeDropped = "", "warehouse"
		return pr, nil
	}}

	answer, _, err := p.Run(withMemory(), "Ab jetzt ohne Tests im warehouse.", AudienceBA, LanguageEN, Thread{}, ev)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(answer.Text, `"warehouse" is indexed`) || strings.Contains(answer.Text, "apply to warehouse") {
		t.Fatalf("text = %q", answer.Text)
	}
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

func TestPipeline_aMemoryIntentWithNothingToKeepRunsAsAQuestion(t *testing.T) {
	db := gatherDB(t)
	c, up := twoStep(t, `{"intent":"memory","terms":[],"code_terms":[],"repos":[],"memory":""}`, "x")
	p := newTestPipeline(t, withUpstream(c), withDB(db))

	// With memory off entirely, and with it on but the model naming no
	// rule, the intent is dropped and the question searched.
	for _, ctx := range []context.Context{context.Background(), withMemory()} {
		answer, _, err := p.Run(ctx, "Never?", AudienceBA, LanguageEN, Thread{}, Events{OnProposal: refuseProposal(t)})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if answer.Scope.Intent == IntentMemory || !strings.Contains(answer.Text, "found nothing") {
			t.Fatalf("answer = %+v", answer)
		}
	}
	if up.streams != 0 {
		t.Fatalf("nothing found must not call the model")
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

// TestPipeline_withoutAProposalTheInstructionIsAskedAsAQuestion: the reader
// said No to the card, and the same words run again with nothing to offer
// (no OnProposal): an ordinary search, the previous question among the lanes.
func TestPipeline_withoutAProposalTheInstructionIsAskedAsAQuestion(t *testing.T) {
	reply := `{"intent":"memory","terms":[],"code_terms":[],"repos":[],
		"memory":"Treat the sources as authoritative.","memory_marker":"in den quellen"}`
	c, _ := twoStep(t, reply, "x")
	var searched []string
	p := newTestPipeline(t, withUpstream(c), withSearcher(func(q retrieve.Query) ([]retrieve.Hit, error) {
		searched = append(searched, q.Texts...)
		return nil, nil
	}))

	answer, _, err := p.Run(withMemory(), "Doch das ist in den quellen!", AudienceBA, LanguageDE, reworkThread(), Events{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if answer.Scope.Intent == IntentMemory {
		t.Errorf("intent = %q, want an ordinary question", answer.Scope.Intent)
	}
	if !slices.Contains(searched, "How is a playback grant issued?") {
		t.Errorf("searched %q, want the previous question among the lanes", searched)
	}
}

// TestKeptRule_isWhatTheProductOffers: the intent eval grades this, so it
// must be the same check Run applies.
func TestKeptRule_isWhatTheProductOffers(t *testing.T) {
	u := Understanding{Memory: "Draw a diagram in every answer.", MemoryMarker: "Ab Jetzt"}
	if got := u.KeptRule("ab jetzt immer mit Diagramm"); got != u.Memory {
		t.Errorf("kept %q, want the rule", got)
	}
	if got := u.KeptRule("zeichne ein diagramm des ablaufs"); got != "" {
		t.Errorf("kept %q from a question without the word", got)
	}
	if u.Memory == "" {
		t.Error("KeptRule changed the understanding it was asked about")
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
		{"don't mention lerb-chooser-ui anymore", "don’t … anymore", true},
		{"don't  mention it\nanymore", "don't mention it anymore", true},
		{"ne le mentionne plus jamais", "ne ... plus jamais", true},
		{"anymore, don't mention it", "don't ... anymore", false},
		{"mention lerb-chooser-ui", "...", false},
		{"mention lerb-chooser-ui", "  ", false},
		{"never mention lerb-chooser-ui.", "never", true},
		{"Von jetzt an, sprich mich mit Grossmeister Jan an", "Von jetzt an", true},
		// A marker is whole words: a fragment inside one is not the reader
		// saying anything.
		{"zeichne ein diagramm des ablaufs", "ab", false},
		{"how does the knowledge base get its data", "now", false},
		{"warum ist das feld immerhin leer", "immer", false},
		// A word in quotes is still the word; a script written without
		// spaces has no word boundary to ask for.
		{"'never' mention lerb-chooser-ui", "never", true},
		{"以后都不要提这个", "以后都", true},
		// A quoted correction is offered too: the card is where the reader
		// says No, and No answers it as the question it was.
		{"Doch das ist in den quellen!", "in den quellen", true},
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

// TestPipeline_aStrayIdIsNotOffered: the model named a rule the reader does
// not have. Nothing is left to offer, so the words run as a question.
func TestPipeline_aStrayIdIsNotOffered(t *testing.T) {
	reply := `{"intent":"memory","terms":[],"code_terms":[],"repos":[],"memory":"","memory_removes":[99]}`
	c := twoStepUpstream(t, reply)
	p := newTestPipeline(t, withUpstream(c))

	answer, _, err := p.Run(withMemory(memory.Row{ID: 3, Text: "Keep it short."}), "Vergiss die Regel.", AudienceBA, LanguageEN, Thread{}, Events{OnProposal: refuseProposal(t)})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if answer.Scope.Intent == IntentMemory {
		t.Fatalf("answer = %+v", answer)
	}
}

func TestPipeline_aProposalThatCouldNotBeStoredFailsATurnThatWasOnlyIt(t *testing.T) {
	db := gatherDB(t)
	c := twoStepUpstream(t, flowchartDirective)
	p := newTestPipeline(t, withUpstream(c), withDB(db))
	var detail map[string]any
	ev := Events{
		OnDetail: func(s string, d map[string]any) {
			if s == "proposing" {
				detail = d
			}
		},
		OnProposal: failProposal,
	}
	if _, _, err := p.Run(withMemory(), "Nie wieder Flowcharts.", AudienceBA, LanguageEN, Thread{}, ev); err == nil || !strings.Contains(err.Error(), "disk") {
		t.Fatalf("err = %v", err)
	}
	if detail["refused"] != "failed" {
		t.Fatalf("detail = %v", detail)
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

func TestProposalAnswer_aRuleWithQuotesIsNotEscaped(t *testing.T) {
	text := ProposalAnswer(LanguageEN, memory.Proposal{Text: `Do not mention "lerb-chooser-ui".`, Removed: []string{`Skip "tests".`}})
	if strings.Contains(text, `\"`) {
		t.Fatalf("Go escapes reached the reader: %q", text)
	}
	if !strings.Contains(text, `"Do not mention "lerb-chooser-ui""`) || !strings.Contains(text, `"Skip "tests""`) {
		t.Fatalf("text = %q", text)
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

func TestAnswer_withoutRulesThePromptIsWhatItWas(t *testing.T) {
	c, plain, _ := streamUpstream(t, "So [1].")
	if _, err := NewAnswerer(c).Answer(context.Background(), "How?", AudienceBA, LanguageEN, twoSources(), Scope{}, FollowUp{}, func(string) {}); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	c, empty, _ := streamUpstream(t, "So [1].")
	if _, err := NewAnswerer(c).Answer(withMemory(), "How?", AudienceBA, LanguageEN, twoSources(), Scope{}, FollowUp{}, func(string) {}); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if *plain != *empty {
		t.Fatalf("an empty memory changed the prompt:\n%s\n---\n%s", *plain, *empty)
	}
	if strings.Contains(*plain, "Standing instructions") {
		t.Fatal("no rules, yet a block")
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

func TestRework_carriesTheReadersRulesToo(t *testing.T) {
	c, prompt, _ := streamUpstream(t, "Short [1].")
	rows := []memory.Row{{ID: 1, Text: "Never draw flowchart diagrams.", ScopeLive: true}}
	th := Thread{Question: "How?", Answer: "Long [1].", Sources: twoSources(), SourcesTotal: 2}
	got, err := NewAnswerer(c).Rework(withMemory(rows...), "shorter", AudienceBA, LanguageEN, th, Scope{}, func(string) {})
	if err != nil {
		t.Fatalf("Rework: %v", err)
	}
	if !strings.Contains(*prompt, "- Never draw flowchart diagrams.") || got.Memories != 1 {
		t.Fatalf("Memories = %d, prompt:\n%s", got.Memories, *prompt)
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

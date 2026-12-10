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

func TestPipeline_aDirectiveAloneIsRememberedAndAnsweredWithoutAModel(t *testing.T) {
	db := gatherDB(t)
	c, up := twoStep(t, flowchartDirective, "never")
	p := newTestPipeline(t, withUpstream(c), withDB(db))
	var got memory.Directive
	var steps []string
	details := map[string]map[string]any{}
	ev := Events{
		OnStatus: func(s string) { steps = append(steps, s) },
		OnDetail: func(s string, d map[string]any) { details[s] = d },
		OnMemory: func(d memory.Directive) (memory.Added, error) {
			got = d
			return memory.Added{Row: memory.Row{ID: 9, Text: d.Text, ScopeLive: true}, Replaced: []string{"Always draw one."}, Deleted: []int64{3}}, nil
		},
	}
	holder := memory.NewHolder([]memory.Row{{ID: 3, Text: "Always draw one."}})

	answer, clar, err := p.Run(memory.With(context.Background(), holder), "Zeig mir nie wieder Flowcharts.", AudienceBA, LanguageDE, Thread{}, ev)
	if err != nil || clar != nil {
		t.Fatalf("Run: %v %v", err, clar)
	}

	if got.Text != "Never draw flowchart diagrams." || len(got.Replaces) != 1 {
		t.Fatalf("directive handed to the caller = %+v", got)
	}
	if up.streams != 0 {
		t.Fatalf("%d answer calls, want none for a turn that was only a rule", up.streams)
	}
	if answer.Scope.Intent != IntentMemory || len(answer.Sources) != 0 {
		t.Fatalf("answer = %+v", answer)
	}
	if !strings.Contains(answer.Text, `Notiert: "Never draw flowchart diagrams". `) || !strings.Contains(answer.Text, `Ersetzt: "Always draw one".`) {
		t.Fatalf("text = %q", answer.Text)
	}
	if strings.Join(steps, ",") != "understanding,remembering" {
		t.Fatalf("steps = %v", steps)
	}
	if d := details["remembering"]; d["memory"] != "Never draw flowchart diagrams." || d["marker"] != "nie wieder" {
		t.Fatalf("remembering detail = %v", d)
	}
	// The holder was updated in place: the old rule went, the new one leads.
	rows := holder.Rows()
	if len(rows) != 1 || rows[0].ID != 9 {
		t.Fatalf("holder rows = %+v", rows)
	}
}

func TestPipeline_aDirectiveBesideAQuestionIsAppliedToThatSameAnswer(t *testing.T) {
	db := gatherDB(t)
	hitID := seedChunk(t, db, "a.go", 0, 1, 10, "f", "func f() {}")
	reply := `{"intent":"how","terms":["t"],"code_terms":["f"],"repos":[],"memory":"Never draw flowchart diagrams.","memory_marker":"never"}`
	c, up := twoStep(t, reply, "So [1].")
	p := newTestPipeline(t, withUpstream(c),
		withDB(db), withSearch(&fakeSearch{hits: []retrieve.Hit{hitFor(t, db, hitID)}}))
	ev := Events{OnMemory: func(d memory.Directive) (memory.Added, error) {
		return memory.Added{Row: memory.Row{ID: 1, Text: d.Text, ScopeLive: true}}, nil
	}}

	answer, _, err := p.Run(withMemory(), "How does f work, and never show me flowcharts again?", AudienceBA, LanguageEN, Thread{}, ev)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if up.streams != 1 || answer.Scope.Intent != "how" {
		t.Fatalf("streams = %d, intent = %q: the question must still be answered", up.streams, answer.Scope.Intent)
	}
	if !strings.Contains(up.system, "- Never draw flowchart diagrams.\n") {
		t.Fatalf("the rule given in the same breath is missing from the prompt:\n%s", up.system)
	}
	if answer.Memories != 1 {
		t.Fatalf("Memories = %d", answer.Memories)
	}
}

func TestPipeline_aMemoryIntentWithNothingToKeepRunsAsAQuestion(t *testing.T) {
	db := gatherDB(t)
	c, up := twoStep(t, `{"intent":"memory","terms":[],"code_terms":[],"repos":[],"memory":""}`, "x")
	p := newTestPipeline(t, withUpstream(c), withDB(db))

	// With memory off entirely, and with it on but the model naming no
	// rule, the intent is dropped and the question searched.
	for _, ctx := range []context.Context{context.Background(), withMemory()} {
		answer, _, err := p.Run(ctx, "Never?", AudienceBA, LanguageEN, Thread{}, Events{OnMemory: func(memory.Directive) (memory.Added, error) {
			t.Fatal("nothing to remember, yet the caller was asked to")
			return memory.Added{}, nil
		}})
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

// TestPipeline_aRuleWithoutTheReadersWordForItIsNotKept is the incident:
// "zeichne ein diagramm des ablaufs" asked for THIS answer drawn, and the
// understanding filed it as a standing rule anyway. A rule is kept only on
// the reader's own word that it lasts, quoted from the question — never on
// the model's judgement alone.
func TestPipeline_aRuleWithoutTheReadersWordForItIsNotKept(t *testing.T) {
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
			ev := Events{OnMemory: func(d memory.Directive) (memory.Added, error) {
				t.Fatalf("kept %+v with no word of the reader's saying it lasts", d)
				return memory.Added{}, nil
			}}

			answer, _, err := p.Run(withMemory(), "zeichne ein diagramm des ablaufs", AudienceBA, LanguageDE, reworkThread(), ev)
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

// TestPipeline_aDroppedRuleAloneIsSearched is the second incident: "Doch das
// ist in den quellen!" came back as a rule alone, on a marker that says
// nothing lasts. The rule goes, and the turn is a new search over the
// question and the previous one — not a rework of the answer it corrects.
func TestPipeline_aDroppedRuleAloneIsSearched(t *testing.T) {
	reply := `{"intent":"memory","terms":[],"code_terms":[],"repos":[],
		"memory":"Treat the sources as authoritative.","memory_marker":"in den quellen"}`
	c, _ := twoStep(t, reply, "x")
	var searched []string
	p := newTestPipeline(t, withUpstream(c), withSearcher(func(q retrieve.Query) ([]retrieve.Hit, error) {
		searched = append(searched, q.Texts...)
		return nil, nil
	}))
	ev := Events{OnMemory: func(d memory.Directive) (memory.Added, error) {
		t.Fatalf("kept %+v on a marker that says nothing lasts", d)
		return memory.Added{}, nil
	}}

	answer, _, err := p.Run(withMemory(), "Doch das ist in den quellen!", AudienceBA, LanguageDE, reworkThread(), ev)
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

// TestPipeline_theReadersWordKeepsTheRuleWhateverItsCase:the marker is
// checked against the question, case folded; "Ab jetzt" is "ab jetzt".
func TestPipeline_theReadersWordKeepsTheRuleWhateverItsCase(t *testing.T) {
	reply := `{"intent":"memory","terms":[],"code_terms":[],"repos":[],
		"memory":"Draw a diagram in every answer.","memory_marker":"ab jetzt"}`
	c := twoStepUpstream(t, reply)
	p := newTestPipeline(t, withUpstream(c))
	var got memory.Directive
	ev := Events{OnMemory: func(d memory.Directive) (memory.Added, error) {
		got = d
		return memory.Added{Row: memory.Row{ID: 1, Text: d.Text, ScopeLive: true}}, nil
	}}

	if _, _, err := p.Run(withMemory(), "Ab jetzt immer mit Diagramm, bitte.", AudienceBA, LanguageDE, Thread{}, ev); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got.Text != "Draw a diagram in every answer." {
		t.Errorf("kept %+v", got)
	}
}

// TestKeptRule_isWhatTheProductKeeps: the intent eval grades this, so it
// must be the same check Run applies.
func TestKeptRule_isWhatTheProductKeeps(t *testing.T) {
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
// question's, in its order; spelling and spacing are not the test.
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
		{"never mention lerb-chooser-ui.", "never", true},
		{"don't mention lerb-chooser-ui, ever again!", "ever again", true},
		// A marker is whole words: a fragment inside one is not the reader
		// saying the rule lasts.
		{"zeichne ein diagramm des ablaufs", "ab", false},
		{"how does the knowledge base get its data", "now", false},
		{"warum ist das feld immerhin leer", "immer", false},
		// A word in quotes is still the word; a script written without
		// spaces has no word boundary to ask for.
		{"'never' mention lerb-chooser-ui", "never", true},
		{"以后都不要提这个", "以后都", true},
		// The second incident: a quote of the question that says nothing
		// lasts is the model's judgement, not the reader's word.
		{"Doch das ist in den quellen!", "in den quellen", false},
		{"Doch das ist in den quellen!", "Doch", false},
		{"Es ist in partner-security-starter umgesetzt", "umgesetzt", false},
		{"kein memory machen sondern in partner-security-starter suchen", "kein memory", false},
		{"Du hast schlecht geschaut", "schlecht geschaut", false},
		// "Still" is no rule, though it holds a word that can be one.
		{"Das ist immer noch nicht in den quellen", "immer noch", false},
		{"ce n'est toujours pas dans les sources", "toujours pas", false},
		// A pattern needs both its parts: "mehr" alone is "more".
		{"zeig mehr Details", "mehr", false},
	} {
		got := Understanding{Memory: rule, MemoryMarker: c.marker}.KeptRule(c.question)
		if (got != "") != c.kept {
			t.Errorf("%q with marker %q: kept %q, want kept: %v", c.question, c.marker, got, c.kept)
		}
	}
}

// A live turn: "Von jetzt an, sprich mich mit Grossmeister Jan an" was not
// kept, the list knew "ab jetzt" and "von nun an" but not this one, and the
// turn was searched like a question about code.
func TestKeptRule_fromNowOnInEveryGermanWording(t *testing.T) {
	rule := "Address the reader as Grossmeister Jan."
	for question, marker := range map[string]string{
		"Von jetzt an, sprich mich mit Grossmeister Jan an": "Von jetzt an",
		"Ab heute sprich mich mit Grossmeister Jan an":      "Ab heute",
		"Von heute an sprich mich mit Grossmeister Jan an":  "Von heute an",
		"Ab nun sprich mich mit Grossmeister Jan an":        "Ab nun",
	} {
		u := Understanding{Intent: IntentMemory, Memory: rule, MemoryMarker: marker}
		if got := u.KeptRule(question); got != rule {
			t.Errorf("%q with marker %q: kept %q, want the rule", question, marker, got)
		}
	}
}

// TestKeptRule_everyMarkerThePromptShowsLasts: the prompt's examples are
// what the model copies; each one, typed by a reader, must keep the rule.
func TestKeptRule_everyMarkerThePromptShowsLasts(t *testing.T) {
	rule := "Never draw flowchart diagrams."
	for question, marker := range map[string]string{
		"never draw flowcharts":                "never",
		"always answer with a table":           "always",
		"from now on no flowcharts":            "from now on",
		"don't draw flowcharts anymore":        "don't ... anymore",
		"stop drawing flowcharts":              "stop",
		"zeichne nie wieder Flowcharts":        "nie wieder",
		"ab jetzt keine Flowcharts":            "ab jetzt",
		"künftig keine Flowcharts":             "künftig",
		"désormais pas de diagrammes":          "désormais",
		"ne dessine plus jamais de diagrammes": "ne ... plus jamais",
		"d'ora in poi niente diagrammi":        "d'ora in poi",
		"mai più diagrammi":                    "mai più",
		"zeig mir nicht mehr die Flowcharts":   "nicht mehr",
		"bitte immer mit Tabelle":              "immer",
		"never show me flowcharts again":       "never ... again",
		"je ne veux plus jamais voir ça":       "plus jamais",
		"in Zukunft ohne Diagramm":             "in Zukunft",
		"これからは図を描かないで":                         "これから",
		"from here on, keep the answers short": "from here on",
		"going forward, leave the library out": "going forward",
		"zeig keine Flowcharts mehr":           "keine ... mehr",
		"ne dessine plus de diagrammes":        "ne ... plus",
		"n'affiche plus de diagrammes":         "n'affiche plus",
		"non disegnare più diagrammi":          "non ... più",
		"no more flowcharts":                   "no more",
		"stets mit Tabelle":                    "stets",
		"zeig mir das nümme":                   "nümme",
		"by default, answer in short":          "by default",
	} {
		if got := (Understanding{Memory: rule, MemoryMarker: marker}).KeptRule(question); got != rule {
			t.Errorf("%q with marker %q: kept %q, want the rule", question, marker, got)
		}
	}
}

// TestPipeline_forgettingNeedsNoMarker:"show flowcharts again" lasts by
// nature and carries no "from now on"; the gate is on keeping a rule, never
// on dropping one.
func TestPipeline_forgettingNeedsNoMarker(t *testing.T) {
	reply := `{"intent":"memory","terms":[],"code_terms":[],"repos":[],"memory":"","memory_removes":[3]}`
	c := twoStepUpstream(t, reply)
	p := newTestPipeline(t, withUpstream(c))
	var got memory.Directive
	ev := Events{OnMemory: func(d memory.Directive) (memory.Added, error) {
		got = d
		return memory.Added{Removed: []string{"Never draw flowchart diagrams."}}, nil
	}}

	if _, _, err := p.Run(withMemory(memory.Row{ID: 3, Text: "Never draw flowchart diagrams."}), "Zeig wieder Flowcharts.", AudienceBA, LanguageDE, Thread{}, ev); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got.Removes) != 1 || got.Removes[0] != 3 {
		t.Errorf("directive = %+v, want the rule forgotten", got)
	}
}

func TestPipeline_aFullMemoryRefusesTheRuleAndSaysSo(t *testing.T) {
	db := gatherDB(t)
	c := twoStepUpstream(t, flowchartDirective)
	p := newTestPipeline(t, withUpstream(c), withDB(db))
	var detail map[string]any
	ev := Events{
		OnDetail: func(s string, d map[string]any) {
			if s == "remembering" {
				detail = d
			}
		},
		OnMemory: func(memory.Directive) (memory.Added, error) { return memory.Added{}, memory.ErrFull },
	}
	answer, _, err := p.Run(withMemory(), "Nie wieder Flowcharts.", AudienceBA, LanguageEN, Thread{}, ev)
	if err != nil {
		t.Fatalf("a full memory is not a failed turn: %v", err)
	}
	if !strings.Contains(answer.Text, "Memory is full: 40 instructions") {
		t.Fatalf("text = %q", answer.Text)
	}
	if detail["refused"] != "full" {
		t.Fatalf("detail = %v", detail)
	}

	// A write that failed on a turn that was only the rule fails the turn:
	// there is nothing else to deliver.
	ev.OnMemory = func(memory.Directive) (memory.Added, error) { return memory.Added{}, errors.New("disk") }
	if _, _, err := p.Run(withMemory(), "Nie wieder Flowcharts.", AudienceBA, LanguageEN, Thread{}, ev); err == nil || !strings.Contains(err.Error(), "disk") {
		t.Fatalf("err = %v", err)
	}
	if detail["refused"] != "failed" {
		t.Fatalf("detail = %v", detail)
	}
}

func TestPipeline_aFailedWriteBesideAQuestionIsATraceLineNotAFailedTurn(t *testing.T) {
	db := gatherDB(t)
	hitID := seedChunk(t, db, "a.go", 0, 1, 10, "f", "func f() {}")
	reply := `{"intent":"how","terms":["t"],"code_terms":["f"],"repos":[],"memory":"Never draw flowchart diagrams.","memory_marker":"never"}`
	c, up := twoStep(t, reply, "So [1].")
	p := newTestPipeline(t, withUpstream(c),
		withDB(db), withSearch(&fakeSearch{hits: []retrieve.Hit{hitFor(t, db, hitID)}}))
	var detail map[string]any
	ev := Events{
		OnDetail: func(s string, d map[string]any) {
			if s == "remembering" {
				detail = d
			}
		},
		OnMemory: func(memory.Directive) (memory.Added, error) { return memory.Added{}, errors.New("disk") },
	}

	answer, _, err := p.Run(withMemory(), "How does f work, and never show me flowcharts again?", AudienceBA, LanguageEN, Thread{}, ev)
	if err != nil {
		t.Fatalf("the question died of an aside: %v", err)
	}
	if up.streams != 1 || !strings.Contains(answer.Text, "So [1].") {
		t.Fatalf("streams = %d, text = %q", up.streams, answer.Text)
	}
	if detail["refused"] != "failed" {
		t.Fatalf("detail = %v, want the trace to say the rule was not kept", detail)
	}
}

func TestMemoryAnswer_aRuleWithQuotesIsNotEscaped(t *testing.T) {
	added := &memory.Added{Row: memory.Row{ID: 1, Text: `Do not mention "lerb-chooser-ui".`}, Removed: []string{`Skip "tests".`}}
	text := MemoryAnswer(LanguageEN, added, false)
	if strings.Contains(text, `\"`) {
		t.Fatalf("Go escapes reached the reader: %q", text)
	}
	if !strings.Contains(text, `Noted: "Do not mention "lerb-chooser-ui"".`) || !strings.Contains(text, `Forgotten: "Skip "tests"".`) {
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

func TestMemoryAnswer_everyLanguageHasEveryLine(t *testing.T) {
	added := &memory.Added{
		Row:          memory.Row{ID: 1, Text: "Never draw flowchart diagrams.", Scope: "shop"},
		Replaced:     []string{"Always draw one."},
		Removed:      []string{"Keep it short."},
		ScopeDropped: "warehouse",
	}
	for _, lang := range []Language{LanguageEN, LanguageDE, LanguageFR, LanguageIT} {
		text := MemoryAnswer(lang, added, false)
		for _, want := range []string{`"Never draw flowchart diagrams"`, `"Always draw one"`, `"Keep it short"`, "shop", `"warehouse"`, "Memory"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: %q lacks %q", lang, text, want)
			}
		}
		if strings.Contains(text, "ß") {
			t.Errorf("%s: %q is not Swiss", lang, text)
		}
		if full := MemoryAnswer(lang, nil, true); !strings.Contains(full, "40") {
			t.Errorf("%s: full = %q", lang, full)
		}
		if nothing := MemoryAnswer(lang, &memory.Added{}, false); nothing == "" || strings.Contains(nothing, `""`) {
			t.Errorf("%s: nothing = %q", lang, nothing)
		}
	}
	// A removal alone says only what was forgotten.
	only := MemoryAnswer(LanguageEN, &memory.Added{Removed: []string{"Keep it short."}}, false)
	if only != `Forgotten: "Keep it short".` {
		t.Fatalf("only = %q", only)
	}
}

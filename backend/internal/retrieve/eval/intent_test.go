package eval

import (
	"context"
	"testing"
	"time"

	"github.com/trick77/rongo/internal/ask"
	"github.com/trick77/rongo/internal/memory"
)

// intentStages are the declared stage names the classifier is told about,
// the way the product hands it declaredStages().Names(). Without them the
// prompt says no stage is declared and "between" is always empty, so a
// release question could not be measured at all.
var intentStages = []string{"prod", "intg", "test"}

// intentCase is one question and the lane it must reach. want is the intent
// asserted exactly, for the two lanes the pipeline branches on; notLane says
// only that neither of them is taken, which is the real requirement for a
// question that must be searched: "how", "why" and "where" route the same
// way and the gate picking one over another changes nothing.
//
// The stages themselves are not asserted here: the classifier no longer
// reports them, releasePair reads them from the question's own words, and
// release_test.go covers that.
type intentCase struct {
	name     string
	question string
	follows  string
	want     string
	notLane  bool
	record   bool
	// answered is the previous turn's answer, for a follow-up that refers
	// to it: a rework exists only with one above.
	answered string
	// memory runs the case with memory on, and rule says whether the
	// product offers to keep a standing rule from it: a card the reader says
	// Remember or No on (ask.Understanding.KeptRule). anyRule leaves that
	// open: a card on a correction is acceptable by design, No answers it as
	// the question it was, so only the lane is graded.
	memory  bool
	rule    bool
	anyRule bool
}

// intentCases is the gate's routing measured where it is decided, which
// TestEvalMeasureAnswers cannot see: its rubrics grade answer prose and
// carry no intent, and its corpus declares no stages.
//
// The bug behind these: a turn asking how something is configured on prod,
// followed by "and how is it configured on intg", was classified release
// and answered from commits. recall puts both turns in one message, so the
// gate counted two stages across two questions and read a version delta
// out of a configuration question.
var intentCases = []intentCase{{
	name:     "config follow-up keeps the stage of its own question",
	question: "and how is it configured on intg?",
	follows:  "how is the request timeout configured on prod?",
	notLane:  true,
}, {
	name:     "a configuration difference across two stages is not a release",
	question: "what is the config difference on the request timeout between intg and prod?",
	notLane:  true,
}, {
	name:     "release notes are a release",
	question: "release notes between intg and prod",
	want:     ask.IntentRelease,
}, {
	name:     "release notes in German are a release",
	question: "Release Notes zwischen intg und prod",
	want:     ask.IntentRelease,
}, {
	name:     "a hyphen is not a different word",
	question: "release-notes between intg and prod",
	want:     ask.IntentRelease,
}, {
	// Recorded, not graded. The trigger moved off stage count, so this
	// phrasing asks for no notes and could have fallen to a search or to
	// "changes". Two runs said "release" both times, which is why nothing
	// was lost by narrowing the trigger; left recorded rather than asserted
	// because it is the gate's own reading, not a rule the product states.
	name:     "what is between two stages, with no notes asked for",
	question: "what is between prod and intg?",
	record:   true,
}, {
	// The incident: one reply called this a rework AND a standing rule, the
	// next a rule alone, and every later answer of that reader drew one.
	name:     "a diagram of the previous answer is a rework and no rule",
	question: "zeichne ein diagramm des ablaufs",
	follows:  "wie funktioniert der bypass der partnervalidierung?",
	answered: bypassAnswer,
	want:     ask.IntentRework,
	memory:   true,
}, {
	name:     "the same in English",
	question: "draw that as a diagram",
	follows:  "how does the partner validation bypass work?",
	answered: bypassAnswer,
	want:     ask.IntentRework,
	memory:   true,
}, {
	name:     "the same in French",
	question: "fais-en un diagramme",
	follows:  "comment fonctionne le contournement de la validation?",
	answered: bypassAnswer,
	want:     ask.IntentRework,
	memory:   true,
}, {
	name:     "a table of the previous answer is a rework and no rule",
	question: "als Tabelle bitte",
	follows:  "wie funktioniert der bypass der partnervalidierung?",
	answered: bypassAnswer,
	want:     ask.IntentRework,
	memory:   true,
}, {
	name:     "from now on is a rule",
	question: "ab jetzt immer mit Diagramm",
	want:     ask.IntentMemory,
	memory:   true,
	rule:     true,
}, {
	name:     "never again is a rule",
	question: "never show me flowcharts again",
	want:     ask.IntentMemory,
	memory:   true,
	rule:     true,
}, {
	// The second incident: five follow-ups that corrected the answer or
	// pointed at a repository were each kept as a standing rule, ended
	// templated, searched nothing. The model quoted words of the question
	// as the marker. Nothing is kept on its own any more: at worst the
	// reader is asked, and No searches. The lane is what is graded.
	name:     "a correction is no release lane",
	question: "Doch das ist in den quellen!",
	follows:  caseQuestion,
	answered: caseAnswer,
	notLane:  true,
	memory:   true,
	anyRule:  true,
}, {
	name:     "look closer is no release lane",
	question: "du musst genauer schauen, das ist in den quellen belegt",
	follows:  caseQuestion,
	answered: caseAnswer,
	notLane:  true,
	memory:   true,
	anyRule:  true,
}, {
	name:     "a repository pointer is no release lane",
	question: "Es ist in partner-security-starter umgesetzt",
	follows:  caseQuestion,
	answered: caseAnswer,
	notLane:  true,
	memory:   true,
	anyRule:  true,
}, {
	name:     "a complaint with a repository pointer is no release lane",
	question: "Du hast schlecht geschaut, es ist in partner-security-starter umgesetzt",
	follows:  caseQuestion,
	answered: caseAnswer,
	notLane:  true,
	memory:   true,
	anyRule:  true,
}, {
	name:     "narrowing this answer to one subject is no release lane",
	question: "Es geht mir nur um die Rückfälle",
	follows:  "Fallübersicht2, UVIV-Rückfälle vor 2022, wann wird ein UVIV-Rückfall ausgeblendet?",
	answered: caseAnswer,
	notLane:  true,
	memory:   true,
	anyRule:  true,
}, {
	name:     "asking for no memory is no release lane",
	question: "kein memory machen sondenr in partner-security-starter suchen nach der initalen frage",
	follows:  caseQuestion,
	answered: caseAnswer,
	notLane:  true,
	memory:   true,
	anyRule:  true,
}, {
	// The live miss of the word list: the phrase was not on it, and the
	// turn searched 51k tokens of code instead of asking.
	name:     "von jetzt an is a rule",
	question: "Von jetzt an, sprich mich mit Grossmeister Jan an",
	want:     ask.IntentMemory,
	memory:   true,
	rule:     true,
}}

// caseQuestion and caseAnswer are the second incident's first turn, the
// answer cut to its opening as the understanding step sees it.
const (
	caseQuestion = "In der Fallübersicht, wenn wir einen uviv fall anzeigen und dieser vor 2022 liegt, " +
		"was sind genau die kriterien, damit dieser angezeigt wird oder nicht?"
	caseAnswer = "Laut Kommentar in falluebersicht2-service sollen IV-Stellen mit UVIV-Vertrag Fälle mit " +
		"Ereignisdatum vor dem 1. Januar 2022 nicht sehen – ausgenommen Rückfälle ab diesem Stichtag; die " +
		"eigentliche Entscheidungslogik liegt jedoch in einer externen Freigabekomponente, deren Implementierung " +
		"nicht unter den Quellen ist."
)

// bypassAnswer is the opening of the incident's first answer, which is all
// the understanding step is shown of one.
const bypassAnswer = "Der CRM-Bypass der Partnervalidierung funktioniert so, dass eine Schadenmeldung mit dem " +
	"Verarbeitungshinweis BYPASS_PARTNERVALIDATION bei der Ereignisregistrierung an Syrius technisch verändert " +
	"wird: Die Sozialversicherungsnummer wird entfernt und eine vorhandene Personalnummer durch einen künstlichen " +
	"Wert mit Präfix BYPASS- ersetzt; in einer Produktionsumgebung wird diese Änderung nicht angewendet."

// TestEvalUnderstandIntent measures the classifier's intent on the release
// gate, one short-gate call per case. Run it twice: a pinned gate call still
// re-rolls, and a one-case gap between runs says nothing.
//
//	BACKEND_EVAL=1 BACKEND_LLM_MODEL=... BACKEND_LLM_GATE_MODEL=... LLMWIRE_<PROVIDER>_API_KEY=... go test ./internal/retrieve/eval/ -run TestEvalUnderstandIntent -v
func TestEvalUnderstandIntent(t *testing.T) {
	requireEval(t)
	u := ask.NewUnderstander(evalLLM(t, 2*time.Minute))

	for _, tc := range intentCases {
		t.Run(tc.name, func(t *testing.T) {
			thread := ask.Thread{Question: tc.follows, Answer: tc.answered}
			ctx := context.Background()
			if tc.memory {
				ctx = memory.With(ctx, memory.NewHolder(nil))
			}
			var got ask.Understanding
			var last error
			for attempt := 1; attempt <= expandAttempts; attempt++ {
				got, last = u.Understand(ctx, tc.question, thread, intentStages)
				if last == nil {
					break
				}
				t.Logf("RETRY %d/%d: %v", attempt, expandAttempts, last)
				time.Sleep(time.Duration(attempt) * time.Second)
			}
			if last != nil {
				t.Fatalf("understand: %v", last)
			}
			if tc.record {
				t.Logf("RECORDED intent=%q stage=%q", got.Intent, got.Stage)
				return
			}
			switch {
			case tc.notLane:
				if got.Intent == ask.IntentRelease || got.Intent == ask.IntentChanges {
					t.Errorf("intent = %q, want a searched turn (stage=%q)", got.Intent, got.Stage)
				}
			case got.Intent != tc.want:
				t.Errorf("intent = %q, want %q (stage=%q)", got.Intent, tc.want, got.Stage)
			}
			if tc.memory {
				kept := got.KeptRule(tc.question)
				t.Logf("memory=%q marker=%q kept=%q", got.Memory, got.MemoryMarker, kept)
				if !tc.anyRule && (kept != "") != tc.rule {
					t.Errorf("rule offered = %q, want offered: %v", kept, tc.rule)
				}
			}
		})
	}
}

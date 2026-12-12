package ask

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/trick77/rongo/internal/llm"
)

// modelUpstream answers one completion with the given content and records the
// request it saw.
func modelUpstream(t *testing.T, content string) (*llm.Client, *string, *string) {
	t.Helper()
	var gotModel, gotPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &req)
		gotModel = req.Model
		for _, m := range req.Messages {
			gotPrompt += m.Content + "\n"
		}
		writeCompletion(w, content)
	}))
	t.Cleanup(srv.Close)
	return fakeLLM(t, srv), &gotModel, &gotPrompt
}

const appleTVReply = `{
  "intent": "how",
  "terms": ["playback without sign-in", "access for external playback devices"],
  "code_terms": ["AirPlay", "playbackgrant", "token"],
  "repos": ["peeq"]
}`

func TestUnderstand_returnsTermsAndGuessedCodeVocabulary(t *testing.T) {
	// The whole point of this step: the question says "Apple TV", the code says
	// "AirPlay". A fake that echoed the question's own words back would measure
	// an expansion that expands nothing.
	c, _, _ := modelUpstream(t, appleTVReply)
	q := "How does an Apple TV get at the media file without signing in?"

	got, err := NewUnderstander(c).Understand(context.Background(), q, Thread{}, nil)
	if err != nil {
		t.Fatalf("Understand: %v", err)
	}

	if got.Intent != "how" {
		t.Errorf("Intent = %q", got.Intent)
	}
	if len(got.CodeTerms) == 0 {
		t.Fatal("no code vocabulary guessed")
	}
	var bridged bool
	for _, term := range got.CodeTerms {
		if !strings.Contains(strings.ToLower(q), strings.ToLower(term)) {
			bridged = true
		}
	}
	if !bridged {
		t.Errorf("code terms %v all appear in the question already — that is not an expansion", got.CodeTerms)
	}
	if len(got.Repos) != 1 || got.Repos[0] != "peeq" {
		t.Errorf("Repos = %v", got.Repos)
	}
}

func TestUnderstand_runsOnTheGateLane(t *testing.T) {
	// Nobody reads this output; it is an id-and-label step. Running it on Pro
	// would pay the expensive queue for a JSON blob.
	c, model, prompt := modelUpstream(t, appleTVReply)

	if _, err := NewUnderstander(c).Understand(context.Background(), "How does shipping work?", Thread{}, nil); err != nil {
		t.Fatalf("Understand: %v", err)
	}

	if *model != testGateModel {
		t.Errorf("model = %q, want the short-gate deployment", *model)
	}
	if !strings.Contains(*prompt, "How does shipping work?") {
		t.Error("the question never reached the prompt")
	}
}

func TestUnderstand_malformedJsonIsAnErrorNotAnEmptyExpansion(t *testing.T) {
	// An empty Understanding would silently fall back to searching the raw
	// question — the exact behaviour this step exists to replace, and it would
	// look like the expansion simply did not help.
	c, _, _ := modelUpstream(t, "I think you mean the playback code?")

	_, err := NewUnderstander(c).Understand(context.Background(), "x", Thread{}, nil)

	if err == nil {
		t.Fatal("prose answer accepted as an understanding")
	}
}

// TestUnderstand_readsTheAskForEveryRepository pins the one thing that lets a
// reader opt out of the repository card in advance: saying so in the question.
// Without it "in all repos, how are token costs calculated?" is
// indistinguishable from a question that named nothing, and the router would
// ask which repository was meant after the reader already said.
func TestUnderstand_readsTheAskForEveryRepository(t *testing.T) {
	c, _, prompt := modelUpstream(t, `{
  "intent": "how",
  "terms": ["token cost"],
  "code_terms": ["pricing"],
  "repos": [],
  "all_repos": true
}`)

	got, err := NewUnderstander(c).Understand(context.Background(), "in all repos, how are token costs calculated in $?", Thread{}, nil)
	if err != nil {
		t.Fatalf("Understand: %v", err)
	}
	if !got.AllRepos {
		t.Error("all_repos must reach the understanding, or the reader's own words never leave this step")
	}
	if len(got.Repos) != 0 {
		t.Errorf("Repos = %v, want none named", got.Repos)
	}
	if !strings.Contains(*prompt, "all_repos") {
		t.Errorf("the prompt never asks for the field:\n%s", *prompt)
	}
}

// TestUnderstand_carriesThePreviousTurnSoAFollowUpCanBeResolved: "Kannst du
// das in einem Diagramm aufzeigen?" names no mechanism, no module and no
// repository, because the reader named all three a turn ago. Alone it is
// searched for as the word "Diagramm".
func TestUnderstand_carriesThePreviousTurnSoAFollowUpCanBeResolved(t *testing.T) {
	c, _, prompt := modelUpstream(t, `{"intent":"how","terms":["t"],"code_terms":["c"],"repos":[]}`)
	prev := Thread{
		Question: "Wie unterscheidet sich rongo von reinem RAG auf dem Quellcode?",
		Answer:   "rongo indexiert Symbole mit universal-ctags [1] und zitiert jede Aussage [2].",
	}

	if _, err := NewUnderstander(c).Understand(context.Background(),
		"Kannst du das in einem Diagramm aufzeigen?", prev, nil); err != nil {
		t.Fatalf("Understand: %v", err)
	}

	if !strings.Contains(*prompt, prev.Question) {
		t.Errorf("the previous question never reached the call:\n%s", *prompt)
	}
	if !strings.Contains(*prompt, "universal-ctags") {
		t.Errorf("the previous answer never reached the call:\n%s", *prompt)
	}
	if strings.Contains(*prompt, "[1]") {
		t.Errorf("citation markers number sources this call cannot see:\n%s", *prompt)
	}
	if !strings.Contains(*prompt, "Question: Kannst du das in einem Diagramm aufzeigen?") {
		t.Errorf("the question being asked now must be the last thing in the message:\n%s", *prompt)
	}
}

// TestUnderstand_thePriorQuestionIsStampedNotRead: the previous question
// reaches the search because Go puts it there, not because the model chose to
// keep it. A reply that volunteers "prior" cannot influence the field, and a
// first turn leaves it empty.
func TestUnderstand_thePriorQuestionIsStampedNotRead(t *testing.T) {
	c, _, _ := modelUpstream(t, `{"intent":"how","terms":["t"],"code_terms":["c"],"repos":[],"prior":"nonsense the model made up"}`)
	prev := Thread{Question: "Wann genau und was genau macht der ZAS Check?", Answer: "ServiceZas prüft die Versichertennummer."}

	got, err := NewUnderstander(c).Understand(context.Background(), "In welchem Formularschritt passiert das?", prev, nil)
	if err != nil {
		t.Fatalf("Understand: %v", err)
	}
	if got.Prior != prev.Question {
		t.Errorf("Prior = %q, want the previous question the record holds, never the model's own word", got.Prior)
	}

	c2, _, _ := modelUpstream(t, `{"intent":"how","terms":["t"],"code_terms":["c"],"repos":[],"prior":"nonsense"}`)
	first, err := NewUnderstander(c2).Understand(context.Background(), "How is pricing resolved?", Thread{}, nil)
	if err != nil {
		t.Fatalf("Understand: %v", err)
	}
	if first.Prior != "" {
		t.Errorf("Prior = %q on a first turn, want empty", first.Prior)
	}
}

// TestSearchTexts_aFirstTurnIsUnchanged: the lanes a question with no thread
// behind it searches are exactly what they were. This is the eval baseline.
func TestSearchTexts_aFirstTurnIsUnchanged(t *testing.T) {
	u := Understanding{Terms: []string{"pricing", "cost per token"}, CodeTerms: []string{"Price", "CostNanoUSD"}}
	q := "How is pricing resolved?"

	texts := u.SearchTexts(q)

	want := []string{q, "pricing cost per token", u.CodeText()}
	if !slices.Equal(texts, want) {
		t.Errorf("search texts = %v, want %v", texts, want)
	}
	if texts[len(texts)-1] != u.CodeText() {
		t.Error("the last lane must stay CodeText's: the keyword lane finds the code rung by comparing the two")
	}
}

// TestSearchTexts_aFollowUpSearchesThePreviousQuestion is the whole fix. A
// follow-up names its subject a turn ago, so the search has to carry it -
// whatever the expansion came back with.
func TestSearchTexts_aFollowUpSearchesThePreviousQuestion(t *testing.T) {
	// Terms and code terms that lost the subject entirely, which is the
	// failure this exists for.
	u := Understanding{
		Prior:     "Wann genau und was genau macht der ZAS Check?",
		Terms:     []string{"Wo im Formularablauf findet dieser Vorgang statt?"},
		CodeTerms: []string{"FormStep", "StepSequence"},
	}
	q := "In welchem Formularschritt passiert das?"

	texts := u.SearchTexts(q)

	if len(texts) != 4 {
		t.Fatalf("search texts = %v, want the question, the previous question, the terms and the code", texts)
	}
	if texts[0] != q {
		t.Errorf("first lane = %q, want the question as asked", texts[0])
	}
	if texts[1] != u.Prior {
		t.Errorf("second lane = %q, want the previous question", texts[1])
	}
	if !strings.Contains(strings.Join(texts, " "), "ZAS") {
		t.Error("the subject the follow-up points at never reaches the search")
	}
	if texts[len(texts)-1] != u.CodeText() {
		t.Error("the last lane must stay CodeText's")
	}
}

// TestUnderstandPrompt_aFirstTurnIsByteIdenticalToTheMeasuredOne is the guard
// the eval cannot be: TestEvalMeasureAnswers has no follow-up questions, so a
// first turn's prompt is the only part of this change it could see, and the
// cheapest way not to move that number is not to touch those bytes.
//
// The golden is the rendering of the prompt as it stood when the baseline was
// taken. A deliberate first-turn prompt change updates it AND re-runs the
// eval twice; anything else failing here is an accident.
func TestUnderstandPrompt_aFirstTurnIsByteIdenticalToTheMeasuredOne(t *testing.T) {
	first := understandPrompt(false, false)
	if !strings.HasSuffix(first, goldenFirstTurnTail) {
		t.Errorf("the first-turn prompt no longer ends as the measured one did.\ngot tail:\n%q\nwant tail:\n%q",
			first[max(0, len(first)-len(goldenFirstTurnTail)):], goldenFirstTurnTail)
	}
	// Every %s is filled: a stray verb would reach the model as "%!s(MISSING)".
	if strings.Contains(first, "%!") {
		t.Errorf("unfilled format verb in the prompt:\n%s", first)
	}
	if strings.Contains(understandPrompt(true, true), "%!") {
		t.Error("unfilled format verb in the memory+follow-up prompt")
	}
}

// goldenFirstTurnTail is the last paragraphs of the first-turn prompt exactly
// as origin/master renders them, blank lines included.
const goldenFirstTurnTail = `A question may arrive with the previous turn of the conversation above it. That
material is there for ONE purpose: to resolve what the current question leaves
out - "that", "this", "it", "and how about the other one", a question with no
subject at all. Everything you answer with describes the CURRENT question. A
follow-up that stays on the subject inherits it; a follow-up that changes the
subject gets the new one, and the previous turn contributes nothing to it. A
follow-up that only moves the window of a changes question ("only the last
two days") keeps intent "changes" and the topic.

code_terms is the most important part. The question is phrased in the language
of the business domain, the code is not: someone asking about an "Apple TV"
means "AirPlay" in the code; someone asking about "disk almost full" means
"statfs" or "free bytes". Guess that bridge, even when you are not sure. Do not
simply repeat the words of the question.

No running text, no explanation, just the JSON object.`

// TestUnderstand_aFollowUpIsToldToCarryTheSubject: the gate is driven by the
// thread, not by a flag a caller might forget.
func TestUnderstand_aFollowUpIsToldToCarryTheSubject(t *testing.T) {
	c, _, sys := modelUpstream(t, `{"intent":"how","terms":["t"],"code_terms":["c"],"repos":[]}`)
	prev := Thread{Question: "Wann genau und was genau macht der ZAS Check?", Answer: "ServiceZas prüft."}

	if _, err := NewUnderstander(c).Understand(context.Background(), "In welchem Formularschritt passiert das?", prev, nil); err != nil {
		t.Fatalf("Understand: %v", err)
	}
	if !strings.Contains(strings.Join(strings.Fields(*sys), " "), "EVERY entry of terms") {
		t.Errorf("the follow-up rule never reached the call:\n%s", *sys)
	}
}

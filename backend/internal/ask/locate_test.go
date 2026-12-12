package ask

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trick77/rongo/internal/llm"
	"github.com/trick77/rongo/internal/retrieve"
)

// The fixtures here are the case the loop was built for, spelled the way the
// estate spells it: a German question about "Anzahl Haustiere" whose answer is a
// converter calling setAnzahlhaustiere, a name FTS5 indexes inside one token and
// a keyword lane therefore cannot reach. Placeholder identifiers would test
// that a loop loops; these test that it reaches the place, and a cap once
// shipped green with stems called alpha, bravo and charlie while the feature
// did not work on its own case.

// locateRound is one scripted upstream turn: the tool calls to answer with,
// or content when the model is done.
type locateRound struct {
	content string
	calls   []llm.ToolCall
	// finish overrides the finish reason, so a round can be cut at the cap.
	finish string
}

// locateLLM answers each round in order and records how many it was asked
// for. A round past the end answers "done", so a loop that runs longer than
// the script says is visible as a round count, not a hang.
func locateLLM(t *testing.T, rounds []locateRound, asked *int) *llm.Client {
	t.Helper()
	return locateLLMSeeing(t, rounds, asked, nil)
}

// locateLLMSeeing is locateLLM that also records the tool results each
// request carried, so a test can check what the model was TOLD.
func locateLLMSeeing(t *testing.T, rounds []locateRound, asked *int, told *[]string) *llm.Client {
	t.Helper()
	// The fake advances its own round counter. It must not depend on the
	// caller passing one: with a nil counter an earlier version replayed
	// round one forever, and the test asserting that the SECOND query differs
	// from the first failed against a loop that was working correctly.
	seen := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if told != nil {
			*told = (*told)[:0]
			for _, m := range req.Messages {
				if m.Role == "tool" {
					*told = append(*told, m.Content)
				}
			}
		}
		i := seen
		seen++
		if asked != nil {
			*asked = seen
		}
		msg := map[string]any{"content": "done"}
		finish := "stop"
		if i < len(rounds) {
			msg["content"] = rounds[i].content
			if calls := rounds[i].calls; len(calls) > 0 {
				wire := make([]any, 0, len(calls))
				for n, c := range calls {
					wire = append(wire, map[string]any{
						"id": c.ID, "type": "function", "index": n,
						"function": map[string]any{"name": c.Name, "arguments": c.Arguments},
					})
				}
				msg["tool_calls"] = wire
				finish = "tool_calls"
			}
			if rounds[i].finish != "" {
				finish = rounds[i].finish
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": msg, "finish_reason": finish}},
			"usage":   map[string]int{},
		})
	}))
	t.Cleanup(srv.Close)
	return fakeLLM(t, srv)
}

// locateSearcher is a Searcher whose grep lane answers from a fixed table of
// pattern to hits, so a test can say what the substring scan sees.
type locateSearcher struct {
	seeds  map[string][]retrieve.Hit
	search map[string][]retrieve.Hit
	// asked records every pattern the scan was given, in order: the loop's
	// whole point is that the SECOND query differs from the first.
	asked *[]string
	// repos records the repository restriction each call ran under, so a
	// test can check the ceiling reached the lookup.
	repos *[]string
}

func (s locateSearcher) Search(_ context.Context, q retrieve.Query) ([]retrieve.Hit, error) {
	return s.search[q.Text], nil
}

// SeedHits is NOT what the grep tool calls, and answering from the same table
// is what hid a real defect: the tool used to call SeedHits, whose accessor
// derivation, length floor and file ceiling would have returned nothing for a
// literal the model had spelled correctly. A fake keyed on the query text
// made that invisible, because it is the one thing the real SeedHits does not
// do. Left returning nothing, so a tool wired to it fails its test.
func (s locateSearcher) SeedHits(_ context.Context, _ retrieve.Query) ([]retrieve.Hit, error) {
	return nil, nil
}

// Substring is the raw scan the grep tool calls: the literal term, nothing
// derived from it.
func (s locateSearcher) Substring(_ context.Context, term string, _ int, repos []string, _ string, _ retrieve.StagePrefixes) ([]retrieve.Hit, error) {
	if s.asked != nil {
		*s.asked = append(*s.asked, term)
	}
	if s.repos != nil {
		*s.repos = append(*s.repos, repos...)
	}
	return s.seeds[term], nil
}

func (s locateSearcher) ResolveRepos(_ context.Context, want []string, _ string) ([]string, []string, error) {
	return want, nil, nil
}

func (s locateSearcher) Parked(context.Context, []string) ([]string, error) {
	return nil, nil
}

func call(id, name, args string) llm.ToolCall {
	return llm.ToolCall{ID: id, Name: name, Arguments: args}
}

func TestLocate_isOffWithoutAClient(t *testing.T) {
	db := gatherDB(t)
	id := seedChunk(t, db, "Converter.java", 0, 1, 10, "toHouseholdType", "class X {}")
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000})
	sources := []Source{sourceOf(t, db, id)}

	got, report, err := g.Locate(context.Background(), "wo?", sources, nil, false, nil)
	if err != nil {
		t.Fatalf("Locate: %v", err)
	}
	if report.Skipped != "off" {
		t.Errorf("Skipped = %q, want off", report.Skipped)
	}
	if len(got) != 1 {
		t.Errorf("sources = %d, want the ones it was given", len(got))
	}
}

func TestLocate_grepLandsTheConverterTheRankedLanesMissed(t *testing.T) {
	// The case in one test: the gathered sources NAME the field, the place
	// that sets it is reachable only by substring, and the loop asks for it.
	db := gatherDB(t)
	namingID := seedChunk(t, db, "HouseholdEntity.java", 0, 100, 120, "anzahlHaustiere",
		"@Column(name = \"anzahl_haustiere\") private Integer anzahlHaustiere;")
	converterID := seedChunk(t, db, "ConverterPetRegistry.java", 0, 150, 170, "toHouseholdType",
		"Optional.ofNullable(household.getAnzahlHaustiere()).ifPresent(wsHousehold::setAnzahlhaustiere);")

	var asked []string
	searcher := locateSearcher{
		seeds: map[string][]retrieve.Hit{"setAnzahlhaustiere": {hitInFor(t, db, converterID)}},
		asked: &asked,
	}
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		WithLocateLoop(locateLLM(t, []locateRound{
			{calls: []llm.ToolCall{call("c1", "grep", `{"pattern":"setAnzahlhaustiere"}`)}},
			{content: "FOUND: ConverterPetRegistry.java:150 ifPresent(wsHousehold::setAnzahlhaustiere)"},
		}, nil), searcher)
	sources := []Source{sourceOf(t, db, namingID)}

	got, report, err := g.Locate(context.Background(),
		"Wie wird die Anzahl Haustiere an Ledger uebermittelt?", sources, nil, false, nil)
	if err != nil {
		t.Fatalf("Locate: %v", err)
	}

	s, ok := sourceIn(got, "peeq", "ConverterPetRegistry.java")
	if !ok {
		t.Fatalf("sources = %v, want the converter the loop looked for", repoPaths(got))
	}
	// The reason says how it arrived and carries the index's spelling, never
	// the model's prose: reachedVia renders it for the answer prompt.
	if s.Reason != "locate:found" {
		t.Errorf("reason = %q, want locate:found: grep shows lines, the conclusion admits", s.Reason)
	}
	// Never hop 0: hitRepos reads hop 0 to say which repositories the
	// question's own search reached, and a loop landing is not that.
	if s.Hop != 3 {
		t.Errorf("hop = %d, want MaxHops+2", s.Hop)
	}
	if len(report.Calls) != 1 || !strings.Contains(report.Calls[0], "grep(setAnzahlhaustiere) 1 lines") {
		t.Errorf("Calls = %v, want the grep with its line count", report.Calls)
	}
}

func TestLocate_stopsAtTheRoundCeiling(t *testing.T) {
	// A model that keeps asking is bounded by rounds, not by calls.
	db := gatherDB(t)
	id := seedChunk(t, db, "HouseholdEntity.java", 0, 100, 120, "anzahlHaustiere", "private Integer anzahlHaustiere;")
	asked := 0
	searcher := locateSearcher{seeds: map[string][]retrieve.Hit{}}
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		WithLocateLoop(locateLLM(t, []locateRound{
			{calls: []llm.ToolCall{call("c1", "grep", `{"pattern":"a"}`)}},
			{calls: []llm.ToolCall{call("c2", "grep", `{"pattern":"b"}`)}},
			{calls: []llm.ToolCall{call("c3", "grep", `{"pattern":"c"}`)}},
			{calls: []llm.ToolCall{call("c4", "grep", `{"pattern":"d"}`)}},
		}, &asked), searcher)

	_, report, err := g.Locate(context.Background(), "wo?", []Source{sourceOf(t, db, id)}, nil, false, nil)
	if err != nil {
		t.Fatalf("Locate: %v", err)
	}
	// The looking rounds, plus the one closing call that asks what was found.
	// The conclusion is real spend and is counted: a trace reporting fewer
	// calls than the meter was billed for is a record disagreeing with the
	// bill.
	if want := locateMaxRounds + 1; asked != want {
		t.Errorf("asked the model %d times, want %d looking rounds plus the conclusion", asked, want)
	}
	if report.Rounds != locateMaxRounds {
		t.Errorf("Rounds = %d, want %d", report.Rounds, locateMaxRounds)
	}
}

func TestLocate_aFailedRoundKeepsWhatLandedAndNeverFailsTheTurn(t *testing.T) {
	// Same contract as the gap pass: every question was answered before this
	// loop existed, so it may never do worse than nothing.
	db := gatherDB(t)
	id := seedChunk(t, db, "HouseholdEntity.java", 0, 100, 120, "anzahlHaustiere", "private Integer anzahlHaustiere;")
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		WithLocateLoop(gapLLMFailing(t), locateSearcher{})
	g.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	sources := []Source{sourceOf(t, db, id)}

	got, report, err := g.Locate(context.Background(), "wo?", sources, nil, false, nil)
	if err != nil {
		t.Fatalf("Locate must not fail the turn: %v", err)
	}
	if report.Skipped != "call failed" {
		t.Errorf("Skipped = %q, want 'call failed'", report.Skipped)
	}
	if len(got) != 1 {
		t.Errorf("sources = %v, want the ones it was given", repoPaths(got))
	}
}

func TestLocate_staysOutOfAResumedTurn(t *testing.T) {
	// A module card replays exactly the hits its candidate was built from and
	// searches for nothing more, because the answer has to be built from what
	// the reader was offered. A loop looking past that would cite code the
	// card never showed.
	db := gatherDB(t)
	id := seedChunk(t, db, "HouseholdEntity.java", 0, 100, 120, "anzahlHaustiere",
		"private Integer anzahlHaustiere;")
	var asked []string
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		WithLocateLoop(locateLLM(t, []locateRound{
			{calls: []llm.ToolCall{call("c1", "grep", `{"pattern":"setAnzahlhaustiere"}`)}},
		}, nil), locateSearcher{seeds: map[string][]retrieve.Hit{}, asked: &asked})

	got, report, err := g.Locate(context.Background(), "wo?",
		[]Source{sourceOf(t, db, id)}, nil, true, nil)
	if err != nil {
		t.Fatalf("Locate: %v", err)
	}
	if report.Skipped != "resumed" {
		t.Errorf("Skipped = %q, want resumed", report.Skipped)
	}
	if len(asked) != 0 {
		t.Errorf("the scan ran %v on a resumed turn, want nothing", asked)
	}
	if len(got) != 1 {
		t.Errorf("sources = %d, want exactly what the card replayed", len(got))
	}
}

func TestLocate_honoursTheTurnsRepositoriesAsACeiling(t *testing.T) {
	// A thread is a funnel: it narrows and never widens. The loop is the one
	// place where the MODEL picks what to look in, so a repository the turn
	// did not reach must be refused rather than searched — and refused OUT
	// LOUD, because silently searching everything is the quiet widening the
	// rule exists to stop.
	db := gatherDB(t)
	seedRepo(t, db, "loom")
	id := seedChunkIn(t, db, "peeq", "HouseholdEntity.java", 0, 1, 10, "anzahlHaustiere",
		"private Integer anzahlHaustiere;")

	var asked []string
	searcher := locateSearcher{seeds: map[string][]retrieve.Hit{}, asked: &asked}
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		WithLocateLoop(locateLLM(t, []locateRound{
			{calls: []llm.ToolCall{call("c1", "grep", `{"pattern":"setAnzahlhaustiere","repo":"loom"}`)}},
			{content: "fertig"},
		}, nil), searcher)

	_, report, err := g.Locate(context.Background(), "wo?",
		[]Source{sourceOf(t, db, id)}, []string{"peeq"}, false, nil)
	if err != nil {
		t.Fatalf("Locate: %v", err)
	}
	// The scan must not have run at all: a repo outside the ceiling is
	// refused before the lookup, never widened into.
	if len(asked) != 0 {
		t.Errorf("the scan was asked %v, want nothing outside the turn's repositories", asked)
	}
	if len(report.Refused) != 1 || !strings.Contains(report.Refused[0], "outside") {
		t.Errorf("Refused = %v, want the call reported as outside the turn", report.Refused)
	}
}

func TestLocate_withNoRepoNamedTheToolSearchesTheTurnsOwn(t *testing.T) {
	// The other half: the model naming no repository must not mean "the whole
	// corpus". A pinned thread whose loop searched everything would admit and
	// cite a repository the reader excluded.
	db := gatherDB(t)
	id := seedChunkIn(t, db, "peeq", "HouseholdEntity.java", 0, 1, 10, "anzahlHaustiere",
		"private Integer anzahlHaustiere;")

	var gotRepos []string
	searcher := locateSearcher{seeds: map[string][]retrieve.Hit{}, repos: &gotRepos}
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		WithLocateLoop(locateLLM(t, []locateRound{
			{calls: []llm.ToolCall{call("c1", "grep", `{"pattern":"setAnzahlhaustiere"}`)}},
			{content: "fertig"},
		}, nil), searcher)

	if _, _, err := g.Locate(context.Background(), "wo?",
		[]Source{sourceOf(t, db, id)}, []string{"peeq"}, false, nil); err != nil {
		t.Fatalf("Locate: %v", err)
	}
	if len(gotRepos) != 1 || gotRepos[0] != "peeq" {
		t.Errorf("the scan ran over %v, want the turn's own repositories", gotRepos)
	}
}

func TestLocate_tellsTheModelWhyACallFoundNothing(t *testing.T) {
	// A call refused for its repository name, its arguments or its tool
	// found nothing for a reason that is not the spelling. "Try a different
	// spelling" would send the model away from a pattern that was right.
	db := gatherDB(t)
	id := seedChunk(t, db, "HouseholdEntity.java", 0, 100, 120, "anzahlHaustiere",
		"private Integer anzahlHaustiere;")
	var told []string
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		WithLocateLoop(locateLLMSeeing(t, []locateRound{
			{calls: []llm.ToolCall{
				call("c1", "grep", `{"pattern":"setAnzahlhaustiere","repo":"nope"}`),
				call("c2", "grep", `{"pattern":`),
				call("c3", "fetch", `{}`),
				call("c4", "grep", `{"pattern":"setAnzahlHaustiere"}`),
			}},
			{content: "Nichts gefunden."},
		}, nil, &told), locateSearcher{seeds: map[string][]retrieve.Hit{}})

	if _, _, err := g.Locate(context.Background(), "wo?",
		[]Source{sourceOf(t, db, id)}, nil, false, nil); err != nil {
		t.Fatalf("Locate: %v", err)
	}
	if len(told) != 4 {
		t.Fatalf("tool results = %q, want one per call", told)
	}
	for i, want := range []string{"not in the index", "not valid JSON", "no tool", "Nothing found"} {
		if !strings.Contains(told[i], want) {
			t.Errorf("result %d = %q, want it to say %q", i+1, told[i], want)
		}
	}
	for i := range told[:3] {
		if strings.Contains(told[i], "spelling") {
			t.Errorf("result %d = %q, tells the model to respell a call that was refused", i+1, told[i])
		}
	}
}

func TestLocate_searchAndReadLandAndEmptyArgumentsAreToldApart(t *testing.T) {
	// The other tools land like grep does, and a call with its one argument
	// left out is told that, not "nothing found": it looked up nothing.
	db := gatherDB(t)
	id := seedChunk(t, db, "HouseholdEntity.java", 0, 100, 120, "anzahlHaustiere",
		"private Integer anzahlHaustiere;")
	seedChunk(t, db, "ConverterPetRegistry.java", 0, 150, 170, "toHouseholdType",
		"Optional.ofNullable(household.getAnzahlHaustiere()).ifPresent(wsHousehold::setAnzahlhaustiere);")
	mapper := seedChunk(t, db, "HouseholdMapper.java", 0, 10, 30, "map",
		"target.setAnzahlHaustiere(source.getAnzahlHaustiere());")
	var told []string
	searcher := locateSearcher{search: map[string][]retrieve.Hit{
		"Anzahl Haustiere uebermitteln": {hitInFor(t, db, mapper)},
	}}
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		WithLocateLoop(locateLLMSeeing(t, []locateRound{
			{calls: []llm.ToolCall{
				call("c1", "search", `{"query":"Anzahl Haustiere uebermitteln"}`),
				call("c2", "read", `{"repo":"peeq","path":"ConverterPetRegistry.java","line":162}`),
				call("c3", "search", `{}`),
				call("c4", "grep", `{}`),
				call("c5", "symbol", `{}`),
				call("c6", "read", `{"repo":"peeq"}`),
			}},
			{content: "ConverterPetRegistry.java:162"},
		}, nil, &told), searcher)

	got, report, err := g.Locate(context.Background(), "wo?",
		[]Source{sourceOf(t, db, id)}, nil, false, nil)
	if err != nil {
		t.Fatalf("Locate: %v", err)
	}
	for _, path := range []string{"HouseholdMapper.java", "ConverterPetRegistry.java"} {
		s, ok := sourceIn(got, "peeq", path)
		if !ok {
			t.Errorf("sources = %v, want %s landed", repoPaths(got), path)
			continue
		}
		if !strings.HasPrefix(s.Reason, "locate:") {
			t.Errorf("%s arrived as %q, want a locate reason", path, s.Reason)
		}
	}
	if len(report.Landed) != 2 || len(report.Refused) != 4 {
		t.Errorf("Landed = %v, Refused = %v, want two landings and four calls not run", report.Landed, report.Refused)
	}
	if len(told) != 6 {
		t.Fatalf("tool results = %q, want one per call", told)
	}
	for i, r := range told[2:] {
		if !strings.Contains(r, "nothing was looked up") {
			t.Errorf("result %d = %q, want it to say nothing was looked up", i+3, r)
		}
	}
}

func TestLocate_runsAtMostTheCallLimitPerTurn(t *testing.T) {
	// A measured round came back with 38 calls. Running them all
	// would spend the reserve on one guess-storm; the rest are refused and
	// said so in the report.
	db := gatherDB(t)
	id := seedChunk(t, db, "HouseholdEntity.java", 0, 100, 120, "anzahlHaustiere",
		"private Integer anzahlHaustiere;")
	var calls []llm.ToolCall
	for i := 0; i < locateMaxCalls+4; i++ {
		calls = append(calls, call(fmt.Sprintf("c%d", i), "grep", fmt.Sprintf(`{"pattern":"p%d"}`, i)))
	}
	var asked, told []string
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		WithLocateLoop(locateLLMSeeing(t, []locateRound{
			{calls: calls},
			{content: "fertig"},
		}, nil, &told), locateSearcher{seeds: map[string][]retrieve.Hit{}, asked: &asked})

	_, report, err := g.Locate(context.Background(), "wo?",
		[]Source{sourceOf(t, db, id)}, nil, false, nil)
	if err != nil {
		t.Fatalf("Locate: %v", err)
	}
	if len(asked) != locateMaxCalls {
		t.Errorf("the scan ran %d times, want %d", len(asked), locateMaxCalls)
	}
	if want := fmt.Sprintf("at most %d tools per turn", locateMaxCalls); !strings.Contains(locateSystem, want) {
		t.Errorf("the prompt never tells the model the limit %q", want)
	}
	if len(report.Refused) != 4 {
		t.Errorf("Refused = %v, want the 4 calls over the limit", report.Refused)
	}
	// Every call the next request advertises has its result. The turn goes
	// back whole (a signed one on the Messages protocol cannot be trimmed),
	// so the calls over the limit are answered with a refusal.
	if len(told) != len(calls) {
		t.Fatalf("tool results = %d, want one per call the model asked for (%d)", len(told), len(calls))
	}
}

func TestPointedFirst_actsOnlyOnAFoundPlace(t *testing.T) {
	// A conclusion naming a file it rejected must not promote it: "only
	// reads it; not found" put the wrong file first and told the answer to
	// open with it.
	sources := []Source{
		{ChunkID: 1, Path: "a/HouseholdEntity.java", StartLine: 1, EndLine: 50},
		{ChunkID: 2, Path: "a/UserService.java", StartLine: 1, EndLine: 80},
		{ChunkID: 3, Path: "a/ConverterPetRegistry.java", StartLine: 140, EndLine: 170},
	}
	cases := []struct {
		name  string
		found string
		first int64
	}{
		{"a found place with its line", "FOUND: ConverterPetRegistry.java:150 calls the setter.", 3},
		{"not found naming a file", "NOT FOUND: UserService.java:12 only reads it.", 1},
		{"found at a line no gathered chunk holds", "FOUND: UserService.java:400 sets it.", 1},
		{"a longer name is not the file", "FOUND: MyConverterPetRegistry.java:150", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := pointedFirst(append([]Source(nil), sources...), c.found)
			if got[0].ChunkID != c.first {
				t.Errorf("first = %s, want chunk %d", got[0].Path, c.first)
			}
		})
	}
}

func TestLocate_grepListsMatchingLinesGroupedByFileLikeATerminalGrep(t *testing.T) {
	// opencode's first grep on the flagship returned 100 matching lines,
	// grouped by file, and the answering line was among them. The loop's
	// grep shows the same shape: every matching line, deduplicated across
	// overlapping chunks, the files the turn already holds marked.
	db := gatherDB(t)
	entity := seedChunk(t, db, "HouseholdEntity.java", 0, 1, 20, "HouseholdEntity",
		"class HouseholdEntity {\n  private Integer anzahlHaustiere;\n}")
	conv1 := seedChunk(t, db, "ConverterPetRegistry.java", 0, 150, 165, "toHouseholdType",
		"void toHouseholdType() {\n  x();\n  Optional.ofNullable(h.getAnzahlHaustiere()).ifPresent(ws::setAnzahlhaustiere);\n}")
	// An overlapping window over the same line must not list it twice.
	conv2 := seedChunk(t, db, "ConverterPetRegistry.java", 1, 152, 170, "toHouseholdType",
		"  Optional.ofNullable(h.getAnzahlHaustiere()).ifPresent(ws::setAnzahlhaustiere);\n}")
	var told []string
	searcher := locateSearcher{seeds: map[string][]retrieve.Hit{
		"anzahlhaustiere": {hitInFor(t, db, entity), hitInFor(t, db, conv1), hitInFor(t, db, conv2)},
	}}
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		WithLocateLoop(locateLLMSeeing(t, []locateRound{
			{calls: []llm.ToolCall{call("c1", "grep", `{"pattern":"anzahlhaustiere"}`)}},
			{content: "NOT FOUND: still looking"},
		}, nil, &told), searcher).WithLocateRounds(1)

	got, _, err := g.Locate(context.Background(), "wo?", []Source{sourceOf(t, db, entity)}, nil, false, nil)
	if err != nil {
		t.Fatalf("Locate: %v", err)
	}
	if len(told) == 0 {
		t.Fatal("no tool result reached the model")
	}
	out := told[0]
	for _, want := range []string{
		"Found 2 matching lines",
		"peeq HouseholdEntity.java [among the sources]",
		"  Line 2: private Integer anzahlHaustiere;",
		"peeq ConverterPetRegistry.java\n",
		"  Line 152: Optional.ofNullable(h.getAnzahlHaustiere()).ifPresent(ws::setAnzahlhaustiere);",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("grep output missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "Line 152:") != 1 {
		t.Errorf("line 152 listed %d times, want once across overlapping chunks:\n%s", strings.Count(out, "Line 152:"), out)
	}
	if len(got) != 1 {
		t.Errorf("sources = %v, want grep to admit nothing by itself", repoPaths(got))
	}
}

func TestLocate_aFoundPlaceOnlyGrepShowedIsAdmittedAndPutFirst(t *testing.T) {
	// grep admits nothing; the model decides. The place its conclusion
	// names is fetched, admitted and put first, so the answer can cite it.
	db := gatherDB(t)
	entity := seedChunk(t, db, "HouseholdEntity.java", 0, 1, 20, "HouseholdEntity", "private Integer anzahlHaustiere;")
	conv := seedChunk(t, db, "svc/ConverterPetRegistry.java", 0, 150, 170, "toHouseholdType",
		"x();\nx();\nOptional.ofNullable(h.getAnzahlHaustiere()).ifPresent(ws::setAnzahlhaustiere);")
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		WithLocateLoop(locateLLM(t, []locateRound{
			{calls: []llm.ToolCall{call("c1", "grep", `{"pattern":"setAnzahlhaustiere"}`)}},
			{content: "FOUND: svc/ConverterPetRegistry.java:152 ifPresent(ws::setAnzahlhaustiere)"},
		}, nil), locateSearcher{seeds: map[string][]retrieve.Hit{
			"setAnzahlhaustiere": {hitInFor(t, db, conv)},
		}}).WithLocateRounds(1)

	got, _, err := g.Locate(context.Background(), "wo?", []Source{sourceOf(t, db, entity)}, nil, false, nil)
	if err != nil {
		t.Fatalf("Locate: %v", err)
	}
	if got[0].ChunkID != conv {
		t.Errorf("first source = %s, want the converter the conclusion named", got[0].Path)
	}
	if got[0].Reason != "locate:found" {
		t.Errorf("reason = %q, want locate:found", got[0].Reason)
	}
}

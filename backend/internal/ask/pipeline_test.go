package ask

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/trick77/rongo/internal/llm"
	"github.com/trick77/rongo/internal/projects"
	"github.com/trick77/rongo/internal/retrieve"
	"github.com/trick77/rongo/internal/stages"
	"github.com/trick77/rongo/internal/units"
)

// fakeSearch records the query it was handed and returns fixed hits.
type fakeSearch struct {
	// mu guards the record: a comparison turn searches its repositories
	// concurrently.
	mu   sync.Mutex
	hits []retrieve.Hit
	got  retrieve.Query
	// substrings is what the raw scan finds, keyed on the literal term, and
	// substringTerms is every term it was asked for, in order.
	substrings     map[string][]retrieve.Hit
	substringTerms []string
	// queries is every query the turn ran, in order. A comparison turn runs
	// one per named repository, and only the sequence shows that.
	queries []retrieve.Query
	// indexed is what this fake index carries. Nil means "whatever the
	// question named", which is what every test that does not care about
	// scope wants: the guess passes through unchanged, as it did before
	// ResolveRepos existed.
	indexed []string
	// parked is what this fake index holds with `enabled: false`: not in
	// indexed, and not gone either.
	parked []string
}

// Parked answers from parked, in the order asked.
func (f *fakeSearch) Parked(_ context.Context, names []string) ([]string, error) {
	var out []string
	for _, n := range names {
		for _, p := range f.parked {
			if n == p {
				out = append(out, n)
			}
		}
	}
	return out, nil
}

func (f *fakeSearch) Search(_ context.Context, q retrieve.Query) ([]retrieve.Hit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = q
	f.queries = append(f.queries, q)
	return f.hits, nil
}

// Substring answers from a table keyed on the literal term, so a test can say
// what the raw scan sees. Nothing derived: that is the point of the method.
func (f *fakeSearch) Substring(_ context.Context, term string, _ int, _ []string, _ string, _ retrieve.StagePrefixes) ([]retrieve.Hit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.substringTerms = append(f.substringTerms, term)
	return f.substrings[term], nil
}

// ResolveRepos answers from indexed: the names it holds are the ones this
// fake index carries, and everything else the question named is unknown.
func (f *fakeSearch) ResolveRepos(_ context.Context, want []string, _ string) (known, unknown []string, err error) {
	if f.indexed == nil {
		return want, nil, nil
	}
	for _, n := range want {
		found := false
		for _, have := range f.indexed {
			if have == n {
				found = true
				break
			}
		}
		if found {
			known = append(known, n)
		} else {
			unknown = append(unknown, n)
		}
	}
	return known, unknown, nil
}

// searchFunc adapts a plain function to Searcher, for tests that only care
// whether search was called at all — Resume and Reexplain must never call it.
type searchFunc func(retrieve.Query) ([]retrieve.Hit, error)

// searchFuncMu serialises the closures: a comparison turn searches its
// repositories concurrently, and a test's closure records what it saw.
var searchFuncMu sync.Mutex

func (f searchFunc) Search(_ context.Context, q retrieve.Query) ([]retrieve.Hit, error) {
	searchFuncMu.Lock()
	defer searchFuncMu.Unlock()
	return f(q)
}

// ResolveRepos knows no repository: these tests never name one, and a fake
// that invented an index would hide a turn that searched the wrong scope.
func (f searchFunc) ResolveRepos(_ context.Context, _ []string, _ string) (known, unknown []string, err error) {
	return nil, nil, nil
}

// Substring scans nothing: the locate loop is off in these tests, and a
// pipeline with no loop must behave exactly as it did before the loop existed.
func (f searchFunc) Substring(_ context.Context, _ string, _ int, _ []string, _ string, _ retrieve.StagePrefixes) ([]retrieve.Hit, error) {
	return nil, nil
}

// Parked knows no parked repository: a name these tests resolve to nothing
// is one the index no longer carries.
func (f searchFunc) Parked(context.Context, []string) ([]string, error) {
	return nil, nil
}

// indexedSearch is searchFunc plus an index that carries some repositories.
// ResumeRepo asks whether the chosen one is still there before searching, so
// a fake that knows nothing would make every repository look deleted.
type indexedSearch struct {
	searchFunc
	indexed []string
}

func (s indexedSearch) ResolveRepos(_ context.Context, want []string, _ string) (known, unknown []string, err error) {
	for _, w := range want {
		for _, i := range s.indexed {
			if w == i {
				known = append(known, w)
			}
		}
	}
	return known, nil, nil
}

// withIndexedSearcher overrides the searcher with one whose index carries
// exactly the named repositories.
func withIndexedSearcher(indexed []string, fn func(retrieve.Query) ([]retrieve.Hit, error)) pipelineOpt {
	return func(f *pipelineFakes) { f.search = indexedSearch{searchFunc: searchFunc(fn), indexed: indexed} }
}

// fakeRouter returns a canned Decision regardless of input, so pipeline tests
// can drive Run's ask/don't-ask branch without a database, a margin or a
// model — Router's own ladder is route_test.go's job.
type fakeRouter struct {
	d   Decision
	err error
	// named is what Run passed as the question's resolved repositories, so a
	// test can check the rung's input reaches the router at all.
	named []string
	// all is the understanding's "the reader asked for every repository"
	// signal, for the same reason.
	all bool
	// projects is the declared grouping this turn sees. The zero Map is
	// "nothing declared", which is what almost every test here wants.
	projects    projects.Map
	projectsErr error
	// projectReads counts Projects calls: one turn reads the map once.
	projectReads int
	// units and unitDeps are what each repository is built from, per
	// repository name. Nil is a repository of one build.
	units    map[string][]units.Unit
	unitDeps map[string][]units.Dep
	// stages is the declared stage set this turn sees.
	stages stages.Set
}

func (f *fakeRouter) Route(_ context.Context, _ string, _ Audience, _ Language, _ []retrieve.Hit, namedRepos []string, allRepos bool) (Decision, error) {
	f.named = namedRepos
	f.all = allRepos
	return f.d, f.err
}

// Projects returns whatever the test declared, and the zero Map by default —
// which answers every repository with its own name, so a test that says nothing
// about projects gets the behaviour rongo had before they existed.
func (f *fakeRouter) Projects(context.Context) (projects.Map, error) {
	f.projectReads++
	return f.projects, f.projectsErr
}

// Units returns what the test declared for the repository, or nothing.
func (f *fakeRouter) Units(_ context.Context, repo string) ([]units.Unit, []units.Dep, error) {
	return f.units[repo], f.unitDeps[repo], nil
}

// Stages returns whatever the test declared; nil by default.
func (f *fakeRouter) Stages(_ context.Context) (stages.Set, error) {
	return f.stages, nil
}

// pipelineFakes is what newTestPipeline wires by default; an option overrides
// one piece without a test having to restate the rest.
type pipelineFakes struct {
	upstream *llm.Client
	search   Searcher
	db       *sql.DB
	gatherer *Gatherer
	router   Routes
}

type pipelineOpt func(*pipelineFakes)

// withUpstream overrides the model client a test pipeline talks to.
func withUpstream(c *llm.Client) pipelineOpt {
	return func(f *pipelineFakes) { f.upstream = c }
}

// withSearch overrides the searcher with a value the test keeps a handle on,
// typically a *fakeSearch it later reads the recorded query from.
func withSearch(s Searcher) pipelineOpt {
	return func(f *pipelineFakes) { f.search = s }
}

// withSearcher is withSearch for a bare function.
func withSearcher(fn func(retrieve.Query) ([]retrieve.Hit, error)) pipelineOpt {
	return withSearch(searchFunc(fn))
}

// withDB builds the gatherer over the database the test seeded, so the
// pipeline reads the chunks the test wrote.
func withDB(db *sql.DB) pipelineOpt {
	return func(f *pipelineFakes) { f.db = db }
}

// withGatherer hands the pipeline a gatherer the test built itself, for a
// test about the gatherer's own options.
func withGatherer(g *Gatherer) pipelineOpt {
	return func(f *pipelineFakes) { f.gatherer = g }
}

// withRouter overrides the router a test pipeline is built with.
func withRouter(r Routes) pipelineOpt {
	return func(f *pipelineFakes) { f.router = r }
}

// withRouterAsking makes the router end the turn with n named candidates,
// each carrying its own single hit so a later Resume can be driven from it.
func withRouterAsking(n int) pipelineOpt {
	cs := make([]Candidate, n)
	for i := range cs {
		repo := fmt.Sprintf("repo%d", i)
		cs[i] = Candidate{
			Repo:      repo,
			ModuleKey: fmt.Sprintf("m%d", i),
			Title:     fmt.Sprintf("Candidate %d", i),
			Summary:   "Testkandidat",
			Hits:      []retrieve.Hit{{ChunkID: int64(i + 1), Repo: repo, Path: "a.go"}},
		}
	}
	return func(f *pipelineFakes) { f.router = &fakeRouter{d: Decision{Ask: true, Candidates: cs}} }
}

// newTestPipeline builds a Pipeline over a migrated database, an upstream
// that answers both the understanding call and the final answer, a searcher
// that returns nothing, and a router that never asks — so each test overrides
// only the piece it is testing.
func newTestPipeline(t *testing.T, opts ...pipelineOpt) *Pipeline {
	t.Helper()
	f := pipelineFakes{
		search: &fakeSearch{},
		router: &fakeRouter{},
	}
	for _, o := range opts {
		o(&f)
	}
	// Defaults are built only when the test did not bring its own: a migrated
	// database and a fake server are not free.
	if f.upstream == nil {
		f.upstream = twoStepUpstream(t, appleTVReply, "Answer [1].")
	}
	if f.gatherer != nil && f.db != nil {
		t.Fatal("withDB and withGatherer together: the gatherer already holds a database")
	}
	if f.gatherer == nil {
		if f.db == nil {
			f.db = gatherDB(t)
		}
		f.gatherer = NewGatherer(f.db, GatherOptions{MaxHops: 1, TokenBudget: 5000})
	}
	return NewPipeline(f.upstream, f.search, f.gatherer, f.router)
}

// seen is what a two-step upstream recorded of its ANSWER calls; the
// understanding call leaves no trace, so a test can say the turn made no
// answer call by any of these being empty.
type seen struct {
	streams int      // answer calls streamed
	prompts []string // every message of every answer call, in order
	system  string   // the system message of the last answer call
}

// prompt is every recorded message joined, one per line, the shape a test
// greps with strings.Contains.
func (s *seen) prompt() string {
	var p string
	for _, m := range s.prompts {
		p += m + "\n"
	}
	return p
}

// twoStep answers the understanding call with the JSON and the answer call
// with a stream of the tokens, telling them apart by whether streaming was
// requested, and records what the answer call was handed.
func twoStep(t *testing.T, understanding string, tokens ...string) (*llm.Client, *seen) {
	t.Helper()
	s := &seen{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &req)
		if !req.Stream {
			writeCompletion(w, understanding)
			return
		}
		s.streams++
		for _, m := range req.Messages {
			s.prompts = append(s.prompts, m.Content)
			if m.Role == "system" {
				s.system = m.Content
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(w, tokens, "")
	}))
	t.Cleanup(srv.Close)
	return fakeLLM(t, srv), s
}

// twoStepUpstream is twoStep for a test that reads nothing back from it.
func twoStepUpstream(t *testing.T, understanding string, answerTokens ...string) *llm.Client {
	t.Helper()
	c, _ := twoStep(t, understanding, answerTokens...)
	return c
}

func TestPipeline_searchesWithTheExpansionNotJustTheQuestion(t *testing.T) {
	// The measured point of this phase. Searching the raw question alone is
	// what left the six questions at ranks 23 to 52.
	db := gatherDB(t)
	hitID := seedChunk(t, db, "backend/internal/playbackgrant/store.go", 0, 1, 20, "NewGrant", "func NewGrant() {}")
	search := &fakeSearch{hits: []retrieve.Hit{hitFor(t, db, hitID)}}
	c := twoStepUpstream(t, appleTVReply, "Access runs through a grant [1].")
	p := newTestPipeline(t, withUpstream(c), withDB(db), withSearch(search))
	q := "How does an Apple TV get at the media file without signing in?"

	got, _, err := p.Run(context.Background(), q, AudienceBA, LanguageEN, Thread{}, Events{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(search.got.Texts) < 2 {
		t.Fatalf("search texts = %v, want the question plus expansions", search.got.Texts)
	}
	if !strings.Contains(strings.ToLower(strings.Join(search.got.Texts, " ")), "airplay") {
		t.Errorf("search texts = %v, want the guessed code vocabulary", search.got.Texts)
	}
	if len(search.got.Repos) != 1 || search.got.Repos[0] != "peeq" {
		t.Errorf("repos = %v, want the hint from the understanding step", search.got.Repos)
	}
	if len(got.Citations) != 1 {
		t.Errorf("citations = %+v", got.Citations)
	}
}

func TestPipeline_nothingFoundNamesTheTermsItTried(t *testing.T) {
	// A dead end someone can act on — the vocabulary was wrong, ask
	// differently — instead of a shrug. And never an answer assembled from
	// whatever happened to be in context.
	db := gatherDB(t)
	c := twoStepUpstream(t, appleTVReply, "I suspect ...")
	p := newTestPipeline(t, withUpstream(c), withDB(db))

	got, _, err := p.Run(context.Background(), "How does shipping work?", AudienceBA, LanguageEN, Thread{}, Events{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if !strings.Contains(got.Text, "found nothing") {
		t.Errorf("text = %q", got.Text)
	}
	if !strings.Contains(strings.ToLower(got.Text), "airplay") {
		t.Errorf("text = %q, want the tried terms named", got.Text)
	}
	if len(got.Citations) != 0 {
		t.Errorf("citations = %+v, want none", got.Citations)
	}
}

func TestRunEndsTheTurnWithAClarification(t *testing.T) {
	// Given a router that asks
	p := newTestPipeline(t, withRouterAsking(2))

	// When
	answer, clar, err := p.Run(context.Background(), "frage", AudienceBA, LanguageEN, Thread{}, Events{})

	// Then
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if clar == nil {
		t.Fatal("want a clarification")
	}
	if answer.Text != "" {
		t.Errorf("a turn that asks writes no answer, got %q", answer.Text)
	}
	if len(clar.Candidates) != 2 {
		t.Errorf("got %d candidates", len(clar.Candidates))
	}
	if len(clar.Understanding.CodeTerms) == 0 {
		t.Error("the understanding travels with the clarification, or the resumed turn re-derives different terms")
	}
}

func TestResumeGathersFromTheGivenHitsAndNeverSearches(t *testing.T) {
	// Given a searcher that fails the test if it is called
	p := newTestPipeline(t, func(f *pipelineFakes) {
		f.search = indexedSearch{searchFunc: func(retrieve.Query) ([]retrieve.Hit, error) {
			t.Fatal("a resumed turn must not search again: the answer has to come from what the card offered")
			return nil, nil
		}, indexed: []string{"peeq"}}
	})

	// When
	answer, err := p.Resume(context.Background(), "frage", AudienceBA, LanguageEN,
		[]retrieve.Hit{{ChunkID: 1, Repo: "peeq", Path: "a.go"}}, Scope{}, Thread{}, Events{})

	// Then
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if answer.Text == "" {
		t.Error("want an answer")
	}
	if len(answer.Sources) == 0 {
		t.Error("the answer must carry what it was written from, so the turn can be re-explained later")
	}
}

// TestResumeRepoSearchesTheChosenRepositoryAtFullDepth is the one resume path
// that searches again. A repository card groups hits out of ONE fused list of
// searchK, so the runner-up repository may have contributed two or three
// chunks; answering from those would make the choice worse than the answer it
// replaced. Searching the chosen repository on its own gives it the depth a
// question naming it would have got.
func TestResumeRepoSearchesTheChosenRepositoryAtFullDepth(t *testing.T) {
	var got retrieve.Query
	p := newTestPipeline(t, withIndexedSearcher([]string{"loom"}, func(q retrieve.Query) ([]retrieve.Hit, error) {
		got = q
		return []retrieve.Hit{{ChunkID: 1, Repo: "loom", Path: "a.go"}}, nil
	}))

	answer, err := p.ResumeRepo(context.Background(), "how are token costs calculated in $?",
		Understanding{CodeTerms: []string{"pricing"}}, []string{"loom"}, AudienceBA, LanguageEN, Scope{Known: []string{"loom"}}, Thread{}, Events{})
	if err != nil {
		t.Fatalf("resume repo: %v", err)
	}
	if len(got.Repos) != 1 || got.Repos[0] != "loom" {
		t.Errorf("searched repos = %v, want only the chosen one", got.Repos)
	}
	if got.K != searchK {
		t.Errorf("searched K = %d, want the same depth a named repository gets (%d)", got.K, searchK)
	}
	if got.Question != "" {
		t.Errorf("Question = %q, want it left out — knownRepos would union the other repositories back in", got.Question)
	}
	if got.Texts[0] != "how are token costs calculated in $?" {
		t.Errorf("texts = %v, want the stored understanding's search texts, question first", got.Texts)
	}
	if answer.Text == "" {
		t.Error("want an answer")
	}
	if answer.Scope.Known[0] != "loom" {
		t.Errorf("scope = %+v, want the choice carried into the record", answer.Scope)
	}
}

// TestResumeRepoWithNoRepositorySearchesTheWholeCorpus is the card's "all
// repositories" entry: the search the turn would have run had it never asked.
func TestResumeRepoWithNoRepositorySearchesTheWholeCorpus(t *testing.T) {
	var got retrieve.Query
	p := newTestPipeline(t, withSearcher(func(q retrieve.Query) ([]retrieve.Hit, error) {
		got = q
		return []retrieve.Hit{{ChunkID: 1, Repo: "peeq", Path: "a.go"}}, nil
	}))

	if _, err := p.ResumeRepo(context.Background(), "frage", Understanding{}, nil,
		AudienceBA, LanguageEN, Scope{All: true}, Thread{}, Events{}); err != nil {
		t.Fatalf("resume repo: %v", err)
	}
	if len(got.Repos) != 0 {
		t.Errorf("searched repos = %v, want the whole corpus", got.Repos)
	}
	if got.Question == "" {
		t.Error("the unscoped search keeps the question, the way an ordinary turn does")
	}
}

// TestResumeRepoRefusesWhenTheChosenRepositoryLeftTheIndex: a restriction the
// index cannot resolve is not a narrow search, it is no search at all —
// knownRepos drops a name it does not carry, and an empty restriction means
// the whole corpus. Between the card and the choice the repository can leave
// repos.yaml or be renamed. Answering from every repository while the record
// says it answered from the chosen one is the substitution this rung exists
// to prevent, so the turn fails instead and the card stays open for another
// choice.
func TestResumeRepoRefusesWhenTheChosenRepositoryLeftTheIndex(t *testing.T) {
	p := newTestPipeline(t, withIndexedSearcher([]string{"peeq"}, func(retrieve.Query) ([]retrieve.Hit, error) {
		t.Fatal("a repository the index no longer carries must not be searched for across the whole corpus")
		return nil, nil
	}))

	_, err := p.ResumeRepo(context.Background(), "frage", Understanding{}, []string{"loom"},
		AudienceBA, LanguageEN, Scope{Known: []string{"loom"}}, Thread{}, Events{})
	if err == nil {
		t.Fatal("want an error when the chosen repository is gone from the index")
	}
	if !strings.Contains(err.Error(), "loom") {
		t.Errorf("err = %v, want it to name the repository that went missing", err)
	}
}

// TestRunCarriesTheAllReposSignalToTheRouterAndTheRecord: the reader's own
// words have to reach the rung that would otherwise ask them again, and the
// stored scope, so a re-explain answers under the same permission.
func TestRunCarriesTheAllReposSignalToTheRouterAndTheRecord(t *testing.T) {
	fr := &fakeRouter{}
	db := gatherDB(t)
	c := twoStepUpstream(t, `{"intent":"how","terms":["t"],"code_terms":["c"],"repos":[],"all_repos":true}`, "Answer.")
	p := newTestPipeline(t, withUpstream(c), withDB(db), withRouter(fr))

	got, _, err := p.Run(context.Background(), "in all repos, how are token costs calculated?", AudienceBA, LanguageEN, Thread{}, Events{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !fr.all {
		t.Error("the router never learned the reader asked for every repository")
	}
	if !got.Scope.All {
		t.Error("the record never learned it either, so a re-explain would ask which repository was meant")
	}
}

// TestRunAnswersAFollowUpOutOfTheThreadsOwnRepository is the funnel. The
// follow-up names no repository — the reader named it a turn ago — and before
// the pin existed it was searched across the corpus and carded back with
// "which repository did you mean?", the one question the thread had already
// answered.
func TestRunAnswersAFollowUpOutOfTheThreadsOwnRepository(t *testing.T) {
	// Given a question that names nothing, in a thread narrowed to rongo.
	fr := &fakeRouter{}
	db := gatherDB(t)
	search := &fakeSearch{indexed: []string{"loom", "rongo"}}
	c := twoStepUpstream(t, `{"intent":"how","terms":["t"],"code_terms":["c"],"repos":[]}`, "Answer.")
	p := newTestPipeline(t, withUpstream(c), withDB(db), withSearch(search), withRouter(fr))

	// When the turn runs with the thread's pin.
	got, clar, err := p.Run(context.Background(), "Kannst du das in einem Diagramm aufzeigen?",
		AudienceBA, LanguageEN, Thread{Pin: []string{"rongo"}}, Events{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Then the search, the router and the record all say rongo.
	if clar != nil {
		t.Fatal("a thread that already narrowed must not be asked which repository was meant")
	}
	if len(search.got.Repos) != 1 || search.got.Repos[0] != "rongo" {
		t.Errorf("searched repos = %v, want the thread's own", search.got.Repos)
	}
	if len(fr.named) != 1 || fr.named[0] != "rongo" {
		t.Errorf("router saw named = %v, want the pin — the rung that would otherwise card reads this", fr.named)
	}
	if len(got.Scope.Known) != 1 || got.Scope.Known[0] != "rongo" {
		t.Errorf("scope = %+v, want the inherited repository in the record", got.Scope)
	}
}

// TestRunNeverWidensAPinnedThread: a thread narrows and never the other way.
// "In all repos" is a widening, so inside a pinned thread it is not honoured —
// the way out is a new thread, and the notice says so.
func TestRunNeverWidensAPinnedThread(t *testing.T) {
	fr := &fakeRouter{}
	db := gatherDB(t)
	search := &fakeSearch{indexed: []string{"loom", "rongo"}}
	c := twoStepUpstream(t, `{"intent":"how","terms":["t"],"code_terms":["c"],"repos":[],"all_repos":true}`, "Answer.")
	p := newTestPipeline(t, withUpstream(c), withDB(db), withSearch(search), withRouter(fr))

	got, _, err := p.Run(context.Background(), "in all repos, how are token costs calculated?",
		AudienceBA, LanguageEN, Thread{Pin: []string{"rongo"}}, Events{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if fr.all || got.Scope.All {
		t.Error("a pinned thread must not answer across the corpus, whatever the question asks for")
	}
	if len(search.got.Repos) != 1 || search.got.Repos[0] != "rongo" {
		t.Errorf("searched repos = %v, want the pin to hold", search.got.Repos)
	}
}

// TestRunSaysWhichNamedRepositoryTheThreadLeftOut: the name was right and the
// code is indexed, and the turn still did not read it. An answer that dropped
// half of what was asked about silently reads exactly like one that covered it.
func TestRunSaysWhichNamedRepositoryTheThreadLeftOut(t *testing.T) {
	db := gatherDB(t)
	search := &fakeSearch{indexed: []string{"loom", "rongo"}}
	c := twoStepUpstream(t, `{"intent":"how","terms":["t"],"code_terms":["c"],"repos":["loom"]}`, "Answer.")
	p := newTestPipeline(t, withUpstream(c), withDB(db), withSearch(search))

	var notices []string
	got, _, err := p.Run(context.Background(), "und wie macht das loom?", AudienceBA, LanguageEN,
		Thread{Pin: []string{"rongo"}}, Events{OnNotice: func(text string) { notices = append(notices, text) }})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got.Scope.Outside) != 1 || got.Scope.Outside[0] != "loom" {
		t.Errorf("scope.Outside = %v, want the named repository the thread does not carry", got.Scope.Outside)
	}
	if len(got.Scope.Unknown) != 0 {
		t.Errorf("scope.Unknown = %v, want it empty — loom is indexed, it is just not this thread", got.Scope.Unknown)
	}
	joined := strings.Join(notices, " ")
	if !strings.Contains(joined, "loom") || !strings.Contains(joined, "new thread") {
		t.Errorf("notice = %q, want it to name loom and the way to ask about it", joined)
	}
	// And the narrowing is a fact, not just a sentence: knownRepos unions in
	// every indexed repository the QUESTION names as a whole word, so a pinned
	// search that carried the question would search loom after all — while the
	// notice above said it had not and the prompt said the turn knows nothing
	// about it.
	if search.got.Question != "" {
		t.Errorf("pinned search carried the question (%q), which unions the named repository back in", search.got.Question)
	}
	if len(search.got.Repos) != 1 || search.got.Repos[0] != "rongo" {
		t.Errorf("searched repos = %v, want the pin alone", search.got.Repos)
	}
}

// TestRunFailsWhenTheThreadsRepositoryLeftTheIndex: the pin comes off a stored
// row, and a repository can leave repos.yaml between two turns. knownRepos
// drops a name it does not carry and an empty restriction means the whole
// corpus, so the turn would answer from everything while the notice and the
// record both said one repository — the substitution ResumeRepo already fails
// rather than commits.
func TestRunFailsWhenTheThreadsRepositoryLeftTheIndex(t *testing.T) {
	db := gatherDB(t)
	search := &fakeSearch{indexed: []string{"peeq"}}
	c := twoStepUpstream(t, `{"intent":"how","terms":["t"],"code_terms":["c"],"repos":[]}`, "Answer.")
	p := newTestPipeline(t, withUpstream(c), withDB(db), withSearch(search))

	_, _, err := p.Run(context.Background(), "und wie schnell ist das?", AudienceBA, LanguageEN,
		Thread{Pin: []string{"rongo"}}, Events{})
	if err == nil {
		t.Fatal("want an error when the thread's own repository is gone from the index")
	}
	if !strings.Contains(err.Error(), "rongo") {
		t.Errorf("err = %v, want it to name the repository that went missing", err)
	}
	if len(search.queries) != 0 {
		t.Errorf("ran %d searches, want none — an unresolvable pin must not become the whole corpus", len(search.queries))
	}
}

// TestRunSaysSoWhenAPinnedThreadCannotAnswerAcrossTheCorpus: refusing to widen
// is right, refusing silently is not. The question asked for every repository
// and names none, so there is nothing for Outside to carry — and without this
// the turn would hand the model a corpus-wide comparison question, one
// thread's sources, and no rule about the gap between them.
func TestRunSaysSoWhenAPinnedThreadCannotAnswerAcrossTheCorpus(t *testing.T) {
	db := gatherDB(t)
	search := &fakeSearch{indexed: []string{"loom", "rongo"}}
	c := twoStepUpstream(t, `{"intent":"how","terms":["t"],"code_terms":["c"],"repos":[],"all_repos":true}`, "Answer.")
	p := newTestPipeline(t, withUpstream(c), withDB(db), withSearch(search))

	var notices []string
	got, _, err := p.Run(context.Background(), "vergleiche das mit allen anderen Repositories", AudienceBA, LanguageEN,
		Thread{Pin: []string{"rongo"}}, Events{OnNotice: func(text string) { notices = append(notices, text) }})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !got.Scope.AllDenied {
		t.Error("the record never learned the reader asked for the whole corpus and did not get it")
	}
	if got.Scope.All {
		t.Error("a pinned thread must not record permission to answer across the corpus")
	}
	joined := strings.Join(notices, " ")
	if !strings.Contains(joined, "every project") || !strings.Contains(joined, "new thread") {
		t.Errorf("notice = %q, want the reader told what they are not getting and how to get it", joined)
	}
}

// TestTheAnswerPromptForbidsInventingTheRestOfTheCorpus is the other half of
// that: the model holds a question asking about every repository and sources
// from one, which is answerMissingRepo's position with no name to put in it.
func TestTheAnswerPromptForbidsInventingTheRestOfTheCorpus(t *testing.T) {
	c, prompt, _ := streamUpstream(t, "x")
	sc := Scope{Known: []string{"rongo"}, AllDenied: true}
	if _, err := NewAnswerer(c).Answer(context.Background(), "vergleiche das mit allen Repositories",
		AudienceBA, LanguageEN, twoSources(), sc, FollowUp{}, nil); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if !strings.Contains(*prompt, "Only rongo is in front of you") {
		t.Errorf("the prompt never says what the turn actually has:\n%s", *prompt)
	}
	if !strings.Contains(*prompt, "Make no claim of any kind about any other repository") {
		t.Errorf("nothing stops the model from writing the rest of the corpus out of training:\n%s", *prompt)
	}
}

// TestTheAnswerPromptForbidsClaimsAboutARepositoryTheThreadLeftOut: the model
// is handed "und wie macht das loom?" and rongo-only sources. Without a rule it
// writes loom's side out of its own training, which is the invention the whole
// prompt is built to prevent — the same position an unindexed repository puts
// it in, for a different reason.
func TestTheAnswerPromptForbidsClaimsAboutARepositoryTheThreadLeftOut(t *testing.T) {
	c, prompt, _ := streamUpstream(t, "x")
	sc := Scope{Known: []string{"rongo"}, Outside: []string{"loom"}}
	if _, err := NewAnswerer(c).Answer(context.Background(), "und wie macht das loom?",
		AudienceBA, LanguageEN, twoSources(), sc, FollowUp{}, nil); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if !strings.Contains(*prompt, "this thread does not cover: loom") {
		t.Errorf("the prompt never names the repository the thread left out:\n%s", *prompt)
	}
	if !strings.Contains(*prompt, "make no claim of any kind about their code") {
		t.Errorf("the prompt never forbids inventing that repository's side:\n%s", *prompt)
	}
}

// TestTheLoopsNotFoundNeverOverridesASourceThatAnswers: the loop runs last,
// over sources the walk already gathered, and reads clipped excerpts, so a
// false "not found" is its expected failure. A prompt telling the answer to
// report "not in the index" on the note's word would throw away a source that
// answers the question.
func TestTheLoopsNotFoundNeverOverridesASourceThatAnswers(t *testing.T) {
	c, prompt, _ := streamUpstream(t, "x")
	sc := Scope{Located: "Not found in the index."}
	if _, err := NewAnswerer(c).Answer(context.Background(), "wo wird das gesetzt?",
		AudienceDev, LanguageEN, twoSources(), sc, FollowUp{}, nil); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if strings.Contains(*prompt, "say so plainly rather than answering") {
		t.Errorf("the prompt lets the loop's \"not found\" override the sources:\n%s", *prompt)
	}
	if !strings.Contains(*prompt, "weakest evidence") {
		t.Errorf("the prompt never ranks the loop's note below the sources:\n%s", *prompt)
	}
	if !strings.Contains(*prompt, "Open the answer with that place") {
		t.Errorf("the prompt never tells the answer to lead with the place the loop read:\n%s", *prompt)
	}
}

// TestTheAnswerPromptCarriesThePreviousQuestionAndItsAnswerAsContext: "the
// flow" in a follow-up is the flow the previous answer described, so the
// answer goes in beside the question. It goes in as context, never as a
// source: without its markers, fenced off from the numbered list, under a
// rule that it is not cited and its claims are not restated as fact.
func TestTheAnswerPromptCarriesThePreviousQuestionAndItsAnswerAsContext(t *testing.T) {
	c, prompt, _ := streamUpstream(t, "x")
	if _, err := NewAnswerer(c).Answer(context.Background(), "Und wo wird der Bypass geprüft?",
		AudienceBA, LanguageEN, twoSources(), Scope{},
		FollowUp{Question: "Wie funktioniert der Bypass?", Answer: "Der Hinweis wird bei der Registrierung gelesen [1][2]."}, nil); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if !strings.Contains(*prompt, "Wie funktioniert der Bypass?") {
		t.Errorf("the previous question never reached the prompt:\n%s", *prompt)
	}
	if !strings.Contains(*prompt, "Der Hinweis wird bei der Registrierung gelesen .") {
		t.Errorf("the previous answer, markers stripped, never reached the prompt:\n%s", *prompt)
	}
	if strings.Contains(*prompt, "gelesen [1]") {
		t.Errorf("the previous answer kept its markers, which point at another turn's list:\n%s", *prompt)
	}
	if !strings.Contains(*prompt, "never a source") {
		t.Errorf("nothing says the previous answer is not citable:\n%s", *prompt)
	}
	if !strings.Contains(*prompt, "Do not restate what") {
		t.Errorf("nothing stops the turn from writing the same answer again:\n%s", *prompt)
	}
}

// TestRun_aPinMissingOneRepositoryFailsTheTurn: a pin that lost ONE of its
// repositories is not a narrower pin. The survivors would be searched while
// the scope, the notice and the record all named the full list — the same
// substitution ResumeRepo refuses, so the turn fails the same way.
func TestRun_aPinMissingOneRepositoryFailsTheTurn(t *testing.T) {
	db := gatherDB(t)
	search := &fakeSearch{indexed: []string{"rongo"}}
	c := twoStepUpstream(t, `{"intent":"how","terms":["t"],"code_terms":["c"],"repos":[]}`, "Answer.")
	p := newTestPipeline(t, withUpstream(c), withDB(db), withSearch(search))

	_, _, err := p.Run(context.Background(), "und das?", AudienceBA, LanguageEN,
		Thread{Pin: []string{"peeq", "rongo"}}, Events{})

	if err == nil {
		t.Fatal("want the turn to fail when a pinned repository left the index")
	}
	if !strings.Contains(err.Error(), "peeq") || strings.Contains(err.Error(), "rongo") {
		t.Errorf("err = %v, want it to name the missing repository alone", err)
	}
	if len(search.queries) != 0 {
		t.Errorf("searched %d times, want no search on a pin the index cannot honour", len(search.queries))
	}
}

// TestResumeRepo_aParkedChoiceSaysItIsParked: parked is not purged (its index
// and citations stay), so "no longer carries" would be false; the turn still
// fails.
func TestResumeRepo_aParkedChoiceSaysItIsParked(t *testing.T) {
	search := &fakeSearch{indexed: []string{"loom"}, parked: []string{"peeq"}}
	p := newTestPipeline(t, func(f *pipelineFakes) { f.search = search })

	_, err := p.ResumeRepo(context.Background(), "frage", Understanding{}, []string{"peeq", "loom"},
		AudienceBA, LanguageEN, Scope{Known: []string{"peeq", "loom"}}, Thread{}, Events{})

	if err == nil || !strings.Contains(err.Error(), "peeq") || !strings.Contains(err.Error(), "parked") {
		t.Errorf("err = %v, want it to say peeq is parked", err)
	}

	// One parked and one purged: each is named for what it is.
	_, err = p.ResumeRepo(context.Background(), "frage", Understanding{}, []string{"peeq", "ledger"},
		AudienceBA, LanguageEN, Scope{Known: []string{"peeq", "ledger"}}, Thread{}, Events{})
	if err == nil || !strings.Contains(err.Error(), "peeq is parked") || !strings.Contains(err.Error(), "ledger are no longer") {
		t.Errorf("err = %v, want peeq parked and ledger gone", err)
	}
}

// TestResume_aModuleCardOnAParkedRepoSaysItIsParked: a module card replays
// the hits it stored, so a repository parked or purged since the card was
// asked would answer again from them — new answers from a repository that
// answers nothing.
func TestResume_aModuleCardOnAParkedRepoSaysItIsParked(t *testing.T) {
	search := &fakeSearch{indexed: []string{"loom"}, parked: []string{"peeq"}}
	p := newTestPipeline(t, func(f *pipelineFakes) { f.search = search })
	hits := []retrieve.Hit{{ChunkID: 900001, Repo: "peeq", Path: "internal/a.go", StartLine: 1, EndLine: 3, RawText: "func One() {}", Score: 1}}

	_, err := p.Resume(context.Background(), "frage", AudienceBA, LanguageEN, hits,
		Scope{Known: []string{"peeq"}}, Thread{}, Events{})

	if err == nil || !strings.Contains(err.Error(), "peeq is parked") {
		t.Errorf("err = %v, want it to say peeq is parked", err)
	}
}

// TestRunNarrowsFurtherInsideThePin: the pin is a ceiling, not a floor. A
// thread pinned to two repositories by a comparison is still a thread, and
// "and in rongo?" inside it has to reach rongo alone.
func TestRunNarrowsFurtherInsideThePin(t *testing.T) {
	db := gatherDB(t)
	search := &fakeSearch{indexed: []string{"peeq", "rongo"}}
	c := twoStepUpstream(t, `{"intent":"how","terms":["t"],"code_terms":["c"],"repos":["rongo"]}`, "Answer.")
	p := newTestPipeline(t, withUpstream(c), withDB(db), withSearch(search))

	got, _, err := p.Run(context.Background(), "and in rongo?", AudienceBA, LanguageEN,
		Thread{Pin: []string{"peeq", "rongo"}}, Events{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got.Scope.Known) != 1 || got.Scope.Known[0] != "rongo" {
		t.Errorf("scope = %+v, want the narrower half of the pin", got.Scope)
	}
	if len(got.Scope.Outside) != 0 {
		t.Errorf("scope.Outside = %v, want nothing — rongo is inside the pin", got.Scope.Outside)
	}
	if len(search.got.Repos) != 1 || search.got.Repos[0] != "rongo" {
		t.Errorf("searched repos = %v, want only the narrowed one", search.got.Repos)
	}
}

func TestReexplainAnswersFromStoredSourcesWithoutSearchingOrGathering(t *testing.T) {
	p := newTestPipeline(t, withSearcher(func(retrieve.Query) ([]retrieve.Hit, error) {
		t.Fatal("re-explaining must not search")
		return nil, nil
	}))

	answer, err := p.Reexplain(context.Background(), "frage", AudienceDev, LanguageEN,
		[]Source{{ChunkID: 1, Repo: "peeq", Path: "a.go", Text: "package a", StartLine: 1, EndLine: 1}}, Scope{}, Events{})
	if err != nil {
		t.Fatalf("reexplain: %v", err)
	}
	if answer.Text == "" {
		t.Error("want an answer")
	}
}

// TestReexplainRebuildsTheProjectStructure: Scope.Structure is never
// persisted, so a re-explain that did not rebuild it would answer the same
// question from the same sources with the structure block gone — present when
// the reader first asked, missing the moment they flip the answer to another
// audience.
func TestReexplainRebuildsTheProjectStructure(t *testing.T) {
	c, prompt, _ := streamUpstream(t, "x")
	p := newTestPipeline(t, withUpstream(c), withRouter(&fakeRouter{projects: shopMap(t)}))

	_, err := p.Reexplain(context.Background(), "frage", AudienceDev, LanguageEN,
		[]Source{{ChunkID: 1, Repo: "shop-ui", Path: "a.ts", Text: "export {}", StartLine: 1, EndLine: 1}},
		Scope{Known: []string{"shop-backend", "shop-events", "shop-ui"}}, Events{})
	if err != nil {
		t.Fatalf("reexplain: %v", err)
	}

	if !strings.Contains(*prompt, `Project "shop" is one product`) {
		t.Errorf("a re-explained turn must carry the structure block too:\n%s", *prompt)
	}
}

func TestReexplainRefusesWhenNothingIsLeftToAnswerFrom(t *testing.T) {
	// A re-index can remove a chunk. Answering the same question from
	// different code would be a silent substitution — exactly what the
	// invariants forbid.
	p := newTestPipeline(t)
	_, err := p.Reexplain(context.Background(), "frage", AudienceDev, LanguageEN, nil, Scope{}, Events{})
	if err == nil {
		t.Fatal("want an error when the gathered basis is gone")
	}
}

// TestResumeRepoSearchesEveryChosenRepositorySeparately is the too-broad
// panel's own resume: the reader picked more than one repository off it, and
// two or more named repositories are a comparison, which searches each side at
// full depth rather than letting one of them fill a single fused cut.
func TestResumeRepoSearchesEveryChosenRepositorySeparately(t *testing.T) {
	var queries []retrieve.Query
	p := newTestPipeline(t, withIndexedSearcher([]string{"loom", "peeq"}, func(q retrieve.Query) ([]retrieve.Hit, error) {
		queries = append(queries, q)
		return []retrieve.Hit{{ChunkID: 1, Repo: q.Repos[0], Path: "a.go"}}, nil
	}))

	answer, err := p.ResumeRepo(context.Background(), "how is retry done?",
		Understanding{CodeTerms: []string{"retry"}}, []string{"loom", "peeq"},
		AudienceBA, LanguageEN, Scope{Known: []string{"loom", "peeq"}}, Thread{}, Events{})
	if err != nil {
		t.Fatalf("resume repo: %v", err)
	}
	if len(queries) != 2 {
		t.Fatalf("ran %d searches, want one per chosen repository", len(queries))
	}
	for i, q := range queries {
		if len(q.Repos) != 1 {
			t.Errorf("search %d covered %v, want one repository at a time", i, q.Repos)
		}
		if q.K != searchK {
			t.Errorf("search %d used K = %d, want each side at full depth (%d)", i, q.K, searchK)
		}
		if q.Question != "" {
			t.Errorf("search %d kept the question (%q); knownRepos would union the others back in", i, q.Question)
		}
	}
	if answer.Text == "" {
		t.Error("want an answer")
	}
}

// A repository can leave repos.yaml between the panel being shown and the
// reader picking off it. Searching the survivors would answer from two
// repositories while the record, the notice and the prompt rules all say
// three — the same substitution the single-repository path already fails on.
func TestResumeRepoFailsWhenOneOfTheChosenRepositoriesIsGone(t *testing.T) {
	searched := false
	p := newTestPipeline(t, withIndexedSearcher([]string{"loom"}, func(retrieve.Query) ([]retrieve.Hit, error) {
		searched = true
		return nil, nil
	}))

	_, err := p.ResumeRepo(context.Background(), "frage", Understanding{}, []string{"loom", "peeq"},
		AudienceBA, LanguageEN, Scope{Known: []string{"loom", "peeq"}}, Thread{}, Events{})
	if err == nil {
		t.Fatal("want an error when one of the chosen repositories is gone from the index")
	}
	if searched {
		t.Error("a turn that cannot cover what it claims must not search at all")
	}
}

// TestAPinnedFollowUpStillSearchesWhatThePreviousQuestionAsked is the
// regression test for a thread that answered about the ZAS check and was then
// asked "in welchem Formularschritt passiert das?". The expansion rewrote the
// pronoun instead of resolving it - "dieser Vorgang", no subject - and under a
// pin the raw question is dropped, so the model's guesses were the entire
// search. The previous question has to be in there on its own account.
func TestAPinnedFollowUpStillSearchesWhatThePreviousQuestionAsked(t *testing.T) {
	var got retrieve.Query
	p := newTestPipeline(t, withIndexedSearcher([]string{"peeq"}, func(q retrieve.Query) ([]retrieve.Hit, error) {
		got = q
		return nil, nil
	}))
	prev := Thread{
		Pin:      []string{"peeq"},
		Question: "Wann genau und was genau macht der ZAS Check?",
		Answer:   "ServiceZas prüft die Versichertennummer.",
	}

	if _, _, err := p.Run(context.Background(), "In welchem Formularschritt passiert das?",
		AudienceBA, LanguageDE, prev, Events{}); err != nil {
		t.Fatalf("run: %v", err)
	}

	// The pin drops the raw question, which is what leaves the guesses alone.
	if got.Question != "" {
		t.Errorf("Query.Question = %q, want it dropped under a pin", got.Question)
	}
	if !slices.Contains(got.Texts, prev.Question) {
		t.Errorf("Texts = %v, want the previous question among them", got.Texts)
	}
}

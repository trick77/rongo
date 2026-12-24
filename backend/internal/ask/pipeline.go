package ask

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/rongo/internal/llm"
	"github.com/trick77/rongo/internal/memory"
	"github.com/trick77/rongo/internal/projects"
	"github.com/trick77/rongo/internal/retrieve"
	"github.com/trick77/rongo/internal/stages"
	"github.com/trick77/rongo/internal/units"
)

// searchK is how many fused hits the gatherer starts from. Deeper than the ten
// a person would read, because the reference walk uses the tail: a handler that
// ranks twelfth is still the thread that leads to the service.
const searchK = 20

// comparisonK caps what a comparison turn carries out of retrieval, however
// many repositories the question named: two sides at full depth, and no more.
const comparisonK = 2 * searchK

// Searcher is the retrieval half. An interface so the pipeline can be tested
// without an embedding endpoint.
type Searcher interface {
	Search(ctx context.Context, q retrieve.Query) ([]retrieve.Hit, error)
	// ResolveRepos splits the understanding's guessed repository names into
	// the ones the index carries and the ones it does not.
	ResolveRepos(ctx context.Context, want []string, question string) (known, unknown []string, err error)
	// Substring scans the raw source for one literal term, for the locate
	// loop's grep tool: it tells the model that nothing found means the
	// spelling was wrong, so the scan has to be of the text it asked for.
	Substring(ctx context.Context, term string, n int, repos []string, question string, stage retrieve.StagePrefixes) ([]retrieve.Hit, error)
	// Parked is the names among names held with `enabled: false`. ResolveRepos
	// drops a parked repository the way it drops a purged one; a turn failing
	// on one has to say which, because parked is not gone.
	Parked(ctx context.Context, names []string) ([]string, error)
}

// Routes decides whether a turn can be answered from the gathered hits or
// must ask the reader to choose among candidates. An interface — satisfied by
// *Router — so the pipeline can be tested without a database or a model.
type Routes interface {
	Route(ctx context.Context, question string, audience Audience, lang Language, hits []retrieve.Hit, namedRepos []string, allRepos bool) (Decision, error)
	// Projects is the declared grouping, read fresh per turn. It sits on this
	// interface rather than on a second dependency because the router already
	// owns the database handle the pipeline would otherwise need for nothing
	// else.
	Projects(ctx context.Context) (projects.Map, error)
	// Units is what one repository is built from, as its manifests declare
	// it. Same owner as Projects, for the same reason.
	Units(ctx context.Context, repo string) ([]units.Unit, []units.Dep, error)
	// Stages is every declared deployment stage of every enabled repository,
	// read fresh per turn like Projects. Same owner, same reason.
	Stages(ctx context.Context) (stages.Set, error)
}

// Clarification is how a turn ends when it asks instead of answering. The
// understanding travels with it: a resumed turn that re-derives its own
// search terms can search differently and answer from material the card
// never showed.
type Clarification struct {
	Understanding Understanding
	Candidates    []Candidate
	// Scope is what the question said about repositories. A turn that ends by
	// asking has one too, and it is part of the record: the candidates on the
	// card come from a corpus the named repository may have been missing from.
	Scope Scope
	// TooBroad is the turn having asked for a narrower question instead of
	// asking which candidate was meant. The candidates are then every
	// repository that matched, one row each, named by the index rather than
	// by a model.
	TooBroad bool
}

// Events is how a caller watches a turn. Both may be nil.
type Events struct {
	// OnStatus reports which step is running, for the UI to show something
	// while the slow part happens.
	OnStatus func(step string)
	// OnToken receives the answer as it is written.
	OnToken func(tok string)
	// OnNotice reports what the turn has to say about its own scope. Called
	// before the search, at most once, and not at all when there is nothing
	// to say — which is every ordinary turn.
	OnNotice func(text string)
	// OnDetail reports what a step found, once the step is done: the
	// understanding's terms and scope, hits per repository, the routing rung,
	// the sources by reason, the answer's usage. Facts the pipeline held
	// anyway and used to log for nobody; the trace draws them under the step.
	OnDetail func(step string, detail map[string]any)
	// OnProposal offers the reader the standing instruction the
	// understanding read out of the question: stored on the turn, drawn as a
	// card under it. Nothing is kept until the reader says so. Nil means
	// nothing is offered — a "No" asked again, a resume — and a question that
	// was only an instruction runs as a question. Returns the offer as the
	// reader is shown it — the scope resolved against the index — which is
	// what the turn's own answer then words.
	OnProposal func(p memory.Proposal) (memory.Proposal, error)
}

func (e Events) detail(step string, d map[string]any) {
	if e.OnDetail != nil && len(d) > 0 {
		e.OnDetail(step, d)
	}
}

func (e Events) notice(text string) {
	if text != "" && e.OnNotice != nil {
		e.OnNotice(text)
	}
}

func (e Events) status(step string) {
	if e.OnStatus != nil {
		e.OnStatus(step)
	}
}

// tokens wraps OnToken so the first token that arrives reports "writing".
//
// "answering" is reported before the model is called, and on a reasoning model
// the wait between the two is most of the turn — the reader was told the answer
// was being written while nothing was being written yet. Splitting the step in
// two makes the trace honest and puts a number on each half: how long it thought
// and how long it wrote.
func (e Events) tokens() func(string) {
	first := true
	return func(tok string) {
		if first {
			first = false
			e.status("writing")
		}
		if e.OnToken != nil {
			e.OnToken(tok)
		}
	}
}

// Pipeline runs a question end to end: understand, search, route, gather,
// answer.
type Pipeline struct {
	understander *Understander
	search       Searcher
	router       Routes
	gatherer     *Gatherer
	answerer     *Answerer
	// models is optional: without it a turn answers with no process listing,
	// which is every turn before process models were read.
	models Models
	// history is the commit lane, optional; see WithHistory.
	history Histories
	now     func() time.Time
	// releases is the checkout side of a release turn, optional; see
	// WithReleases.
	releases Releaser
}

// WithModels gives the pipeline the index's process models, so a turn whose
// sources include a BPMN file can tell the answer how that process is wired.
func (p *Pipeline) WithModels(m Models) *Pipeline {
	p.models = m
	return p
}

// NewPipeline wires the steps.
func NewPipeline(c *llm.Client, s Searcher, g *Gatherer, r Routes) *Pipeline {
	return &Pipeline{
		understander: NewUnderstander(c),
		search:       s,
		router:       r,
		gatherer:     g,
		answerer:     NewAnswerer(c),
	}
}

// Thread is what earlier turns of a conversation left behind, and the whole of
// what a later turn inherits from them. Zero is the first turn of a thread,
// which inherits nothing and behaves exactly as every turn did before this
// existed.
//
// It is two different things on purpose, because they are read by different
// steps and answer different questions:
//
//   - Pin is WHERE the turn may look. A ceiling on the repositories, applied
//     after the question has been understood, and the reason a follow-up is
//     never asked which repository was meant.
//   - Question and Answer are WHAT the turn is about. They reach the
//     understanding step, so that "show me that as a diagram" resolves to the
//     subject the reader is following up on instead of being searched for as
//     the word "diagram", and the answering prompt, so that "the flow" is the
//     flow the previous answer described.
//
// Answer is the previous answer's TEXT. In an ordinary follow-up it reaches
// the answering prompt as context and never as a source (answerFollowUpAnswer):
// sources are the truth, and a model handed its own earlier prose as
// something to cite ends up citing new sources for claims they never made.
//
// A rework ("summarize", "as a table") is about the answer itself: it is
// handed over together with Sources, the material it was written from, so
// every claim in the reworked text still has its source in front of the model.
type Thread struct {
	// Pin is the repositories the thread has already narrowed to.
	Pin []string
	// All is the reader's own permission to answer across the corpus, given
	// on a card for THIS question: carried by a retry of the turn it was
	// given in, so the repository card does not ask again. Never inherited
	// by a later question.
	All bool
	// Question is the last question this thread asked and got an answer to.
	Question string
	// Answer is the answer that question got.
	Answer string
	// Sources is what Answer was written from, re-read from git at the
	// commit each was read at, and SourcesTotal is how many the record
	// holds. A source git can no longer produce — a purged repository, a
	// replaced snapshot — is missing from Sources and not from SourcesTotal,
	// which is how a rework tells a whole basis from a partial one.
	Sources      []Source
	SourcesTotal int
	// ReadBasis reads Sources with their text, for the one turn that needs
	// it: a rework. Until then Sources says what the basis is and no more,
	// because reading it means reading every file from git. Nil when Sources
	// already carries the text.
	ReadBasis func(context.Context) ([]Source, int, error)
}

// Run answers one question, or ends the turn by asking which of several
// independent candidates was meant. Exactly one of the returned Answer and
// *Clarification is meaningful: a non-nil Clarification means the turn ended
// with a question, and the Answer is the zero value.
//
// A turn that finds nothing ends with "nothing found" AND the terms that were
// tried, never with an answer assembled from whatever was in context. Naming
// the terms is the difference between a dead end someone can act on — the
// vocabulary was wrong, ask differently — and a shrug.
//
// t is what earlier turns of this thread left behind, zero for the first one.
func (p *Pipeline) Run(ctx context.Context, question string, audience Audience, lang Language, t Thread, ev Events) (Answer, *Clarification, error) {
	pin := t.Pin
	ev.status("understanding")
	declared := p.declaredStages(ctx)
	u, err := p.understander.Understand(ctx, question, t, declared.Names())
	if err != nil {
		return Answer{}, nil, err
	}
	// A rule the reader gave no word for is not even offered. What a turn
	// that was ONLY that rule becomes depends on the marker. None at all: a
	// request about this answer's form ("zeichne ein diagramm des ablaufs"),
	// so a rework — and the guard below makes it an ordinary question on a
	// first turn. A marker the question does not hold, paraphrased: a
	// correction ("Doch das ist in den quellen!") that wants a new search,
	// where a rework would restate the disputed answer from its own sources.
	rule := u.Memory
	if u.standingOnly(question) {
		slog.Info("instruction not offered: the marker is not the reader's words", "thread", llm.ThreadID(ctx),
			"memory", rule, "marker", u.MemoryMarker)
		if u.Intent == IntentMemory && u.Directive().Empty() {
			u.Intent = IntentRework
			if strings.TrimSpace(u.MemoryMarker) != "" {
				u.Intent = ""
			}
		}
	}
	// A rework the guard refuses is an ordinary question from here on, in
	// the record too: the intent rides the scope onto the row, and a
	// re-explain of that row keys on it to rework again.
	if u.Intent == IntentRework && !isRework(u, t) {
		u.Intent = ""
	}
	// The instruction is offered, never kept: the reader decides on the card,
	// and a rule kept applies from the next turn on. A turn that was ONLY the
	// instruction ends here, templated: there is nothing to search for. One
	// the understanding called a memory but that offered nothing — nothing to
	// keep, or nobody to ask, as on a "No" asked again — runs as the
	// ordinary question it must then have been. An offer that failed beside
	// a question is the trace's to report, not the turn's to die of; alone,
	// it is the whole turn.
	prop, offered, propErr := p.propose(ctx, u, ev, u.Intent == IntentMemory)
	if u.Intent == IntentMemory {
		switch {
		case propErr != nil:
			return Answer{}, nil, propErr
		case !offered:
			u.Intent = ""
		default:
			return answerProposal(lang, prop), nil, nil
		}
	}
	// The stage before the repositories: a reader writing "in production"
	// gets it guessed as a repository name as often as not, and unresolved
	// it would become a false "no project called production in the index".
	stage, stageDetail := resolveStage(question, u.Stage, declared)
	u.Repos = withoutStageWords(u.Repos, declared)

	known, unknown, err := p.search.ResolveRepos(ctx, u.Repos, question)
	if err != nil {
		return Answer{}, nil, fmt.Errorf("resolve the named repositories: %w", err)
	}
	// The thread's own narrowing wins over anything this question says about
	// repositories, in one direction only: it can take repositories away, it
	// can never add one. A follow-up names nothing because the reader already
	// named it a turn ago, and answering it across the corpus — or asking
	// which repository was meant — throws away the one thing the thread had
	// established. AllRepos goes with it: "in all repos" is a widening, and a
	// thread does not widen.
	outside := outsideThePin(known, pin)
	all := u.AllRepos || t.All
	allDenied := false
	if len(pin) > 0 {
		// The pin comes off a stored row, and between the turn that wrote it
		// and this one the repository can leave repos.yaml or be renamed. A
		// restriction the index cannot resolve is not a narrow search, it is no
		// search at all: knownRepos drops a name it does not carry and an empty
		// restriction means the whole corpus, so the turn would answer from
		// everything while the notice, the pills and the record all said one
		// repository. Same reasoning as ResumeRepo's, and the same outcome — the
		// turn fails rather than substituting a corpus for a thread.
		live, _, err := p.search.ResolveRepos(ctx, pin, "")
		if err != nil {
			return Answer{}, nil, fmt.Errorf("resolve the thread's repositories: %w", err)
		}
		// One repository gone is as fatal as all of them: searching the
		// survivors answers from two while the record says three. Parked
		// fails the same way and says so — its index stays, it is not gone.
		if gone := missingRepos(pin, live); len(gone) > 0 {
			return Answer{}, nil, p.unresolved(ctx, gone, "this thread is about %s, which the index no longer carries")
		}
		pin = live
		// Narrowing, not replacing. A thread pinned to two repositories by a
		// comparison is still a thread, and "and in rongo?" inside it has to
		// reach rongo alone. Naming nothing the pin holds — the ordinary
		// follow-up, and the one that named a repository the thread left
		// behind — falls back to the whole pin, because the alternative is an
		// empty restriction, which means the whole corpus.
		if narrowed := keepIn(known, pin); len(narrowed) > 0 {
			known = narrowed
		} else {
			known = pin
		}
		// "In allen Repositories" is a widening, and a thread does not widen.
		// Refusing it is right; refusing it silently is not — the question
		// asked for the whole corpus and the answer will cover one thread's
		// worth, which is exactly the kind of quiet substitution Scope.Outside
		// exists to stop. Recorded so the reader is told and the model is
		// forbidden to fill the gap from its own training.
		allDenied = all
		all = false
	}
	// The intent travels in the scope rather than as an argument of its own:
	// it is part of the record, so a resumed turn reads it off the stored
	// clarification and a re-explained one off the stored row.
	scope := Scope{Known: known, Unknown: unknown, Outside: outside, AllDenied: allDenied, All: all,
		Stage: stage, Intent: u.Intent, Census: u.Census, stages: declared, stagesLoaded: true}
	// The rung above routing. A question that names a repository the index does
	// not carry arrives at Route as "named nothing" and cards on the repository
	// rung; without this line the route log reports a question that named no
	// repository, and the reader is certain they named one. The pin is logged
	// beside it for the same reason: under one, "known" is the thread's doing
	// rather than the question's.
	slog.Info("scope", "thread", llm.ThreadID(ctx), "known", known, "unknown", unknown,
		"outside", outside, "pin", pin, "all_repos", all, "all_denied", allDenied, "stage", stage)
	// Sent before the search rather than with the answer: it is already known
	// here, and a turn that goes on to fail or to ask has still told the
	// reader what its scope was.
	ev.notice(ScopeNotice(lang, scope))
	ev.detail("understanding", withStageDetail(understandingDetail(u, scope, pin, t.Sources), stageDetail))

	// A changes question leaves here: its sources are commits, and neither
	// the fused search nor the routing ladder has anything to say about a
	// date window.
	if p.isChanges(u) {
		answer, err := p.answerChanges(ctx, question, audience, lang, u, scope, FollowUp{Question: t.Question}, ev)
		return answer, nil, err
	}
	// A release question leaves here for the same reason: its sources are
	// the commits between two deployed versions.
	if p.isRelease(u) {
		answer, err := p.answerRelease(ctx, question, audience, lang, u, scope, FollowUp{Question: t.Question}, ev)
		return answer, nil, err
	}
	// A rework leaves here too: the previous answer and its own sources are
	// the whole of what it reads, and a search on "summarize" has nothing to
	// add but a second, different answer.
	if isRework(u, t) {
		if t.ReadBasis != nil {
			if t.Sources, t.SourcesTotal, err = t.ReadBasis(ctx); err != nil {
				return Answer{}, nil, fmt.Errorf("read the previous answer's basis: %w", err)
			}
		}
		answer, err := p.answerRework(ctx, question, audience, lang, t, scope, ev)
		return answer, nil, err
	}

	texts := u.SearchTexts(question)
	scope.words = strings.Join(texts, " ")
	ev.status("searching")
	// The question is left out of a pinned search, for the reason searchScoped's
	// comparison loop leaves it out: knownRepos UNIONS in every indexed
	// repository the question names as a whole word, and that union is what
	// makes a guess unable to exclude what the reader typed. Under a pin it
	// would undo the pin — "und wie macht das loom?" would search loom while
	// the notice said loom was not searched and the prompt said the turn knows
	// nothing about it. The narrowing has to be a fact, not a sentence.
	scopedQuestion := question
	if len(pin) > 0 {
		scopedQuestion = ""
	}
	hits, err := p.searchScoped(ctx, scopedQuestion, u.Prior, texts, u.CodeText(), known, declared.Prefixes(stage),
		p.onlyOneProduct(ctx, &scope, known))
	if err != nil {
		return Answer{}, nil, fmt.Errorf("search: %w", err)
	}
	ev.detail("searching", searchDetail(hits))

	ev.status("routing")
	d, err := p.router.Route(ctx, question, audience, lang, hits, known, all)
	if err != nil {
		return Answer{}, nil, err
	}
	ev.detail("routing", routingDetail(d))
	if d.Ask {
		// The turn ends here. The understanding travels with it: a resumed
		// turn that re-derives its own terms can search differently and
		// answer from material the card never showed.
		return Answer{}, &Clarification{Understanding: u, Candidates: d.Candidates, Scope: scope, TooBroad: d.TooBroad}, nil
	}

	// Gathering keeps starting from ALL hits, never from a candidate's own
	// subset. The published 0.955 was measured that way; narrowing here would
	// be an unmeasured regression. Routing decides whether to ask, not what
	// to read.
	// Reported without the previous question: "nothing found, searched for:"
	// is what the reader asked this turn, and the thread's older question is
	// search material they did not type here. Naming it would say the turn
	// went looking for something they asked a turn ago.
	answer, err := p.gatherAndAnswer(ctx, question, audience, lang, hits, scope, withoutPrior(texts, u.Prior), followUpOf(t), ev)
	return answer, nil, err
}

// stagesOf is the declared stages for this turn, read once and kept on the
// scope: every entry point — a fresh turn, a resume, a re-explain, a release
// — needs them, and each used to read them again.
func (p *Pipeline) stagesOf(ctx context.Context, scope *Scope) stages.Set {
	if scope.stagesLoaded {
		return scope.stages
	}
	scope.stages, scope.stagesLoaded = p.declaredStages(ctx), true
	return scope.stages
}

// projectsOf is the turn's project map, read on first use and kept on the
// scope, so the steps that ask through it read it once a turn.
func (p *Pipeline) projectsOf(ctx context.Context, scope *Scope) (projects.Map, error) {
	if scope.pmLoaded {
		return scope.pm, nil
	}
	pm, err := p.router.Projects(ctx)
	if err != nil {
		return projects.Map{}, err
	}
	scope.pm, scope.pmLoaded = pm, true
	return pm, nil
}

// onlyOneProduct reports whether the turn's repositories are exactly ALL the
// members of one product, its libraries included: what naming the project
// expands to, a project turn searched as one. Naming some members is a
// comparison of those members even when Covered, which treats a library as
// optional, calls them the whole product: "compare how the ui and the backend
// retry" must search each side, or one fills the cut and the other has nothing
// to compare. Two products, or a product beside a loose repository, is a
// comparison. Project data unavailable is not one product.
//
// repos is what will be searched, which is not always scope.Known: a resumed
// card choice keeps the stored entry in Known, and resolving it can name the
// project and expand to every member. Judged on the stored [vers] while the
// four repositories it resolved to were searched, the choice ran as a
// four-sided comparison and the three libraries took three quarters of the cut.
func (p *Pipeline) onlyOneProduct(ctx context.Context, scope *Scope, repos []string) bool {
	if len(repos) < 2 {
		return false
	}
	pm, err := p.projectsOf(ctx, scope)
	if err != nil {
		return false
	}
	covered := pm.Covered(repos)
	if len(covered) != 1 || len(looseOf(repos, covered, pm)) != 0 {
		return false
	}
	have := setOf(repos)
	for _, m := range pm.Members(covered[0]) {
		if !have[m] {
			return false
		}
	}
	return true
}

// looseOf is the repositories in known that no covered project accounts for.
func looseOf(known, covered []string, pm projects.Map) []string {
	accounted := map[string]bool{}
	for _, name := range covered {
		for _, m := range pm.Members(name) {
			accounted[m] = true
		}
	}
	var loose []string
	for _, r := range known {
		if !accounted[r] {
			loose = append(loose, r)
		}
	}
	return loose
}

// hitRepoNames is the repositories the search hits came from, deduplicated.
func hitRepoNames(hits []retrieve.Hit) []string {
	var names []string
	for _, h := range hits {
		if h.Repo != "" {
			names = append(names, h.Repo)
		}
	}
	return distinct(names)
}

// hitRepos is the repositories a turn's SEARCH HITS came from, deduplicated
// and sorted. Hop 0 only: a reference walk and a crossing reach files the
// question never asked for, and counting those would name a repository the
// turn merely passed through.
func hitRepos(sources []Source) []string {
	var names []string
	for _, s := range sources {
		if s.Hop == 0 && s.Repo != "" {
			names = append(names, s.Repo)
		}
	}
	out := distinct(names)
	sort.Strings(out)
	return out
}

// distinct is names each once, first occurrence kept, in the order given.
// Nothing to keep is nil, never an empty slice.
func distinct(names []string) []string {
	seen := make(map[string]bool, len(names))
	var out []string
	for _, n := range names {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// withoutPrior drops the previous-question lane from the list a failed search
// reports back. The lane earns its place in the search, never in the sentence.
// Filtered from index 1 and at most once: texts[0] is the reader's own
// question, and a reader who asks the same thing twice in one thread makes
// the two strings equal. SearchTexts adds no lane in that case, so there is
// nothing here to remove and removing by value would take the reader's own
// question out of the sentence instead.
func withoutPrior(texts []string, prior string) []string {
	if prior = strings.TrimSpace(prior); prior == "" {
		return texts
	}
	for i := 1; i < len(texts); i++ {
		if texts[i] == prior {
			out := make([]string, 0, len(texts)-1)
			out = append(out, texts[:i]...)
			return append(out, texts[i+1:]...)
		}
	}
	return texts
}

// outsideThePin is the repositories the question named, the index carries, and
// the thread does not — the ones a pinned turn will not search after all.
//
// It is not an error and not a mishearing: the name was right and the code is
// indexed. It is the funnel's cost, and it is said out loud above the answer
// (Scope.Outside) for the same reason an unindexed name is: an answer that
// silently dropped half of what was asked about reads exactly like an answer
// that covered it.
func outsideThePin(named, pin []string) []string {
	// No pin is the whole corpus, so nothing is outside it — and dropIn over
	// an empty set would say every named repository is.
	if len(pin) == 0 {
		return nil
	}
	return dropIn(named, pin)
}

// setOf is names as a membership set.
func setOf(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return set
}

// keepIn is the names that are in the set, in the order and multiplicity
// given. Nothing kept is nil, never an empty slice.
func keepIn(names, set []string) []string {
	in := setOf(set)
	var out []string
	for _, n := range names {
		if in[n] {
			out = append(out, n)
		}
	}
	return out
}

// dropIn is the names that are not in the set, in the order and multiplicity
// given. Nothing left is nil, never an empty slice.
func dropIn(names, set []string) []string {
	in := setOf(set)
	var out []string
	for _, n := range names {
		if !in[n] {
			out = append(out, n)
		}
	}
	return out
}

// unresolved is the error for a turn whose repositories did not all resolve:
// goneFormat for the ones the index no longer carries, and its own sentence
// for a parked one, which keeps its index and citations and is not gone. The
// turn fails either way — a thread does not widen, and the survivors are not
// what the record says was searched.
func (p *Pipeline) unresolved(ctx context.Context, missing []string, goneFormat string) error {
	parked, err := p.search.Parked(ctx, missing)
	if err != nil {
		return fmt.Errorf("look up parked repositories: %w", err)
	}
	if len(parked) == 0 {
		return fmt.Errorf(goneFormat, strings.Join(missing, ", "))
	}
	msg := fmt.Sprintf("%s is parked (enabled: false) and answers nothing until it is enabled again",
		strings.Join(parked, ", "))
	if gone := missingRepos(missing, parked); len(gone) > 0 {
		msg += "; " + fmt.Sprintf(goneFormat, strings.Join(gone, ", "))
	}
	return errors.New(msg)
}

// missingRepos is the names of want the index did not resolve, each once, in
// the order want holds them. A set comparison, not a count: a library folded
// into two products is one repository named twice, never one missing.
func missingRepos(want, resolved []string) []string {
	return dropIn(distinct(want), resolved)
}

// describeProjects fills in the two project fields of a scope: which projects
// this turn covers whole, and the structure block describing them.
//
// Only a NARROWED scope gets them. A corpus-wide turn leaves Known empty, and
// filling Projects with every project would hand the answer prompt the
// comparison rule on an ordinary question — "cover every one of them, say
// plainly where they differ" about a corpus the reader never asked to compare.
// The cost is that a corpus-wide question about a single-project corpus gets no
// structure block; the block describes the scope a turn is confined to, and
// that turn is confined to nothing.
//
// A failure here is logged and swallowed. The grouping decides how well an
// answer is phrased, not whether it is correct, and losing a whole turn because
// repo_uses could not be read would be the worse trade.
func (p *Pipeline) describeProjects(ctx context.Context, scope Scope) Scope {
	// The declared stages ride on the scope for the answer: they label a
	// source under a stage directory and narrow the crossing when one was
	// asked. Read here rather than in Run because every entry point — a
	// resume, a re-explain — comes through here and needs them alike.
	scope.Stages = p.stagesOf(ctx, &scope)
	if len(scope.Known) == 0 {
		return scope
	}
	pm, err := p.projectsOf(ctx, &scope)
	if err != nil {
		slog.Warn("projects unavailable, answering without the structure block",
			"thread", llm.ThreadID(ctx), logging.Err(err))
		return scope
	}
	scope.Projects = pm.Covered(scope.Known)
	var ps []projects.Project
	for _, name := range scope.Projects {
		if pr, ok := pm.Project(name); ok {
			ps = append(ps, pr)
		}
	}
	scope.Loose = looseOf(scope.Known, scope.Projects, pm)
	// What each repository in scope is built from: the apps and services a
	// person names, and which uses which. Templated from the manifests the
	// indexer read (internal/units), never a source, closed by the same rule
	// the project block is. A repository of one build adds nothing.
	var parts string
	for _, repo := range scope.Known {
		us, deps, err := p.router.Units(ctx, repo)
		if err != nil {
			slog.Warn("units unavailable, answering without them", "thread", llm.ThreadID(ctx), "repo", repo, logging.Err(err))
			continue
		}
		parts += units.Describe(repo, us, deps)
	}
	scope.Structure = withParts(StructureBlock(ps), parts)
	return scope
}

// declaredStages reads the stage declarations for this turn. Unavailable
// reads as none declared, and says so: a turn then answers without a stage,
// which is the ordinary turn, rather than failing.
func (p *Pipeline) declaredStages(ctx context.Context) stages.Set {
	declared, err := p.router.Stages(ctx)
	if err != nil {
		slog.Warn("stages unavailable, answering without them", "thread", llm.ThreadID(ctx), logging.Err(err))
		return nil
	}
	return declared
}

// resolveStage settles which stage a turn is about, from the reader's own
// words first and the understanding step's field second, and reports how
// for the trace.
//
// The reader's wording wins: a declared stage name or alias in the question
// is the reader narrowing the turn, the same way a named repository is. The
// model's field covers the phrasings no alias can — "the integration
// environment" for intg — and it is only ever one of the declared names, or
// dropped. When the two disagree the turn is NOT narrowed and the trace says
// so: narrowing on a guess against the reader's own words would hand back
// one stage's value as the answer to a question about another.
//
// Two stages named at once is a question about both, and both is what an
// unnarrowed turn gathers.
func resolveStage(question, guessed string, declared stages.Set) (string, map[string]any) {
	detail := map[string]any{}
	named := declared.Mentioned(question)
	model, ok := declared.Resolve(guessed)
	if guessed != "" && !ok {
		detail["stage_dropped"] = guessed
	}
	switch {
	case len(named) >= 2:
		detail["stages_named"] = named
		return "", detail
	case len(named) == 1 && ok && model != named[0]:
		detail["stage_conflict"] = []string{named[0], model}
		return "", detail
	case len(named) == 1:
		return named[0], detail
	case ok:
		return model, detail
	}
	return "", detail
}

// withoutStageWords drops a stage name or alias from the guessed
// repositories: "production" is a stage, and left in it would resolve to no
// repository and be reported as one the index lacks.
func withoutStageWords(repos []string, declared stages.Set) []string {
	var out []string
	for _, r := range repos {
		if _, isStage := declared.Resolve(r); !isStage {
			out = append(out, r)
		}
	}
	return out
}

// withStageDetail folds the stage resolution into the understanding step's
// trace detail.
func withStageDetail(d, stage map[string]any) map[string]any {
	for k, v := range stage {
		d[k] = v
	}
	return d
}

// withParts appends the units paragraphs to a structure block so that the
// never-cite sentence closes the whole block once, last. StructureBlock
// closes its block with that sentence; it is moved behind the paragraphs
// rather than left in the middle, where the parts list would sit outside
// the rule.
func withParts(structure, parts string) string {
	if parts == "" {
		return structure
	}
	return strings.TrimSuffix(structure, structureIsConfiguration) + parts + structureIsConfiguration
}

// gather is the reading step every entry point runs: the walk and the
// crossings, then the gap pass over what they produced, reported as one step
// because a reader is told what was read, not how many lookups it took.
//
// One function rather than two copies: the gap pass has to run on a resumed
// turn as well, and a step a resume skips is a turn answered from less code
// than the same question answered a minute earlier.
func (p *Pipeline) gather(ctx context.Context, question string, hits []retrieve.Hit, scope Scope, ev Events) ([]Source, Scope, error) {
	ev.status("gathering")
	census, err := p.census(ctx, scope)
	if err != nil {
		return nil, scope, err
	}
	scope.Links = census.Listing
	sources, located, err := p.gatherSeeded(ctx, question, hits, scope, census, ev)
	// What the locate loop concluded, carried to the answer prompt. Empty
	// whenever the loop is off or looked at nothing.
	scope.Located = located
	return sources, scope, err
}

// gatherSeeded is the gather under a census that has already been read. It
// returns the sources and, when the locate loop ran, the sentence it wrote
// about what it found: a pointer the answer prompt carries.
func (p *Pipeline) gatherSeeded(ctx context.Context, question string, hits []retrieve.Hit, scope Scope, census Census, ev Events) ([]Source, string, error) {
	stage := scope.Stages.Prefixes(scope.Stage)
	// The turn's ceiling, from what the question named or what its search
	// hit, before anything is gathered: the walk, the crossings, the gap pass
	// and the loop all run under it. See turnCeiling.
	pm, perr := p.projectsOf(ctx, &scope)
	if perr != nil {
		slog.Warn("projects unavailable, gathering confined to the repositories named or hit",
			"thread", llm.ThreadID(ctx), logging.Err(perr))
	}
	ceiling := turnCeiling(scope.Known, hitRepoNames(hits), pm)
	words := scope.words
	if words == "" {
		words = question
	}
	g := p.gatherer.forTurn(scope.Resumed).within(ceiling).withTerms(words)
	sources, err := g.GatherSeeded(ctx, hits, census.Landings, stage)
	if err != nil {
		return nil, "", err
	}
	sources, report, err := g.FillGaps(ctx, question, sources, stage)
	if err != nil {
		return nil, "", err
	}
	// The locate loop runs last: it reads what everything before it gathered
	// and looks again for the one place a locate question turns on. Off
	// unless a client was given, and it never fails the turn.
	// The loop's search tools stay narrowed to what the question named or
	// the thread pinned; what it admits stays inside the turn's ceiling.
	searchIn := scope.Known
	if len(searchIn) == 0 {
		searchIn = ceiling
	}
	sources, locate, err := p.gatherer.within(ceiling).Locate(ctx, question, sources, searchIn, scope.Resumed, stage)
	if err != nil {
		return nil, "", err
	}
	ev.detail("gathering", withLocateDetail(
		withCensusDetail(gatherDetail(sources, p.gatherer.opts.TokenBudget, report), census), locate))
	return sources, locate.Found, nil
}

// withLocateDetail adds what the loop did, and only on a turn that ran one:
// the trace is stored per message, and "locate_rounds: 0" on every turn the
// loop is off for would be a record of an absence. Every key is a fact the
// loop already held — no second model call describes it.
func withLocateDetail(d map[string]any, r LocateReport) map[string]any {
	// A turn the loop never looked at leaves no block: "Located in 0 rounds,
	// resumed" would be the record of an absence.
	if r.Skipped == "off" || r.Skipped == "resumed" || r.Skipped == "no sources" {
		return d
	}
	// A reason and the counts TOGETHER, never the reason alone: a round that
	// landed something and a later round that failed both happen on the same
	// turn, and reporting only "call failed" leaves the step saying it found
	// nothing beside an answer citing what it found. Every step reports what
	// it found.
	if r.Skipped != "" {
		d["locate"] = r.Skipped
	}
	if r.Rounds == 0 {
		return d
	}
	d["locate_rounds"] = r.Rounds
	// Every call with what came of it, the ones that found nothing included:
	// that is why the next call was spelled differently.
	if len(r.Steps) > 0 {
		d["locate_steps"] = r.Steps
	}
	if r.Concluded {
		d["locate_concluded"] = true
	}
	// What the conclusion did to the sources, never the conclusion itself:
	// that sentence is the model's, in the question's language, with claims
	// about code nothing cites. It stays a pointer for the answer prompt.
	if r.Outcome != "" {
		d["locate_outcome"] = r.Outcome
	}
	if r.Place != nil {
		d["locate_place"] = r.Place
	}
	return d
}

// census reads the link sites of the named repositories when the question
// asked for a listing, and nothing otherwise. Nothing named is nothing read:
// a census over the corpus is the spread the repository rung refuses, and an
// "all repositories" permission does not open it either — forty landings
// per repository across the estate is not an answer about anything.
func (p *Pipeline) census(ctx context.Context, scope Scope) (Census, error) {
	if scope.Census != CensusLink || len(scope.Known) == 0 {
		return Census{}, nil
	}
	return p.gatherer.LinkCensus(ctx, scope.Known)
}

// withCensusDetail adds what the census found to the gathering step, only
// on a turn that ran one: the trace is stored per message, and "links: 0"
// on every mechanism question would be a record of an absence.
func withCensusDetail(d map[string]any, c Census) map[string]any {
	if c.Sites == 0 {
		return d
	}
	d["link_sites"] = c.Sites
	d["links"] = len(c.Landings)
	return d
}

// gatherAndAnswer is the tail both entry points share: expand the hits, settle
// what the turn has to say about its own footing, and answer under that.
//
// It is one function rather than two similar ones because DocsOnly is only
// knowable after the gather, and Resume gathers too. A flag set in Run alone
// would be absent from every resumed turn — the clarification's scope is
// stored before anything has been gathered, so it can only ever say false —
// and the reader would be told nothing on exactly the turns a card sent them
// into a single module.
//
// terms are the search terms for the "nothing found" answer; a resume has none
// to report, having searched nothing.
func (p *Pipeline) gatherAndAnswer(ctx context.Context, question string, audience Audience, lang Language,
	hits []retrieve.Hit, scope Scope, terms []string, followingUp FollowUp, ev Events) (Answer, error) {

	scope = p.describeProjects(ctx, scope)

	sources, scope, err := p.gather(ctx, question, hits, scope, ev)
	if err != nil {
		return Answer{}, err
	}
	if len(sources) == 0 {
		return Answer{Text: NothingFound(lang, terms), Scope: scope}, nil
	}

	// Re-sent rather than sent once: the scope sentence went out before the
	// search, because a turn that fails or asks has still told the reader what
	// it was looking at, and only now is there a second thing to say. A later
	// notice replaces the earlier one in the UI, so this carries both.
	scope.Processes = p.describeProcesses(ctx, sources)
	if scope.DocsOnly = DocsOnly(sources); scope.DocsOnly {
		ev.notice(ScopeNotice(lang, scope))
	}

	return p.answer(ctx, question, audience, lang, sources, scope, followingUp, ev)
}

// answer is the one Pro call every entry point ends in, with the writing
// step's detail attached once the stream has closed: what it cost, and how
// many of the sources in front of the model it actually cited.
func (p *Pipeline) answer(ctx context.Context, question string, audience Audience, lang Language,
	sources []Source, scope Scope, followingUp FollowUp, ev Events) (Answer, error) {
	ev.status("answering")
	answer, err := p.answerer.Answer(ctx, question, audience, lang, sources, scope, followingUp, ev.tokens())
	answer.Scope = scope
	if err == nil {
		ev.detail("writing", writingDetail(answer, len(sources)))
	}
	return answer, err
}

// writingDetail is what the writing step found: what the call cost, how many
// of the sources in front of the model it cited, and how the stream itself
// went. Facts the step already held — no second call is made to report them.
func writingDetail(answer Answer, sources int) map[string]any {
	d := map[string]any{
		"prompt_tokens":     answer.Usage.Prompt,
		"completion_tokens": answer.Usage.Completion,
		"cited":             len(answer.Citations),
		"sources":           sources,
		// The prompt by section, measured rather than billed — the split
		// the endpoint never reports. The reader is told which is which
		// where it is drawn.
		"prompt_system":   answer.Prompt.System,
		"prompt_sources":  answer.Prompt.Sources,
		"prompt_question": answer.Prompt.Question,
	}
	// Only past one: a turn that took a second call is worth a line in the
	// timeline, and saying "1 attempt" on every other turn is noise. The
	// client counts it, so every step could report it the same way.
	if answer.Usage.Attempts > 1 {
		d["attempts"] = answer.Usage.Attempts
	}
	// How many of the reader's standing instructions the prompt carried.
	// Only past zero: a reader with none is every reader before memory.
	if answer.Memories > 0 {
		d["memories"] = answer.Memories
	}
	// How much of the prompt the endpoint had read before and did not
	// charge full price for again. Absent when the reply carried no
	// details object: that is unknown, not zero.
	if answer.Usage.PromptDetails != nil {
		d["cached_tokens"] = answer.Usage.PromptDetails.Cached
	}
	return d
}

// understandingDetail is what the first step found: the phrasings the search
// will run, the identifiers the model guessed, and the scope the turn settled
// on. Terms and code terms are the model's; the scope is the index's answer
// to them, which is why both are shown — a guess that missed the index is
// exactly what a reader wants to see when a search came back thin.
func understandingDetail(u Understanding, scope Scope, pin []string, prior []Source) map[string]any {
	d := map[string]any{}
	// What the turn below this one actually answered out of, recorded so the
	// question "should a follow-up inherit its predecessor's repository" can
	// be settled with a number instead of an argument. Hop 0 is a search hit;
	// Reason is rewritten on promoted hits and cannot be used for this.
	// Reported only, never applied: scope is read from the question and never
	// inferred from the hits.
	if repos := hitRepos(prior); len(repos) > 0 {
		d["prior_repos"] = repos
	}
	if u.Intent != "" {
		d["intent"] = u.Intent
	}
	if len(u.Terms) > 0 {
		d["terms"] = u.Terms
	}
	if len(u.CodeTerms) > 0 {
		d["code_terms"] = u.CodeTerms
	}
	if len(scope.Known) > 0 {
		d["repos"] = scope.Known
	}
	if len(scope.Unknown) > 0 {
		d["unknown_repos"] = scope.Unknown
	}
	if len(scope.Outside) > 0 {
		d["outside_repos"] = scope.Outside
	}
	if len(pin) > 0 {
		d["pinned"] = true
	}
	if scope.All {
		d["all_repos"] = true
	}
	if scope.Stage != "" {
		d["stage"] = scope.Stage
	}
	return d
}

// searchDetail is what the search returned: how many hits, per repository,
// and the best one with the lanes that found it — "keyword strict" against
// "semantic" is the difference between a literal match and a guess.
func searchDetail(hits []retrieve.Hit) map[string]any {
	d := map[string]any{"hits": len(hits)}
	perRepo := map[string]int{}
	for _, h := range hits {
		perRepo[h.Repo]++
	}
	if len(perRepo) > 0 {
		d["per_repo"] = perRepo
	}
	if len(hits) > 0 {
		best := map[string]any{"repo": hits[0].Repo, "path": hits[0].Path}
		if len(hits[0].Lanes) > 0 {
			best["lanes"] = hits[0].Lanes
		}
		d["best"] = best
	}
	return d
}

// routingDetail is the decision and the rung that made it, plus what the
// rung counted. The rung name is the ladder's own (route.go); the trace
// turns it into a sentence a reader understands.
func routingDetail(dec Decision) map[string]any {
	d := map[string]any{"rung": dec.Rung}
	switch {
	case dec.TooBroad:
		d["decision"] = "too_broad"
	case dec.Ask:
		d["decision"] = "ask"
	default:
		d["decision"] = "answer"
	}
	if dec.Ask && len(dec.Candidates) > 0 {
		names := make([]string, 0, len(dec.Candidates))
		for _, c := range dec.Candidates {
			if c.Repo != "" {
				names = append(names, c.Repo)
			}
		}
		d["candidates"] = names
	}
	if dec.Projects > 0 {
		d["projects"] = dec.Projects
	}
	if dec.Repos > 0 {
		d["repos"] = dec.Repos
	}
	return d
}

// gatherDetail is what reached the answer and how: hits, symbol references,
// crossings on a queue or route, the repositories they span, the budget
// used, and each boundary crossed with the token that crossed it.
func gatherDetail(sources []Source, budget int, gaps GapReport) map[string]any {
	d := map[string]any{"sources": len(sources)}
	var hits, refs, crossings, gapped, tokens int
	repos := map[string]bool{}
	var crossed []map[string]string
	seenCrossing := map[string]bool{}
	for _, s := range sources {
		tokens += estimateTokens(s.Text)
		repos[s.Repo] = true
		kind, value, from, isEdge := edgeVia(s.Reason)
		switch {
		case s.Reason == "hit":
			hits++
		case isEdge:
			crossings++
			via := kind + " " + value
			fromRepo, _, _ := strings.Cut(from, "/")
			key := fromRepo + "->" + s.Repo + " " + via
			if !seenCrossing[key] {
				seenCrossing[key] = true
				crossed = append(crossed, map[string]string{"from": fromRepo, "to": s.Repo, "via": via})
			}
		case strings.HasPrefix(s.Reason, "gap:"):
			// Counted apart from the references: a chunk fetched by name
			// after the walk had stopped is not something the walk reached.
			gapped++
		case strings.HasPrefix(s.Reason, "link:"):
			// A census landing is not a reference either: it was seeded,
			// not reached. Reported by withCensusDetail beside the count
			// of sites it was drawn from.
		case strings.HasPrefix(s.Reason, "locate:"):
			// Nor is a locate landing: the model asked for it by name after
			// reading the sources. withLocateDetail reports the loop's own
			// calls beside this, so counting it here too would inflate the
			// walk's number.
		default:
			refs++
		}
	}
	d["hits"] = hits
	d["references"] = refs
	d["crossings"] = crossings
	d["tokens"] = tokens
	if budget > 0 {
		d["budget"] = budget
	}
	d["repos"] = len(repos)
	if len(crossed) > 0 {
		d["crossed"] = crossed
	}
	// Nothing about a pass that is switched off, the count of what it landed
	// included. The trace is stored per message, and "gaps: 0" on every turn
	// of a deployment that never had the pass would be a record of an absence.
	if gaps.Skipped == "off" {
		return d
	}
	d["gaps"] = gapped
	if len(gaps.Asked) > 0 {
		asked := make([]string, 0, len(gaps.Asked))
		for _, n := range gaps.Asked {
			asked = append(asked, n.Name+" ("+n.Kind+")")
		}
		d["gap_asked"] = asked
	}
	if len(gaps.Landed) > 0 {
		d["gap_landed"] = gaps.Landed
	}
	if len(gaps.Unresolved) > 0 {
		d["gap_unresolved"] = gaps.Unresolved
	}
	if len(gaps.Refused) > 0 {
		d["gap_refused"] = gaps.Refused
	}
	if gaps.Skipped != "" {
		d["gap_skipped"] = gaps.Skipped
	}
	return d
}

// searchScoped runs the search the turn's scope calls for.
//
// One search over the whole corpus, or over the one repository the question
// named, is the ordinary case and is unchanged. Two or more named repositories
// is not: the fused list is cut to searchK and nothing reserves room in it per
// repository — RepoDecay ships off, measured a wash in
// docs/measurements/2026-08-22-repo-diversity.md — so one repository can fill
// the cut and the "comparison" would have only one side to compare. Searching
// each named repository separately makes the representation a fact rather
// than a hope, and costs nothing but the extra query: no new retrieval
// machinery, no knob, Query.Repos as it already is.
//
// searchK per repository, not searchK divided among them: each side gets the
// same depth it would have got as the only named one, and gather applies no
// cap to hits by design.
func (p *Pipeline) searchScoped(ctx context.Context, question, prior string, texts []string, code string, known []string, stage retrieve.StagePrefixes, oneProduct bool) ([]retrieve.Hit, error) {
	if len(known) < 2 {
		return p.search.Search(ctx, retrieve.Query{Texts: texts, Code: code, Repos: known, Question: question, Prior: prior, K: searchK, Stage: stage})
	}
	if oneProduct {
		// A project turn is one product, not a comparison of its own
		// repositories: ONE fused search over its members, so every hit is
		// ranked on one scale and the reranker's order survives. Searched per
		// repository, each member's rank-0 chunk scored like any other's
		// (RRF ranks are per search), and a small off-topic repository filled
		// half the cut on a live turn, one hit left for the service holding
		// the answer. comparisonK keeps the depth a project turn had, so only
		// the merge changes. The question may ride along: every repository it
		// names is already a member, so knownRepos adds nothing.
		return p.search.Search(ctx, retrieve.Query{Texts: texts, Code: code, Repos: known, Question: question, Prior: prior, K: comparisonK, Stage: stage})
	}
	// One search per repository, all at once: each is a full retrieval with
	// its own reranker call, and the sides of a comparison do not depend on
	// one another. Collected in repository order, so the merge below sees
	// the same input whichever finished first.
	//
	// The first failure cancels the rest: the turn is lost either way, and a
	// search left running pays for its reranker call to the end. That first
	// failure is what the turn reports — the others then fail as cancelled,
	// which is the consequence, not the cause.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	perRepo := make([][]retrieve.Hit, len(known))
	var (
		wg     sync.WaitGroup
		once   sync.Once
		failed error
	)
	for i, repo := range known {
		wg.Add(1)
		go func(i int, repo string) {
			defer wg.Done()
			// Question is left out on purpose: it names every one of these
			// repositories, and knownRepos would union them all back in,
			// undoing the one-repository-at-a-time cut this exists for.
			hits, err := p.search.Search(ctx, retrieve.Query{Texts: texts, Code: code, Repos: []string{repo}, Prior: prior, K: searchK, Stage: stage})
			if err != nil {
				once.Do(func() {
					failed = err
					cancel()
				})
				return
			}
			perRepo[i] = hits
		}(i, repo)
	}
	wg.Wait()
	// Only a search that failed fails the turn: a caller's context ending as
	// the last search returned leaves the hits standing, as it always did.
	if failed != nil {
		return nil, failed
	}
	var all []retrieve.Hit
	for i := range known {
		all = append(all, perRepo[i]...)
	}
	// Ordered best first across the repositories, as one search would be: the
	// router ranks candidates by their best hit and the gatherer walks in
	// order, and neither should see the repositories' turn order instead.
	// Stable over an input each search already ordered by address, so an equal
	// score falls back to the index's name order, the order knownRepos returns
	// the repositories in, and never to a chunk id.
	sort.SliceStable(all, func(i, j int) bool { return all[i].Score > all[j].Score })
	// Bounded whatever the understanding guessed. Gather never evicts a search
	// hit — an answer cites what it was built on — so every hit here becomes a
	// source, and four named repositories would inline eighty chunks of raw
	// code into the answer prompt with nothing to stop them. Two repositories'
	// worth is the depth this was measured at; a third and fourth side compete
	// for the same room rather than adding more.
	if len(all) > comparisonK {
		all = all[:comparisonK]
	}
	return all, nil
}

// Resume continues a turn after the reader chose one candidate from a
// Clarification. It skips understanding, search and routing entirely — the
// candidate's own hits ARE the search result now — and gathers only from
// them. That is what choosing means: a resumed turn must not go looking for
// anything else.
//
// t is what earlier turns of this thread left behind, the way Run takes it. A
// turn that went through a card is still a turn of the thread, and the reader
// who typed "und wo wird das entschieden?" gets it answered by a clarification
// and then by an answer: without the thread the answer prompt loses the rule
// that says what "das" points at, and the previous answer beside it as
// context (answerFollowUpAnswer).
func (p *Pipeline) Resume(ctx context.Context, question string, audience Audience, lang Language,
	hits []retrieve.Hit, scope Scope, t Thread, ev Events) (Answer, error) {

	// The stored hits replay without a search, so nothing else would notice a
	// repository parked or purged since the card was asked: it would answer
	// again from them. Refused the way ResumeRepo refuses a chosen one.
	named := hitRepoNames(hits)
	known, _, err := p.search.ResolveRepos(ctx, named, "")
	if err != nil {
		return Answer{}, fmt.Errorf("resolve the card's repositories: %w", err)
	}
	if gone := missingRepos(named, known); len(gone) > 0 {
		return Answer{}, p.unresolved(ctx, gone, "the card's repositories %s are no longer in the index")
	}

	// Marked as resumed so the locate loop stays out of it: this path replays
	// the candidate's stored hits and searches for nothing more.
	scope.Resumed = true
	return p.gatherAndAnswer(ctx, question, audience, lang, hits, scope, nil, followUpOf(t), ev)
}

// ResumeRepo continues a turn after the reader chose a REPOSITORY off a
// clarification card, rather than a module.
//
// It searches again, which no other resume path does. A module card stores the
// hits its candidate was built from and replays them, because the answer has
// to be built from exactly what was offered. A repository card cannot work
// that way: the hits it grouped came from one fused list of searchK, and a
// list skewed to the leading repository leaves the runner-up two or three
// chunks to answer from. Searching the chosen repository on its own gives it
// the same depth a question naming it would have got — the same reasoning, and
// the same searchK, as searchScoped's per-repository pass.
//
// More than one repository is the too-broad panel's own resume: the reader
// picked a handful off it, which is the same thing as a question that named
// them, so it searches each one at full depth the way a comparison does.
//
// repos empty is the card's "all repositories" entry: the whole corpus, exactly
// the search the turn would have run without a card at all. The question goes
// back in there because knownRepos may narrow on what it names; in the scoped
// case it is left out for the reason searchScoped gives, or the other
// repositories would be unioned straight back in.
//
// t is what Resume's is: what earlier turns of this thread left behind.
func (p *Pipeline) ResumeRepo(ctx context.Context, question string, u Understanding, repos []string,
	audience Audience, lang Language, scope Scope, t Thread, ev Events) (Answer, error) {

	texts := u.SearchTexts(question)
	stage := p.stagesOf(ctx, &scope).Prefixes(scope.Stage)
	var hits []retrieve.Hit
	if len(repos) > 0 {
		// A restriction the index cannot resolve is not a narrow search, it is
		// no search at all: knownRepos drops a name it does not carry, and an
		// empty restriction means the whole corpus. Between the card being
		// asked and the choice being made the repository can leave repos.yaml
		// or be renamed, and without this the turn would answer from every
		// repository while the record and the notice both say it answered from
		// the one that was picked — the exact substitution this rung exists to
		// prevent. Failing leaves the card open and ochre for another choice,
		// which is what a failed turn is for.
		known, _, err := p.search.ResolveRepos(ctx, repos, "")
		if err != nil {
			return Answer{}, fmt.Errorf("resolve the chosen repositories: %w", err)
		}
		if gone := missingRepos(repos, known); len(gone) > 0 {
			// Not just "all of them gone": a subset is worse, because the turn
			// would run and look right. The scope, the notice and the prompt
			// rules were all written from the full list a few lines up in the
			// handler, so searching the survivors answers from two
			// repositories while the record says three — the substitution this
			// check exists to stop, one repository at a time. Compared as
			// sets: two products sharing a library name it twice, and the
			// resolver folds the repeat.
			return Answer{}, p.unresolved(ctx, gone, "the chosen repositories %s are no longer in the index")
		}
		ev.status("searching")
		// searchScoped: more than one chosen repository is a comparison, one
		// search per side so one cannot fill the cut, unless the choice is
		// one whole product, which is searched as one. The question is left
		// out for the reason the single-repository search left it out:
		// knownRepos would union the other repositories back in and undo the
		// choice.
		hits, err = p.searchScoped(ctx, "", u.Prior, texts, u.CodeText(), known, stage, p.onlyOneProduct(ctx, &scope, known))
		if err != nil {
			return Answer{}, fmt.Errorf("search: %w", err)
		}
	} else {
		ev.status("searching")
		var err error
		hits, err = p.search.Search(ctx, retrieve.Query{Texts: texts, Code: u.CodeText(), Question: question, Prior: u.Prior, K: searchK, Stage: stage})
		if err != nil {
			return Answer{}, fmt.Errorf("search: %w", err)
		}
	}

	ev.detail("searching", searchDetail(hits))
	// The same tail as a fresh turn's, so the process listing and the
	// documentation-only footing come out of a resumed turn the way they come
	// out of any other: a copy of it here once left both off exactly the
	// turns a repository card sent the reader into.
	return p.gatherAndAnswer(ctx, question, audience, lang, hits, scope, withoutPrior(texts, u.Prior), followUpOf(t), ev)
}

// Reexplain answers the same question for the other audience from sources a
// prior turn already gathered, without searching or gathering again.
//
// It refuses when sources is empty. A re-index can remove a chunk between the
// first turn and the re-explain request, and answering the same question from
// different code than the reader already saw would be a silent substitution —
// exactly what "never invent" forbids.
func (p *Pipeline) Reexplain(ctx context.Context, question string, audience Audience, lang Language, sources []Source, scope Scope, ev Events) (Answer, error) {
	if len(sources) == 0 {
		return Answer{}, fmt.Errorf("reexplain: no sources left to answer from")
	}

	// Rebuilt here too. Structure is never persisted, so a re-explain that
	// skipped this would answer the same question from the same sources with
	// the project structure missing — the two-backends disambiguation present
	// in the first answer and gone from the second.
	scope = p.describeProjects(ctx, scope)
	// And the process listing, never persisted either: without it the answer
	// for the other audience loses the flowchart walk the first one had.
	scope.Processes = p.describeProcesses(ctx, sources)
	// The link listing too, for the same reason: it is never persisted, and
	// the record says the turn was a census. Read again from the index, not
	// re-gathered — the sources are the first turn's, so the listing alone.
	if scope.Census == CensusLink && len(scope.Known) > 0 {
		links, err := p.gatherer.LinkListing(ctx, scope.Known)
		if err != nil {
			return Answer{}, err
		}
		scope.Links = links
	}
	// No follow-up rule, on purpose: a re-explain answers the SAME question
	// again for the other audience, and the first answer is right above it in
	// the thread. Telling the model not to restate what was already explained
	// would forbid the one thing this path exists to do.
	return p.answer(ctx, question, audience, lang, sources, scope, FollowUp{}, ev.readAt(sources))
}

// readAt adds to the writing step where a basis re-read from the record came
// from, for the two turns that answer from one: rework and re-explain.
func (e Events) readAt(sources []Source) Events {
	at := readAt(sources)
	if e.OnDetail == nil || len(at) == 0 {
		return e
	}
	next := e.OnDetail
	e.OnDetail = func(step string, d map[string]any) {
		if step == "writing" {
			d["read_at"] = at
		}
		next(step, d)
	}
	return e
}

// What reaches the answer on the flow corpus.
//
// TestFlowEdgeReach measures the edge table on its own and TestFlowLoopDiagnostic
// measures a tool loop that is not the product. This is the product: the
// expanded question through retrieve.Search, then ask.Gatherer with the deployed
// bounds, and the question is which of a flow's parts are among the SOURCES the
// answer is written from. Three arms, so the crossing's contribution is read
// against the symbol walk it sits on rather than against nothing.
//
// Run it after TestEvalIndex has built the flow corpus and
// TestExpandFlowQuestions has frozen the expansions:
//
//	scripts/run-flow-eval.sh TestExpandFlowQuestions
//	scripts/run-flow-eval.sh TestFlowGathered
package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/trick77/rongo/internal/ask"
	"github.com/trick77/rongo/internal/llm"
	"github.com/trick77/rongo/internal/retrieve"
)

// flowExpansionsFile freezes the understanding step's output per flow
// question, for the reason expansions.json exists: the model is not
// deterministic, and a measurement of retrieval must not move with its mood.
func flowExpansionsFile() string {
	return envOr("BACKEND_EVAL_FLOW_EXPANSIONS", "flow-expansions.json")
}

// TestExpandFlowQuestions freezes one expansion per flow question. One
// short-gate call each; BACKEND_EVAL_EXPAND=missing keeps what is frozen and
// calls the model only for questions without an entry.
func TestExpandFlowQuestions(t *testing.T) {
	requireEval(t)
	u := ask.NewUnderstander(evalLLM(t, 2*time.Minute))

	previous := map[string]expansion{}
	if body, err := os.ReadFile(flowExpansionsFile()); err == nil {
		var list []expansion
		if err := json.Unmarshal(body, &list); err != nil {
			t.Fatalf("parse %s: %v", flowExpansionsFile(), err)
		}
		for _, e := range list {
			previous[e.Question] = e
		}
	}

	var out []expansion
	for _, q := range searchedFlowQuestions(t) {
		if old, ok := previous[q.Text]; ok && expandOnlyMissing() {
			out = append(out, old)
			continue
		}
		var got ask.Understanding
		var last error
		for attempt := 1; attempt <= expandAttempts; attempt++ {
			got, last = u.Understand(context.Background(), q.Text, ask.Thread{}, nil)
			if last == nil {
				break
			}
			t.Logf("RETRY %d/%d %s: %v", attempt, expandAttempts, short(q.Text), last)
			time.Sleep(time.Duration(attempt) * time.Second)
		}
		if last != nil {
			if old, ok := previous[q.Text]; ok {
				out = append(out, old)
			}
			t.Errorf("understand %q: %v", q.Text, last)
			continue
		}
		texts := got.SearchTexts(q.Text)
		t.Logf("EXPANDED %-60s -> %v repos=%v", short(q.Text), texts[1:], got.Repos)
		out = append(out, expansion{Question: q.Text, Texts: texts, Repos: got.Repos, Code: got.CodeText()})
	}
	body, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(flowExpansionsFile(), body, 0o644); err != nil {
		t.Fatalf("write %s: %v", flowExpansionsFile(), err)
	}
}

func loadFlowExpansions(t *testing.T) map[string]expansion {
	t.Helper()
	out := map[string]expansion{}
	for _, e := range readExpansionFile(t, flowExpansionsFile(), "TestExpandFlowQuestions") {
		out[e.Question] = e
	}
	return out
}

// flowGatherArm is one configuration of search-then-gather.
type flowGatherArm struct {
	name        string
	hops        int
	noCrossings bool
	// noSameFile is the walk before it followed a call into a helper of the
	// source's own file.
	noSameFile  bool
	routeSuffix bool
	wholeFile   int
	rerank      bool
	// gap turns the directed gap pass on: one short-gate call per question,
	// after the walk and the crossings, whose landings are resolved without a
	// second call. BACKEND_EVAL_GAP=0 leaves the gap arms out.
	gap bool
	// locate turns the locate loop on: after the walk, the crossings and the
	// gap pass, the model may look again with tools. BACKEND_EVAL_LOCATE=0
	// leaves the arm out.
	locate bool
	// oneLook caps the loop at a single round: the cheaper hypothesis the
	// loop has to beat.
	oneLook bool
}

// TestFlowGathered reports, per arm and per question, which parts of the flow
// are among the sources, at which hop, and by what reason — hit, symbol
// reference, or a crossing on a named queue or route. Scored on files, the
// way TestFlowEdgeReach and the loop diagnostic are, so the three tables read
// against each other.
func TestFlowGathered(t *testing.T) {
	requireEval(t)
	dim := embedDim(t)
	db := evalDB(t, dim)
	ctx := context.Background()
	retriever := evalRetriever(t, db)
	expansions := loadFlowExpansions(t)
	questions := searchedFlowQuestions(t)
	deployed := gatherOpts(t)

	arms := []flowGatherArm{
		{name: "search only", hops: 0, noCrossings: true},
		{name: "symbol walk", hops: deployed.MaxHops, noCrossings: true},
		{name: "symbol walk + crossings (the product)", hops: deployed.MaxHops},
		{name: "symbol walk + crossings, no same-file helper", hops: deployed.MaxHops, noSameFile: true},
		{name: "symbol walk + crossings, route suffix matching", hops: deployed.MaxHops, routeSuffix: true},
		{name: "symbol walk + crossings + whole file", hops: deployed.MaxHops, wholeFile: 1500},
	}
	// The reranker reorders the search itself, so it is an arm over a second
	// hit list; it needs a model and is left out when none is configured.
	var reranked *retrieve.Retriever
	var gapClient *llm.Client
	if os.Getenv("BACKEND_LLM_MODEL") != "" {
		reranked = evalRetriever(t, db)
		// The pool is the reranker's; searchTexts lifts the lanes to it.
		rr := evalReranker(t, evalLLM(t, 2*time.Minute))
		reranked.Reranker = rr
		arms = append(arms, flowGatherArm{
			name: fmt.Sprintf("short-gate rerank over %d, %d-rune excerpts + symbol walk + crossings", rr.Pool, rr.Excerpt),
			hops: deployed.MaxHops, rerank: true,
		}, flowGatherArm{
			name: fmt.Sprintf("short-gate rerank over %d, %d-rune excerpts + symbol walk + crossings, no same-file helper", rr.Pool, rr.Excerpt),
			hops: deployed.MaxHops, rerank: true, noSameFile: true,
		})
		// The gap arms, on both hit lists: the pass reads what was gathered,
		// so what it is worth depends on what the search put in front of it.
		if envOr("BACKEND_EVAL_GAP", "1") != "0" {
			gapClient = evalLLM(t, 2*time.Minute)
			arms = append(arms,
				flowGatherArm{
					name: fmt.Sprintf("short-gate rerank over %d, %d-rune excerpts + symbol walk + crossings + gap pass", rr.Pool, rr.Excerpt),
					hops: deployed.MaxHops, rerank: true, gap: true,
				},
				flowGatherArm{name: "symbol walk + crossings + gap pass", hops: deployed.MaxHops, gap: true})
		}
		// The locate loop, on the reranked hit list — the product's own
		// order, so the arm measures what the loop adds to what ships rather
		// than to a list the product does not have.
		if envOr("BACKEND_EVAL_LOCATE", "1") != "0" {
			arms = append(arms, flowGatherArm{
				name: fmt.Sprintf("short-gate rerank over %d, %d-rune excerpts + symbol walk + crossings + locate loop",
					rr.Pool, rr.Excerpt),
				hops: deployed.MaxHops, rerank: true, locate: true})
			// ONE round of the same loop, as the cheaper hypothesis the loop
			// has to beat: the model guesses identifiers once and the scan
			// resolves them, with no chance to act on what came back. If this
			// arm reaches what the loop reaches, the rounds are paying for
			// nothing and the loop is a gap pass with extra steps.
			arms = append(arms, flowGatherArm{
				name: fmt.Sprintf("short-gate rerank over %d, %d-rune excerpts + symbol walk + crossings + one look (no loop)",
					rr.Pool, rr.Excerpt),
				hops: deployed.MaxHops, rerank: true, locate: true, oneLook: true})
		}
	}
	// Every arm here searches with the same keyword lane, so the rung belongs
	// in every label: a table run with a lane the product does not have must
	// not read as the product's.
	for i := range arms {
		arms[i].name += codeLaneLabel()
	}

	// Searched once per question and retriever, shared across the arms: the
	// arms differ in gathering only, and a second embedding call per arm
	// would add the embedding endpoint's own variance to a comparison of the
	// walk.
	search := func(r *retrieve.Retriever) map[string][]retrieve.Hit {
		out := map[string][]retrieve.Hit{}
		for _, q := range questions {
			e, ok := expansions[q.Text]
			if !ok {
				t.Fatalf("no frozen expansion for %q; run TestExpandFlowQuestions", q.Text)
			}
			hits, err := r.Search(ctx, retrieve.Query{Texts: e.Texts, Code: e.code(t), Repos: e.Repos, Question: q.Text, K: gatherSearchK})
			if err != nil {
				t.Fatalf("search %q: %v", q.Text, err)
			}
			out[q.Text] = hits
		}
		return out
	}
	hitsFor := search(retriever)
	var rerankedHits map[string][]retrieve.Hit
	if reranked != nil {
		rerankedHits = search(reranked)
	}

	for _, arm := range arms {
		hitsFor := hitsFor
		if arm.rerank {
			hitsFor = rerankedHits
		}
		opts := ask.GatherOptions{MaxHops: arm.hops, TokenBudget: deployed.TokenBudget,
			NoCrossings: arm.noCrossings, NoSameFile: arm.noSameFile, RouteSuffix: arm.routeSuffix, WholeFileTokens: arm.wholeFile}
		g := ask.NewGatherer(db, opts)
		if arm.gap {
			g = evalGatherer(t, db, opts, gapClient)
		}
		if arm.locate {
			// The retriever the loop's own search and grep tools use is the
			// product's, so the tools reach the same index the arm searched.
			g = evalLocateGatherer(t, db, opts, gapClient, retriever)
			if arm.oneLook {
				g = g.WithLocateRounds(1)
			}
		}
		var totalParts, totalReached, totalSources, whole int
		t.Logf("\n=== arm: %s", arm.name)
		for _, q := range questions {
			sources, err := g.Gather(ctx, hitsFor[q.Text])
			if err != nil {
				t.Fatalf("gather %q: %v", q.Text, err)
			}
			if arm.gap {
				var report ask.GapReport
				sources, report, err = g.FillGaps(ctx, q.Text, sources, nil)
				if err != nil {
					t.Fatalf("fill gaps %q: %v", q.Text, err)
				}
				asked := make([]string, 0, len(report.Asked))
				for _, n := range report.Asked {
					asked = append(asked, n.Name+" ("+n.Kind+")")
				}
				t.Logf("    gap asked %v landed %v unresolved %v refused %v %s",
					asked, report.Landed, report.Unresolved, report.Refused, report.Skipped)
			}
			if arm.locate {
				var lr ask.LocateReport
				// The turn's repository restriction, the same one the search
				// ran under: the loop is a ceiling, not a fresh lookup, so an
				// arm that let it roam wider would measure a product that
				// does not exist.
				sources, lr, err = g.Locate(ctx, q.Text, sources, expansions[q.Text].Repos, false, nil)
				if err != nil {
					t.Fatalf("locate %q: %v", q.Text, err)
				}
				// Empty beside landed: a call that found nothing is why the
				// next one was spelled differently, and it is the half that
				// says whether the loop is doing what it exists to do.
				t.Logf("    locate rounds %d calls %v landed %v empty %v refused %v %s",
					lr.Rounds, lr.Calls, lr.Landed, lr.Empty, lr.Refused, lr.Skipped)
			}
			parts := q.parts()
			reached := 0
			var lines, missing []string
			for _, p := range parts {
				hop, reason := hopAndReason(sources, p)
				if hop < 0 {
					missing = append(missing, p.String())
					continue
				}
				reached++
				lines = append(lines, fmt.Sprintf("    hop %d %-14s %s", hop, reasonKind(reason), p.String()))
			}
			totalParts += len(parts)
			totalReached += reached
			totalSources += len(sources)
			if reached == len(parts) {
				whole++
			}
			sort.Strings(missing)
			t.Logf("  %-70s %d/%d parts, %d sources", short(q.Text), reached, len(parts), len(sources))
			for _, l := range lines {
				t.Log(l)
			}
			if len(missing) > 0 {
				t.Logf("    never gathered: %s", strings.Join(missing, ", "))
			}
		}
		t.Logf("  %s: %d/%d parts, %d/%d questions whole, mean sources %.1f",
			arm.name, totalReached, totalParts, whole, len(questions), float64(totalSources)/float64(len(questions)))
	}
}

// hopAndReason is hopOfCandidate for one flow part: the lowest hop at which
// the file entered the sources, and the reason of that entry.
func hopAndReason(sources []ask.Source, p flowPart) (int, string) {
	best, reason := -1, ""
	for _, s := range sources {
		if s.Repo == p.Repo && s.Path == p.Path && (best < 0 || s.Hop < best) {
			best, reason = s.Hop, s.Reason
		}
	}
	return best, reason
}

// reasonKind folds a source's reason to its class, for a column that lines up.
func reasonKind(reason string) string {
	switch {
	case reason == "hit":
		return "hit"
	case strings.HasPrefix(reason, "edge:"):
		return "crossing"
	case strings.HasPrefix(reason, "gap:"):
		return "gap"
	default:
		return "reference"
	}
}

package ask

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trick77/rongo/internal/llm"
	"github.com/trick77/rongo/internal/retrieve"
)

// gapLLM is an upstream that answers the gap call with reply and records the
// user message it was sent. Routed by prompt content the way the reranker's
// fake is: a system message asking for "missing" is the gap call, and
// anything else is a test wiring two steps to one server.
func gapLLM(t *testing.T, reply string, saw *string) *llm.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		out := reply
		if len(req.Messages) == 0 || !strings.Contains(req.Messages[0].Content, "missing") {
			out = "not the gap call"
		} else if saw != nil && len(req.Messages) > 1 {
			*saw = req.Messages[1].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": out}, "finish_reason": "stop"}},
			"usage":   map[string]int{},
		})
	}))
	t.Cleanup(srv.Close)
	return fakeLLM(t, srv)
}

// gapLLMFailing is an upstream that refuses every call.
func gapLLMFailing(t *testing.T) *llm.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream is down", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	return fakeLLM(t, srv)
}

// warnings collects the warnings a Gatherer logs, so a test can read what the
// gap pass said when it changed nothing.
type warnings struct {
	msgs []string
}

func (w *warnings) Enabled(context.Context, slog.Level) bool { return true }
func (w *warnings) Handle(_ context.Context, r slog.Record) error {
	w.msgs = append(w.msgs, r.Message)
	return nil
}
func (w *warnings) WithAttrs([]slog.Attr) slog.Handler { return w }
func (w *warnings) WithGroup(string) slog.Handler      { return w }

// sourceOf reads a seeded chunk back as a gathered source, so a test can hand
// FillGaps the sources a walk would have produced without running the walk.
func sourceOf(t *testing.T, db *sql.DB, id int64) Source {
	t.Helper()
	h := hitInFor(t, db, id)
	return Source{
		ChunkID: h.ChunkID, Repo: h.Repo, Branch: h.Branch, Path: h.Path, Symbol: h.Symbol,
		StartLine: h.StartLine, EndLine: h.EndLine, SHA: h.SHA, Text: h.RawText, Reason: "hit",
	}
}

func gapGatherer(t *testing.T, db *sql.DB, o GatherOptions, reply string) *Gatherer {
	t.Helper()
	return NewGatherer(db, o).WithGapPass(gapLLM(t, reply, nil))
}

func missing(names ...string) string {
	return `{"missing":[` + strings.Join(names, ",") + `]}`
}

func name(n, kind string) string { return `{"name":"` + n + `","kind":"` + kind + `"}` }

// TestFillGaps_landsASymbolTheSourcesOnlyCall is the pass in one line: the
// gathered code calls unitPrice, nothing among the sources defines it, and
// the definition is fetched by name from the symbols table — deterministically,
// with no second model call.
func TestFillGaps_landsASymbolTheSourcesOnlyCall(t *testing.T) {
	db := gatherDB(t)
	hitID := seedChunk(t, db, "cart.go", 0, 1, 10, "total", "func total() int { return unitPrice() * n }")
	seedChunk(t, db, "price.go", 0, 5, 20, "unitPrice", "func unitPrice() int { return 3 }")
	seedSymbol(t, db, "price.go", "unitPrice", 5)
	g := gapGatherer(t, db, GatherOptions{MaxHops: 1, TokenBudget: 10000}, missing(name("unitPrice", "symbol")))
	sources := []Source{sourceOf(t, db, hitID)}

	got, report, err := g.FillGaps(context.Background(), "how is the total computed?", sources, nil)
	if err != nil {
		t.Fatalf("FillGaps: %v", err)
	}

	s, ok := sourceIn(got, "peeq", "price.go")
	if !ok {
		t.Fatalf("sources = %v, want the definition the gap pass asked for", repoPaths(got))
	}
	if s.Reason != "gap:unitPrice" {
		t.Errorf("reason = %q, want the name the pass looked up", s.Reason)
	}
	if s.Hop != 2 {
		t.Errorf("hop = %d, want MaxHops+1", s.Hop)
	}
	if report.Skipped != "" || len(report.Landed) != 1 || report.Landed[0] != "unitPrice" {
		t.Errorf("report = %+v, want one landing and nothing skipped", report)
	}
	if len(report.Asked) != 1 || report.Asked[0].Kind != "symbol" {
		t.Errorf("asked = %+v", report.Asked)
	}
}

// TestFillGaps_resolvesASymbolInAGatheredRepositoryFirst is
// TestGather_resolvesASymbolInItsOwnRepositoryFirst for the pass: peeq and
// loom define randomToken byte for byte, and a name looked up over the whole
// corpus must land in the repository the answer is already being written
// about, or the citation opens the other product.
func TestFillGaps_resolvesASymbolInAGatheredRepositoryFirst(t *testing.T) {
	db := gatherDB(t)
	seedRepo(t, db, "loom")
	hitID := seedChunkIn(t, db, "peeq", "backend/internal/auth/grant.go", 0, 1, 20, "issueGrant",
		"func issueGrant() string { return randomToken(32) }")
	seedChunkIn(t, db, "peeq", "backend/internal/auth/session.go", 0, 135, 141, "randomToken",
		"func randomToken(n int) string { return \"\" }")
	seedSymbolIn(t, db, "peeq", "backend/internal/auth/session.go", "randomToken", 135)
	// loom's identical copy, whose path sorts first.
	seedChunkIn(t, db, "loom", "backend/internal/auth/session.go", 0, 129, 141, "randomToken",
		"func randomToken(n int) string { return \"\" }")
	seedSymbolIn(t, db, "loom", "backend/internal/auth/session.go", "randomToken", 129)
	g := gapGatherer(t, db, GatherOptions{MaxHops: 1, TokenBudget: 10000}, missing(name("randomToken", "symbol")))

	got, _, err := g.FillGaps(context.Background(), "how is a grant issued?", []Source{sourceOf(t, db, hitID)}, nil)
	if err != nil {
		t.Fatalf("FillGaps: %v", err)
	}

	if !hasIn(got, "peeq", "backend/internal/auth/session.go") {
		t.Errorf("sources = %v, want peeq's own definition", repoPaths(got))
	}
	if hasIn(got, "loom", "backend/internal/auth/session.go") {
		t.Errorf("sources = %v, want no citation into loom", repoPaths(got))
	}
}

// TestFillGaps_stillCrossesForASymbolNoGatheredRepositoryDefines keeps the
// other half of the rule: composition over a real dependency is the reason
// the lookup reaches past the gathered repositories at all.
func TestFillGaps_stillCrossesForASymbolNoGatheredRepositoryDefines(t *testing.T) {
	db := gatherDB(t)
	seedRepo(t, db, "go-sqlite3")
	hitID := seedChunkIn(t, db, "peeq", "backend/internal/store/store.go", 0, 1, 20, "Open",
		"func Open(p string) error { return ZeroBlob(p) }")
	seedChunkIn(t, db, "go-sqlite3", "blob.go", 0, 40, 60, "ZeroBlob", "func ZeroBlob(p string) error { return nil }")
	seedSymbolIn(t, db, "go-sqlite3", "blob.go", "ZeroBlob", 40)
	g := gapGatherer(t, db, GatherOptions{MaxHops: 1, TokenBudget: 10000}, missing(name("ZeroBlob", "symbol")))

	got, _, err := g.FillGaps(context.Background(), "how does peeq open a store?", []Source{sourceOf(t, db, hitID)}, nil)
	if err != nil {
		t.Fatalf("FillGaps: %v", err)
	}

	if !hasIn(got, "go-sqlite3", "blob.go") {
		t.Errorf("sources = %v, want the definition peeq does not have itself", repoPaths(got))
	}
}

// TestFillGaps_landsARouteOnTheChunkHoldingTheLiteral: a route is resolved
// through the edge table, on the chunk at the token's line. The model spelled
// it without the leading slash, which every indexed route carries.
func TestFillGaps_landsARouteOnTheChunkHoldingTheLiteral(t *testing.T) {
	db := gatherDB(t)
	seedRepo(t, db, "orders")
	seedRepo(t, db, "payment")
	hitID := seedChunkIn(t, db, "orders", "OrdersController.java", 0, 1, 20, "post",
		"post(config.getPaymentUri())")
	seedChunkIn(t, db, "payment", "transport.go", 0, 1, 20, "imports", "package payment")
	seedChunkIn(t, db, "payment", "transport.go", 1, 21, 40, "MakeHandler",
		`r.Methods("POST").Path("/paymentAuth").Handler(authorise)`)
	seedTokenIn(t, db, "payment", "transport.go", "route", "/paymentAuth", 30)
	g := gapGatherer(t, db, GatherOptions{MaxHops: 1, TokenBudget: 10000}, missing(name("paymentAuth", "route")))

	got, report, err := g.FillGaps(context.Background(), "how is a payment authorised?", []Source{sourceOf(t, db, hitID)}, nil)
	if err != nil {
		t.Fatalf("FillGaps: %v", err)
	}

	s, ok := sourceIn(got, "payment", "transport.go")
	if !ok {
		t.Fatalf("sources = %v, want the handler the route is served by", repoPaths(got))
	}
	if s.StartLine != 21 {
		t.Errorf("landed on lines %d-%d, want the chunk holding the literal", s.StartLine, s.EndLine)
	}
	if s.Reason != "gap:/paymentAuth" {
		t.Errorf("reason = %q, want the route as the index spells it", s.Reason)
	}
	if len(report.Landed) != 1 {
		t.Errorf("report = %+v", report)
	}
}

// TestFillGaps_reportsANameTheIndexDoesNotKnowAsUnresolved: a name the
// symbols table and the edge table both miss is a gap this pass cannot fill.
// It is reported, never guessed at by matching the word in raw text: every
// landing carries the INDEX's spelling, so there is no path left that stores
// the model's.
func TestFillGaps_reportsANameTheIndexDoesNotKnowAsUnresolved(t *testing.T) {
	db := gatherDB(t)
	hitID := seedChunk(t, db, "cart.go", 0, 1, 10, "total", "func total() {}")
	// Three files mentioning the word, none defining it.
	for _, p := range []string{"a.go", "b.go", "c.go"} {
		seedChunk(t, db, p, 0, 1, 10, "", "// the checkout is described here")
	}
	g := gapGatherer(t, db, GatherOptions{MaxHops: 1, TokenBudget: 10000}, missing(name("checkout", "symbol")))
	sources := []Source{sourceOf(t, db, hitID)}

	got, report, err := g.FillGaps(context.Background(), "how does checkout work?", sources, nil)
	if err != nil {
		t.Fatalf("FillGaps: %v", err)
	}

	if len(got) != len(sources) {
		t.Errorf("sources = %v, want nothing fetched by matching the word", paths(got))
	}
	if len(report.Unresolved) != 1 || report.Unresolved[0] != "checkout" {
		t.Errorf("report = %+v, want the name reported unresolved", report)
	}
}

// TestFillGaps_obeysTheSelectivityCeilings: a name half the corpus defines and
// a token every repository carries are exactly what the walk and the crossing
// refuse to follow, and a lookup by name may not smuggle them back in.
func TestFillGaps_obeysTheSelectivityCeilings(t *testing.T) {
	db := gatherDB(t)
	hitID := seedChunk(t, db, "hit.go", 0, 1, 10, "target", "func target() {}")
	// Five files define Close, one past what the walk will follow.
	for _, p := range []string{"aa.go", "ab.go", "ac.go", "ad.go", "ae.go"} {
		seedChunk(t, db, p, 0, 1, 10, "", "func x() {}")
		seedSymbol(t, db, p, "Close", 1)
	}
	// A route in four repositories, past the spread ceiling.
	for _, r := range []string{"r1", "r2", "r3", "r4"} {
		seedRepo(t, db, r)
		seedChunkIn(t, db, r, "X.java", 0, 1, 10, "", "func y() {}")
		seedTokenIn(t, db, r, "X.java", "route", "/shared", 1)
	}
	g := gapGatherer(t, db, GatherOptions{MaxHops: 1, TokenBudget: 10000},
		missing(name("Close", "symbol"), name("/shared", "route")))
	sources := []Source{sourceOf(t, db, hitID)}

	got, report, err := g.FillGaps(context.Background(), "how is it closed?", sources, nil)
	if err != nil {
		t.Fatalf("FillGaps: %v", err)
	}

	if len(got) != len(sources) {
		t.Errorf("sources = %v, want nothing past the ceilings", repoPaths(got))
	}
	if len(report.Unresolved) != 2 {
		t.Errorf("report = %+v, want both names reported unresolved", report)
	}
}

// TestFillGaps_keepsTheSourcesWhenTheCallFails: a gate-lane outage must not
// fail a turn that already has everything the walk gathered.
func TestFillGaps_keepsTheSourcesWhenTheCallFails(t *testing.T) {
	db := gatherDB(t)
	hitID := seedChunk(t, db, "cart.go", 0, 1, 10, "total", "func total() {}")
	w := &warnings{}
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).WithGapPass(gapLLMFailing(t))
	g.Log = slog.New(w)
	sources := []Source{sourceOf(t, db, hitID)}

	got, report, err := g.FillGaps(context.Background(), "how is the total computed?", sources, nil)
	if err != nil {
		t.Fatalf("FillGaps: %v", err)
	}

	if len(got) != len(sources) || report.Skipped != "call failed" {
		t.Errorf("sources = %v, report = %+v, want the sources kept", repoPaths(got), report)
	}
	if len(w.msgs) != 1 {
		t.Errorf("warnings = %v, want one", w.msgs)
	}
}

// TestFillGaps_neverExceedsTheBudget: the landing is admitted under the same
// rule everything else is, and a pass with no room says so rather than
// trimming what the answer is already built on.
func TestFillGaps_neverExceedsTheBudget(t *testing.T) {
	db := gatherDB(t)
	hitID := seedChunk(t, db, "cart.go", 0, 1, 10, "total", "func total() { unitPrice() }")
	seedChunk(t, db, "price.go", 0, 5, 20, "unitPrice", "func unitPrice() int { "+strings.Repeat("x ", 400)+" }")
	seedSymbol(t, db, "price.go", "unitPrice", 5)
	g := gapGatherer(t, db, GatherOptions{MaxHops: 1, TokenBudget: 60}, missing(name("unitPrice", "symbol")))
	sources := []Source{sourceOf(t, db, hitID)}

	got, report, err := g.FillGaps(context.Background(), "how is the total computed?", sources, nil)
	if err != nil {
		t.Fatalf("FillGaps: %v", err)
	}

	if len(got) != len(sources) {
		t.Errorf("sources = %v, want the oversized landing refused", repoPaths(got))
	}
	// A name the budget refused is reported as refused, not skipped: the pass
	// ran, asked and resolved, and only the room was missing.
	if report.Skipped != "" {
		t.Errorf("skipped = %q, want the pass reported as having run", report.Skipped)
	}
	if len(report.Refused) != 1 || report.Refused[0] != "unitPrice" {
		t.Errorf("report = %+v, want the name the budget refused", report)
	}
}

// TestFillGaps_landsOnlyInTheAskedStage: the pass lands under the same stage
// restriction the search and the crossing ran under, or a turn narrowed to
// production reports every stage after all.
func TestFillGaps_landsOnlyInTheAskedStage(t *testing.T) {
	db := gatherDB(t)
	seedRepo(t, db, "acme-infra")
	hitID := seedChunkIn(t, db, "peeq", "Job.java", 0, 1, 10, "Job", `@Scheduled("${acme.cron.send-digest}")`)
	for _, stage := range []string{"intg", "prod"} {
		p := stage + "/application.properties"
		seedChunkIn(t, db, "acme-infra", p, 0, 1, 10, "", "acme.cron.send-digest=0 0 * ? * * *")
		seedTokenIn(t, db, "acme-infra", p, "property", "acme.cron.send-digest", 1)
	}
	g := gapGatherer(t, db, GatherOptions{MaxHops: 1, TokenBudget: 10000}, missing(name("acme.cron.send-digest", "property")))

	got, _, err := g.FillGaps(context.Background(), "when does the digest run in production?",
		[]Source{sourceOf(t, db, hitID)}, retrieve.StagePrefixes{"acme-infra": "prod/"})
	if err != nil {
		t.Fatalf("FillGaps: %v", err)
	}

	if !hasIn(got, "acme-infra", "prod/application.properties") {
		t.Errorf("sources = %v, want the prod stage", repoPaths(got))
	}
	if hasIn(got, "acme-infra", "intg/application.properties") {
		t.Errorf("sources = %v, want the other stage left out", repoPaths(got))
	}
}

// TestFillGaps_isOffWithoutAClient: the pass ships off, and off changes
// nothing and calls nothing.
func TestFillGaps_isOffWithoutAClient(t *testing.T) {
	db := gatherDB(t)
	hitID := seedChunk(t, db, "cart.go", 0, 1, 10, "total", "func total() {}")
	sources := []Source{sourceOf(t, db, hitID)}

	got, report, err := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		FillGaps(context.Background(), "q", sources, nil)
	if err != nil {
		t.Fatalf("FillGaps: %v", err)
	}
	if len(got) != 1 || report.Skipped != "off" {
		t.Errorf("sources = %v, report = %+v", repoPaths(got), report)
	}
}

// TestFillGaps_capsLandingsAfterTheCeiling: two repositories outside the
// turn's ceiling hold a route in three files each, and one inside holds it
// once. The per-name cap counts admissible landings: filled with the outside
// ones and filtered after, the inside landing was dropped and the name
// reported neither landed, unresolved nor refused.
func TestFillGaps_capsLandingsAfterTheCeiling(t *testing.T) {
	db := gatherDB(t)
	hitID := seedChunk(t, db, "client.go", 0, 1, 10, "call", `get("/shared")`)
	for _, repo := range []string{"a1", "a2"} {
		seedRepo(t, db, repo)
		for _, file := range []string{"X.java", "Y.java", "Z.java"} {
			seedChunkIn(t, db, repo, file, 0, 1, 10, "", "class Handler {}")
			seedTokenIn(t, db, repo, file, "route", "/shared", 1)
		}
	}
	seedRepo(t, db, "loom")
	seedChunkIn(t, db, "loom", "Handler.java", 0, 1, 10, "", `@GetMapping("/shared") void shared() {}`)
	seedTokenIn(t, db, "loom", "Handler.java", "route", "/shared", 1)
	g := gapGatherer(t, db, GatherOptions{MaxHops: 1, TokenBudget: 10000}, missing(name("/shared", "route"))).
		within([]string{"peeq", "loom"})

	got, report, err := g.FillGaps(context.Background(), "who serves /shared?", []Source{sourceOf(t, db, hitID)}, nil)
	if err != nil {
		t.Fatalf("FillGaps: %v", err)
	}

	if !hasIn(got, "loom", "Handler.java") {
		t.Errorf("sources = %v, want the landing inside the ceiling", repoPaths(got))
	}
	for _, repo := range []string{"a1", "a2"} {
		if hasIn(got, repo, "X.java") || hasIn(got, repo, "Y.java") || hasIn(got, repo, "Z.java") {
			t.Errorf("sources = %v, want nothing from outside the ceiling", repoPaths(got))
		}
	}
	if len(report.Landed) != 1 || report.Landed[0] != "/shared" {
		t.Errorf("report = %+v, want /shared landed", report)
	}
}

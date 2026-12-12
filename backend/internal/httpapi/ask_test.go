package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trick77/rongo/internal/ask"
	"github.com/trick77/rongo/internal/auth"
	"github.com/trick77/rongo/internal/llm"
	"github.com/trick77/rongo/internal/memory"
	"github.com/trick77/rongo/internal/retrieve"
	"github.com/trick77/rongo/internal/store/storetest"
	"github.com/trick77/rongo/internal/threads"
	"github.com/trick77/rongo/internal/usage"
)

// testSubject is the identity dev auth mode signs in under. Every seed
// helper that does not take an explicit owner uses it.
const testSubject = "dev-user"

// otherSubject is anyone who is not the reader making the request.
const otherSubject = "someone-else"

// testDeps wires a dev-auth service and a thread store over a fresh database,
// with both readers seeded: a thread references its owner, and Create fails
// against a subject with no user row. Each test adds what its handler needs.
// Dev auth re-admits testSubject on every request, so what it is seeded with
// here never reaches a handler.
func testDeps(t *testing.T) (Deps, *threads.Store, *sql.DB) {
	t.Helper()
	db := storetest.Open(t, 4)
	svc := auth.NewService(db, "dev", "")
	for _, subject := range []string{testSubject, otherSubject} {
		if _, err := svc.UpsertUser(context.Background(), subject, subject+"@example.invalid", true); err != nil {
			t.Fatalf("seed user %q: %v", subject, err)
		}
	}
	st := threads.NewStore(db)
	return Deps{Auth: svc, Threads: st}, st, db
}

// turnSeed is what answerTurn writes beyond the question and the answer.
type turnSeed struct {
	audience  string
	citations []ask.Citation
	sources   []ask.Source
}

type turnOption func(*turnSeed)

// citing is what the answer's markers point at.
func citing(c ...ask.Citation) turnOption {
	return func(s *turnSeed) { s.citations = c }
}

// withSources records the chunks the answer was written from, saved after the
// turn finished the way the pipeline does.
func withSources(src ...ask.Source) turnOption {
	return func(s *turnSeed) { s.sources = src }
}

// forDeveloper asks as a Developer; the default is an Analyst.
func forDeveloper() turnOption {
	return func(s *turnSeed) { s.audience = "dev" }
}

// answerTurn seeds a thread of subject's with one finished turn: the question,
// its answer and whatever opts add. It hands back the thread and the message.
func answerTurn(t *testing.T, st *threads.Store, subject, question, answer string, opts ...turnOption) (threads.Thread, threads.Message) {
	t.Helper()
	seed := turnSeed{audience: "ba"}
	for _, o := range opts {
		o(&seed)
	}
	ctx := context.Background()
	th, err := st.Create(ctx, subject, question)
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	m, err := st.AddQuestion(ctx, th.ID, seed.audience, "en", question, 0)
	if err != nil {
		t.Fatalf("add question: %v", err)
	}
	if err := st.Finish(ctx, m.ID, answer, seed.citations); err != nil {
		t.Fatalf("finish: %v", err)
	}
	if seed.sources != nil {
		if err := st.SaveSources(ctx, m.ID, seed.sources); err != nil {
			t.Fatalf("save sources: %v", err)
		}
	}
	return th, m
}

// fakeAsker drives the handler without a model endpoint. It emits its tokens
// one at a time, so a handler that assembles the answer before writing fails.
type fakeAsker struct {
	tokens    []string
	citations []ask.Citation
	err       error
	gotAud    ask.Audience
	gotLang   ask.Language
	// gotScope is the scope a resumed or re-explained turn was handed, so a
	// test can check the handler carried it over from the stored message
	// rather than starting the turn with none.
	gotScope ask.Scope
	// calls is what the fake "pays for" before it decides how the turn ends,
	// recorded into the meter on the context the way the real clients do.
	calls []usage.Call

	// clarification, when set, makes Run end the turn by asking instead of
	// answering.
	clarification *ask.Clarification

	resumeTokens []string
	resumeErr    error
	// resumedRepo records the repository a repo-grained resume searched, and
	// resumedRepoCall whether that path ran at all — the two are different
	// facts, because the card's "all repositories" entry resumes with an
	// empty repo on purpose.
	resumedRepo     string
	resumedRepos    []string
	resumedRepoCall bool

	reexplainTokens []string
	reexplainErr    error

	// notice, when set, is what Run reports about the turn's scope, and
	// scope is what it hands back for the record.
	notice string
	scope  ask.Scope

	// sources is what the answer claims to have been written from. Empty is
	// the nothing-found answer, which is what the real pipeline returns when
	// it gathered nothing.
	sources []ask.Source

	// gotThread is what the handler read off the thread and handed the
	// pipeline: what earlier turns narrowed to, and what they last answered.
	gotThread ask.Thread
	// reworked says the re-explain of a rework row went through Rework, and
	// reworkInstruction what it was told to do.
	reworked          bool
	reworkInstruction string

	// during runs inside the turn, with the turn's own context, so a test can
	// do something to the thread while it is being answered.
	during func(ctx context.Context)

	// proposal, when set, is what the fake "understood" as a standing
	// instruction and offers the handler through OnProposal before
	// answering; offered says the handler took the offer, and memoryRows is
	// what the handler had put on the context for the turn (nil when the
	// deployment keeps none).
	proposal   *memory.Proposal
	offered    bool
	resolved   memory.Proposal
	memoryRows []memory.Row
	memoryOn   bool

	// silentText, when set, is an answer written by a template: returned as
	// text with no sources and never streamed, the way the pipeline answers
	// nothing-found.
	silentText string
}

func (f *fakeAsker) Run(ctx context.Context, _ string, aud ask.Audience, lang ask.Language, t ask.Thread, ev ask.Events) (ask.Answer, *ask.Clarification, error) {
	f.gotAud = aud
	f.gotLang = lang
	f.gotThread = t
	if f.during != nil {
		f.during(ctx)
	}
	for _, c := range f.calls {
		usage.Record(ctx, c)
	}
	// Announced before the turn can end, the way the real pipeline does: a
	// turn that fails or asks back has still been watched, and the timeline it
	// was watched through is the part worth keeping.
	if ev.OnStatus != nil {
		ev.OnStatus("verstehen")
	}
	if f.err != nil {
		return ask.Answer{}, nil, f.err
	}
	if f.notice != "" && ev.OnNotice != nil {
		ev.OnNotice(f.notice)
	}
	f.memoryOn = memory.From(ctx) != nil
	f.memoryRows = memory.From(ctx).Rows()
	f.offered = false
	if f.proposal != nil && ev.OnProposal != nil {
		resolved, err := ev.OnProposal(*f.proposal)
		if err != nil {
			return ask.Answer{}, nil, err
		}
		f.offered, f.resolved = true, resolved
	}
	if f.clarification != nil {
		return ask.Answer{}, f.clarification, nil
	}
	if f.silentText != "" {
		return ask.Answer{Text: f.silentText, Scope: f.scope}, nil, nil
	}
	var text string
	for _, tok := range f.tokens {
		text += tok
		if ev.OnToken != nil {
			ev.OnToken(tok)
		}
	}
	return ask.Answer{Text: text, Citations: f.citations, Scope: f.scope, Sources: f.sources}, nil, nil
}

// Resume answers from the candidate's own hits — it never searches, which is
// the whole point of a resumed turn.
func (f *fakeAsker) Resume(ctx context.Context, _ string, aud ask.Audience, lang ask.Language,
	_ []retrieve.Hit, gotScope ask.Scope, t ask.Thread, ev ask.Events) (ask.Answer, error) {

	f.gotAud = aud
	f.gotScope = gotScope
	f.gotLang = lang
	f.gotThread = t
	if f.during != nil {
		f.during(ctx)
	}
	for _, c := range f.calls {
		usage.Record(ctx, c)
	}
	if f.resumeErr != nil {
		return ask.Answer{}, f.resumeErr
	}
	var text string
	for _, tok := range f.resumeTokens {
		text += tok
		if ev.OnToken != nil {
			ev.OnToken(tok)
		}
	}
	// A resumed turn always carries the sources it was written from, so the
	// handler has something to persist for a later re-explain — and the scope
	// it answered under, which the real pipeline writes onto every answer.
	return ask.Answer{Text: text, Scope: gotScope, Sources: []ask.Source{{ChunkID: 1, Reason: "hit"}}}, nil
}

// ResumeRepo is the repository card's resume: it searches the chosen
// repository again rather than replaying stored hits, so the fake records
// which repository it was handed.
func (f *fakeAsker) ResumeRepo(ctx context.Context, _ string, _ ask.Understanding, repos []string,
	aud ask.Audience, lang ask.Language, gotScope ask.Scope, t ask.Thread, ev ask.Events) (ask.Answer, error) {

	f.gotAud = aud
	f.gotScope = gotScope
	f.gotLang = lang
	f.gotThread = t
	f.resumedRepos = repos
	f.resumedRepo = ""
	if len(repos) > 0 {
		f.resumedRepo = repos[0]
	}
	f.resumedRepoCall = true
	for _, c := range f.calls {
		usage.Record(ctx, c)
	}
	if f.resumeErr != nil {
		return ask.Answer{}, f.resumeErr
	}
	var text string
	for _, tok := range f.resumeTokens {
		text += tok
		if ev.OnToken != nil {
			ev.OnToken(tok)
		}
	}
	return ask.Answer{Text: text, Scope: gotScope, Sources: []ask.Source{{ChunkID: 1, Reason: "hit"}}}, nil
}

func (f *fakeAsker) Reexplain(ctx context.Context, _ string, aud ask.Audience, lang ask.Language, _ []ask.Source, gotScope ask.Scope, ev ask.Events) (ask.Answer, error) {
	f.gotAud = aud
	f.gotScope = gotScope
	f.gotLang = lang
	f.memoryRows = memory.From(ctx).Rows()
	if f.during != nil {
		f.during(ctx)
	}
	for _, c := range f.calls {
		usage.Record(ctx, c)
	}
	if f.reexplainErr != nil {
		return ask.Answer{}, f.reexplainErr
	}
	var text string
	for _, tok := range f.reexplainTokens {
		text += tok
		if ev.OnToken != nil {
			ev.OnToken(tok)
		}
	}
	return ask.Answer{Text: text, Sources: f.sources}, nil
}

// withAskerAsking makes Run end the turn with a two-candidate clarification.
func withAskerAsking() func(*fakeAsker) {
	return func(f *fakeAsker) {
		c := moduleCard()
		f.clarification = &c
	}
}

func withAskerResuming() func(*fakeAsker) {
	return func(f *fakeAsker) { f.resumeTokens = []string{"The ", "answer."} }
}

// Rework records the antecedent it was handed and answers like a re-explain.
func (f *fakeAsker) Rework(ctx context.Context, instruction string, aud ask.Audience, lang ask.Language,
	t ask.Thread, gotScope ask.Scope, ev ask.Events) (ask.Answer, error) {

	f.reworked = true
	f.reworkInstruction = instruction
	f.gotThread = t
	return f.Reexplain(ctx, instruction, aud, lang, t.Sources, gotScope, ev)
}

func withAskerReexplaining() func(*fakeAsker) {
	return func(f *fakeAsker) { f.reexplainTokens = []string{"The ", "explanation."} }
}

// newTestServer builds a server over a fresh dev-auth store, wired to a
// fakeAsker shaped by opts.
func newTestServer(t *testing.T, opts ...func(*fakeAsker)) *Server {
	t.Helper()
	srv, _, _ := newTestServerWithDB(t, opts...)
	return srv
}

// newTestServerWithStore is newTestServer plus the store, for tests that seed
// data or read back what a turn recorded.
func newTestServerWithStore(t *testing.T, opts ...func(*fakeAsker)) (*Server, *threads.Store) {
	t.Helper()
	srv, st, _ := newTestServerWithDB(t, opts...)
	return srv, st
}

// newTestServerWithDB additionally exposes the raw database, for seeding rows
// (chunks, files, repo_state) no threads.Store method writes.
func newTestServerWithDB(t *testing.T, opts ...func(*fakeAsker)) (*Server, *threads.Store, *sql.DB) {
	t.Helper()
	deps, st, db := testDeps(t)
	f := &fakeAsker{}
	for _, o := range opts {
		o(f)
	}
	deps.Ask = f
	return NewServer(deps), st, db
}

func doSSE(t *testing.T, srv *Server, path, body string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec.Body.String()
}

// doStatus posts body to /api/ask and returns the status alone.
func doStatus(t *testing.T, srv *Server, body string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/ask", strings.NewReader(body))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec.Code
}

// moduleCard is the two-module clarification these tests resume from: each
// entry carries its own hits, which is what makes it a module card rather
// than a repository one.
func moduleCard() ask.Clarification {
	return ask.Clarification{
		Understanding: ask.Understanding{CodeTerms: []string{"auth"}},
		Candidates: []ask.Candidate{
			{Repo: "peeq", Branch: "master", ModuleKey: "oauth", Title: "Via OAuth", Summary: "s1",
				Hits: []retrieve.Hit{{ChunkID: 1, Repo: "peeq", Branch: "master", Path: "a.go"}}},
			{Repo: "peeq", Branch: "master", ModuleKey: "sso", Title: "Via SSO", Summary: "s2",
				Hits: []retrieve.Hit{{ChunkID: 2, Repo: "peeq", Branch: "master", Path: "b.go"}}},
		},
	}
}

// seedClarification seeds a thread, its question and the clarification it
// ended with, owned by testSubject.
func seedClarification(t *testing.T, store *threads.Store) (msgID, clarID int64) {
	t.Helper()
	return seedClarificationOwnedBy(t, store, testSubject)
}

func seedClarificationOwnedBy(t *testing.T, store *threads.Store, subject string) (msgID, clarID int64) {
	t.Helper()
	ctx := context.Background()
	th, err := store.Create(ctx, subject, "how is sign-in done?")
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	msg, err := store.AddQuestion(ctx, th.ID, "ba", "en", "how is sign-in done?", 0)
	if err != nil {
		t.Fatalf("add question: %v", err)
	}
	clarID, err = store.Clarify(ctx, msg.ID, moduleCard())
	if err != nil {
		t.Fatalf("clarify: %v", err)
	}
	return msg.ID, clarID
}

// seedRepoClarification seeds a thread whose card offered REPOSITORIES: two
// of them plus the "all repositories" entry, which carries no repository at
// all. The empty module key is the discriminator the handler reads, so this
// helper differs from seedClarification in exactly the way a stored repository
// card does.
func seedRepoClarification(t *testing.T, store *threads.Store) (msgID int64) {
	t.Helper()
	ctx := context.Background()
	th, err := store.Create(ctx, testSubject, "how are token costs calculated in $?")
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	msg, err := store.AddQuestion(ctx, th.ID, "ba", "en", "how are token costs calculated in $?", 0)
	if err != nil {
		t.Fatalf("add question: %v", err)
	}
	if err := store.SetScope(ctx, msg.ID, ask.Scope{Unknown: []string{"shopfront"}}); err != nil {
		t.Fatalf("set scope: %v", err)
	}
	if _, err := store.Clarify(ctx, msg.ID, ask.Clarification{
		Understanding: ask.Understanding{CodeTerms: []string{"pricing"}},
		Candidates: []ask.Candidate{
			{Repo: "peeq", Branch: "master", Title: "Token cost per turn", Summary: "s1"},
			{Repo: "loom", Branch: "master", Title: "Per-request cost", Summary: "s2"},
			{Title: "All repositories", Summary: "Answer across every indexed repository."},
		},
		Scope: ask.Scope{Unknown: []string{"shopfront"}},
	}); err != nil {
		t.Fatalf("clarify: %v", err)
	}
	return msg.ID
}

// threadOf resolves the thread a clarifying message belongs to, the same way
// the handler does: through the subject-scoped Clarification read.
func threadOf(t *testing.T, store *threads.Store, msgID int64) int64 {
	t.Helper()
	clar, err := store.Clarification(context.Background(), testSubject, msgID)
	if err != nil {
		t.Fatalf("clarification: %v", err)
	}
	if clar == nil {
		t.Fatalf("no clarification for message %d", msgID)
	}
	return clar.ThreadID
}

// seedAnsweredMessageWithSources seeds a finished turn whose answer has real,
// joinable sources — a repo, a file and a chunk row, not just a bare chunk id.
func seedAnsweredMessageWithSources(t *testing.T, store *threads.Store, db *sql.DB) int64 {
	t.Helper()
	_, m := answerTurn(t, store, testSubject, "frage", "antwort",
		withSources(ask.Source{ChunkID: seedChunk(t, db), Reason: "hit"}))
	return m.ID
}

// seedAnsweredMessageWithOneVanishedSource seeds a finished turn whose answer
// was written from two chunks, then simulates a re-index removing one of
// them — standing in for the common case: a re-index removes SOME of the
// evidence, not all of it.
func seedAnsweredMessageWithOneVanishedSource(t *testing.T, store *threads.Store, db *sql.DB) int64 {
	t.Helper()
	chunkA := seedChunk(t, db)
	chunkB := seedChunkAt(t, db, "b.go")
	_, m := answerTurn(t, store, testSubject, "frage", "antwort", withSources(
		ask.Source{ChunkID: chunkA, Reason: "hit"},
		ask.Source{ChunkID: chunkB, Reason: "hit"},
	))
	if _, err := db.Exec(`DELETE FROM chunks WHERE id = ?`, chunkB); err != nil {
		t.Fatalf("delete chunk: %v", err)
	}
	return m.ID
}

// seedChunkAt is seedChunk for a second file in the same repo, so a message
// can have two sources.
func seedChunkAt(t *testing.T, db *sql.DB, path string) int64 {
	t.Helper()
	res, err := db.Exec(`INSERT INTO files (repo, path, sha) VALUES ('peeq', ?, 'def')`, path)
	if err != nil {
		t.Fatalf("seed file: %v", err)
	}
	fileID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("seed file: %v", err)
	}
	res, err = db.Exec(`
		INSERT INTO chunks (file_id, ordinal, start_line, end_line, symbol, raw_text, content_hash)
		VALUES (?, 0, 1, 5, '', 'package b', 'hash2')`, fileID)
	if err != nil {
		t.Fatalf("seed chunk: %v", err)
	}
	chunkID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("seed chunk: %v", err)
	}
	return chunkID
}

func seedChunk(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO repo_state (name, clone_url) VALUES ('peeq', 'https://example.invalid/peeq.git')`); err != nil {
		t.Fatalf("seed repo: %v", err)
	}
	res, err := db.Exec(`INSERT INTO files (repo, path, sha) VALUES ('peeq', 'a.go', 'abc')`)
	if err != nil {
		t.Fatalf("seed file: %v", err)
	}
	fileID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("seed file: %v", err)
	}
	res, err = db.Exec(`
		INSERT INTO chunks (file_id, ordinal, start_line, end_line, symbol, raw_text, content_hash)
		VALUES (?, 0, 1, 5, '', 'package a', 'hash1')`, fileID)
	if err != nil {
		t.Fatalf("seed chunk: %v", err)
	}
	chunkID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("seed chunk: %v", err)
	}
	return chunkID
}

// askDeps is testDeps with the asker wired in.
func askDeps(t *testing.T, a Asker) (Deps, *threads.Store) {
	t.Helper()
	deps, st, _ := testDeps(t)
	deps.Ask = a
	return deps, st
}

func postAsk(t *testing.T, deps Deps, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/ask", strings.NewReader(body))
	rec := httptest.NewRecorder()
	NewServer(deps).ServeHTTP(rec, req)
	return rec
}

// events splits an SSE body into "event: name" / "data: payload" pairs.
func events(body string) [][2]string {
	var out [][2]string
	for _, block := range strings.Split(body, "\n\n") {
		var name, data string
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				data = strings.TrimPrefix(line, "data: ")
			}
		}
		if name != "" {
			out = append(out, [2]string{name, data})
		}
	}
	return out
}

func names(evs [][2]string) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e[0]
	}
	return out
}

func TestAsk_streamsThreadStatusTokensAndCitations(t *testing.T) {
	// Given
	deps, _ := askDeps(t, &fakeAsker{
		tokens:    []string{"The ", "shipping ", "runs [1]."},
		citations: []ask.Citation{{Marker: 1, Repo: "peeq", Branch: "master", Path: "a.go"}},
	})

	// When
	rec := postAsk(t, deps, `{"question":"How does shipping work?","audience":"ba"}`)

	// Then
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body.String())
	}
	got := names(events(rec.Body.String()))
	for _, want := range []string{"thread", "status", "token", "citations", "done"} {
		var found bool
		for _, g := range got {
			if g == want {
				found = true
			}
		}
		if !found {
			t.Errorf("no %q event; got %v", want, got)
		}
	}
	// Three separate token events. One event carrying the whole answer would
	// mean the reader waits for the last word before seeing the first.
	var tokens int
	for _, e := range events(rec.Body.String()) {
		if e[0] == "token" {
			tokens++
		}
	}
	if tokens != 3 {
		t.Errorf("token events = %d, want one per token", tokens)
	}
	// The thread event comes first: the UI needs the id before anything else,
	// so a reload mid-answer still finds the conversation.
	if got[0] != "thread" {
		t.Errorf("first event = %q, want thread", got[0])
	}
}

func TestAsk_theModelsTitleIsSentAndTheThreadStopsBeingPending(t *testing.T) {
	// The title is written in the background and nothing can push it, so
	// without this event the header holds "New question" until the list is
	// fetched again. The turn also has to settle the row: the header shows a
	// title only once the row says it is holding one.
	deps, st := askDeps(t, &fakeAsker{tokens: []string{"It runs through a job."}})
	deps.Titler = func(context.Context, string, ask.Language) string { return "Shipping, end to end" }

	rec := postAsk(t, deps, `{"question":"How does shipping work?","audience":"ba"}`)

	var title string
	for _, e := range events(rec.Body.String()) {
		if e[0] == "title" {
			title = e[1]
		}
	}
	if !strings.Contains(title, "Shipping, end to end") {
		t.Errorf("title event = %q, want the model's title", title)
	}
	list, _ := st.List(context.Background(), "dev-user")
	if len(list) != 1 || list[0].Title != "Shipping, end to end" {
		t.Fatalf("threads = %+v, want the model's title stored", list)
	}
	if list[0].TitlePending {
		t.Error("the title landed; the row must stop reading as pending")
	}
}

func TestAsk_persistsTheAnswerAndItsCitations(t *testing.T) {
	deps, st := askDeps(t, &fakeAsker{
		tokens:    []string{"That is how it works [1]."},
		citations: []ask.Citation{{Marker: 1, Repo: "peeq", Branch: "master", Path: "a.go", StartLine: 2, EndLine: 9}},
	})

	postAsk(t, deps, `{"question":"How?","audience":"ba"}`)

	list, err := st.List(context.Background(), "dev-user")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("threads = %+v, want one", list)
	}
	msgs, err := st.Messages(context.Background(), "dev-user", list[0].ID)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(msgs) != 1 || msgs[0].Answer != "That is how it works [1]." {
		t.Fatalf("messages = %+v", msgs)
	}
	if len(msgs[0].Citations) != 1 {
		t.Errorf("citations = %+v, want the evidence stored with the answer", msgs[0].Citations)
	}
}

func TestAsk_aFailedTurnKeepsItsQuestionAndSaysNothingSecret(t *testing.T) {
	// The pipeline error may quote an upstream body. The browser gets a plain
	// message; the record gets the question and the failure.
	deps, st := askDeps(t, &fakeAsker{err: errors.New("upstream said: Bearer sk-secret")})

	rec := postAsk(t, deps, `{"question":"How?","audience":"ba"}`)

	body := rec.Body.String()
	if !strings.Contains(body, "event: error") {
		t.Fatalf("no error event: %s", body)
	}
	if strings.Contains(body, "sk-secret") {
		t.Errorf("the upstream error reached the browser: %s", body)
	}
	list, _ := st.List(context.Background(), "dev-user")
	msgs, _ := st.Messages(context.Background(), "dev-user", list[0].ID)
	if len(msgs) != 1 || msgs[0].Question != "How?" {
		t.Errorf("messages = %+v, want the failed turn kept with its question", msgs)
	}
}

func TestAsk_aTurnStoppedByTheTokenCeilingSaysSoAndStillReportsWhatItPaidFor(t *testing.T) {
	// Given a pipeline whose next call the ceiling refused, after two paid ones
	paid := []usage.Call{
		{Step: "understand", Model: "mimo-v2.6-flash", Prompt: 200000, Completion: 100},
		{Step: "rerank", Model: "mimo-v2.6-flash", Prompt: 60000, Completion: 50},
	}
	deps, st := askDeps(t, &fakeAsker{
		calls: paid,
		err:   fmt.Errorf("answer: %w: 260150 of 250000 tokens", llm.ErrTurnBudget),
	})

	// When
	rec := postAsk(t, deps, `{"question":"How?","audience":"ba"}`)

	// Then: the stream says the ceiling's line, never the generic one or the figures
	body := rec.Body.String()
	if !strings.Contains(body, "event: error") || !strings.Contains(body, turnOverBudget) {
		t.Fatalf("stream did not say the ceiling stopped the turn: %s", body)
	}
	if strings.Contains(body, turnFailed) || strings.Contains(body, "of 250000 tokens") {
		t.Errorf("stream carried the generic line or the raw error: %s", body)
	}
	// And the record says the same, with the calls the turn paid for
	list, _ := st.List(context.Background(), "dev-user")
	msgs, _ := st.Messages(context.Background(), "dev-user", list[0].ID)
	if len(msgs) != 1 || msgs[0].Error != turnOverBudget {
		t.Fatalf("messages = %+v, want the turn recorded with the ceiling's line", msgs)
	}
	if u := usageEvent(t, body); u.Total != 260150 {
		t.Errorf("usage total = %d, want 260150", u.Total)
	}
}

// TestAsk_aFollowUpInheritsWhatTheThreadNarrowedTo: the funnel, from the door
// the browser knocks on. The second turn sends nothing but a question and a
// thread id; the repository has to come off the record.
func TestAsk_aFollowUpInheritsWhatTheThreadNarrowedTo(t *testing.T) {
	// Given a thread whose first turn answered out of rongo.
	a := &fakeAsker{tokens: []string{"x"}, scope: ask.Scope{Known: []string{"rongo"}}}
	deps, _ := askDeps(t, a)
	postAsk(t, deps, `{"question":"How does rongo cite sources?","audience":"ba"}`)

	threads, err := deps.Threads.List(context.Background(), testSubject)
	if err != nil || len(threads) != 1 {
		t.Fatalf("list threads: %v (%d)", err, len(threads))
	}

	// When a follow-up names no repository at all.
	a.gotThread.Pin = nil
	postAsk(t, deps, fmt.Sprintf(`{"question":"Kannst du das in einem Diagramm aufzeigen?","audience":"ba","thread_id":%q}`, threads[0].PublicID))

	// Then the pipeline is told which repository the thread is about, which is
	// what keeps the repository card from asking it again — and what the
	// thread last answered, which is what "das" points at.
	if len(a.gotThread.Pin) != 1 || a.gotThread.Pin[0] != "rongo" {
		t.Errorf("pin = %v, want the repository the thread already narrowed to", a.gotThread.Pin)
	}
	if a.gotThread.Question != "How does rongo cite sources?" {
		t.Errorf("question = %q, want the one the thread last asked", a.gotThread.Question)
	}
	if a.gotThread.Answer != "x" {
		t.Errorf("answer = %q, want the one it got", a.gotThread.Answer)
	}
}

func TestAsk_anotherUsersThreadIsRefused(t *testing.T) {
	// The thread id comes from the browser. Continuing someone else's
	// conversation must not be a matter of guessing a number.
	deps, st := askDeps(t, &fakeAsker{tokens: []string{"x"}})
	other, err := st.Create(context.Background(), otherSubject, "Someone else's question?")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	rec := postAsk(t, deps, fmt.Sprintf(`{"question":"How?","audience":"ba","thread_id":%q}`, other.PublicID))

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestAsk_anEmptyQuestionIsRejectedBeforeAnythingIsRecorded(t *testing.T) {
	deps, st := askDeps(t, &fakeAsker{tokens: []string{"x"}})

	rec := postAsk(t, deps, `{"question":"   ","audience":"ba"}`)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	list, _ := st.List(context.Background(), "dev-user")
	if len(list) != 0 {
		t.Errorf("threads = %+v, want none created for an empty question", list)
	}
}

// gateCalls is what a turn pays for before it decides how to end: the
// understanding gate and the query embedding.
// gateCalls is what a fake turn paid for: one priced call, as llmwire
// prices them on the way in, and one the wire had no rate for.
var gateCalls = []usage.Call{
	{Step: "understand", Model: "mimo-v2.6-flash", Prompt: 100, Completion: 20, CostNanoUSD: usage.Nano(140_000)},
	{Step: "embed", Model: "text-embedding-3-small", Prompt: 12},
}

// usageEvent finds the usage event in an SSE body and decodes it.
func usageEvent(t *testing.T, body string) usage.Report {
	t.Helper()
	for _, e := range events(body) {
		if e[0] == "usage" {
			var r usage.Report
			if err := json.Unmarshal([]byte(e[1]), &r); err != nil {
				t.Fatalf("usage event %q: %v", e[1], err)
			}
			return r
		}
	}
	t.Fatalf("no usage event in:\n%s", body)
	return usage.Report{}
}

func TestAsk_theUsageEventCarriesEveryCallOfTheTurnAndTheCallsAreStored(t *testing.T) {
	// Given
	srv, st := newTestServerWithStore(t, func(f *fakeAsker) {
		f.tokens = []string{"The ", "answer."}
		f.calls = gateCalls
	})

	// When
	body := doSSE(t, srv, "/api/ask", `{"question":"how?"}`)

	// Then: the event sums the calls; total_tokens keeps its old name.
	got := usageEvent(t, body)
	if len(got.Calls) != 2 || got.Calls[0].Step != "understand" || got.Calls[1].Step != "embed" {
		t.Errorf("calls = %+v, want the two gate calls in order", got.Calls)
	}
	if got.Prompt != 112 || got.Completion != 20 || got.Total != 132 {
		t.Errorf("totals = %d/%d/%d, want 112/20/132", got.Prompt, got.Completion, got.Total)
	}
	// The one priced call is the turn's cost; the unpriced one adds nothing.
	if got.CostUSD == nil || *got.CostUSD < 0.00014-1e-12 || *got.CostUSD > 0.00014+1e-12 {
		t.Errorf("cost = %v, want 0.00014 from the one priced call", got.CostUSD)
	}
	// And the record holds them, so a reload and the thread total see them.
	msgs, err := st.Messages(context.Background(), testSubject, threadRowOf(t, st, body))
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(msgs) != 1 || len(msgs[0].Calls) != 2 {
		t.Fatalf("stored calls = %+v, want 2", msgs)
	}
}

// threadIDOf reads the thread id off the first event of an SSE body.
// threadRowOf is threadIDOf followed by the lookup the handlers do: the stream
// says which ADDRESS the turn landed in, and a store call needs the row.
func threadRowOf(t *testing.T, st *threads.Store, body string) int64 {
	t.Helper()
	id, ok, err := st.Resolve(context.Background(), threadIDOf(t, body))
	if err != nil || !ok {
		t.Fatalf("resolve thread: %v (found %v)", err, ok)
	}
	return id
}

func threadIDOf(t *testing.T, body string) string {
	t.Helper()
	for _, e := range events(body) {
		if e[0] == "thread" {
			var p struct {
				ThreadID string `json:"thread_id"`
			}
			if err := json.Unmarshal([]byte(e[1]), &p); err != nil {
				t.Fatalf("thread event: %v", err)
			}
			return p.ThreadID
		}
	}
	t.Fatalf("no thread event in:\n%s", body)
	return ""
}

func TestAskStreamsAClarificationAndEndsTheTurn(t *testing.T) {
	// Given a pipeline that asks
	srv := newTestServer(t, withAskerAsking())

	// When
	body := doSSE(t, srv, "/api/ask", `{"question":"how is sign-in done?"}`)

	// Then
	if !strings.Contains(body, "event: clarification") {
		t.Fatalf("no clarification event in:\n%s", body)
	}
	if strings.Contains(body, "event: token") {
		t.Error("a turn that asks streams no answer")
	}
	if !strings.Contains(body, "event: done") {
		t.Error("the turn must end, or the browser waits forever")
	}
}

// finishGate fails the finish while fail is set, and records the card link
// each finish was handed.
type finishGate struct {
	*threads.Store
	fail    bool
	choices []*threads.Choice
}

func (g *finishGate) FinishWithSources(ctx context.Context, id int64, answer string, cites []ask.Citation, sources []ask.Source, choice *threads.Choice) error {
	g.choices = append(g.choices, choice)
	if g.fail {
		return errors.New("database is locked")
	}
	return g.Store.FinishWithSources(ctx, id, answer, cites, sources, choice)
}

// TestResume_linkChoiceFailureDoesNotLeaveTheCardAnswerable: the link is what
// closes a card, and it lands in the answer's own write. A finish that does
// not commit leaves neither an answer nor a link — the card open for a retry —
// and one that commits has closed it, so no click can put a second answer
// under one card.
func TestResume_linkChoiceFailureDoesNotLeaveTheCardAnswerable(t *testing.T) {
	srv, st := newTestServerWithStore(t, withAskerResuming())
	gate := &finishGate{Store: st, fail: true}
	srv.deps.Threads = gate
	msgID, clarID := seedClarification(t, st)
	req := fmt.Sprintf(`{"question":"how is sign-in done?","clarification_message_id":%d,"choice":1}`, msgID)

	body := doSSE(t, srv, "/api/ask", req)

	if !strings.Contains(body, "event: error") || strings.Contains(body, "event: done") {
		t.Fatalf("want the turn failed, got:\n%s", body)
	}
	if len(gate.choices) != 1 || gate.choices[0] == nil ||
		gate.choices[0].ClarificationID != clarID || gate.choices[0].Idx != 1 || gate.choices[0].Subject != testSubject {
		t.Fatalf("choices = %+v, want the card link handed to the finish", gate.choices)
	}
	if c, _ := st.Clarification(context.Background(), testSubject, msgID); c == nil || c.Answered {
		t.Fatalf("card = %+v, want it open after a finish that did not land", c)
	}

	gate.fail = false
	body = doSSE(t, srv, "/api/ask", req)
	if !strings.Contains(body, "event: done") {
		t.Fatalf("the retry did not answer:\n%s", body)
	}
	if c, _ := st.Clarification(context.Background(), testSubject, msgID); c == nil || !c.Answered {
		t.Fatalf("card = %+v, want it closed by the answer", c)
	}
	if code := doStatus(t, srv, req); code != http.StatusConflict {
		t.Errorf("third choice status = %d, want 409 — the card is answered", code)
	}
}

func TestAskWithAChoiceResumesWithoutSearching(t *testing.T) {
	// Given a stored clarification
	srv, store := newTestServerWithStore(t, withAskerResuming())
	msgID, clarID := seedClarification(t, store)

	// When the reader picks the second candidate
	body := doSSE(t, srv, "/api/ask",
		fmt.Sprintf(`{"question":"how is sign-in done?","clarification_message_id":%d,"choice":1}`, msgID))

	// Then
	if !strings.Contains(body, "event: token") {
		t.Fatalf("a chosen candidate must produce an answer:\n%s", body)
	}
	// and the new turn records where it came from
	msgs, err := store.Messages(context.Background(), testSubject, threadOf(t, store, msgID))
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	last := msgs[len(msgs)-1]
	if last.FromCandidateIdx != 1 {
		t.Errorf("new turn records candidate %d, want 1", last.FromCandidateIdx)
	}
	_ = clarID
}

// TestChoosingARepositorySearchesItAgainRatherThanReplayingHits: a repository
// card stores no hits worth replaying — it grouped one fused list, and the
// runner-up repository's share of it is not an answer. The handler tells the
// two card shapes apart by the stored module key, so cards written before this
// existed still resume from their hits.
func TestChoosingARepositorySearchesItAgainRatherThanReplayingHits(t *testing.T) {
	var asker *fakeAsker
	srv, store := newTestServerWithStore(t, withAskerResuming(), func(f *fakeAsker) { asker = f })
	msgID := seedRepoClarification(t, store)

	body := doSSE(t, srv, "/api/ask",
		fmt.Sprintf(`{"question":"how are token costs calculated in $?","clarification_message_id":%d,"choice":1}`, msgID))

	if !strings.Contains(body, "event: token") {
		t.Fatalf("a chosen repository must produce an answer:\n%s", body)
	}
	if !asker.resumedRepoCall {
		t.Fatal("a repository choice must take the searching resume, not the stored-hits one")
	}
	if asker.resumedRepo != "loom" {
		t.Errorf("searched %q, want the repository that was chosen", asker.resumedRepo)
	}
	// The choice IS the scope now, and the repository the question named that
	// the index does not carry is still said out loud.
	if len(asker.gotScope.Known) != 1 || asker.gotScope.Known[0] != "loom" {
		t.Errorf("scope.Known = %v, want only the chosen repository", asker.gotScope.Known)
	}
	if len(asker.gotScope.Unknown) != 1 || asker.gotScope.Unknown[0] != "shopfront" {
		t.Errorf("scope.Unknown = %v, want the stored notice carried over", asker.gotScope.Unknown)
	}
	if asker.gotScope.All {
		t.Error("choosing one repository is not asking for all of them")
	}
}

// TestChoosingAllRepositoriesAnswersAcrossTheCorpusAndRecordsThat is the
// card's last entry: today's behaviour, one click instead of retyping the
// question — and recorded, so a later re-explain answers under the same
// permission rather than being asked which repository was meant.
func TestChoosingAllRepositoriesAnswersAcrossTheCorpusAndRecordsThat(t *testing.T) {
	var asker *fakeAsker
	srv, store := newTestServerWithStore(t, withAskerResuming(), func(f *fakeAsker) { asker = f })
	msgID := seedRepoClarification(t, store)

	doSSE(t, srv, "/api/ask",
		fmt.Sprintf(`{"question":"how are token costs calculated in $?","clarification_message_id":%d,"choice":2}`, msgID))

	if !asker.resumedRepoCall {
		t.Fatal("the all-repositories entry is a repository choice too")
	}
	if asker.resumedRepo != "" {
		t.Errorf("searched %q, want the whole corpus", asker.resumedRepo)
	}
	if !asker.gotScope.All {
		t.Error("the turn must know it was allowed to answer across every repository")
	}
	if len(asker.gotScope.Known) != 0 {
		t.Errorf("scope.Known = %v, want none — every repository is not a list of them", asker.gotScope.Known)
	}

	msgs, err := store.Messages(context.Background(), testSubject, threadOf(t, store, msgID))
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	if last := msgs[len(msgs)-1]; !last.Scope.All {
		t.Errorf("stored scope = %+v, want the permission in the record", last.Scope)
	}
}

// TestAClarificationBeingAnsweredRefusesASecondChoice is the double-click.
// The answer closes the card, and until it lands the card looks open — so
// a second choice arriving mid-turn used to pass the "already answered"
// check, run a second full resume and link both rows to the card.
func TestAClarificationBeingAnsweredRefusesASecondChoice(t *testing.T) {
	srv, store := newTestServerWithStore(t, withAskerResuming())
	msgID, _ := seedClarification(t, store)
	threadID := threadOf(t, store, msgID)
	asker := srv.deps.Ask.(*fakeAsker)
	var second int
	asker.during = func(context.Context) {
		asker.during = nil
		second = doStatus(t, srv,
			fmt.Sprintf(`{"question":"how is sign-in done?","clarification_message_id":%d,"choice":0}`, msgID))
	}

	// When the same card is chosen again while the first choice is answering
	body := doSSE(t, srv, "/api/ask",
		fmt.Sprintf(`{"question":"how is sign-in done?","clarification_message_id":%d,"choice":1}`, msgID))

	// Then the first answers, the second is refused, and only one row links to the card
	if !strings.Contains(body, "event: token") {
		t.Fatalf("the first choice must answer:\n%s", body)
	}
	if second != http.StatusConflict {
		t.Errorf("second choice mid-turn: status %d, want 409", second)
	}
	msgs, err := store.Messages(context.Background(), testSubject, threadID)
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	var linked int
	for _, m := range msgs {
		if m.FromClarificationID != 0 {
			linked++
		}
	}
	if linked != 1 {
		t.Errorf("%d rows link to the card, want 1", linked)
	}
}

func TestAClarificationOfSomeoneElsesThreadIsRefused(t *testing.T) {
	// The id comes from the browser. Whether it exists is not something to
	// confirm to someone who does not own it.
	srv, store := newTestServerWithStore(t, withAskerResuming())
	msgID, _ := seedClarificationOwnedBy(t, store, "someone-else")

	code := doStatus(t, srv,
		fmt.Sprintf(`{"question":"frage","clarification_message_id":%d,"choice":0}`, msgID))
	if code != http.StatusForbidden {
		t.Errorf("status %d, want 403", code)
	}
}

func TestReexplainAddsANewTurnAndLeavesThePreviousAnswerUntouched(t *testing.T) {
	// Given a finished turn with sources
	srv, store, db := newTestServerWithDB(t, withAskerReexplaining())
	msgID := seedAnsweredMessageWithSources(t, store, db)
	orig, found, err := store.Message(context.Background(), testSubject, msgID)
	if err != nil || !found {
		t.Fatalf("Message: found=%v err=%v", found, err)
	}

	// When re-explaining for the dev audience
	body := doSSE(t, srv, fmt.Sprintf("/api/messages/%d/reexplain", msgID), `{"audience":"dev"}`)
	if !strings.Contains(body, "event: token") {
		t.Fatalf("want a streamed answer:\n%s", body)
	}

	// Then the thread has one more message
	msgs, err := store.Messages(context.Background(), testSubject, orig.ThreadID)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("messages = %+v, want the original turn plus the re-explained one", msgs)
	}

	// and the previous answer is untouched
	if msgs[0].ID != orig.ID || msgs[0].Answer != orig.Answer || msgs[0].Audience != orig.Audience {
		t.Errorf("previous turn = %+v, want it unchanged from %+v", msgs[0], orig)
	}

	// and the new turn carries the requested audience, its own sources and
	// never resumed a clarification
	last := msgs[len(msgs)-1]
	if last.ID == orig.ID {
		t.Fatal("re-explain must create a new message, not rewrite the old one")
	}
	if last.Audience != "dev" {
		t.Errorf("new turn audience = %q, want dev", last.Audience)
	}
	if last.FromCandidateIdx != -1 {
		t.Errorf("new turn FromCandidateIdx = %d, want -1 — it did not resume a clarification", last.FromCandidateIdx)
	}
	newSources, _, err := store.Sources(context.Background(), testSubject, last.ID)
	if err != nil {
		t.Fatalf("Sources: %v", err)
	}
	if len(newSources) == 0 {
		t.Error("the new turn must have its own sources, so it can itself be re-explained later")
	}
}

func TestReexplainSaysSoWhenOnlyPartOfTheBasisIsGone(t *testing.T) {
	// A re-index usually removes SOME chunks, not all of them. Answering from
	// the survivors would be the same question answered from different code
	// than the reader was shown — a silent substitution, exactly what the
	// invariants forbid.
	srv, store, db := newTestServerWithDB(t, withAskerReexplaining())
	msgID := seedAnsweredMessageWithOneVanishedSource(t, store, db)

	body := doSSE(t, srv, fmt.Sprintf("/api/messages/%d/reexplain", msgID), `{"audience":"dev"}`)
	if !strings.Contains(body, "event: error") {
		t.Errorf("a partially vanished basis is an error, never an answer from the surviving source:\n%s", body)
	}
	if !strings.Contains(body, basisGone) {
		t.Errorf("want the basisGone message, not the generic turnFailed one:\n%s", body)
	}
	if strings.Contains(body, "event: token") {
		t.Errorf("a partially vanished basis must not stream an answer:\n%s", body)
	}
}

// seedTooBroad seeds a turn that ended by asking for a narrower question:
// five repositories, no written titles, and no "all repositories" entry —
// answering across all of them is the thing this panel exists to refuse.
func seedTooBroad(t *testing.T, store *threads.Store) (msgID int64) {
	t.Helper()
	ctx := context.Background()
	th, err := store.Create(ctx, testSubject, "how is retry done?")
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	msg, err := store.AddQuestion(ctx, th.ID, "ba", "en", "how is retry done?", 0)
	if err != nil {
		t.Fatalf("add question: %v", err)
	}
	if _, err := store.Clarify(ctx, msg.ID, ask.Clarification{
		TooBroad:      true,
		Understanding: ask.Understanding{CodeTerms: []string{"retry"}},
		Candidates: []ask.Candidate{
			{Repo: "peeq", Branch: "master"},
			{Repo: "loom", Branch: "main"},
			{Repo: "ledger", Branch: "main"},
			{Repo: "gateway", Branch: "main"},
			{Repo: "ingest", Branch: "main"},
		},
	}); err != nil {
		t.Fatalf("clarify: %v", err)
	}
	return msg.ID
}

func TestAsk_theTooBroadPanelSaysSoOnTheWire(t *testing.T) {
	// The browser cannot tell the two apart from the rows alone: a repository
	// card's rows carry a repo and no module key, and so do these.
	srv := newTestServer(t, func(f *fakeAsker) {
		f.clarification = &ask.Clarification{
			TooBroad:      true,
			Understanding: ask.Understanding{CodeTerms: []string{"retry"}},
			Candidates: []ask.Candidate{
				{Repo: "peeq", Branch: "master"},
				{Repo: "loom", Branch: "main"},
			},
		}
	})

	body := doSSE(t, srv, "/api/ask", `{"question":"how is retry done?","audience":"ba"}`)

	if !strings.Contains(body, "event: clarification") {
		t.Fatalf("the turn did not ask:\n%s", body)
	}
	if !strings.Contains(body, `"too_broad":true`) {
		t.Errorf("the clarification event must say the panel is not a card:\n%s", body)
	}
}

// TestAsk_narrowingToTwoProjectsSharingALibrarySearchesItOnce: a library is a
// member of every product using it, so two picked products name it twice. The
// repeat reached ResumeRepo, the resolver folded it, the counts disagreed and
// the turn failed as "no longer in the index" — on every retry.
func TestAsk_narrowingToTwoProjectsSharingALibrarySearchesItOnce(t *testing.T) {
	srv, st := newTestServerWithStore(t, withAskerResuming())
	asker := srv.deps.Ask.(*fakeAsker)
	ctx := context.Background()
	th, err := st.Create(ctx, testSubject, "how is retry done?")
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	msg, err := st.AddQuestion(ctx, th.ID, "ba", "en", "how is retry done?", 0)
	if err != nil {
		t.Fatalf("add question: %v", err)
	}
	if _, err := st.Clarify(ctx, msg.ID, ask.Clarification{
		TooBroad:      true,
		Understanding: ask.Understanding{CodeTerms: []string{"retry"}},
		Candidates: []ask.Candidate{
			{Repo: "shop", Members: []string{"shop-backend", "shop-ui", "commons"}},
			{Repo: "claims", Members: []string{"claims-service", "commons"}},
			{Repo: "peeq", Branch: "master"},
		},
	}); err != nil {
		t.Fatalf("clarify: %v", err)
	}

	body := doSSE(t, srv, "/api/ask",
		fmt.Sprintf(`{"question":"how is retry done?","audience":"ba","clarification_message_id":%d,"repos":["shop","claims"]}`, msg.ID))

	if !strings.Contains(body, "event: done") {
		t.Fatalf("the resumed turn did not finish:\n%s", body)
	}
	want := []string{"shop-backend", "shop-ui", "commons", "claims-service"}
	if fmt.Sprint(asker.resumedRepos) != fmt.Sprint(want) {
		t.Errorf("resumed over %v, want %v — the shared library once", asker.resumedRepos, want)
	}
	if fmt.Sprint(asker.gotScope.Known) != fmt.Sprint(want) {
		t.Errorf("scope.Known = %v, want %v", asker.gotScope.Known, want)
	}
}

func TestAsk_aNarrowingIsRefusedBeyondWhatWasOffered(t *testing.T) {
	// The cap and the membership check are product rules, not conveniences of
	// the page: a browser that sends its own list must not widen a turn past
	// what the panel put in front of the reader.
	cases := []struct {
		name string
		body string
	}{
		{"a repository the panel never offered", `"repos":["peeq","shopfront"]`},
		{"more repositories than a comparison can carry", `"repos":["peeq","loom","ledger","gateway"]`},
		{"the same repository over and over to get past the cap", `"repos":["peeq","peeq","peeq","peeq"]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, st := newTestServerWithStore(t, withAskerResuming())
			asker := srv.deps.Ask.(*fakeAsker)
			msgID := seedTooBroad(t, st)

			req := fmt.Sprintf(`{"question":"how is retry done?","audience":"ba","clarification_message_id":%d,%s}`, msgID, tc.body)

			if tc.name == "the same repository over and over to get past the cap" {
				// Deduplicated to one, which is inside the cap and a perfectly
				// ordinary narrowing.
				doSSE(t, srv, "/api/ask", req)
				if len(asker.resumedRepos) != 1 || asker.resumedRepos[0] != "peeq" {
					t.Errorf("resumed over %v, want the repeat folded into one", asker.resumedRepos)
				}
				return
			}
			if code := doStatus(t, srv, req); code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", code)
			}
			if asker.resumedRepoCall {
				t.Error("a refused narrowing must not reach the pipeline")
			}
		})
	}
}

func TestAsk_theTooBroadPanelIsNotResumableAsACard(t *testing.T) {
	// Without repos the request falls through to Choice, which defaults to 0 —
	// and the panel always has a row 0. That would answer from the
	// highest-scoring repository the reader never picked, and record it as a
	// choice they never made.
	srv, st := newTestServerWithStore(t, withAskerResuming())
	asker := srv.deps.Ask.(*fakeAsker)
	msgID := seedTooBroad(t, st)

	code := doStatus(t, srv,
		fmt.Sprintf(`{"question":"how is retry done?","audience":"ba","clarification_message_id":%d}`, msgID))

	if code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", code)
	}
	if asker.resumedRepoCall {
		t.Error("a panel with nothing picked must not reach the pipeline")
	}
}

// TestChoosingAProjectSearchesTheMembersTheCardOffered: a card entry is a
// project, and what it searches is the member list stored WITH it. A fresh
// lookup would widen the answer whenever a repository joined the project
// between the card being drawn and the reader choosing it, which is the one
// thing a thread must never do.
func TestChoosingAProjectSearchesTheMembersTheCardOffered(t *testing.T) {
	var asker *fakeAsker
	srv, store := newTestServerWithStore(t, withAskerResuming(), func(f *fakeAsker) { asker = f })

	ctx := context.Background()
	th, err := store.Create(ctx, testSubject, "how does checkout work in $?")
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	msg, err := store.AddQuestion(ctx, th.ID, "ba", "en", "how does checkout work in $?", 0)
	if err != nil {
		t.Fatalf("add question: %v", err)
	}
	if _, err := store.Clarify(ctx, msg.ID, ask.Clarification{
		Understanding: ask.Understanding{CodeTerms: []string{"checkout"}},
		Candidates: []ask.Candidate{
			{Repo: "peeq", Branch: "master", Title: "Token cost per turn", Summary: "s1"},
			{Repo: "shop", Title: "Checkout", Summary: "s2", Members: []string{"shop-backend", "shop-ui"}},
		},
	}); err != nil {
		t.Fatalf("clarify: %v", err)
	}

	body := doSSE(t, srv, "/api/ask",
		fmt.Sprintf(`{"question":"how does checkout work in $?","clarification_message_id":%d,"choice":1}`, msg.ID))

	if !strings.Contains(body, "event: token") {
		t.Fatalf("a chosen project must produce an answer:\n%s", body)
	}
	if len(asker.resumedRepos) != 2 || asker.resumedRepos[0] != "shop-backend" || asker.resumedRepos[1] != "shop-ui" {
		t.Errorf("resumed over %v, want the two repositories the card offered", asker.resumedRepos)
	}
	// The pin is repository names throughout, so the thread's ceiling is the
	// stored members and not the project name, which no f.repo ever equals.
	if len(asker.gotScope.Known) != 2 || asker.gotScope.Known[0] != "shop-backend" {
		t.Errorf("scope.Known = %v, want the stored members", asker.gotScope.Known)
	}
}

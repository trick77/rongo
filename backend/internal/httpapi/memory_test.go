package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/trick77/rongo/internal/ask"
	"github.com/trick77/rongo/internal/memory"
	"github.com/trick77/rongo/internal/threads"
)

// memoryServer is a dev-auth server over a real thread store and a real
// memory store, with the fake asker the test configures.
func memoryServer(t *testing.T, f *fakeAsker) (*Server, *threads.Store, *memory.Store, *sql.DB) {
	t.Helper()
	deps, st, db := testDeps(t)
	ms := memory.NewStore(db)
	deps.Ask, deps.Memory = f, ms
	return NewServer(deps), st, ms, db
}

// flowchartProposal is a rule a turn offers, said alone.
func flowchartProposal() *memory.Proposal {
	return &memory.Proposal{Text: "Never draw flowchart diagrams.", Marker: "nie wieder", Alone: true}
}

// askedTurn is the one message the reader's only thread holds.
func askedTurn(t *testing.T, st *threads.Store) threads.Message {
	t.Helper()
	list, err := st.List(context.Background(), testSubject)
	if err != nil || len(list) != 1 {
		t.Fatalf("threads = %+v, %v", list, err)
	}
	msgs, err := st.Messages(context.Background(), testSubject, list[0].ID)
	if err != nil || len(msgs) == 0 {
		t.Fatalf("messages = %+v, %v", msgs, err)
	}
	return msgs[len(msgs)-1]
}

func TestAsk_aDirectiveIsOfferedOnTheTurnNotKept(t *testing.T) {
	// Given a turn whose understanding read a standing instruction
	f := &fakeAsker{tokens: []string{"Soll ich?"}, proposal: flowchartProposal()}
	srv, st, ms, _ := memoryServer(t, f)

	// When
	body := doSSE(t, srv, "/api/ask", `{"question":"Zeig mir nie wieder Flowcharts.","audience":"ba","language":"de"}`)

	// Then nothing is kept ...
	if rows, err := ms.List(context.Background(), testSubject); err != nil || len(rows) != 0 {
		t.Fatalf("rows = %+v, %v: a rule was kept without the reader's word", rows, err)
	}
	// ... the browser was offered it ...
	var offered bool
	for _, ev := range events(body) {
		if ev[0] == "memory" {
			t.Fatalf("a memory event for a rule nobody kept:\n%s", body)
		}
		if ev[0] == "memory_proposal" {
			offered = true
			var got memory.Proposal
			if err := json.Unmarshal([]byte(ev[1]), &got); err != nil || got.Text != "Never draw flowchart diagrams." || !got.Alone {
				t.Fatalf("memory_proposal event = %s (%v)", ev[1], err)
			}
		}
	}
	if !offered {
		t.Fatalf("no memory_proposal event in the stream:\n%s", body)
	}
	// ... and the turn carries the card on a reload.
	if m := askedTurn(t, st); m.Proposal == nil || m.Proposal.Text != "Never draw flowchart diagrams." || m.Memory != nil {
		t.Fatalf("message = %+v", m)
	}
	if !f.memoryOn || !f.offered {
		t.Fatalf("memoryOn = %v, offered = %v", f.memoryOn, f.offered)
	}
}

// TestAsk_anOfferNamesTheScopeItWouldBeKeptUnder: the model's scope is
// resolved against the index before the card is drawn, so a scope the index
// lacks is said now — Remember would store the rule for everywhere.
func TestAsk_anOfferNamesTheScopeItWouldBeKeptUnder(t *testing.T) {
	f := &fakeAsker{tokens: []string{"x"}, proposal: &memory.Proposal{Text: "Skip the tests.", Scope: "warehouse", Alone: true}}
	srv, st, _, _ := memoryServer(t, f)

	body := doSSE(t, srv, "/api/ask", `{"question":"Ab jetzt ohne Tests im warehouse.","audience":"ba"}`)

	if !strings.Contains(body, `"scope_dropped":"warehouse"`) || strings.Contains(body, `"scope":"warehouse"`) {
		t.Fatalf("offer not resolved:\n%s", body)
	}
	if f.resolved.ScopeDropped != "warehouse" || f.resolved.Scope != "" {
		t.Fatalf("the pipeline was handed %+v", f.resolved)
	}
	if m := askedTurn(t, st); m.Proposal == nil || m.Proposal.ScopeDropped != "warehouse" {
		t.Fatalf("stored = %+v", m.Proposal)
	}
}

func TestAcceptMemory_keepsTheRuleLinksItAndDecidesOnce(t *testing.T) {
	f := &fakeAsker{tokens: []string{"x"}, proposal: flowchartProposal()}
	srv, st, ms, _ := memoryServer(t, f)
	doSSE(t, srv, "/api/ask", `{"question":"Zeig mir nie wieder Flowcharts.","audience":"ba"}`)
	msg := askedTurn(t, st)
	path := fmt.Sprintf("/api/messages/%d/memory", msg.ID)

	rec := act(srv, http.MethodPost, path, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("remember = %d: %s", rec.Code, rec.Body.String())
	}
	var got wireMemory
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.ID == 0 || got.Text != "Never draw flowchart diagrams." {
		t.Fatalf("remember answered %s (%v)", rec.Body.String(), err)
	}
	rows, _ := ms.List(context.Background(), testSubject)
	if len(rows) != 1 || rows[0].ID != got.ID || rows[0].ThreadID == "" {
		t.Fatalf("rows = %+v, want the rule kept and linked to its thread", rows)
	}
	if m := askedTurn(t, st); m.Proposal != nil || m.Memory == nil || m.Memory.ID != got.ID {
		t.Fatalf("message = %+v, want the chip in place of the card", m)
	}
	// The card is decided: neither answer counts a second time.
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		if rec := act(srv, method, path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s after Remember = %d, want 404", method, rec.Code)
		}
	}
	if rows, _ := ms.List(context.Background(), testSubject); len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestDeclineMemory_dropsTheOfferAndKeepsNothing(t *testing.T) {
	f := &fakeAsker{tokens: []string{"x"}, proposal: flowchartProposal()}
	srv, st, ms, _ := memoryServer(t, f)
	doSSE(t, srv, "/api/ask", `{"question":"Zeig mir nie wieder Flowcharts.","audience":"ba"}`)
	msg := askedTurn(t, st)
	path := fmt.Sprintf("/api/messages/%d/memory", msg.ID)

	if rec := act(srv, http.MethodDelete, path, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("no = %d: %s", rec.Code, rec.Body.String())
	}
	if rows, _ := ms.List(context.Background(), testSubject); len(rows) != 0 {
		t.Fatalf("rows = %+v", rows)
	}
	if m := askedTurn(t, st); m.Proposal != nil || m.Memory != nil {
		t.Fatalf("message = %+v", m)
	}
	if rec := act(srv, http.MethodPost, path, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("remember after No = %d, want 404", rec.Code)
	}
}

func TestDecideMemory_oneAnswerForNonsenseAndSomeoneElsesTurn(t *testing.T) {
	srv, st, ms, _ := memoryServer(t, &fakeAsker{})
	ctx := context.Background()
	th, err := st.Create(ctx, otherSubject, "frage")
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := st.AddQuestion(ctx, th.ID, "ba", "de", "frage", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProposal(ctx, theirs.ID, *flowchartProposal()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{fmt.Sprintf("/api/messages/%d/memory", theirs.ID), "/api/messages/abc/memory", "/api/messages/0/memory"} {
		for _, method := range []string{http.MethodPost, http.MethodDelete} {
			if rec := act(srv, method, path, ""); rec.Code != http.StatusNotFound {
				t.Errorf("%s %s = %d, want one 404", method, path, rec.Code)
			}
		}
	}
	if rows, _ := ms.List(ctx, otherSubject); len(rows) != 0 {
		t.Fatalf("someone else's offer was kept: %+v", rows)
	}
	if _, ok, _ := st.TakeProposal(ctx, otherSubject, theirs.ID); !ok {
		t.Fatal("someone else's card was decided")
	}
}

func TestDecideMemory_offIs503(t *testing.T) {
	srv, _ := threadActions(t)
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		if rec := act(srv, method, "/api/messages/1/memory", ""); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s with memory off = %d", method, rec.Code)
		}
	}
}

// TestAcceptMemory_aFullMemoryIs409AndTheCardStays: the cap holds on the
// real store behind the real handler, the refusal is in the turn's language,
// and the card is put back so the reader can make room and say it again.
func TestAcceptMemory_aFullMemoryIs409AndTheCardStays(t *testing.T) {
	srv, st, ms, _ := memoryServer(t, &fakeAsker{})
	ctx := context.Background()
	for i := 0; i < memory.MaxRows; i++ {
		if _, err := ms.Add(ctx, testSubject, memory.Directive{Text: fmt.Sprintf("Rule %d.", i)}, 0); err != nil {
			t.Fatalf("seed rule %d: %v", i, err)
		}
	}
	th, _ := st.Create(ctx, testSubject, "frage")
	msg, _ := st.AddQuestion(ctx, th.ID, "ba", "de", "frage", 0)
	if err := st.SetProposal(ctx, msg.ID, *flowchartProposal()); err != nil {
		t.Fatal(err)
	}

	rec := act(srv, http.MethodPost, fmt.Sprintf("/api/messages/%d/memory", msg.ID), "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Das Memory ist voll") {
		t.Fatalf("remember on a full memory = %d: %s", rec.Code, rec.Body.String())
	}
	if rows, _ := ms.List(ctx, testSubject); len(rows) != memory.MaxRows {
		t.Fatalf("%d rows, want the cap untouched", len(rows))
	}
	if _, ok, _ := st.TakeProposal(ctx, testSubject, msg.ID); !ok {
		t.Fatal("the card went with the refusal")
	}
}

// TestAsk_noMemoryOffersNothing: the reader said No to a turn that was only
// the instruction, and the page asks the same words again as a question.
func TestAsk_noMemoryOffersNothing(t *testing.T) {
	f := &fakeAsker{tokens: []string{"x"}, proposal: flowchartProposal()}
	srv, _, _, _ := memoryServer(t, f)

	body := doSSE(t, srv, "/api/ask", `{"question":"Zeig mir nie wieder Flowcharts.","audience":"ba","no_memory":true}`)

	if strings.Contains(body, "event: memory_proposal") || f.offered {
		t.Fatalf("offered again after No:\n%s", body)
	}
	if !f.memoryOn {
		t.Fatal("the answer must still be written under the reader's rules")
	}
}

// TestDeclineMemory_thenTheWordsAreAnsweredAsAnotherAttemptOfTheTurn is the
// page's whole No on a turn that was only the instruction: the card goes,
// and the same words are asked again on the turn that answered with it.
func TestDeclineMemory_thenTheWordsAreAnsweredAsAnotherAttemptOfTheTurn(t *testing.T) {
	f := &fakeAsker{tokens: []string{"x"}, proposal: flowchartProposal()}
	srv, st, ms, _ := memoryServer(t, f)
	doSSE(t, srv, "/api/ask", `{"question":"Zeig mir nie wieder Flowcharts.","audience":"ba"}`)
	first := askedTurn(t, st)
	list, _ := st.List(context.Background(), testSubject)
	if rec := act(srv, http.MethodDelete, fmt.Sprintf("/api/messages/%d/memory", first.ID), ""); rec.Code != http.StatusNoContent {
		t.Fatalf("no = %d", rec.Code)
	}

	body := doSSE(t, srv, "/api/ask", fmt.Sprintf(
		`{"question":"Zeig mir nie wieder Flowcharts.","audience":"ba","thread_id":%q,"head_message_id":%d,"no_memory":true}`,
		list[0].PublicID, first.ID))

	for _, ev := range events(body) {
		if ev[0] == "error" || ev[0] == "memory_proposal" {
			t.Fatalf("%s event on the No path:\n%s", ev[0], body)
		}
	}
	again := askedTurn(t, st)
	if again.ID == first.ID || again.Head() != first.ID || again.Proposal != nil {
		t.Fatalf("second attempt = %+v, want a new row under %d with no card", again, first.ID)
	}
	if rows, _ := ms.List(context.Background(), testSubject); len(rows) != 0 {
		t.Fatalf("rows = %+v", rows)
	}
}

// TestAsk_anAttemptAtAnInstructionTurnNeverOffersAgain: a retry rebuilt from
// the record carries no no_memory, and a failed re-ask after No would offer
// the declined rule again. The server reads it off the turn it joins.
func TestAsk_anAttemptAtAnInstructionTurnNeverOffersAgain(t *testing.T) {
	f := &fakeAsker{tokens: []string{"x"}, proposal: flowchartProposal()}
	srv, st, _, _ := memoryServer(t, f)
	doSSE(t, srv, "/api/ask", `{"question":"Zeig mir nie wieder Flowcharts.","audience":"ba"}`)
	first := askedTurn(t, st)
	if err := st.SetScope(context.Background(), first.ID, ask.Scope{Intent: ask.IntentMemory}); err != nil {
		t.Fatal(err)
	}
	list, _ := st.List(context.Background(), testSubject)
	if rec := act(srv, http.MethodDelete, fmt.Sprintf("/api/messages/%d/memory", first.ID), ""); rec.Code != http.StatusNoContent {
		t.Fatalf("no = %d", rec.Code)
	}

	// An attempt that failed, then one more naming it: both join the turn.
	f.err = errors.New("upstream down")
	doSSE(t, srv, "/api/ask", fmt.Sprintf(
		`{"question":"Zeig mir nie wieder Flowcharts.","audience":"ba","thread_id":%q,"head_message_id":%d,"no_memory":true}`,
		list[0].PublicID, first.ID))
	failed := askedTurn(t, st)
	f.err = nil
	body := doSSE(t, srv, "/api/ask", fmt.Sprintf(
		`{"question":"Zeig mir nie wieder Flowcharts.","audience":"ba","thread_id":%q,"head_message_id":%d}`,
		list[0].PublicID, failed.ID))

	if strings.Contains(body, "event: memory_proposal") || f.offered {
		t.Fatalf("the declined rule was offered again:\n%s", body)
	}
	if again := askedTurn(t, st); again.Head() != first.ID || again.Proposal != nil {
		t.Fatalf("attempt = %+v", again)
	}
}

func TestAsk_theTurnReadsTheReadersRulesAndTheNextTurnSeesAKeptOne(t *testing.T) {
	f := &fakeAsker{tokens: []string{"x"}, proposal: &memory.Proposal{Text: "Keep it short."}}
	srv, st, ms, _ := memoryServer(t, f)
	if _, err := ms.Add(context.Background(), testSubject, memory.Directive{Text: "Never draw flowchart diagrams."}, 0); err != nil {
		t.Fatalf("seed rule: %v", err)
	}
	if _, err := ms.Add(context.Background(), otherSubject, memory.Directive{Text: "Theirs."}, 0); err != nil {
		t.Fatalf("seed rule: %v", err)
	}

	doSSE(t, srv, "/api/ask", `{"question":"How?","audience":"ba"}`)
	if len(f.memoryRows) != 1 || f.memoryRows[0].Text != "Never draw flowchart diagrams." {
		t.Fatalf("first turn's rows = %+v, want the reader's one rule and nobody else's", f.memoryRows)
	}
	msg := askedTurn(t, st)
	if rec := act(srv, http.MethodPost, fmt.Sprintf("/api/messages/%d/memory", msg.ID), ""); rec.Code != http.StatusOK {
		t.Fatalf("remember = %d", rec.Code)
	}

	f.proposal = nil
	doSSE(t, srv, "/api/ask", `{"question":"How?","audience":"ba"}`)
	if len(f.memoryRows) != 2 || f.memoryRows[0].Text != "Keep it short." {
		t.Fatalf("second turn's rows = %+v, want the rule kept since, first", f.memoryRows)
	}
}

func TestAsk_withoutMemoryTheTurnRunsWithNone(t *testing.T) {
	f := &fakeAsker{tokens: []string{"x"}, proposal: flowchartProposal()}
	srv := newTestServer(t, func(a *fakeAsker) { *a = *f })

	body := doSSE(t, srv, "/api/ask", `{"question":"How?","audience":"ba"}`)

	if strings.Contains(body, "event: memory") {
		t.Fatalf("memory off, yet a memory event:\n%s", body)
	}
	for _, ev := range events(body) {
		if ev[0] == "error" {
			t.Fatalf("the turn failed: %s", ev[1])
		}
	}
}

func TestMemory_listsTheReadersRulesNewestFirst(t *testing.T) {
	srv, _, ms, _ := memoryServer(t, &fakeAsker{})
	ctx := context.Background()
	for _, text := range []string{"First.", "Second."} {
		if _, err := ms.Add(ctx, testSubject, memory.Directive{Text: text}, 0); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	if _, err := ms.Add(ctx, otherSubject, memory.Directive{Text: "Theirs."}, 0); err != nil {
		t.Fatalf("seed: %v", err)
	}

	rec := act(srv, http.MethodGet, "/api/memory", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var got memoryPage
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !got.Enabled || len(got.Memories) != 2 || got.Memories[0].Text != "Second." || got.Memories[1].Text != "First." {
		t.Fatalf("page = %+v", got)
	}
}

func TestMemory_offSaysSoAndForgetsNothing(t *testing.T) {
	srv, _ := threadActions(t)

	rec := act(srv, http.MethodGet, "/api/memory", "")
	var got memoryPage
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Enabled || len(got.Memories) != 0 {
		t.Fatalf("page = %s (%v)", rec.Body.String(), err)
	}
	if rec := act(srv, http.MethodDelete, "/api/memory/1", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("delete with memory off = %d", rec.Code)
	}
}

func TestForgetMemory_deletesMineAndAnswersOne404ForTheRest(t *testing.T) {
	srv, _, ms, _ := memoryServer(t, &fakeAsker{})
	ctx := context.Background()
	mine, _ := ms.Add(ctx, testSubject, memory.Directive{Text: "Mine."}, 0)
	theirs, _ := ms.Add(ctx, otherSubject, memory.Directive{Text: "Theirs."}, 0)

	if rec := act(srv, http.MethodDelete, fmt.Sprintf("/api/memory/%d", mine.Row.ID), ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete mine = %d: %s", rec.Code, rec.Body.String())
	}
	if rows, _ := ms.List(ctx, testSubject); len(rows) != 0 {
		t.Fatalf("still there: %+v", rows)
	}
	for _, path := range []string{
		fmt.Sprintf("/api/memory/%d", theirs.Row.ID),
		fmt.Sprintf("/api/memory/%d", mine.Row.ID),
		"/api/memory/abc",
		"/api/memory/0",
	} {
		if rec := act(srv, http.MethodDelete, path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("DELETE %s = %d, want one 404 for gone, not mine and nonsense alike", path, rec.Code)
		}
	}
	if rows, _ := ms.List(ctx, otherSubject); len(rows) != 1 {
		t.Fatalf("the other reader's rule went: %+v", rows)
	}
}

func TestPublicShare_carriesNoMemoryChipAndNoCard(t *testing.T) {
	f := &fakeAsker{tokens: []string{"So [1]."}, proposal: &memory.Proposal{Text: "Never draw flowchart diagrams."}}
	srv, st, _, _ := memoryServer(t, f)
	doSSE(t, srv, "/api/ask", `{"question":"How, and never show flowcharts again?","audience":"ba"}`)
	list, _ := st.List(context.Background(), testSubject)
	sh := share(t, srv, list[0].PublicID)

	// The owner's own read carries the open card ...
	own := act(srv, http.MethodGet, "/api/threads/"+list[0].PublicID, "")
	if !strings.Contains(own.Body.String(), `"memory_proposal":{`) {
		t.Fatalf("the owner's read lacks the card:\n%s", own.Body.String())
	}
	rec := getPublic(srv, "/api/shares/"+sh.Token)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"memory_proposal"`) {
		t.Fatalf("the shared page carries the owner's card (%d):\n%s", rec.Code, rec.Body.String())
	}

	// ... and once kept, the chip, which the link does not.
	msg := askedTurn(t, st)
	if rec := act(srv, http.MethodPost, fmt.Sprintf("/api/messages/%d/memory", msg.ID), ""); rec.Code != http.StatusOK {
		t.Fatalf("remember = %d", rec.Code)
	}
	rec = getPublic(srv, "/api/shares/"+sh.Token)
	if strings.Contains(rec.Body.String(), `"memory"`) {
		t.Fatalf("the shared page carries the owner's rule:\n%s", rec.Body.String())
	}
	own = act(srv, http.MethodGet, "/api/threads/"+list[0].PublicID, "")
	if !strings.Contains(own.Body.String(), `"memory":{"id":`) {
		t.Fatalf("the owner's read lacks the chip:\n%s", own.Body.String())
	}
}

func TestReexplain_runsUnderTheReadersRules(t *testing.T) {
	f := &fakeAsker{tokens: []string{"x"}, reexplainTokens: []string{"y"}}
	srv, st, ms, db := memoryServer(t, f)
	ctx := context.Background()
	if _, err := ms.Add(ctx, testSubject, memory.Directive{Text: "Never draw flowchart diagrams."}, 0); err != nil {
		t.Fatalf("seed: %v", err)
	}
	chunkID := seedChunk(t, db)
	th, _ := st.Create(ctx, testSubject, "How?")
	msg, _ := st.AddQuestion(ctx, th.ID, "ba", "en", "How?", 0)
	if err := st.Finish(ctx, msg.ID, "So [1].", nil); err != nil {
		t.Fatalf("finish: %v", err)
	}
	if err := st.SaveSources(ctx, msg.ID, []ask.Source{{ChunkID: chunkID, Reason: "hit"}}); err != nil {
		t.Fatalf("sources: %v", err)
	}

	doSSE(t, srv, fmt.Sprintf("/api/messages/%d/reexplain", msg.ID), `{"audience":"dev"}`)
	if len(f.memoryRows) != 1 {
		t.Fatalf("re-explain rows = %+v, want the reader's rule", f.memoryRows)
	}
}

// TestAsk_aTemplatedAnswerReachesTheBrowserLive: a turn with no sources
// streams nothing, so its text went only to the record and the reader saw
// an empty answer until a reload. finishTurn sends it whole, once, and says
// the turn is sourceless so the page hides the re-explain action.
func TestAsk_aTemplatedAnswerReachesTheBrowserLive(t *testing.T) {
	// The fake answers with no sources and streams nothing: the shape of
	// nothing-found, no-changes and a rule offered.
	srv := newTestServer(t, func(a *fakeAsker) { a.silentText = "I found nothing about this in the indexed code." })

	body := doSSE(t, srv, "/api/ask", `{"question":"How?","audience":"ba"}`)

	var tokens int
	var doneSourceless bool
	for _, ev := range events(body) {
		switch ev[0] {
		case "token":
			tokens++
			if !strings.Contains(ev[1], "found nothing") {
				t.Fatalf("token = %s", ev[1])
			}
		case "done":
			doneSourceless = strings.Contains(ev[1], `"sourceless":true`)
		}
	}
	if tokens != 1 {
		t.Fatalf("%d token events, want the templated text once:\n%s", tokens, body)
	}
	if !doneSourceless {
		t.Fatalf("done does not say the turn is sourceless:\n%s", body)
	}

	// A streamed answer is not sent twice, and is not sourceless.
	srv = newTestServer(t, func(a *fakeAsker) {
		a.tokens = []string{"So ", "[1]."}
		a.sources = []ask.Source{{ChunkID: 1, Reason: "hit"}}
	})
	body = doSSE(t, srv, "/api/ask", `{"question":"How?","audience":"ba"}`)
	tokens = 0
	for _, ev := range events(body) {
		if ev[0] == "token" {
			tokens++
		}
		if ev[0] == "done" && strings.Contains(ev[1], `"sourceless":true`) {
			t.Fatalf("a streamed answer with sources reads as sourceless:\n%s", body)
		}
	}
	if tokens != 2 {
		t.Fatalf("%d token events, want the two streamed and nothing appended", tokens)
	}
}

// brokenMemoryThreads is a store whose turn row is gone: the offer and the
// memory link hang off it, so writing either fails.
type brokenMemoryThreads struct {
	*threads.Store
}

func (brokenMemoryThreads) SetMemory(context.Context, int64, int64) error {
	return errors.New("FOREIGN KEY constraint failed")
}

func (brokenMemoryThreads) SetProposal(context.Context, int64, memory.Proposal) error {
	return errors.New("FOREIGN KEY constraint failed")
}

// quietLog captures slog for one test.
func quietLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var log bytes.Buffer
	restore := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(restore) })
	return &log
}

func TestOnProposal_saysNothingWhenTheThreadWasDeletedMidTurn(t *testing.T) {
	// Given a thread deleted while its turn offered a rule: the record
	// context outlives the request, so only the TURN's context knows why the
	// write failed.
	log := quietLog(t)
	deps, st, db := testDeps(t)
	deps.Memory = memory.NewStore(db)
	deps.Threads = brokenMemoryThreads{Store: st}
	srv := NewServer(deps)
	ctx := context.Background()
	th, err := st.Create(ctx, testSubject, "frage")
	if err != nil {
		t.Fatal(err)
	}
	msg, err := st.AddQuestion(ctx, th.ID, "ba", "de", "frage", 0)
	if err != nil {
		t.Fatal(err)
	}
	turn, cancel := context.WithCancelCause(ctx)
	cancel(errThreadDeleted)
	record := context.WithoutCancel(turn)

	// When
	var sent []string
	onProposal := srv.onProposal(turn, record, msg.ID, func(name string, _ any) { sent = append(sent, name) })
	if _, err := onProposal(*flowchartProposal()); err == nil {
		t.Fatal("an offer that was not stored reported success")
	}

	// Then the deliberate delete is not logged as an error, and no card went out
	if log.Len() != 0 {
		t.Errorf("log = %q, want silence for a deleted thread", log.String())
	}
	if len(sent) != 0 {
		t.Errorf("sent %v for an offer that was not stored", sent)
	}
}

// TestAcceptMemory_aLinkThatFailsStillKeepsTheRule: the rule is the reader's
// word and is kept; the chip on a reload is what a failed link costs.
func TestAcceptMemory_aLinkThatFailsStillKeepsTheRule(t *testing.T) {
	log := quietLog(t)
	deps, st, db := testDeps(t)
	ms := memory.NewStore(db)
	deps.Memory = ms
	deps.Threads = brokenMemoryThreads{Store: st}
	srv := NewServer(deps)
	ctx := context.Background()
	th, _ := st.Create(ctx, testSubject, "frage")
	msg, _ := st.AddQuestion(ctx, th.ID, "ba", "de", "frage", 0)
	if err := st.SetProposal(ctx, msg.ID, *flowchartProposal()); err != nil {
		t.Fatal(err)
	}

	if rec := act(srv, http.MethodPost, fmt.Sprintf("/api/messages/%d/memory", msg.ID), ""); rec.Code != http.StatusOK {
		t.Fatalf("remember = %d: %s", rec.Code, rec.Body.String())
	}
	if rows, _ := ms.List(ctx, testSubject); len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	if !strings.Contains(log.String(), "record memory link failed") {
		t.Fatalf("log = %q", log.String())
	}
}

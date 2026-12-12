package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trick77/rongo/internal/ask"
	"github.com/trick77/rongo/internal/memory"
	"github.com/trick77/rongo/internal/threads"
)

// readFailingThreads is a store whose named reads fail the way a busy
// database does, so a test can see what a turn does without them.
type readFailingThreads struct {
	*threads.Store
	scope, last bool
}

var errLocked = errors.New("database is locked")

func (r *readFailingThreads) ThreadScope(ctx context.Context, subject string, id int64) ([]string, error) {
	if r.scope {
		return nil, errLocked
	}
	return r.Store.ThreadScope(ctx, subject, id)
}

func (r *readFailingThreads) LastTurnBefore(ctx context.Context, subject string, id int64, before int) (threads.Message, bool, error) {
	if r.last {
		return threads.Message{}, false, errLocked
	}
	return r.Store.LastTurnBefore(ctx, subject, id, before)
}

// refusedBeforeTheStream asserts a 500 with no stream and no new row: the
// refusal has to land before AddQuestion, or the record holds a question
// nobody answered.
func refusedBeforeTheStream(t *testing.T, rec *httptest.ResponseRecorder, st *threads.Store, threadID int64, rows int) {
	t.Helper()
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "event:") || strings.Contains(rec.Body.String(), errLocked.Error()) {
		t.Errorf("body = %q, want no stream and no database text", rec.Body.String())
	}
	msgs, err := st.Messages(context.Background(), testSubject, threadID)
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	if len(msgs) != rows {
		t.Errorf("thread holds %d rows, want %d — nothing written", len(msgs), rows)
	}
}

// threadWithOneAnswer is a thread narrowed to rongo by one answered turn,
// served through a store whose reads the test can break afterwards.
func threadWithOneAnswer(t *testing.T, a *fakeAsker) (Deps, *threads.Store, *readFailingThreads, threads.Thread) {
	t.Helper()
	a.tokens, a.scope = []string{"x"}, ask.Scope{Known: []string{"rongo"}}
	deps, st := askDeps(t, a)
	postAsk(t, deps, `{"question":"How does rongo cite sources?","audience":"ba"}`)
	list, err := st.List(context.Background(), testSubject)
	if err != nil || len(list) != 1 {
		t.Fatalf("list threads: %v (%d)", err, len(list))
	}
	failing := &readFailingThreads{Store: st}
	deps.Threads = failing
	return deps, st, failing, list[0]
}

// failedRow adds a failed turn to the thread, joining head.
func failedRow(t *testing.T, st *threads.Store, threadID int64, audience, question string, head int64) threads.Message {
	t.Helper()
	m, err := st.AddQuestion(context.Background(), threadID, audience, "en", question, head)
	if err != nil {
		t.Fatalf("add question: %v", err)
	}
	if err := st.Fail(context.Background(), m.ID, "kaputt"); err != nil {
		t.Fatalf("fail: %v", err)
	}
	return m
}

// TestAsk_aThreadWhosePinCannotBeReadFailsBeforeTheStream: an unreadable pin
// is not an un-narrowed thread. Searching the whole corpus under a thread
// that named one repository answers a question nobody asked.
func TestAsk_aThreadWhosePinCannotBeReadFailsBeforeTheStream(t *testing.T) {
	t.Run("typed into the thread", func(t *testing.T) {
		deps, st, failing, th := threadWithOneAnswer(t, &fakeAsker{})
		failing.scope = true

		rec := postAsk(t, deps, fmt.Sprintf(`{"thread_id":%q,"question":"und das?","audience":"ba"}`, th.PublicID))

		refusedBeforeTheStream(t, rec, st, th.ID, 1)
	})
	t.Run("a retry of a row that recorded no scope", func(t *testing.T) {
		deps, st, failing, th := threadWithOneAnswer(t, &fakeAsker{})
		failed := failedRow(t, st, th.ID, "ba", "und das?", 0)
		failing.scope = true

		rec := postAsk(t, deps, fmt.Sprintf(`{"thread_id":%q,"question":"und das?","audience":"ba","head_message_id":%d}`,
			th.PublicID, failed.ID))

		refusedBeforeTheStream(t, rec, st, th.ID, 2)
	})
}

// TestAsk_aReworkWhoseAntecedentCannotBeReadFails: "summarize" with no
// previous turn is a fresh search dressed as a summary. A previous turn that
// could not be READ is not a previous turn that is absent.
func TestAsk_aReworkWhoseAntecedentCannotBeReadFails(t *testing.T) {
	deps, st, failing, th := threadWithOneAnswer(t, &fakeAsker{})
	failing.last = true

	rec := postAsk(t, deps, fmt.Sprintf(`{"thread_id":%q,"question":"summarize","audience":"ba"}`, th.PublicID))

	refusedBeforeTheStream(t, rec, st, th.ID, 1)
}

// failingMemories cannot read the reader's rules.
type failingMemories struct{ *memory.Store }

func (failingMemories) List(context.Context, string) ([]memory.Row, error) {
	return nil, errLocked
}

// TestAsk_memoryUnreadableFailsBeforeTheStream: a reader's rules that could
// not be read are not a reader without rules. The answer would be written
// against what they told rongo, in a form they asked it never to use.
func TestAsk_memoryUnreadableFailsBeforeTheStream(t *testing.T) {
	a := &fakeAsker{tokens: []string{"x"}}
	srv, st, ms, _ := memoryServer(t, a)
	srv.deps.Memory = failingMemories{ms}

	req := httptest.NewRequest(http.MethodPost, "/api/ask", strings.NewReader(`{"question":"frage","audience":"ba"}`))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "event:") {
		t.Errorf("status = %d body = %q, want a 500 before the stream", rec.Code, rec.Body.String())
	}
	// Not even the thread: a refusal must not leave an empty one behind.
	list, err := st.List(context.Background(), testSubject)
	if err != nil || len(list) != 0 {
		t.Errorf("threads = %+v (%v), want none", list, err)
	}
}

// failingCall is a store whose one named call fails the way a busy database
// does; every other call reaches the real store.
type failingCall struct {
	*threads.Store
	fail string
}

func (f *failingCall) ListPage(ctx context.Context, subject string, opts threads.ListOptions) (threads.ThreadPage, error) {
	if f.fail == "ListPage" {
		return threads.ThreadPage{}, errLocked
	}
	return f.Store.ListPage(ctx, subject, opts)
}

func (f *failingCall) Messages(ctx context.Context, subject string, id int64) ([]threads.Message, error) {
	if f.fail == "Messages" {
		return nil, errLocked
	}
	return f.Store.Messages(ctx, subject, id)
}

// lockedMemory is a memory store that cannot be read or written.
type lockedMemory struct{}

func (lockedMemory) List(context.Context, string) ([]memory.Row, error) { return nil, errLocked }
func (lockedMemory) Add(context.Context, string, memory.Directive, int64) (memory.Added, error) {
	return memory.Added{}, errLocked
}
func (lockedMemory) Remove(context.Context, string, int64) (bool, error) { return false, errLocked }
func (lockedMemory) ResolveScope(context.Context, memory.Proposal) (memory.Proposal, error) {
	return memory.Proposal{}, errLocked
}

// TestReads_aFailedReadIsABare500: whichever read a route cannot do, the
// reader gets a 500 that says nothing about the database.
func TestReads_aFailedReadIsABare500(t *testing.T) {
	// Given an answered thread of this reader's
	deps, st, _ := testDeps(t)
	th, _ := answerTurn(t, st, testSubject, "How does routing decide?", "It is a ladder.")
	deps.Memory = lockedMemory{}

	for _, c := range []struct{ fail, method, path string }{
		{"ListPage", http.MethodGet, "/api/threads"},
		{"Messages", http.MethodGet, "/api/threads/" + th.PublicID},
		{"memory", http.MethodGet, "/api/memory"},
	} {
		t.Run(c.fail+" "+c.method+" "+c.path, func(t *testing.T) {
			// When the one call fails
			deps.Threads = &failingCall{Store: st, fail: c.fail}
			rec := act(NewServer(deps), c.method, c.path, "")

			// Then the answer is a 500 without the database's text
			if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), errLocked.Error()) {
				t.Errorf("got %d %q, want a bare 500", rec.Code, rec.Body.String())
			}
		})
	}
}

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trick77/rongo/internal/auth"
	"github.com/trick77/rongo/internal/store/storetest"
	"github.com/trick77/rongo/internal/threads"
)

// threadActions wires a dev-auth server over a real thread store and hands
// back both, so a test can act through HTTP and read the record directly.
func threadActions(t *testing.T) (*Server, *threads.Store) {
	t.Helper()
	deps, st, _ := testDeps(t)
	return NewServer(deps), st
}

// act sends one thread action, on the shared `do` from auth_handlers_test.go.
func act(srv *Server, method, path, body string) *httptest.ResponseRecorder {
	return do(srv, httptest.NewRequest(method, path, strings.NewReader(body)))
}

func TestDeleteThread_takesItOffTheRail(t *testing.T) {
	// Given a thread of this reader's
	ctx := context.Background()
	srv, st := threadActions(t)
	th, err := st.Create(ctx, testSubject, "How is sign-in done?")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// When
	rec := act(srv, http.MethodDelete, fmt.Sprintf("/api/threads/%s", th.PublicID), "")

	// Then
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d (%s), want 204", rec.Code, rec.Body.String())
	}
	list, _ := st.List(ctx, testSubject)
	if len(list) != 0 {
		t.Errorf("threads = %+v, want the list empty", list)
	}
}

// Reading is held to the same rule as deleting: an address that names no
// thread and one that names someone else's must answer alike, or the one route
// that reads a thread becomes the oracle every other one refuses to be.
func TestThread_anotherReadersThreadIsNotFound(t *testing.T) {
	ctx := context.Background()
	srv, st := threadActions(t)
	th, err := st.Create(ctx, otherSubject, "How is sign-in done?")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	theirs := act(srv, http.MethodGet, fmt.Sprintf("/api/threads/%s", th.PublicID), "")
	nobodys := act(srv, http.MethodGet, "/api/threads/AAAAAAAAAAAAAAAAAAAAAA", "")

	if theirs.Code != http.StatusNotFound {
		t.Errorf("another reader's thread = %d (%s), want 404", theirs.Code, theirs.Body.String())
	}
	if nobodys.Code != theirs.Code {
		t.Errorf("an unknown address = %d, another reader's = %d; they must not be told apart",
			nobodys.Code, theirs.Code)
	}
}

func TestDeleteThread_anotherReadersThreadIsNotFound(t *testing.T) {
	// Someone else's thread reads exactly like one that never existed: the
	// answer must not tell a caller which threads are out there.
	ctx := context.Background()
	srv, st := threadActions(t)
	th, err := st.Create(ctx, otherSubject, "How is sign-in done?")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	rec := act(srv, http.MethodDelete, fmt.Sprintf("/api/threads/%s", th.PublicID), "")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	list, _ := st.List(ctx, otherSubject)
	if len(list) != 1 {
		t.Errorf("threads = %+v, want the other reader's thread standing", list)
	}
}

func TestRenameThread_writesTheTypedTitle(t *testing.T) {
	// Given
	ctx := context.Background()
	srv, st := threadActions(t)
	th, err := st.Create(ctx, testSubject, "How is sign-in done?")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// When
	rec := act(srv, http.MethodPatch, fmt.Sprintf("/api/threads/%s", th.PublicID), `{"title":"Sign-in, the whole path"}`)

	// Then
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d (%s), want 204", rec.Code, rec.Body.String())
	}
	list, _ := st.List(ctx, testSubject)
	if list[0].Title != "Sign-in, the whole path" {
		t.Errorf("title = %q, want the typed one", list[0].Title)
	}
}

func TestRenameThread_refusesAnEmptyTitle(t *testing.T) {
	ctx := context.Background()
	srv, st := threadActions(t)
	th, _ := st.Create(ctx, testSubject, "How is sign-in done?")

	for _, body := range []string{`{"title":"   "}`, `{}`, `not json`} {
		rec := act(srv, http.MethodPatch, fmt.Sprintf("/api/threads/%s", th.PublicID), body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d, want 400", body, rec.Code)
		}
	}
	list, _ := st.List(ctx, testSubject)
	if !strings.HasPrefix(list[0].Title, "How is sign-in") {
		t.Errorf("title = %q, want the placeholder untouched", list[0].Title)
	}
}

func TestRenameThread_anotherReadersThreadIsNotFound(t *testing.T) {
	ctx := context.Background()
	srv, st := threadActions(t)
	th, _ := st.Create(ctx, otherSubject, "How is sign-in done?")

	rec := act(srv, http.MethodPatch, fmt.Sprintf("/api/threads/%s", th.PublicID), `{"title":"Mine now"}`)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestThreadActions_withoutAStoreAnswer503(t *testing.T) {
	db := storetest.Open(t, 4)
	srv := NewServer(Deps{Auth: auth.NewService(db, "dev", "")})

	for _, c := range []struct{ method, path, body string }{
		{http.MethodDelete, "/api/threads/1", ""},
		{http.MethodPatch, "/api/threads/1", `{"title":"x"}`},
		{http.MethodPost, "/api/threads/1/star", ""},
	} {
		rec := act(srv, c.method, c.path, c.body)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: status = %d, want 503", c.method, rec.Code)
		}
	}
}

// TestDeleteThread_stopsTheAnswerBeingWrittenIntoIt is the delete that lands
// mid-answer. Without the cancel the turn runs its model calls to completion,
// and is paid for, against a thread whose rows the cascade has already taken.
func TestDeleteThread_stopsTheAnswerBeingWrittenIntoIt(t *testing.T) {
	// Given a turn that deletes its own thread while it is being answered
	var turnCtx context.Context
	srv, st := newTestServerWithStore(t, func(f *fakeAsker) {
		f.tokens = []string{"The ", "answer."}
	})
	asker := srv.deps.Ask.(*fakeAsker)
	asker.during = func(ctx context.Context) {
		turnCtx = ctx
		list, err := st.List(ctx, testSubject)
		if err != nil || len(list) != 1 {
			t.Fatalf("List = %+v, %v; want the one thread being answered", list, err)
		}
		rec := act(srv, http.MethodDelete, fmt.Sprintf("/api/threads/%s", list[0].PublicID), "")
		if rec.Code != http.StatusNoContent {
			t.Fatalf("delete status = %d (%s), want 204", rec.Code, rec.Body.String())
		}
	}

	// When
	doSSE(t, srv, "/api/ask", `{"question":"How is sign-in done?"}`)

	// Then the turn was cut short, and says why
	if turnCtx == nil {
		t.Fatal("the turn never ran")
	}
	if turnCtx.Err() == nil {
		t.Error("the turn is still running after its thread was deleted")
	}
	if !errors.Is(context.Cause(turnCtx), errThreadDeleted) {
		t.Errorf("cause = %v, want errThreadDeleted", context.Cause(turnCtx))
	}
	// And nothing was written back into it: the answer that was in flight has
	// nowhere to land, which is the point of deleting a thread.
	list, err := st.List(context.Background(), testSubject)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("threads = %+v, want the list empty", list)
	}
}

func TestStarThread_marksTheRowAndListsItApart(t *testing.T) {
	// Given two threads of this reader's
	ctx := context.Background()
	srv, st := threadActions(t)
	old, err := st.Create(ctx, testSubject, "How is sign-in done?")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := st.Create(ctx, testSubject, "Where is the cart?"); err != nil {
		t.Fatalf("Create: %v", err)
	}

	// When the older one is starred
	rec := act(srv, http.MethodPost, fmt.Sprintf("/api/threads/%s/star", old.PublicID), "")

	// Then it is a 204 and the row carries the star
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d (%s), want 204", rec.Code, rec.Body.String())
	}
	got, _, _ := st.Get(ctx, testSubject, old.ID)
	if !got.Starred {
		t.Error("the thread is not starred")
	}

	// And the starred list is it alone, past a limit the plain list would cut it off at
	rec = act(srv, http.MethodGet, "/api/threads?limit=1&starred=true", "")
	var page listPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("body %s: %v", rec.Body.String(), err)
	}
	if len(page.Items) != 1 || page.Items[0]["id"] != old.PublicID || page.Items[0]["starred"] != true {
		t.Errorf("starred page = %+v, want the starred thread alone", page.Items)
	}

	// And unstarring takes it back off
	rec = act(srv, http.MethodPost, fmt.Sprintf("/api/threads/%s/unstar", old.PublicID), "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("unstar status = %d, want 204", rec.Code)
	}
	if got, _, _ := st.Get(ctx, testSubject, old.ID); got.Starred {
		t.Error("still starred after unstar")
	}
}

func TestStarThread_someoneElsesIsNotFound(t *testing.T) {
	ctx := context.Background()
	srv, st := threadActions(t)
	th, err := st.Create(ctx, otherSubject, "Theirs")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	rec := act(srv, http.MethodPost, fmt.Sprintf("/api/threads/%s/star", th.PublicID), "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if got, _, _ := st.Get(ctx, otherSubject, th.ID); got.Starred {
		t.Error("a 404 starred the thread")
	}
}

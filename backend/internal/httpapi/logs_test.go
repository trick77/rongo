package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/trick77/rongo/internal/ask"
	"github.com/trick77/rongo/internal/auth"
	"github.com/trick77/rongo/internal/logstore"
	"github.com/trick77/rongo/internal/store/storetest"
	"github.com/trick77/rongo/internal/threads"
	"github.com/trick77/rongo/internal/usage"
)

const (
	testLogToken   = "log-0123456789abcdef0123456789abcdef"
	testAdminToken = "admin-0123456789abcdef0123456789abcd"
)

// fakeLogs answers 200 "logs" for whoever reaches it.
var fakeLogs = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
	_, _ = w.Write([]byte("logs"))
})

// logsServer is token mode, so no caller is admitted without credentials.
func logsServer(t *testing.T, logToken string) *Server {
	t.Helper()
	return NewServer(Deps{Auth: auth.NewService(storetest.Open(t, 4), "token", testAdminToken),
		Logs: fakeLogs, LogToken: logToken, Repos: fakeRepos{}})
}

func call(srv *Server, method, path, bearer string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestLogs_access(t *testing.T) {
	srv := logsServer(t, testLogToken)
	cases := []struct {
		name, method, path, bearer string
		want                       int
	}{
		{"log token reads the log", http.MethodGet, "/api/logs?level=warn", testLogToken, http.StatusOK},
		{"log token, HEAD", http.MethodHead, "/api/logs", testLogToken, http.StatusOK},
		{"admin's token does not read the log", http.MethodGet, "/api/logs", testAdminToken, http.StatusUnauthorized},
		{"no credentials", http.MethodGet, "/api/logs", "", http.StatusUnauthorized},
		{"wrong token", http.MethodGet, "/api/logs", testLogToken + "x", http.StatusUnauthorized},
		{"log token opens nothing else", http.MethodGet, "/api/repos", testLogToken, http.StatusUnauthorized},
		{"log token never writes", http.MethodPost, "/api/repos/reindex", testLogToken, http.StatusUnauthorized},
		// The SPA's catch-all takes every other method.
		{"no write on the log route", http.MethodPost, "/api/logs", testLogToken, http.StatusNotFound},
	}
	for _, c := range cases {
		if rec := call(srv, c.method, c.path, c.bearer); rec.Code != c.want {
			t.Errorf("%s: %s %s = %d, want %d (%s)", c.name, c.method, c.path, rec.Code, c.want, rec.Body)
		}
	}
}

func TestLogs_withoutALogTokenNothingReads(t *testing.T) {
	srv := logsServer(t, "")
	for _, bearer := range []string{testLogToken, testAdminToken, ""} {
		if rec := call(srv, http.MethodGet, "/api/logs", bearer); rec.Code != http.StatusUnauthorized {
			t.Errorf("bearer %q: status = %d, want 401", bearer, rec.Code)
		}
	}
}

// TestLogs_aSessionIsRefused: behind an authenticating proxy that skips this
// path, X-Forwarded-User is whatever the client sent, so no session reads it.
func TestLogs_aSessionIsRefused(t *testing.T) {
	srv := NewServer(Deps{Auth: devAuth(t), Logs: fakeLogs, LogToken: testLogToken})
	if rec := call(srv, http.MethodGet, "/api/logs", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("dev admin: status = %d (%s), want 401", rec.Code, rec.Body)
	}

	// proxy mode, no admin group: every forwarded user is an admin.
	svc := auth.NewService(storetest.Open(t, 4), "proxy", "")
	srv = NewServer(Deps{Auth: svc, Logs: fakeLogs, LogToken: testLogToken})
	req := httptest.NewRequest(http.MethodGet, "/api/logs", nil)
	req.Header.Set(auth.ProxyUserHeader, testSubject)
	if rec := do(srv, req); rec.Code != http.StatusUnauthorized {
		t.Errorf("forwarded user: status = %d (%s), want 401", rec.Code, rec.Body)
	}
}

// threadLogFixture is a token-mode server over a real thread store, with the
// log kept in the same database unless noLogs.
type threadLogFixture struct {
	srv *Server
	st  *threads.Store
	db  *sql.DB
}

func newThreadLogFixture(t *testing.T, logToken string, noLogs bool) threadLogFixture {
	t.Helper()
	db := storetest.Open(t, 4)
	svc := auth.NewService(db, "token", testAdminToken)
	for _, subject := range []string{testSubject, otherSubject} {
		if _, err := svc.UpsertUser(context.Background(), subject, subject+"@example.invalid", false); err != nil {
			t.Fatalf("seed user %q: %v", subject, err)
		}
	}
	st := threads.NewStore(db)
	deps := Deps{Auth: svc, Threads: st, LogToken: logToken, Repos: fakeRepos{}}
	if !noLogs {
		ls := logstore.New(logstore.Options{})
		ls.Attach(context.Background(), db)
		t.Cleanup(ls.Close)
		deps.Logs = ls
	}
	return threadLogFixture{srv: NewServer(deps), st: st, db: db}
}

// logRow writes one stored log record straight into the table, as the
// writer would have; thread "" leaves the attr out. It answers the row id.
func (f threadLogFixture) logRow(t *testing.T, msg, thread string) int64 {
	t.Helper()
	attrs := map[string]string{"repo": "r"}
	if thread != "" {
		attrs["thread"] = thread
	}
	b, _ := json.Marshal(attrs)
	res, err := f.db.Exec(`INSERT INTO log_records (at, level, msg, attrs) VALUES (?, 'INFO', ?, ?)`,
		time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z"), msg, string(b))
	if err != nil {
		t.Fatalf("insert log record: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

func threadLogPath(th threads.Thread) string { return "/api/logs/threads/" + th.PublicID }

type threadLogBody struct {
	Thread   map[string]any    `json:"thread"`
	Messages []threads.Message `json:"messages"`
	Sources  []loggedSource    `json:"sources"`
	Feedback *struct {
		Verdict       int    `json:"verdict"`
		Expected      string `json:"expected"`
		UpToMessageID int64  `json:"upToMessageId"`
		UpdatedAt     string `json:"updatedAt"`
	} `json:"feedback"`
	Logs struct {
		Records []logstore.PageRecord `json:"records"`
		More    bool                  `json:"more"`
	} `json:"logs"`
}

func readThreadLog(t *testing.T, rec *httptest.ResponseRecorder) threadLogBody {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s), want 200", rec.Code, rec.Body)
	}
	var b threadLogBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return b
}

func recordIDs(recs []logstore.PageRecord) []int64 {
	out := []int64{}
	for _, r := range recs {
		out = append(out, r.ID)
	}
	return out
}

func TestLogThread_onlyTheLogTokenReads(t *testing.T) {
	f := newThreadLogFixture(t, testLogToken, false)
	th := answeredThread(t, f.st, otherSubject)
	path := threadLogPath(th)

	cases := []struct {
		name, bearer string
		want         int
	}{
		{"log token reads another subject's thread", testLogToken, http.StatusOK},
		{"no credentials", "", http.StatusUnauthorized},
		{"admin bearer", testAdminToken, http.StatusUnauthorized},
		{"wrong token", testLogToken + "x", http.StatusUnauthorized},
	}
	for _, c := range cases {
		rec := call(f.srv, http.MethodGet, path, c.bearer)
		if rec.Code != c.want {
			t.Errorf("%s: %d (%s), want %d", c.name, rec.Code, rec.Body, c.want)
		}
		if c.want == http.StatusUnauthorized && !strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf("%s: body %q is not a JSON error", c.name, rec.Body)
		}
	}
}

// A signed-in reader, admin or not, is no log token: the route never looks
// at a session.
func TestLogThread_aSignedInReaderIsRefused(t *testing.T) {
	// dev mode signs everyone in as an admin.
	deps, st, _ := testDeps(t)
	deps.LogToken = testLogToken
	th := answeredThread(t, st, testSubject)
	if rec := act(NewServer(deps), http.MethodGet, threadLogPath(th), ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("dev admin on own thread: %d (%s), want 401", rec.Code, rec.Body)
	}

	// proxy mode with an admin group and none sent: a plain reader.
	db := storetest.Open(t, 4)
	svc := auth.NewService(db, "proxy", "")
	svc.SetProxyAdminGroup("admins")
	st = threads.NewStore(db)
	if _, err := svc.UpsertUser(context.Background(), testSubject, "", false); err != nil {
		t.Fatal(err)
	}
	th = answeredThread(t, st, testSubject)
	srv := NewServer(Deps{Auth: svc, Threads: st, LogToken: testLogToken})
	req := httptest.NewRequest(http.MethodGet, threadLogPath(th), nil)
	req.Header.Set(auth.ProxyUserHeader, testSubject)
	if rec := do(srv, req); rec.Code != http.StatusUnauthorized {
		t.Errorf("signed-in non-admin on own thread: %d (%s), want 401", rec.Code, rec.Body)
	}
}

func TestLogThread_withoutALogTokenNothingReads(t *testing.T) {
	f := newThreadLogFixture(t, "", false)
	th := answeredThread(t, f.st, otherSubject)
	for _, bearer := range []string{testLogToken, testAdminToken, ""} {
		if rec := call(f.srv, http.MethodGet, threadLogPath(th), bearer); rec.Code != http.StatusUnauthorized {
			t.Errorf("bearer %q: %d, want 401", bearer, rec.Code)
		}
	}
}

func TestLogThread_unknownAddressIs404(t *testing.T) {
	f := newThreadLogFixture(t, testLogToken, false)
	rec := call(f.srv, http.MethodGet, "/api/logs/threads/AAAAAAAAAAAAAAAAAAAAAA", testLogToken)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "no such thread") {
		t.Errorf("%d %s, want 404 no such thread", rec.Code, rec.Body)
	}
}

// The whole thread, verbatim: an operator diagnosing a bad answer needs the
// words the reader typed, credential-shaped or not.
func TestLogThread_carriesTheThreadVerbatim(t *testing.T) {
	f := newThreadLogFixture(t, testLogToken, false)
	ctx := context.Background()
	question := "How does login work? password: hunter2-invented"
	th, m := answerTurn(t, f.st, otherSubject, question, "Like so [1].",
		citing(ask.Citation{Marker: 1, Repo: "r", Path: "a.go", StartLine: 1, EndLine: 2}))
	if err := f.st.SaveUsage(ctx, m.ID, []usage.Call{{Step: "answer", Model: "m", Prompt: 10, Completion: 5}}); err != nil {
		t.Fatalf("SaveUsage: %v", err)
	}
	if ok, err := f.st.SetFeedback(ctx, otherSubject, th.ID, -1, "Name the handler."); err != nil || !ok {
		t.Fatalf("SetFeedback: ok=%v err=%v", ok, err)
	}

	rec := call(f.srv, http.MethodGet, threadLogPath(th), testLogToken)
	b := readThreadLog(t, rec)

	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	if b.Thread["id"] != th.PublicID || b.Thread["title"] != th.Title {
		t.Errorf("thread = %v, want id %q title %q", b.Thread, th.PublicID, th.Title)
	}
	if len(b.Messages) != 1 || b.Messages[0].Question != question || b.Messages[0].Answer != "Like so [1]." {
		t.Fatalf("messages = %+v, want the turn verbatim", b.Messages)
	}
	if b.Messages[0].Usage == nil || len(b.Messages[0].Usage.Calls) != 1 {
		t.Errorf("usage = %+v, want the stored call priced", b.Messages[0].Usage)
	}
	if b.Feedback == nil || b.Feedback.Verdict != -1 || b.Feedback.Expected != "Name the handler." ||
		b.Feedback.UpdatedAt == "" || b.Feedback.UpToMessageID != m.ID {
		t.Errorf("feedback = %+v", b.Feedback)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "hunter2-invented") {
		t.Error("the question's text was redacted")
	}
	if strings.Contains(body, otherSubject) {
		t.Errorf("body carries the owner's subject: %s", body)
	}
	var raw map[string]map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &raw)
	if _, ok := raw["thread"]["ID"]; ok {
		t.Error("thread carries its row id")
	}
}

// A reader asking "did the helper come from the search or from the walk"
// gets it per source: the reason it was gathered for, and which marker cites
// it.
func TestLogThread_saysHowEachSourceWasGathered(t *testing.T) {
	f := newThreadLogFixture(t, testLogToken, false)
	th, m := answerTurn(t, f.st, otherSubject, "When is a case released?", "Like so [1][2].",
		citing(
			ask.Citation{Marker: 1, Repo: "lib", Path: "Rules.java", StartLine: 64, EndLine: 87},
			ask.Citation{Marker: 2, Repo: "lib", Path: "Rules.java", StartLine: 88, EndLine: 91},
			ask.Citation{Marker: 3, Repo: "lib", SHA: "aaa1111", Kind: ask.SourceCommit, Subject: "Start date"},
		),
		withSources(
			ask.Source{ChunkID: 1, Repo: "lib", Path: "Rules.java", StartLine: 64, EndLine: 87, Reason: "hit"},
			ask.Source{ChunkID: 2, Repo: "lib", Path: "Rules.java", StartLine: 88, EndLine: 91, Symbol: "isAfterStart",
				Reason: "reference:isAfterStart", Hop: 1},
			ask.Source{ChunkID: 3, Repo: "lib", Path: "Other.java", StartLine: 1, EndLine: 9, Reason: "reference:Other", Hop: 1},
			ask.Source{Kind: ask.SourceCommit, CommitID: 7, Repo: "lib", SHA: "aaa1111", Reason: "hit"},
		))

	rec := call(f.srv, http.MethodGet, threadLogPath(th), testLogToken)
	b := readThreadLog(t, rec)

	want := []loggedSource{
		{Ordinal: m.Ordinal, Marker: 1, Repo: "lib", Path: "Rules.java", StartLine: 64, EndLine: 87, Reason: "hit"},
		{Ordinal: m.Ordinal, Marker: 2, Repo: "lib", Path: "Rules.java", StartLine: 88, EndLine: 91,
			Symbol: "isAfterStart", Reason: "reference:isAfterStart", Hop: 1},
		{Ordinal: m.Ordinal, Repo: "lib", Path: "Other.java", StartLine: 1, EndLine: 9, Reason: "reference:Other", Hop: 1},
		{Ordinal: m.Ordinal, Marker: 3, Repo: "lib", SHA: "aaa1111", Reason: "hit"},
	}
	if !reflect.DeepEqual(b.Sources, want) {
		t.Errorf("sources =\n%+v\nwant\n%+v", b.Sources, want)
	}
}

// A record that cannot be read back fails the read: a thread log without
// its sources would answer "how was this gathered" with silence.
func TestLogThread_unreadableSourcesAre500(t *testing.T) {
	f := newThreadLogFixture(t, testLogToken, true)
	th := answeredThread(t, f.st, otherSubject)
	// The messages read only asks whether a row exists; the hop is read by
	// the sources read alone.
	if _, err := f.db.Exec(`ALTER TABLE message_sources DROP COLUMN hop`); err != nil {
		t.Fatalf("drop: %v", err)
	}
	if rec := call(f.srv, http.MethodGet, threadLogPath(th), testLogToken); rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d (%s), want 500", rec.Code, rec.Body)
	}
}

func TestLogThread_noVerdictIsNull(t *testing.T) {
	f := newThreadLogFixture(t, testLogToken, false)
	th := answeredThread(t, f.st, otherSubject)
	rec := call(f.srv, http.MethodGet, threadLogPath(th), testLogToken)
	b := readThreadLog(t, rec)
	if b.Feedback != nil || !strings.Contains(rec.Body.String(), `"feedback":null`) {
		t.Errorf("feedback = %s, want null", rec.Body)
	}
}

// Only this thread's records, matched whole: thread 1's are not thread 10's.
func TestLogThread_carriesOnlyThisThreadsRecords(t *testing.T) {
	f := newThreadLogFixture(t, testLogToken, false)
	th := answeredThread(t, f.st, otherSubject)
	id := strconv.FormatInt(th.ID, 10)

	a := f.logRow(t, "routed", id)
	f.logRow(t, "other thread", id+"0")
	f.logRow(t, "no thread", "")
	b := f.logRow(t, "answered", id)

	got := readThreadLog(t, call(f.srv, http.MethodGet, threadLogPath(th), testLogToken))
	if fmt.Sprint(recordIDs(got.Logs.Records)) != fmt.Sprint([]int64{a, b}) || got.Logs.More {
		t.Errorf("records %v more %v, want [%d %d] false", recordIDs(got.Logs.Records), got.Logs.More, a, b)
	}
	if got.Logs.Records[0].Msg != "routed" || got.Logs.Records[0].Attrs["thread"] != id {
		t.Errorf("first record = %+v", got.Logs.Records[0])
	}
}

func TestLogThread_keepsTheNewest500(t *testing.T) {
	f := newThreadLogFixture(t, testLogToken, false)
	th := answeredThread(t, f.st, otherSubject)
	id := strconv.FormatInt(th.ID, 10)
	var all []int64
	for i := range 503 {
		all = append(all, f.logRow(t, fmt.Sprintf("m%d", i), id))
	}

	got := readThreadLog(t, call(f.srv, http.MethodGet, threadLogPath(th), testLogToken))
	if fmt.Sprint(recordIDs(got.Logs.Records)) != fmt.Sprint(all[3:]) || !got.Logs.More {
		t.Errorf("got %d records (first %v) more %v, want the newest 500 ascending, more",
			len(got.Logs.Records), recordIDs(got.Logs.Records)[:1], got.Logs.More)
	}
}

func TestLogThread_withoutALogStoreTheRestStillComes(t *testing.T) {
	f := newThreadLogFixture(t, testLogToken, true)
	th := answeredThread(t, f.st, otherSubject)
	rec := call(f.srv, http.MethodGet, threadLogPath(th), testLogToken)
	b := readThreadLog(t, rec)
	if !strings.Contains(rec.Body.String(), `"logs":{"records":[],"more":false}`) {
		t.Errorf("logs = %s, want an empty page", rec.Body)
	}
	if len(b.Messages) != 1 || b.Thread["id"] != th.PublicID {
		t.Errorf("thread %v messages %d, want both", b.Thread, len(b.Messages))
	}
}

func TestLogThread_aDatabaseThatCannotAnswerIs500(t *testing.T) {
	f := newThreadLogFixture(t, testLogToken, true)
	th := answeredThread(t, f.st, otherSubject)
	_ = f.db.Close()
	if rec := call(f.srv, http.MethodGet, threadLogPath(th), testLogToken); rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestLogs_withoutAStoreAnswers503(t *testing.T) {
	srv := NewServer(Deps{Auth: auth.NewService(storetest.Open(t, 4), "token", testAdminToken),
		LogToken: testLogToken})
	if rec := call(srv, http.MethodGet, "/api/logs", testLogToken); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", rec.Code)
	}
}

package indexer

import (
	"context"
	"log/slog"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trick77/rongo/internal/gitrepo"
	"github.com/trick77/rongo/internal/repos"
	"github.com/trick77/rongo/internal/store/storetest"
)

// TestRun_aShutdownMidCycleIsNotAFailure: a cancelled run is the process
// ending, not a broken repository. It logged "poll cycle failed" at Error and
// tried to record the failure with the dead context, which failed too.
func TestRun_aShutdownMidCycleIsNotAFailure(t *testing.T) {
	// Given a repository whose index run sees the shutdown arrive, and one
	// after it the cycle never reaches
	db := storetest.Open(t, 1536)
	s := NewStateStore(db)
	if _, err := s.SyncSpecs(context.Background(), []repos.Spec{
		snapshotSpec("acme-core"), snapshotSpec("acme-web"),
	}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root := t.TempDir()
	cap := &capture{}
	p := NewPoller(PollerDeps{
		State: s,
		Git:   gitrepo.New(gitBin, root),
		Index: func(ctx context.Context, _ RepoState, _ string, _ []string) (Counts, error) {
			cancel()
			return Counts{}, ctx.Err()
		},
		Interval:   time.Hour,
		FirstDelay: time.Millisecond,
		Logger:     slog.New(cap),
	})
	extract(t, root, map[string]string{"a.go": "package a\n"})

	// When
	p.Run(ctx)

	// Then nothing reads as a failure, in the log or on the Repos page
	cap.mu.Lock()
	for _, r := range cap.records {
		if r.Level >= slog.LevelWarn {
			t.Errorf("logged %s %q at shutdown", r.Level, r.Message)
		}
	}
	cap.mu.Unlock()
	if st := stateOf(t, s, "acme-core"); st.LastError != "" {
		t.Errorf("LastError = %q, want none", st.LastError)
	}
}

// capture collects log records so a test can assert on what a run SAID, not
// only on what it wrote to the database. A silent healthy run is the defect
// these lines exist to fix, so it has to be a defect a test can see.
type capture struct {
	mu      sync.Mutex
	records []slog.Record
}

func (c *capture) Enabled(context.Context, slog.Level) bool { return true }

func (c *capture) Handle(_ context.Context, r slog.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, r.Clone())
	return nil
}

func (c *capture) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *capture) WithGroup(string) slog.Handler      { return c }

// find returns the first record with this message, and whether there was one.
func (c *capture) find(msg string) (slog.Record, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.records {
		if r.Message == msg {
			return r, true
		}
	}
	return slog.Record{}, false
}

func (c *capture) messages() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, r := range c.records {
		out = append(out, r.Message)
	}
	return out
}

// attr reads one attribute off a record.
func attr(r slog.Record, key string) (slog.Value, bool) {
	var v slog.Value
	var found bool
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == key {
			v, found = a.Value, true
			return false
		}
		return true
	})
	return v, found
}

func loggingPoller(t *testing.T, s *StateStore, idx IndexFunc) (*Poller, string, *capture) {
	t.Helper()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	root := t.TempDir()
	cap := &capture{}
	return NewPoller(PollerDeps{
		State:  s,
		Git:    gitrepo.New(gitBin, root),
		Index:  idx,
		Tokens: func(string) string { return "" },
		Logger: slog.New(cap),
	}), root, cap
}

// TestPollOnce_reportsWhatItIndexed: a successful index used to log nothing at
// all, so "the index is stale" and "the poller stopped running" produced
// identical output — none. The counts on the line are whole-repo totals, so
// `mode=incremental total_files=5000` needs `changed` beside it or it reads as
// five thousand files touched when one was.
func TestPollOnce_reportsWhatItIndexed(t *testing.T) {
	// Given
	db := storetest.Open(t, 1536)
	s := NewStateStore(db)
	ctx := context.Background()
	if _, err := s.SyncSpecs(ctx, []repos.Spec{snapshotSpec("acme-core")}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}
	// A big repository, so the two numbers cannot be confused for each other:
	// IndexRepo returns whole-repo totals, which is exactly why reading them as
	// the size of the run is wrong.
	index := func(context.Context, RepoState, string, []string) (Counts, error) {
		return Counts{Files: 5000, Chunks: 40000}, nil
	}
	p, root, cap := loggingPoller(t, s, index)
	extract(t, root, map[string]string{
		"a.go": "package a\n", "b.go": "package b\n", "c.go": "package c\n",
	})
	if err := p.PollOnce(ctx); err != nil {
		t.Fatalf("first PollOnce() err = %v", err)
	}
	full, ok := cap.find("repository indexed")
	if !ok {
		t.Fatalf("no 'repository indexed' line; logged %v", cap.messages())
	}
	for key, want := range map[string]string{"repo": "acme-core", "mode": "full"} {
		if got, found := attr(full, key); !found || got.String() != want {
			t.Errorf("%s = %v, want %q", key, got, want)
		}
	}
	for _, key := range []string{"sha", "total_files", "total_chunks", "took"} {
		if _, found := attr(full, key); !found {
			t.Errorf("'repository indexed' carries no %s", key)
		}
	}
	// A full run indexed everything, so a `changed` count would read as a diff
	// size that does not exist.
	if _, found := attr(full, "changed"); found {
		t.Error("'repository indexed' carries changed on a full run")
	}
	// The production handler is slog.NewJSONHandler, which encodes a
	// time.Duration as integer nanoseconds: `took` must be rendered first.
	finished, ok := cap.find("poll cycle finished")
	if !ok {
		t.Fatalf("no 'poll cycle finished' line; logged %v", cap.messages())
	}
	if got, _ := attr(finished, "took"); got.Kind() != slog.KindString || !strings.ContainsAny(got.String(), "smµn") {
		t.Errorf("took = %v (%v), want a string with a unit a person reads", got, got.Kind())
	}

	// When: one file of three changes
	cap.records = nil
	extract(t, root, map[string]string{"b.go": "package b // v2\n"})
	if err := p.PollOnce(ctx); err != nil {
		t.Fatalf("second PollOnce() err = %v", err)
	}

	// Then: one path changed, five thousand held. Both stated, neither able to
	// pass for the other.
	rec, ok := cap.find("repository indexed")
	if !ok {
		t.Fatalf("no 'repository indexed' line; logged %v", cap.messages())
	}
	if got, _ := attr(rec, "changed"); got.Int64() != 1 {
		t.Errorf("changed = %v, want 1", got)
	}
	if got, _ := attr(rec, "total_files"); got.Int64() != 5000 {
		t.Errorf("total_files = %v, want the whole repository's 5000", got)
	}
	if got, _ := attr(rec, "mode"); got.String() != "incremental" {
		t.Errorf("mode = %v, want incremental", got)
	}
}

// TestPollOnce_countsAFailureWithoutStoppingTheCycle: one unreachable
// repository must be visible as a failure AND leave the rest of the corpus
// reported.
func TestPollOnce_countsAFailureWithoutStoppingTheCycle(t *testing.T) {
	// Given: a snapshot whose drop was never extracted, beside a healthy one
	db := storetest.Open(t, 1536)
	s := NewStateStore(db)
	ctx := context.Background()
	if _, err := s.SyncSpecs(ctx, []repos.Spec{
		snapshotSpec("acme-core"),
		snapshotSpec("missing-drop"),
	}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}
	p, root, cap := loggingPoller(t, s, (&recordingIndex{}).fn)
	extract(t, root, map[string]string{"a.go": "package a\n"})

	// When
	if err := p.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce() err = %v", err)
	}

	// Then
	rec, ok := cap.find("poll cycle finished")
	if !ok {
		t.Fatalf("no 'poll cycle finished' line; logged %v", cap.messages())
	}
	for key, want := range map[string]int64{"checked": 2, "indexed": 1, "failed": 1} {
		got, found := attr(rec, key)
		if !found || got.Int64() != want {
			t.Errorf("%s = %v, want %d", key, got, want)
		}
	}
	failure, ok := cap.find("repository poll failed")
	if !ok {
		t.Fatal("no 'repository poll failed' line")
	}
	if got, _ := attr(failure, "repo"); got.String() != "missing-drop" {
		t.Errorf("failure names %v, want missing-drop", got)
	}
}

// TestPollOnce_neverLogsATokenOrACredential: these lines carry a clone_url and
// an error verbatim, and both are places a secret has leaked before.
func TestPollOnce_neverLogsATokenOrACredential(t *testing.T) {
	// Given: an https remote on a closed local port, so the clone carries the
	// token in its URL and fails at once, without DNS or network
	db := storetest.Open(t, 1536)
	s := NewStateStore(db)
	ctx := context.Background()
	if _, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "private", CloneURL: "https://127.0.0.1:1/acme/private.git",
			Branch: "main", TokenEnv: "TEST_FORGE_TOKEN", Enabled: true, Project: "private"},
	}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}
	p, _, cap := loggingPoller(t, s, (&recordingIndex{}).fn)
	// The token is asked for by its environment variable NAME: asking for the
	// repository name resolved every token to "" and fetched anonymously.
	var asked []string
	p.tokens = func(name string) string {
		asked = append(asked, name)
		return "ghp_supersecrettokenvalue0000000000000000" // ship:allow-secret: invented fixture
	}

	// When
	if err := p.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce() err = %v", err)
	}

	// Then
	if len(asked) != 1 || asked[0] != "TEST_FORGE_TOKEN" {
		t.Errorf("the poller asked for %v, want [TEST_FORGE_TOKEN]", asked)
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if !slices.ContainsFunc(cap.records, func(r slog.Record) bool { return r.Message == "repository poll failed" }) {
		t.Fatalf("the failure path did not run; logged %v", cap.records)
	}
	for _, r := range cap.records {
		var sb strings.Builder
		sb.WriteString(r.Message)
		r.Attrs(func(a slog.Attr) bool {
			sb.WriteString(" " + a.Key + "=" + a.Value.String())
			return true
		})
		if strings.Contains(sb.String(), "ghp_supersecret") {
			t.Fatalf("a log line carries the token: %s", sb.String())
		}
	}
}

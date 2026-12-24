// Command rongo serves the API and the embedded SPA.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // the image ships no zoneinfo; TZ from .env must load anyway

	kitauth "github.com/trick77/ship/kit/auth"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/ship/kit/run"
	"github.com/trick77/ship/kit/version"

	"github.com/trick77/rongo/internal/ask"
	"github.com/trick77/rongo/internal/auth"
	"github.com/trick77/rongo/internal/config"
	"github.com/trick77/rongo/internal/embed"
	"github.com/trick77/rongo/internal/exttools"
	"github.com/trick77/rongo/internal/gitrepo"
	"github.com/trick77/rongo/internal/history"
	"github.com/trick77/rongo/internal/httpapi"
	"github.com/trick77/rongo/internal/indexer"
	"github.com/trick77/rongo/internal/llm"
	"github.com/trick77/rongo/internal/logstore"
	"github.com/trick77/rongo/internal/memory"
	"github.com/trick77/rongo/internal/modules"
	"github.com/trick77/rongo/internal/release"
	"github.com/trick77/rongo/internal/repos"
	"github.com/trick77/rongo/internal/repostatus"
	"github.com/trick77/rongo/internal/retrieve"
	"github.com/trick77/rongo/internal/sourceview"
	"github.com/trick77/rongo/internal/store"
	"github.com/trick77/rongo/internal/symbols"
	"github.com/trick77/rongo/internal/threads"
)

// shutdownTimeout bounds the drain on a stop signal: in-flight requests get
// this long, then kit's Serve closes the server, answers still streaming
// included. The family's value.
const shutdownTimeout = 15 * time.Second

// hashPassword reads a password from stdin and prints its bcrypt hash, the
// value BACKEND_ADMIN_PASSWORD_HASH wants. Stdin, not an argument, so the
// plaintext never lands in a shell history or a process list.
func hashPassword(in io.Reader, out io.Writer) error {
	raw, err := io.ReadAll(io.LimitReader(in, 4096))
	if err != nil {
		return err
	}
	pw := strings.TrimRight(string(raw), "\r\n")
	if pw == "" {
		return errors.New("read an empty password from stdin")
	}
	hash, err := kitauth.HashPassword(pw)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, hash)
	return err
}

// setupLogging makes slog's default kit's ECS log on w, as every other service
// of the family writes it: one JSON object per line, for the log collector.
// secrets are masked in every line.
func setupLogging(w io.Writer, level string, secrets []string) error {
	_, err := logging.Setup(logging.Options{Level: level, LevelVar: "BACKEND_LOG_LEVEL",
		Format: logging.ECS, Service: "rongo", Writer: w, Redact: logstore.MaskSecrets(secrets)})
	return err
}

// ownSecrets are the process's own tokens, which no log line may show.
func ownSecrets(cfg config.Config) []string {
	return []string{cfg.LogToken, cfg.AdminToken, cfg.OIDCClientSecret, string(cfg.SessionKey)}
}

func main() {
	// Parsed before the config is read: hashing a password needs no
	// environment, and an operator setting rongo up has none yet.
	probe := flag.Bool("healthcheck", false, "probe /readyz and exit; used by the container healthcheck")
	hashPw := flag.Bool("hash-password", false, "read a password from stdin, print its bcrypt hash for BACKEND_ADMIN_PASSWORD_HASH, and exit")
	flag.Parse()
	if *hashPw {
		if err := hashPassword(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "hash-password: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	// At the default level until the config says which: a refused config is a
	// log line like any other.
	if err := setupLogging(os.Stderr, "", nil); err != nil {
		slog.Error("logging setup failed", logging.Err(err))
		os.Exit(1)
	}
	cfg, err := config.Load()
	if err != nil {
		slog.Error("configuration refused", logging.Err(err))
		os.Exit(1)
	}
	// The pattern syntax is internal/pathglob's, shared with repos.yaml, so
	// the check lives there and config stays a leaf. A malformed pattern
	// fails the boot: silently matching nothing would keep the excluded
	// content in the index while the setting looked right.
	selector, err := indexer.SelectorOf(cfg.IndexSelect())
	if err != nil {
		slog.Error("configuration refused", logging.Err(err))
		os.Exit(1)
	}

	if *probe {
		os.Exit(healthcheck(cfg.Addr))
	}

	// config already refused a level kit would not parse.
	secrets := ownSecrets(cfg)
	if err := setupLogging(os.Stderr, cfg.LogLevel, secrets); err != nil {
		slog.Error("configuration refused", logging.Err(err))
		os.Exit(1)
	}
	// Every record from info up is also kept for GET /api/logs, whatever the
	// stderr level. It queues from here and is written once the database is
	// attached below; the process's own tokens are masked in it too.
	logs := logstore.New(logstore.Options{Secrets: secrets})
	slog.SetDefault(slog.New(logs.Handler(slog.Default().Handler())))

	tools, err := exttools.Resolve()
	if err != nil {
		slog.Error("required external tool missing or wrong", logging.Err(err))
		os.Exit(1)
	}
	slog.Info("external tools resolved", "git", tools.Git, "ctags", tools.Ctags)

	// Both model clients before the database is touched, so a missing
	// endpoint variable stops the boot where a config error would: with
	// nothing migrated, purged or swept.
	embedder, models, err := newModelClients(cfg, llm.Config{})
	if err != nil {
		slog.Error("model endpoint", logging.Err(err))
		os.Exit(1)
	}

	// ctx is the process-wide root: startup work, the background workers and
	// the server all hang off it, and a stop signal ends it, so Ctrl-C during
	// a slow boot (OIDC discovery, the first migration) ends that too.
	ctx, stop := run.Context(context.Background())
	defer stop()

	if err := os.MkdirAll(filepath.Dir(cfg.DBPath), 0o750); err != nil {
		slog.Error("create data directory", logging.Err(err))
		os.Exit(1)
	}

	db, err := store.Open(cfg.DBPath)
	if err != nil {
		slog.Error("open database", logging.Err(err))
		os.Exit(1)
	}
	defer func() { _ = db.Close() }()
	if err := migrateForModel(db); err != nil {
		slog.Error("prepare database", logging.Err(err))
		os.Exit(1)
	}
	// Deferred after db.Close, so it runs first: the final flush still has
	// its database.
	logs.Attach(ctx, db)
	defer logs.Close()
	// fail ends the boot or the run from here on. os.Exit skips the deferred
	// Close, and the record saying why is the one a reader of the stored log
	// is after.
	fail := func() {
		logs.Close()
		os.Exit(1)
	}
	// A title call cannot outlive the process that started it, so a thread
	// still waiting for one was orphaned by the last shutdown. Left pending it
	// would hold "New question" in its header for good.
	threadStore := threads.NewStore(db)
	if err := threadStore.SettleTitles(ctx); err != nil {
		slog.Error("settle orphaned thread titles", logging.Err(err))
		fail()
	}
	// The same for the turns themselves: a row still unfinished now was left
	// by a crash, and a share's ceiling sits below the oldest unfinished row,
	// so an orphan would hold every later turn off the public page for good.
	if n, err := threadStore.FailOrphaned(ctx); err != nil {
		slog.Error("fail orphaned turns", logging.Err(err))
		fail()
	} else if n > 0 {
		slog.Warn("marked turns left unfinished by the last shutdown as failed", "turns", n)
	}
	authSvc := auth.NewService(db, string(cfg.AuthMode), cfg.AdminToken)
	// kit's signed cookie in the modes that sign in: the claims travel in it,
	// so there is no session table and nothing to sweep.
	var sessions *kitauth.Sessions
	if cfg.SessionKey != nil {
		if sessions, err = auth.NewSessions(cfg.SessionKey, cfg.CookieSecure, cfg.OIDCAdminGroup); err != nil {
			slog.Error("session cookie", logging.Err(err))
			fail()
		}
		authSvc.SetSessions(sessions)
	}
	if cfg.AuthMode == config.AuthModePassword {
		if err := authSvc.SetPasswordAccount(cfg.AdminUser, cfg.AdminPasswordHash); err != nil {
			slog.Error("password account", logging.Err(err))
			fail()
		}
	}
	authSvc.SetOIDCAdminGroup(cfg.OIDCAdminGroup)
	authSvc.SetProxyAdminGroup(cfg.ProxyAdminGroup)

	// Built before the list is synced: a repository that left the list is purged
	// from the database, and its checkout has to go with it.
	gitClient := gitrepo.New(tools.Git, cfg.RepoRoot).WithAuth(gitrepo.Auth{
		SSHKey: cfg.GitSSHKey, SSHKnownHosts: cfg.GitSSHKnownHosts, CAFile: cfg.GitCAFile,
	})

	// An INVALID repos.yaml stops the server. A MISSING one does not.
	//
	// The two used to be one case, and both only warned. That is a worse trade
	// than it looks, and it cost an evening to learn: a file that fails to parse
	// leaves the previous list in the database untouched, so rongo comes up
	// serving a complete, confident, arbitrarily stale corpus while indexing
	// sits idle. Nothing in the UI says the configuration was refused — the
	// Repos page cannot report a file it never loaded, it can only show what the
	// database still holds, which is the LAST good file. The symptom reaching
	// the operator was a `uses` arrow pointing the wrong way, nine hours after a
	// stray character on line one had frozen everything.
	//
	// So: a file that is present and wrong is an operator mistake that has to be
	// fixed now, and refusing to boot is the only signal that cannot be missed.
	// Under compose this restarts in a loop, which is loud, which is the point.
	//
	// A file that is ABSENT is a different fact — a first run before conf/ has
	// been populated, or a mount that is not there yet. rongo comes up, because
	// an existing index still answers questions and taking the server down over
	// a mount that has not appeared yet would be the worse trade. But it does
	// NOT poll: the poller reads state.Active() out of the DATABASE, so with a
	// populated one it would happily go on fetching the PREVIOUS list, refreshing
	// last_run_at, and reporting "Index current" for a configuration nobody can
	// see — the exact deception this whole change exists to remove, just reached
	// by the other door. Not polling is what makes "indexing is idle" true, and
	// a frozen last_run_at is then the honest signal on the Repos page.
	//
	// listLoaded gates that below. It is the single fact the rest of the boot
	// needs: whether what is in the database came from the file on disk.
	state := indexer.NewStateStore(db)
	listLoaded := false
	// Each repository's index rules, for the pipeline. repos.yaml is read at
	// start only, so this is the whole of them until the next one.
	var rules map[string]repos.Index
	// The branch patterns, for the poller, by the same reasoning.
	var patterns map[string]*repos.BranchPattern
	if specs, err := repos.Load(cfg.ReposFile); errors.Is(err, fs.ErrNotExist) {
		slog.Warn("no repository list; not indexing, and answers come from whatever was indexed before",
			"path", cfg.ReposFile)
	} else if err != nil {
		slog.Error("repository list is invalid; refusing to start rather than run on a stale one",
			"path", cfg.ReposFile, logging.Err(err))
		fail()
	} else if synced, err := state.SyncSpecs(ctx, specs); err != nil {
		slog.Error("recording the repository list failed", logging.Err(err))
		fail()
	} else {
		// The checkout is left to the poller: its origin check re-clones one
		// that points at the old remote.
		for _, name := range synced.Reset {
			slog.Info("clone_url changed; index reset", "repo", name)
		}
		purged := synced.Purged
		for _, p := range purged {
			slog.Info("repository left the list; index purged", "repo", p.Name)
			// A snapshot's directory is an archive the operator extracted by
			// hand into the repository root. rongo did not create it and does
			// not delete it: the index is what governs answers, and destroying
			// somebody's unpacked source to tidy up after a YAML edit is not a
			// trade this makes. Re-adding the entry indexes it again from what
			// is still on disk.
			if p.Snapshot {
				slog.Info("the extracted snapshot directory was left in place",
					"repo", p.Name, "dir", filepath.Join(cfg.RepoRoot, p.Name))
				continue
			}
			// Not fatal. The index is already gone, which is what governs the
			// answers; a checkout left behind is disk, and exiting here would
			// turn a stale directory into a server that will not boot.
			if err := gitClient.RemoveCheckout(p.Name); err != nil {
				slog.Error("removing the purged checkout failed", "repo", p.Name, logging.Err(err))
			}
		}
		// A purged repository's vectors go with its index.
		if len(purged) > 0 {
			indexer.PruneEmbedCacheAndLog(ctx, db, slog.Default(), "purged", len(purged))
		}
		rules = indexer.RulesOf(specs)
		patterns = indexer.PatternsOf(specs)
		listLoaded = true
	}

	// vec0 never frees a deleted vector's storage, and every search reads all
	// of it (indexer.CompactVectors). Compacted here before anything reads,
	// and vacuumed only then: the rewrite blocks writers, which at boot is
	// nobody.
	indexer.LogVectorIndexAtBoot(ctx, db, slog.Default())

	// OUTSIDE the branch above, deliberately: every boot says what it holds,
	// including the one where the file was missing. That boot is exactly the one
	// where the question matters most — the database may carry a whole corpus
	// nobody just configured, and a silent start would leave the operator with
	// no way to tell an empty rongo from one serving a list that is no longer
	// on disk.
	//
	// Read back from the DATABASE, not from specs: the YAML says what was asked
	// for, this says what rongo actually holds — the resolved branch, the commit
	// it last indexed, how much of it, whether the last run failed, and the
	// declared uses edges.
	indexer.LogInventory(ctx, state, slog.Default(), cfg.ReposFile, listLoaded)

	pipeline := indexer.New(indexer.Deps{
		DB:       db,
		Git:      gitClient,
		Symbols:  symbols.NewExtractor(tools.Ctags),
		Embedder: embedder,
		Cache:    embed.NewCache(db, embed.Model, embed.Dim()),
		Writer:   indexer.NewWriter(db),
		Selector: selector,
		Rules:    rules,
		Chunk:    chunkOptions(cfg),
	})

	// The commit lane: the branch's first-parent history beside the file
	// index, written by the poller and read by a "what changed" turn.
	commits := history.New(db)
	poller := indexer.NewPoller(indexer.PollerDeps{
		State:        state,
		Git:          gitClient,
		Index:        pipeline.IndexRepo,
		History:      commits,
		HistoryDepth: cfg.HistoryDepth,
		Patterns:     patterns,
		// Tokens are read from the environment by the variable name the YAML
		// entry declared. The value never appears in repos.yaml.
		Tokens: os.Getenv,
	})

	// Indexing can be switched off for a deployment that only serves the UI.
	// The server still comes up and the Repos page still shows what is
	// configured; nothing is fetched or embedded.
	pollCtx, stopPolling := context.WithCancel(ctx)
	defer stopPolling()
	var workers sync.WaitGroup
	// Decided here, started below: the workers begin only after the last
	// step that can still exit the process before the server (provider
	// discovery), so a fetch or an index transaction is never killed by a
	// boot that failed for an unrelated reason. A listen that fails is the
	// one exception, and it stops the workers like a signal does.
	indexing := false
	switch {
	case cfg.IndexEnabled && !listLoaded:
		// No list on disk, but possibly a whole corpus in the database. The
		// poller reads state.Active() from that database, so starting it here
		// would fetch and re-index the PREVIOUS list, refresh every
		// last_run_at, and leave the Repos page reporting "Index current" for a
		// configuration that exists nowhere — which is the deception this
		// change exists to remove, reached by the other door. The index stays
		// and still answers; it simply stops moving, and a frozen last_run_at
		// is the honest signal.
		slog.Warn("not indexing: no repository list on disk",
			"path", cfg.ReposFile,
			"fix", "provide the file and restart; the existing index still answers until then")
	case cfg.IndexEnabled:
		// The exclusion list is read at start, and nothing else revisits files
		// an earlier run already embedded: an incremental run touches only
		// changed paths, and the poller idles while HEAD is unchanged. So the
		// list is applied to the existing index here, once per start. A
		// failure is logged, not fatal: the next poll still indexes correctly.
		// It runs on the poller's goroutine so the HTTP side comes up without
		// waiting for it, and so a shutdown cancels it like any other index work.
		indexing = true
	default:
		slog.Warn("indexing is disabled; no repository will be fetched or embedded",
			"fix", "set BACKEND_INDEX_ENABLED=true")
	}

	// The viewer and the answer pipeline read files through the same service:
	// the viewer shows a citation, the pipeline reads a process model whose
	// nodes were cited, both at the indexed commit under the same rules. A
	// thread reads its answers' sources back through it too, at the commit
	// each was read at, so a re-index since the answer changes nothing.
	source := sourceview.New(db, gitClient, cfg.IndexMaxFileBytes).WithCommits(gitClient)
	deps := httpapi.Deps{
		Auth:     authSvc,
		Repos:    repostatus.New(db, moduleOpts(cfg)),
		Threads:  threadStore.WithEvidence(source),
		Source:   source,
		Commit:   source,
		Sessions: sessions,
		Ready:    []httpx.Check{{Name: "database", Run: db.PingContext}},
		Logs:     logs,
		LogToken: cfg.LogToken,
	}
	// Discovery talks to the provider, so a rongo that cannot reach Authelia
	// fails here rather than coming up healthy and rejecting every login. The
	// timeout is its own: the boot context has no deadline, and an unreachable
	// provider would otherwise hang the process instead of reporting it.
	if cfg.AuthMode == config.AuthModeOIDC {
		discoverCtx, cancelDiscover := context.WithTimeout(ctx, 30*time.Second)
		oidcSvc, err := kitauth.NewOIDC(discoverCtx, oidcConfig(cfg))
		cancelDiscover()
		if err != nil {
			slog.Error("oidc provider discovery failed", "issuer", cfg.OIDCIssuer, logging.Err(err))
			fail()
		}
		deps.OIDC = oidcSvc
	}
	// Said at boot like the inventory is: the ceiling is what stops a turn
	// nobody bounded, and a host running without one should be able to see
	// that in its log rather than find out from a bill.
	if cfg.TurnMaxTokens > 0 {
		slog.Info("turn token ceiling", "max_tokens", cfg.TurnMaxTokens)
	} else {
		slog.Warn("turn token ceiling off", "max_tokens", 0)
	}
	// One short-gate call reorders a pool of sixty before the cut to twenty:
	// measured twice on the pinned corpus (unique gathered 0.905 → 0.952,
	// composition 4/5 → 5/5, flow corpus 27/30 → 28/30), see
	// docs/measurements/2026-09-11-arms-after-the-crossing.md. It stores
	// nothing; a call that fails or a reply it cannot read keeps the fused
	// order, so the gate lane going down never fails a search.
	retriever := retrieve.New(db, embedder)
	retriever.Reranker = retrieve.NewLLMReranker(models, retrieve.DefaultRerankPool)
	// The locate loop, on by default at three rounds. One round measured the
	// same files as three when grep admitted chunks by address; now grep shows
	// every matching line and the model decides, which takes a look, a narrowing
	// and a confirmation. BACKEND_LOCATE_ROUNDS=0 switches it off.
	gatherer := ask.NewGatherer(db, ask.GatherOptions{MaxHops: cfg.GatherMaxHops, TokenBudget: cfg.GatherTokenBudget})
	if cfg.LocateRounds > 0 {
		gatherer = gatherer.WithLocateLoop(models, retriever).WithLocateRounds(cfg.LocateRounds)
		slog.Info("locate loop on", "rounds", cfg.LocateRounds)
	}
	deps.Ask = ask.NewPipeline(
		models,
		retriever,
		gatherer,
		ask.NewRouter(models, db, cfg.RouteMargin, moduleOpts(cfg)),
	).WithModels(source).WithHistory(commits, time.Now).
		// The release turn: tags and ancestry from the checkouts, the
		// commits between two deployed versions from the lane.
		WithReleases(release.New(gitClient, db, poller.Depth()))
	// The reader's standing instructions. Nil leaves the understanding
	// prompt as it was before memory existed, which is what the eval
	// baseline compares against.
	if cfg.Memory {
		deps.Memory = memory.NewStore(db)
	}
	deps.Titler = func(ctx context.Context, question string, lang ask.Language) string {
		return ask.Title(ctx, models, question, lang)
	}
	deps.Suggester = func(ctx context.Context, question, answer string, audience ask.Audience,
		sources []ask.Source, scope ask.Scope, lang ask.Language,
	) []string {
		return ask.Followups(ctx, models, question, answer, audience, sources, scope, lang)
	}
	// Only a poller that runs takes re-index requests: with indexing off, or
	// no list loaded, a request would be accepted, queued on the row and
	// served by nobody, and the page would show it queued for good.
	if indexing {
		deps.Reindex = poller
	}
	srv := httpapi.NewServer(deps)

	if indexing {
		workers.Add(1)
		go func() {
			defer workers.Done()
			pipeline.SweepAll(pollCtx, state)
			poller.Run(pollCtx)
		}()
	}
	// kit's server: header and idle timeouts, no WriteTimeout (an answer
	// streams for minutes). serve returns when ctx ends and the drain is done,
	// or when the listen fails. Then the background workers are stopped and
	// waited for, so a shutdown cannot leave a git command or a half-written
	// transaction behind.
	err = serve(ctx, httpx.NewServer(cfg.Addr, srv), cfg.AuthMode)
	stopPolling()
	workers.Wait()
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		// The drain outlasted the limit: kit closed the server, answers still
		// streaming with it. A stop that took too long, not a failure; the cut
		// turns are failed at the next boot (FailOrphaned).
		slog.Warn("answers still streaming were cut short", "limit", shutdownTimeout)
	case err != nil:
		slog.Error("server failed", logging.Err(err))
		fail()
	}
	slog.Info("stopped")
}

// serve runs srv until ctx ends and logs started once the port is bound: a
// taken port logs none.
func serve(ctx context.Context, srv *http.Server, mode config.AuthMode) error {
	return httpx.ServeReady(ctx, srv, shutdownTimeout, func(net.Addr) {
		slog.Info("started", "addr", srv.Addr, "auth_mode", string(mode), "version", version.String())
	})
}

// healthcheck is the container probe's exit code. Readiness, not liveness:
// Traefik routes on the container's health and Docker never restarts an
// unhealthy one, so the failure that matters is a process that serves but
// cannot reach its database. Under Kubernetes the manifest's probes take
// over: liveness on /healthz, readiness on /readyz.
func healthcheck(addr string) int {
	return httpx.Healthcheck(httpx.LocalURL(addr, "/readyz"))
}

// oidcConfig is kit's OIDC flow as rongo runs it. No Group: admin is decided
// from the ID token's groups at session time, never a login gate.
func oidcConfig(cfg config.Config) kitauth.OIDCConfig {
	return kitauth.OIDCConfig{
		Issuer:       cfg.OIDCIssuer,
		ClientID:     cfg.OIDCClientID,
		ClientSecret: cfg.OIDCClientSecret,
		RedirectURL:  cfg.OIDCRedirectURL,
		// Not kit's default: an Authelia client that does not list the groups
		// scope refuses the whole request. Groups come off the ID token
		// (auth.Claims) through claims_policy 'legacy'.
		Scopes: []string{"openid", "profile", "email"},
		// rongo_oidc_state and the rest: a sibling app on the parent domain
		// must not overwrite a half-finished login.
		CookiePrefix: "rongo_",
		Secure:       cfg.CookieSecure,
	}
}

// chunkOptions applies the comment switch to the default sizing. Comments are
// kept unless BACKEND_INDEX_COMMENTS=0: the search lanes then carry code only,
// while chunks.raw_text keeps the untouched source for citations.
func chunkOptions(cfg config.Config) indexer.ChunkOptions {
	o := indexer.DefaultChunkOptions()
	o.StripComments = !cfg.IndexComments
	return o
}

// moduleOpts are the clustering constants. The Repos page and the routing layer
// must be given the same ones, or the count on the page describes a cut nobody
// searches against.
func moduleOpts(cfg config.Config) modules.Opts {
	return modules.Opts{MinChunks: cfg.ModuleMinChunks, MaxChunks: cfg.ModuleMaxChunks}
}

// newModelClients builds the embedder and the chat client. The endpoints are
// the env vars each model's llmwire profile names, read by llmwire; a missing
// one comes back named.
//
// One embedder for indexing and for the query side of every answer. It is
// needed whether or not indexing is on, so a missing variable is fatal either
// way. The chat client is always wired: a rongo that indexes but cannot
// answer is not a mode anyone wants to be in by accident. Its Timeout bounds
// one whole call, body included. The answer streams for as long as its
// budget takes, hidden reasoning counted, and a short default would cut a
// slow model mid-answer; config.DefaultLLMTimeout carries the arithmetic.
// The idle watchdog, not this one, is what catches a
// stalled upstream.
//
// chat carries what the environment does not: nothing in production, a
// synthetic registry and a fake's variables in a test.
func newModelClients(cfg config.Config, chat llm.Config) (*embed.Client, *llm.Client, error) {
	embedder, err := embed.NewClient(embed.Config{}, nil)
	if err != nil {
		return nil, nil, err
	}
	// The lanes are profile ids; llm.NewClient refuses one the registry does
	// not know or that cannot do its lane's work, naming the models that
	// could, before the database is touched. Logged here whether set or not:
	// which model answers is the first thing anyone reading a quality
	// complaint wants to know.
	chat.Timeout = cfg.LLMTimeout
	chat.TurnMaxTokens = cfg.TurnMaxTokens
	chat.Answer = cfg.LLMModel
	chat.Gate = cfg.LLMGateModel
	chat.GateTemperature = cfg.LLMGateTemperature
	chat.AnswerReasoning = cfg.LLMReasoning
	models, err := llm.NewClient(chat, nil)
	if err != nil {
		return nil, nil, err
	}
	gateTemp := "default"
	if cfg.LLMGateTemperature != nil {
		gateTemp = fmt.Sprint(*cfg.LLMGateTemperature)
	}
	answerReasoning := "unpinned (default; balanced where no knob outruns the timeout)"
	if cfg.LLMReasoning != "" {
		answerReasoning = cfg.LLMReasoning
	}
	slog.Info("model lanes",
		"answer", models.Deployment(llm.LaneAnswer), "gate", models.Deployment(llm.LaneGate),
		"answer_reasoning", answerReasoning, "gate_temperature", gateTemp, "timeout", cfg.LLMTimeout)
	return embedder, models, nil
}

// migrateForModel applies the migrations at embed.Model's vector width and
// then refuses a database built at any other. The vec0 table's width is
// fixed when the file is created, so a build with a different embedding
// model pointed at an existing file fails here, loudly, rather than with a
// rejected insert on every chunk much later — and, worse, a semantic lane
// that silently answers nothing.
func migrateForModel(db *sql.DB) error {
	if err := store.Migrate(db, embed.Dim()); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	built, err := store.BuiltDim(db)
	if err != nil {
		return fmt.Errorf("read the vector table's dimension: %w", err)
	}
	if built != embed.Dim() {
		return fmt.Errorf("this database was built for a different embedding model: built %d wide, %s is %d wide; point BACKEND_DB_PATH at a fresh file, or run the build this database was made with",
			built, embed.Model, embed.Dim())
	}
	return nil
}

package indexer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path"

	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/rongo/internal/edges"
	"github.com/trick77/rongo/internal/gitrepo"
	"github.com/trick77/rongo/internal/repodeps"
	"github.com/trick77/rongo/internal/repos"
	"github.com/trick77/rongo/internal/symbols"
	"github.com/trick77/rongo/internal/units"
)

// GitClient is the part of gitrepo.Client the pipeline uses.
type GitClient interface {
	ListPaths(ctx context.Context, spec repos.Spec, sha string) ([]string, error)
	ListEntries(ctx context.Context, spec repos.Spec, sha string) ([]gitrepo.Change, error)
	ChangedEntries(ctx context.Context, spec repos.Spec, fromSHA, toSHA string) ([]gitrepo.Change, error)
	ReadFile(ctx context.Context, spec repos.Spec, sha, path string) ([]byte, error)
}

// SymbolExtractor is symbols.Extractor, as an interface so a test can make one
// file fail without a broken ctags on the machine.
type SymbolExtractor interface {
	Extract(ctx context.Context, path string, body []byte) ([]symbols.Symbol, error)
}

// Embedder turns texts into vectors, aligned to input order.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// VectorCache is the content-hash embedding cache.
type VectorCache interface {
	Get(ctx context.Context, hashes []string) (map[string][]float32, error)
	// PutAll stores the vectors of one embedding call together: one
	// transaction, not one autocommit per vector.
	PutAll(ctx context.Context, hashes []string, vecs [][]float32) error
}

// Deps are the pipeline's collaborators.
type Deps struct {
	DB       *sql.DB
	Git      GitClient
	Symbols  SymbolExtractor
	Embedder Embedder
	Cache    VectorCache
	Writer   *Writer
	Selector *Selector
	// Rules are each repository's `index:` block, by name (RulesOf), applied
	// on top of Selector to that repository alone.
	Rules  map[string]repos.Index
	Chunk  ChunkOptions
	Logger *slog.Logger
}

// Indexer runs the indexing pipeline for one repository at one commit.
type Indexer struct {
	db       *sql.DB
	git      GitClient
	symbols  SymbolExtractor
	embedder Embedder
	cache    VectorCache
	writer   *Writer
	selector *Selector
	rules    map[string]repos.Index
	chunk    ChunkOptions
	log      *slog.Logger
}

// New builds an Indexer, filling in the defaults.
func New(d Deps) *Indexer {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Selector == nil {
		d.Selector = NewSelector(DefaultSelectOptions())
	}
	// Field by field, not struct by struct: replacing the whole struct would
	// discard StripComments for a caller who set only that, and the cost of
	// noticing is a full re-embed of the corpus.
	if def := DefaultChunkOptions(); d.Chunk.TargetTokens <= 0 {
		d.Chunk.TargetTokens = def.TargetTokens
		if d.Chunk.MaxTokens <= 0 {
			d.Chunk.MaxTokens = def.MaxTokens
		}
		if d.Chunk.OverlapTokens <= 0 {
			d.Chunk.OverlapTokens = def.OverlapTokens
		}
	}
	return &Indexer{
		db: d.DB, git: d.Git, symbols: d.Symbols, embedder: d.Embedder,
		cache: d.Cache, writer: d.Writer, selector: d.Selector, rules: d.Rules,
		chunk: d.Chunk, log: d.Logger,
	}
}

// IndexRepo indexes one repository at sha. paths is nil for a full index and
// carries the changed paths for an incremental one.
//
// The returned Counts are the repository's TOTALS after the run, not this run's
// delta: they go straight onto repo_state, where the Repos page reads them as
// the size of the whole index. An incremental run reporting "2 files" would
// read as a corpus that had shrunk to two files.
func (ix *Indexer) IndexRepo(ctx context.Context, st RepoState, sha string, paths []string) (Counts, error) {
	spec := repos.Spec{Name: st.Name, CloneURL: st.CloneURL, Branch: st.Branch, Enabled: true}

	targets, err := ix.targets(ctx, spec, st, sha, paths)
	if err != nil {
		return Counts{}, err
	}
	run, tree, err := ix.forRun(ctx, spec, st, sha, paths, targets)
	if err != nil {
		return Counts{}, err
	}
	return run.indexTargets(ctx, spec, st, sha, paths, targets, tree)
}

// indexTargets is IndexRepo once the targets and the repository's rules are
// known. tree is the listing at sha when a version directory came or went,
// and the rows outside targets have to be reconciled; nil otherwise.
func (ix *Indexer) indexTargets(ctx context.Context, spec repos.Spec, st RepoState, sha string, paths []string, targets, tree []target) (Counts, error) {
	read, done := ix.reader(ctx, spec)
	defer done()

	declared := ix.syncStructure(ctx, spec, st, sha, read)

	if paths == nil {
		// A full run reads the tree at sha and nothing else, so a file the
		// index holds from an earlier commit and the tree no longer has
		// would stay — retrieved, cited at a commit it is not in — for good:
		// every later diff runs from sha and never names it. On a first
		// sight there is nothing to retire; on a requested re-index there
		// may be.
		keep := make(map[string]bool, len(targets))
		for _, tg := range targets {
			keep[tg.path] = true
		}
		if err := ix.writer.DeleteFilesNotIn(ctx, st.Name, keep); err != nil {
			return Counts{}, err
		}
	}

	for _, tg := range targets {
		if ctx.Err() != nil {
			return Counts{}, ctx.Err()
		}
		// Not a file is treated like a deletion: a symlink that replaced a
		// file takes its rows away, and one that was never indexed costs a
		// no-op delete. The mode is unknown ("") only where a caller handed
		// over bare paths; those are read like any file.
		if tg.deleted || (tg.mode != "" && !gitrepo.Indexable(tg.mode)) {
			if err := ix.writer.DeleteFile(ctx, st.Name, tg.path); err != nil {
				return Counts{}, err
			}
			continue
		}
		if err := ix.indexOne(ctx, spec, st, sha, tg, read); err != nil {
			return Counts{}, err
		}
	}
	if tree != nil {
		if err := ix.reconcile(ctx, spec, st, sha, targets, tree, read); err != nil {
			return Counts{}, err
		}
	}
	ix.linkUnits(ctx, st, declared)
	// The run replaced chunks; their old vectors, and those of a reset that
	// preceded it, go now.
	PruneEmbedCacheAndLog(ctx, ix.db, ix.log, "repo", st.Name)
	// The replaced chunks left their vectors' storage behind in chunks_vec.
	// Compacting here would lock out live turns; the next boot does it.
	WarnVectorBloat(ctx, ix.db, ix.log, "repo", st.Name)
	return ix.totals(ctx, st.Name)
}

// readFile reads one path at one commit. A blob over limit bytes, when limit
// is non-zero, may be refused with a *gitrepo.TooLargeError; only the batch
// reader can refuse before holding it, the slow way reads whole.
type readFile func(ctx context.Context, spec repos.Spec, sha, path string, limit int64) ([]byte, error)

// unlimited is a GitClient read as a readFile: it cannot refuse unread.
func unlimited(read func(ctx context.Context, spec repos.Spec, sha, path string) ([]byte, error)) readFile {
	return func(ctx context.Context, spec repos.Spec, sha, path string, _ int64) ([]byte, error) {
		return read(ctx, spec, sha, path)
	}
}

// batchGit is a git that can keep one process open for all of a run's reads.
// gitrepo.Client is one; a test's fake need not be.
type batchGit interface {
	NewReader(ctx context.Context, spec repos.Spec) (*gitrepo.Reader, error)
}

// reader is how this run reads files, and what to call when the run is over.
// One git process for the whole run where the git offers it: a process per
// file was a third of what a file costs outside embedding. Where it does not,
// the process will not start, or it dies under the run, the run reads a file
// at a time as it always did: one process lost must not fail every file after
// it, and the next poll with them.
//
// The returned read is for the run's own goroutine.
func (ix *Indexer) reader(ctx context.Context, spec repos.Spec) (readFile, func()) {
	bg, ok := ix.git.(batchGit)
	if !ok {
		ix.log.Debug("git offers no batch reader; reading a file at a time", "repo", spec.Name)
		return unlimited(ix.git.ReadFile), func() {}
	}
	r, err := bg.NewReader(ctx, spec)
	if err != nil {
		ix.log.Warn("batch reader not started; reading a file at a time", "repo", spec.Name, logging.Err(err))
		return unlimited(ix.git.ReadFile), func() {}
	}
	return ix.untilLost(r.ReadFileLimited, unlimited(ix.git.ReadFile)), func() { _ = r.Close() }
}

// untilLost reads through batch until it reports the reader gone, and a file
// at a time from then on, the file that found it out included.
func (ix *Indexer) untilLost(batch, single readFile) readFile {
	lost := false
	return func(ctx context.Context, spec repos.Spec, sha, path string, limit int64) ([]byte, error) {
		if !lost {
			body, err := batch(ctx, spec, sha, path, limit)
			// Only a reader that is gone, and never a run that was
			// cancelled: that one ends here.
			if !errors.Is(err, gitrepo.ErrReaderBroken) || ctx.Err() != nil {
				return body, err
			}
			lost = true
			ix.log.Warn("batch reader lost; reading a file at a time", "repo", spec.Name, logging.Err(err))
		}
		return single(ctx, spec, sha, path, limit)
	}
}

// structure is what the manifests said, carried from before the file pass to
// after it: the import-level links between nx units are read out of the
// indexed chunks, so they can only be written once the files are in.
// scanned is false when the tree could not be listed, which keeps the
// previous units in place rather than clearing them.
type structure struct {
	scanned bool
	units   []units.Unit
	deps    []units.Dep
	// mods is each go.mod's text by path, for repo_deps.
	mods    map[string][]byte
	aliases map[string]string
	// unread is a manifest that could not be read: the coordinates found
	// are then not the whole of them.
	unread bool
}

// syncStructure records what this repository publishes and pulls (repo_deps)
// and what it is built from (units, unit_deps). A failure here is logged and
// swallowed: both tables are routing and prompt hints, and losing them
// degrades a clarification decision or a sentence of the answer. Failing the
// index run over it would take the whole repository out of search for a
// manifest problem.
func (ix *Indexer) syncStructure(ctx context.Context, spec repos.Spec, st RepoState, sha string, readAt readFile) structure {
	paths, err := ix.git.ListPaths(ctx, spec, sha)
	if err != nil {
		ix.log.Warn("list paths for repo_deps failed", "repo", st.Name, logging.Err(err))
		return structure{}
	}
	// A manifest under node_modules/, third_party/ or a build directory is
	// not this repository's: the file selector skips those paths, and so
	// does the structure scan.
	paths = ownPaths(paths)
	// Unlimited: a manifest is read for structure whatever the file ceiling.
	// A failed read is noted apart from a manifest that parses badly: the
	// one is transient, the other says the same thing every run.
	unread := false
	read := func(p string) ([]byte, error) {
		body, err := readAt(ctx, spec, sha, p, 0)
		if err != nil {
			unread = true
		}
		return body, err
	}
	mods := map[string][]byte{}
	for _, p := range paths {
		if path.Base(p) != "go.mod" {
			continue
		}
		body, err := read(p)
		if err != nil {
			ix.log.Warn("read go.mod failed", "repo", st.Name, "path", p, logging.Err(err))
			continue
		}
		mods[p] = body
	}

	us, deps, skipped := units.Scan(st.Name, paths, read)
	for _, s := range skipped {
		ix.log.Warn("manifest skipped", "repo", st.Name, "manifest", s)
	}
	aliases := units.Aliases(paths, read)
	return structure{scanned: true, units: us, deps: deps, mods: mods, aliases: aliases, unread: unread}
}

// linkUnits writes what the manifests said: the repository's units, every
// edge between them (the declared ones and the ones only the source shows)
// and its repo_deps coordinates, once the source is indexed. One step,
// after the files: the previous structure stands until the new one is
// whole, so a question asked mid-run reads a complete structure rather than
// units with no edges, or repo_deps at a commit the units are not at. Same
// policy as syncStructure: logged, never fatal.
func (ix *Indexer) linkUnits(ctx context.Context, st RepoState, s structure) {
	if !s.scanned {
		return
	}
	var publishes, requires []string
	for _, u := range s.units {
		if u.Publishes != "" {
			publishes = append(publishes, u.Publishes)
		}
	}
	for _, d := range s.deps {
		if d.Coordinate != "" {
			requires = append(requires, d.Coordinate)
		}
	}
	// The rows follow the tree, a tree with no manifest left clearing them.
	// A manifest that could not be read keeps the previous rows whole: a
	// partial rewrite would drop its coordinates over a transient failure.
	if !s.unread {
		if err := repodeps.SyncWith(ctx, ix.db, st.Name, s.mods, publishes, requires); err != nil {
			ix.log.Warn("sync repo_deps failed", "repo", st.Name, logging.Err(err))
		}
	}
	deps := s.deps
	imports, err := units.ImportDeps(ctx, ix.db, st.Name, s.units, s.aliases)
	if err != nil {
		ix.log.Warn("link unit imports failed", "repo", st.Name, logging.Err(err))
	}
	deps = append(deps, imports...)
	if err := units.Sync(ctx, ix.db, st.Name, s.units, deps); err != nil {
		ix.log.Warn("sync units failed", "repo", st.Name, logging.Err(err))
	}
}

// target is one path this run has to deal with, and whether it is gone.
type target struct {
	path    string
	deleted bool
	// mode is the tree entry's mode, "" when unknown (bare paths handed over
	// by a caller with no diff to read it from).
	mode string
	// size is the blob's size from the listing, 0 when unknown.
	size int64
}

// targets resolves what to work on. A full run lists the tree; an incremental
// one re-reads the diff's STATUS and modes, because the poller hands over path
// names only and --name-only cannot say whether a path was modified or
// removed. Guessing from a failed read would conflate a broken checkout with
// deleted code and silently drop files that still exist.
func (ix *Indexer) targets(ctx context.Context, spec repos.Spec, st RepoState, sha string, paths []string) ([]target, error) {
	if paths == nil {
		all, err := ix.git.ListEntries(ctx, spec, sha)
		if err != nil {
			return nil, err
		}
		out := make([]target, 0, len(all))
		for _, e := range all {
			out = append(out, target{path: e.Path, mode: e.Mode, size: e.Size})
		}
		return out, nil
	}
	changed := map[string]gitrepo.Change{}
	if st.LastSHA != "" {
		changes, err := ix.git.ChangedEntries(ctx, spec, st.LastSHA, sha)
		if err != nil {
			return nil, err
		}
		for _, c := range changes {
			changed[c.Path] = c
		}
	}
	out := make([]target, 0, len(paths))
	for _, p := range paths {
		c := changed[p]
		out = append(out, target{path: p, deleted: c.Deleted, mode: c.Mode, size: c.Size})
	}
	return out, nil
}

// indexOne runs one file through the pipeline: read, select, symbols, chunk,
// cache, embed, write.
func (ix *Indexer) indexOne(ctx context.Context, spec repos.Spec, st RepoState, sha string, tg target, read readFile) error {
	path := tg.path
	lang := LanguageOf(path)
	// The verdicts the path alone decides come before the read: an excluded
	// or vendored file used to be read, redacted and scanned for credentials
	// before it was skipped. Recorded with no size, since nothing was read.
	if decision, detail, decided := ix.selector.SelectPath(path); decided {
		ix.log.Debug("file not indexed", "repo", st.Name, "path", path,
			"reason", string(decision), "detail", detail)
		return ix.writer.RecordSkipped(ctx, st.Name, path, sha, lang, string(decision), 0)
	}
	// So do the ceilings, on the size git listed: the body check came after
	// git had handed over every byte, and one 2 GB artifact took the poller
	// down. An unknown size is refused by the reader instead, unread.
	if decision, detail, decided := ix.selector.SelectSize(path, tg.size); decided {
		return ix.recordUnread(ctx, st, path, sha, lang, decision, detail, tg.size)
	}
	body, err := read(ctx, spec, sha, path, ix.selector.MaxBytes())
	var tooLarge *gitrepo.TooLargeError
	if errors.As(err, &tooLarge) {
		return ix.recordUnread(ctx, st, path, sha, lang, SkipTooLarge, tooLargeDetail, tooLarge.Size)
	}
	if err != nil {
		// A submodule pointer or a symlink never gets here: targets drops
		// them by mode. What is left is a real read failure, and it fails
		// the run so last_sha does not advance and the next poll retries.
		// Logged and skipped, the file kept its previous commit's chunks and
		// sha for good, and nothing ever revisited it.
		return fmt.Errorf("read %s at %s: %w", path, gitrepo.ShortSHA(sha), err)
	}
	// body from here on is the selector's: redacted where the file is
	// configuration, so no credential value reaches ctags, a chunk, the
	// embedding endpoint or the edge table.
	decision, detail, body := ix.selector.SelectBody(path, body)
	if decision != Include {
		// The stored reason is the DECISION, which the answer layer renders;
		// the detail (which vendored directory, which secret pattern) is a
		// diagnostic and stays in the log, never in a row a user reads.
		ix.log.Debug("file not indexed", "repo", st.Name, "path", path,
			"reason", string(decision), "detail", detail)
		return ix.writer.RecordSkipped(ctx, st.Name, path, sha, lang, string(decision), len(body))
	}

	var syms []symbols.Symbol
	if lang == "bpmn" {
		// A process model has a reader of its own: ctags has no BPMN parser,
		// and its generic XML output would be nothing or noise. Decided here,
		// on the language, so the ctags extractor stays a ctags extractor.
		syms, err = symbols.ExtractBPMN(body)
	} else if isSchemaLang(lang) {
		// Same for a schema: ctags' XML parser tags nothing a type is named by.
		syms, err = symbols.ExtractXSD(body)
	} else if lang == symbols.MTextLang {
		// And for M/TEXT, which ctags does not know at all.
		syms, err = symbols.ExtractMText(path, body)
	} else {
		syms, err = ix.symbols.Extract(ctx, path, body)
	}
	if err != nil {
		// ctags failing on one file is a degradation, not a failure: the
		// chunker falls back to line windows and the file stays searchable.
		ix.log.Warn("symbol extraction failed; falling back to line windows",
			"repo", st.Name, "path", path, logging.Err(err))
		syms = nil
	}

	chunks := ChunkFile(st.Name, path, body, syms, ix.chunk)
	if len(chunks) == 0 {
		// An empty or blank file. It is recorded with a REASON rather than with
		// an empty one: a file row carrying no skip reason and no chunks would
		// be indistinguishable from a file the pipeline silently failed on, and
		// "this file exists but was not indexed" has to say why.
		return ix.writer.RecordSkipped(ctx, st.Name, path, sha, lang, string(SkipEmpty), len(body))
	}

	vecs, err := ix.vectors(ctx, chunks)
	if err != nil {
		// Unlike a ctags failure this is fatal for the run. Writing the rest
		// would mark the repository indexed while part of it had silently never
		// been embedded, and no later run would notice.
		return fmt.Errorf("embed %s/%s: %w", st.Name, path, err)
	}
	// Extraction, not inference: every token is a literal that stood next to a
	// messaging call or a route declaration in this file. It costs no model
	// call and no network, so it rides along with the file rather than needing
	// a pass of its own.
	toks := edges.Extract(path, body)
	return ix.writer.ReplaceFile(ctx, st.Name, path, sha, lang, len(body), chunks, vecs, syms, toks)
}

// recordUnread records a verdict reached on a blob never read, at the size
// git reported.
func (ix *Indexer) recordUnread(ctx context.Context, st RepoState, path, sha, lang string, d Decision, detail string, size int64) error {
	ix.log.Debug("file not indexed", "repo", st.Name, "path", path,
		"reason", string(d), "detail", detail)
	return ix.writer.RecordSkipped(ctx, st.Name, path, sha, lang, string(d), int(size))
}

// vectors resolves one file's chunks to vectors, embedding only the misses.
//
// The cache lookup is what makes a dev re-index bearable and a production
// diff-reindex cheap: unchanged content is never embedded twice, and the misses
// travel in ONE batched call rather than one call per chunk.
func (ix *Indexer) vectors(ctx context.Context, chunks []Chunk) ([][]float32, error) {
	hashes := make([]string, len(chunks))
	for i, c := range chunks {
		hashes[i] = c.ContentHash
	}
	cached, err := ix.cache.Get(ctx, hashes)
	if err != nil {
		return nil, err
	}

	var missTexts []string
	var missHashes []string
	seen := map[string]bool{}
	for _, c := range chunks {
		if _, ok := cached[c.ContentHash]; ok || seen[c.ContentHash] {
			continue
		}
		// A file can hold two identical chunks (two empty methods). Embedding
		// the text once and reusing it keeps the batch honest about its size.
		seen[c.ContentHash] = true
		missTexts = append(missTexts, c.Text)
		missHashes = append(missHashes, c.ContentHash)
	}

	if len(missTexts) > 0 {
		fresh, err := ix.embedder.Embed(ctx, missTexts)
		if err != nil {
			return nil, err
		}
		if len(fresh) != len(missTexts) {
			return nil, fmt.Errorf("embedder returned %d vectors for %d texts", len(fresh), len(missTexts))
		}
		for i, h := range missHashes {
			cached[h] = fresh[i]
		}
		if err := ix.cache.PutAll(ctx, missHashes, fresh); err != nil {
			return nil, err
		}
	}

	out := make([][]float32, len(chunks))
	for i, c := range chunks {
		v, ok := cached[c.ContentHash]
		if !ok {
			return nil, fmt.Errorf("no vector for chunk %d", c.Ordinal)
		}
		out[i] = v
	}
	return out, nil
}

// sweep re-applies every path-and-size rule, the operator's exclusion lists
// (global and the repository's own, already on ix) and the built-in ones
// alike, to what a repository already holds, recording every indexed file
// that now matches as skipped with its own reason and clearing its chunks.
// It returns how many files it changed and the repository's totals
// afterwards. SweepAll runs it at start.
//
// It exists because nothing else would ever revisit those files: an
// incremental run only touches the paths a commit changed, and the poller
// does nothing at all while HEAD is unchanged. A pattern added to
// BACKEND_INDEX_EXCLUDE, or a rule that ships with a newer build, would
// otherwise take effect only for files someone happens to edit later, while
// the ones already embedded stayed searchable. Verdicts that need the body
// (secrets, the generated-code marker) are not re-applied: they were
// already decided on the bytes that were indexed.
func (ix *Indexer) sweep(ctx context.Context, repo string) (int, Counts, error) {
	changed, err := ix.retire(ctx, repo)
	if err != nil || changed == 0 {
		return 0, Counts{}, err
	}
	counts, err := ix.totals(ctx, repo)
	// The swept chunks' vectors go with them: a boot purge is one of the two
	// moments the cache is pruned at, and a vector of excluded content kept
	// here would come back as a hit on the next full index of anything.
	PruneEmbedCacheAndLog(ctx, ix.db, ix.log, "repo", repo, "reason", "sweep")
	WarnVectorBloat(ctx, ix.db, ix.log, "repo", repo, "reason", "sweep")
	return changed, counts, err
}

// retire records every indexed file of repo the selector now skips as
// skipped, clearing its chunks, and returns how many it changed.
func (ix *Indexer) retire(ctx context.Context, repo string) (int, error) {
	rows, err := ix.db.QueryContext(ctx, `
		SELECT path, sha, lang, size FROM files WHERE repo = ? AND skip_reason = ''`, repo)
	if err != nil {
		return 0, fmt.Errorf("list indexed files of %s: %w", repo, err)
	}
	type indexed struct {
		path, sha, lang string
		size            int
		why             Decision
	}
	var hits []indexed
	for rows.Next() {
		var f indexed
		if err := rows.Scan(&f.path, &f.sha, &f.lang, &f.size); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if d, _ := ix.selector.selectByPath(f.path, f.size); d != Include {
			f.why = d
			hits = append(hits, f)
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, f := range hits {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if err := ix.writer.RecordSkipped(ctx, repo, f.path, f.sha, f.lang, string(f.why), f.size); err != nil {
			return 0, err
		}
	}
	return len(hits), nil
}

// totals counts what the repository currently holds, for the Repos page.
func (ix *Indexer) totals(ctx context.Context, repo string) (Counts, error) {
	var c Counts
	err := ix.db.QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM files WHERE repo = ?),
		       (SELECT COUNT(*) FROM chunks ch JOIN files f ON f.id = ch.file_id WHERE f.repo = ?)`,
		repo, repo).Scan(&c.Files, &c.Chunks)
	if err != nil {
		return Counts{}, fmt.Errorf("count %s: %w", repo, err)
	}
	return c, nil
}

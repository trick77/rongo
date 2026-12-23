import { useEffect, useId, useState } from "react";
import { Chevron } from "./icons";
import { shortSha } from "./paths";
import { DiagramSvg } from "@trick77/diagram/react";
import { useDrawn, type FlowNode, type FlowSpec } from "./diagram";
import { toDrawing } from "./diagramExport";
import { ModalShell, cancelButton, saveButton } from "./ThreadModals";
import { Icon } from "./Icon";

/** One row of GET /api/repos. */
export type Repo = {
  name: string;
  branch: string;
  last_sha: string;
  /** The last poll, whatever it found: the poller's pulse, not the index. */
  last_run_at: string | null;
  /** The last time the index was written; null until the first run. This is
   * what "is my push in the answers yet" reads. */
  last_indexed_at: string | null;
  files: number;
  chunks: number;
  modules: number;
  enabled: boolean;
  /** A hand-extracted source drop rather than a clone: no remote, so its commit
   * never moves on its own. Drawn, because without the word a correct one-off
   * index reads exactly like a poller that stopped. */
  snapshot: boolean;
  last_error: string;
  /** An admin asked for a full re-index and the poller has not run it yet. */
  reindex_queued?: boolean;
  /** The product this repository belongs to. A repository standing alone is a
   * project of one named after itself, so this is never empty in practice. */
  project: string;
  /** What part it plays, free-form: backend, ui, consumer, contract. Named for
   * this table's own column header — repos.yaml calls the field `part` too. */
  part: string;
  /** One sentence saying what it does. */
  description: string;
  /** The container image it is built into, tag-less, as repos.yaml declares
   * it: what a release turn pairs a deployed version with. Optional because a
   * row from an older build has no such field. */
  image?: string;
  /** The siblings it depends on, inside the same project, and any library. */
  uses: string[];
  /** A shared library from the `libraries:` block: a project of one no product
   * owns, which any project's `uses` may name. Optional because a row from an
   * older build has no such field. */
  library?: boolean;
  /** The commit lane: how many commits are recorded for the branch and when
   * the newest was made. Optional because a row from an older build has
   * neither; a snapshot has none by design. */
  commits?: number;
  newest_commit_at?: string | null;
};

/** historyLine says what the commit lane holds for one repository, for the
 * tooltip beside its indexed time. A snapshot has no history and says so. */
export function historyLine(r: Repo): string {
  if (r.snapshot) return "No history: a snapshot has no commits.";
  const n = r.commits ?? 0;
  if (n === 0) return "No commits recorded yet.";
  return `${n} ${n === 1 ? "commit" : "commits"} recorded, newest ${ago(r.newest_commit_at ?? null)}.`;
}

/** Project is one product and the repositories it is made of. */
type Project = { name: string; repos: Repo[] };

/** byProject groups the flat list the API returns, projects sorted by name and
 * members sorted within each. The API already sorts by repository name; the
 * grouping must not lean on that, because the page's whole claim is that a
 * project is one thing however its members happen to arrive. */
export function byProject(repos: Repo[]): Project[] {
  const at = new Map<string, Repo[]>();
  for (const r of repos) {
    const key = projectOf(r);
    const list = at.get(key);
    if (list) list.push(r);
    else at.set(key, [r]);
  }
  return [...at.entries()]
    .map(([name, rs]) => ({
      name,
      repos: [...rs].sort((a, b) => a.name.localeCompare(b.name)),
    }))
    .sort((a, b) => a.name.localeCompare(b.name));
}

/** libraryNames is the set of shared libraries on the page, which is what a
 * project's wiring needs to draw an edge leaving it: the target is not a
 * member, and it is the one non-member an edge may legitimately point at. */
export function libraryNames(repos: Repo[]): Set<string> {
  return new Set(repos.filter((r) => r.library).map((r) => r.name));
}

/** usedBy lists the repositories naming a library in their `uses`, sorted, for
 * the line under the library's own heading. It is the one fact the library
 * panel has that its table does not: which products are built on it. */
export function usedBy(library: string, repos: Repo[]): string[] {
  return repos
    .filter((r) => (r.uses ?? []).includes(library))
    .map((r) => r.name)
    .sort((a, b) => a.localeCompare(b));
}

/** wiringSpec turns a project's declared `uses` edges into the flow spec
 * an answer's diagram used to be written in, which toDrawing then writes as
 * the source the renderer draws. The spec is kept as the middle step because
 * it already says what a node is, and a test can assert on it without
 * parsing diagram syntax.
 *
 * An entry point — a repository nothing in the project uses — comes out as a
 * pill, which is what `start` draws as.
 *
 * An edge to a library leaves the project, and is drawn as leaving it: the
 * library is a node of its own at the edge of the picture, an `end` so it
 * reads as a terminal rather than a member, labelled as a library. Any other
 * target outside the project is ignored — repos.Load refuses one, so it can
 * only be a hand-written row, and an arrow into nowhere is worse than none.
 *
 * Returns null when there is no edge to draw. A project of one has no wiring,
 * and neither has a set of repositories nobody declared a connection between:
 * a picture of unconnected boxes says less than the table under it. */
export function wiringSpec(
  p: Project,
  libraries: Set<string> = new Set(),
): FlowSpec | null {
  const member = new Set(p.repos.map((r) => r.name));
  const edges = edgesOf(p, libraries);
  if (edges.length === 0) return null;
  const reached = new Set(edges.map((e) => e.to));
  // Only the repositories an edge actually touches. A member nothing connects
  // to would otherwise be drawn as a box floating beside the graph AND named
  // in the line beneath it — the same fact twice, once as a picture that says
  // nothing. It belongs in the list alone.
  const touched = new Set(edges.flatMap((e) => [e.from, e.to]));
  const external = [...new Set(edges.map((e) => e.to))]
    .filter((u) => !member.has(u))
    .sort();
  return {
    type: "flow",
    nodes: [
      ...p.repos
        .filter((r) => touched.has(r.name))
        .map((r) => ({
          id: r.name,
          label: r.part ? `${r.name} · ${r.part}` : r.name,
          // A diagram node's own kind, unrelated to the repository's part: it
          // says whether layoutFlow draws a pill or a box.
          kind: (reached.has(r.name) ? "step" : "start") as FlowNode["kind"],
        })),
      ...external.map((u) => ({
        id: u,
        label: `${u} · library`,
        kind: "end" as const,
      })),
    ],
    edges,
  };
}

/** parkedSummary is the one line standing in for every repository the page is
 * not showing, or null when there is nothing to say.
 *
 * Null rather than an empty string, because nothing disabled is the ordinary
 * case and it has to stay completely quiet — an empty paragraph is still a gap
 * in the layout. Counting lives here rather than in the component so it can be
 * read at every count without rendering.
 *
 * It says how many repositories, how many projects they sit in, and how many of
 * those projects have no enabled member left. That last clause earns its place:
 * a wholly parked project loses its panel AND its name, so nothing else on the
 * page would hint the product exists. A single parked row inside a live project
 * is a smaller absence and gets no special mention.
 *
 * No names. They live in repos.yaml, which is where the flag was set and the
 * only place it can be changed; a list here would be a second copy of the truth
 * with nothing a reader could do about it. */
export type Parked = {
  /** What is missing, and how much of it. Set brighter: it is the scannable half. */
  count: string;
  /** What being parked means. Faint: it is the same every time. */
  note: string;
};

export function parkedSummary(repos: Repo[]): Parked | null {
  const parked = repos.filter((r) => !r.enabled);
  if (parked.length === 0) return null;

  const projects = new Set(parked.map(projectOf));
  const live = new Set(repos.filter((r) => r.enabled).map(projectOf));
  const whole = [...projects].filter((p) => !live.has(p)).length;

  const what =
    parked.length === 1
      ? "1 repository is"
      : projects.size === 1
        ? `${parked.length} repositories in 1 project are`
        : `${parked.length} repositories in ${projects.size} projects are`;
  // "the project entirely" when there is only one and it went whole; "one
  // project entirely" when it is one of several. Both read as English; a single
  // phrase for both does not.
  const entirely =
    whole === 0
      ? ""
      : whole === projects.size && projects.size === 1
        ? ", the project entirely"
        : whole === 1
          ? ", one project entirely"
          : `, ${whole} projects entirely`;
  const they =
    parked.length === 1
      ? "It keeps its index and is"
      : "They keep their index and are";
  return {
    count: `${what} disabled and not shown${entirely}.`,
    note: `${they} not polled.`,
  };
}

/** unconnected are the members no declared edge touches in either direction.
 * They are listed under the picture rather than drawn into it: nothing in the
 * project reaches them, and that is a fact worth stating — it is what keeps an
 * answer about the storefront from attributing a call to the admin API. */
export function unconnected(
  p: Project,
  libraries: Set<string> = new Set(),
): Repo[] {
  const touched = new Set(edgesOf(p, libraries).flatMap((e) => [e.from, e.to]));
  return touched.size === 0 ? [] : p.repos.filter((r) => !touched.has(r.name));
}

/** The project a repository is drawn under: its own name when it declares none. */
const projectOf = (r: Repo) => r.project || r.name;

/** The declared uses edges that land on a member or a declared library. An
 * arrow to anything else is a dependency the page cannot draw. */
function edgesOf(
  p: Project,
  libraries: Set<string>,
): { from: string; to: string }[] {
  const member = new Set(p.repos.map((r) => r.name));
  return p.repos.flatMap((r) =>
    (r.uses ?? [])
      .filter((u) => member.has(u) || libraries.has(u))
      .map((u) => ({ from: r.name, to: u })),
  );
}

/**
 * Three states, deliberately kept apart: still loading, could not be reached,
 * and reached but empty. Collapsing the last two would show "nothing is
 * indexed" to someone whose server simply could not answer.
 */
type State =
  | { kind: "loading" }
  | { kind: "failed"; message: string }
  | { kind: "loaded"; repos: Repo[] };

function ago(iso: string | null): string {
  if (!iso) return "never";
  const then = new Date(iso);
  if (Number.isNaN(then.getTime())) return "unknown";
  return then.toLocaleString("en-GB", {
    dateStyle: "short",
    timeStyle: "short",
  });
}

/** relative says how long ago a run happened, in the words a person uses. */
export function relative(iso: string | null, now = Date.now()): string {
  if (!iso) return "never";
  const then = new Date(iso).getTime();
  if (Number.isNaN(then)) return "unknown";
  const min = Math.max(0, Math.round((now - then) / 60000));
  if (min < 1) return "just now";
  if (min < 60) return `${min} min ago`;
  const h = Math.round(min / 60);
  if (h < 24) return `${h} h ago`;
  return `${Math.round(h / 24)} d ago`;
}

/** lastRunAt is the most recent run across the list, or null when none ran. */
export function lastRunAt(repos: Repo[]): string | null {
  return (
    repos
      .map((r) => r.last_run_at)
      .filter((x): x is string => !!x)
      .sort()
      .at(-1) ?? null
  );
}

function rowState(r: Repo): string {
  if (r.last_error) return "error";
  if (!r.enabled) return "disabled";
  return "ok";
}

/**
 * What stopped working, above everything that did not. A repository whose
 * fetch fails keeps answering from its last index, so nothing else on the page
 * looks wrong; and it sorted by name like any other row, which on a long list
 * put the one fact worth acting on below the fold.
 */
function FailureNotice({
  repo,
  ask,
}: {
  repo: Repo;
  ask?: (scope: ReindexScope) => void;
}) {
  return (
    <section
      aria-label={`${repo.name} could not be updated`}
      className="mb-3 flex flex-wrap items-center justify-between gap-x-6 gap-y-3 rounded-ui-lg border border-danger/50 bg-danger/10 px-4.5 py-3.5"
    >
      <div className="min-w-0 flex-1 basis-64">
        <p className="font-medium text-ink">{repo.name} could not be updated</p>
        <p className="mt-0.5 text-sm text-ink-dim">
          {repo.last_indexed_at
            ? `Answers use the state from ${relative(repo.last_indexed_at)}.`
            : "It has no index yet, so no answer uses it."}
        </p>
        <p className="mt-0.5 font-mono text-[12.5px] break-words text-muted">
          {repo.last_error}
        </p>
      </div>
      {ask && (
        <button
          type="button"
          className={actionButton}
          disabled={repo.reindex_queued}
          onClick={() => ask({ kind: "repo", name: repo.name })}
        >
          {repo.reindex_queued ? "Re-index queued" : "Try again"}
        </button>
      )}
    </section>
  );
}

/** What a re-index confirmation is about: one repository, one project's
 * members, or every active repository. */
type ReindexScope =
  | { kind: "repo"; name: string }
  | { kind: "project"; name: string; repos: string[] }
  | { kind: "all"; count: number };

/** reindexCopy is what the modal says the click costs. Honest about it: a
 * full re-index re-reads every file, but only content whose bytes changed
 * is embedded again — unchanged chunks hit the cache by content hash — so
 * after a rule change it is the files that rule touched, a fraction of a
 * first index. "All" is the same fact over the whole corpus, said louder. */
export function reindexCopy(scope: ReindexScope): {
  title: string;
  body: string;
  button: string;
} {
  const cost =
    "Every file is read and selected again, and every chunk whose text changed is embedded again at the " +
    "embedding endpoint's price. Unchanged content is not re-embedded. The run starts with the next poll cycle.";
  switch (scope.kind) {
    case "repo":
      return {
        title: `Re-index ${scope.name}`,
        body: cost,
        button: "Re-index",
      };
    case "project":
      return {
        title: `Re-index ${scope.name}`,
        body: `${scope.repos.length} ${scope.repos.length === 1 ? "repository" : "repositories"} (${scope.repos.join(", ")}). ${cost}`,
        button: `Re-index ${scope.repos.length === 1 ? "1 repository" : `${scope.repos.length} repositories`}`,
      };
    case "all":
      return {
        title: "Re-index every repository",
        body:
          `All ${scope.count} active repositories, in one cycle. ${cost} ` +
          "This is the widest thing the page can ask for; the cost grows with every repository whose files changed under a new rule.",
        button: `Re-index all ${scope.count}`,
      };
  }
}

/** reindexScope is what a panel's button asks about. A project that is its
 * one repository under the same name is that repository, so the dialog does
 * not list it back as "1 repository (peeq)". */
export function reindexScope(project: Project): ReindexScope {
  const only = project.repos.length === 1 ? project.repos[0] : undefined;
  if (only && only.name === project.name)
    return { kind: "repo", name: only.name };
  return {
    kind: "project",
    name: project.name,
    repos: project.repos.map((r) => r.name),
  };
}

/** reindexPaths is the request the confirmation sends: one POST per
 * repository, or the one that covers the corpus. */
export function reindexPaths(scope: ReindexScope): string[] {
  switch (scope.kind) {
    case "repo":
      return [`/api/repos/${encodeURIComponent(scope.name)}/reindex`];
    case "project":
      return scope.repos.map(
        (r) => `/api/repos/${encodeURIComponent(r)}/reindex`,
      );
    case "all":
      return ["/api/repos/reindex"];
  }
}

function ReindexModal({
  scope,
  busy,
  error,
  onCancel,
  onConfirm,
}: {
  scope: ReindexScope;
  busy: boolean;
  error: string | null;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const copy = reindexCopy(scope);
  return (
    <ModalShell title={copy.title} onCancel={onCancel}>
      <p className="mt-3 text-sm/6 text-ink-dim">{copy.body}</p>
      {scope.kind === "all" && (
        <p className="mt-2 text-sm/6 font-medium text-accent-strong">
          This incurs embedding costs across the whole corpus.
        </p>
      )}
      {error && (
        <p role="alert" className="mt-2 text-sm/6 text-accent-strong">
          {error}
        </p>
      )}
      {/* Cancel takes the focus: the safe half of a paid choice is the one
          Enter should land on. */}
      <div className="mt-4 flex justify-end gap-2">
        <button
          autoFocus
          type="button"
          className={cancelButton}
          onClick={onCancel}
        >
          Cancel
        </button>
        <button
          type="button"
          className={saveButton}
          disabled={busy}
          onClick={onConfirm}
        >
          {copy.button}
        </button>
      </div>
    </ModalShell>
  );
}

// rongo's secondary button, as the Memory page's Forget: bordered, sans,
// 13px. The part, branch and state pills around it are borderless, 11-12px
// and mostly mono; the first cut shared their size and sat in their row, and
// a reader took it for one more pill.
const actionButton =
  "inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full border border-border bg-panel px-3 font-sans text-[13px] text-ink-dim transition-colors hover:border-elevated-border hover:bg-active disabled:opacity-50 disabled:hover:border-border disabled:hover:bg-panel";

function ReindexLabel({ text }: { text: string }) {
  return (
    <>
      <Icon name="retry" size="14px" />
      {text}
    </>
  );
}

export default function RepoList({ admin = false }: { admin?: boolean }) {
  const [state, setState] = useState<State>({ kind: "loading" });
  const [reindex, setReindex] = useState<ReindexScope | null>(null);
  const [busy, setBusy] = useState(false);
  const [reindexError, setReindexError] = useState<string | null>(null);
  // Bumped after a request lands, so the queued marks come back from the
  // record rather than being guessed.
  const [version, setVersion] = useState(0);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const res = await fetch("/api/repos");
        if (!res.ok) {
          if (!cancelled) {
            setState({ kind: "failed", message: `Status ${res.status}` });
          }
          return;
        }
        const repos = (await res.json()) as Repo[];
        if (!cancelled) setState({ kind: "loaded", repos });
      } catch {
        if (!cancelled) setState({ kind: "failed", message: "network error" });
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [version]);

  async function confirmReindex() {
    if (!reindex) return;
    setBusy(true);
    setReindexError(null);
    try {
      for (const path of reindexPaths(reindex)) {
        const res = await fetch(path, { method: "POST" });
        if (!res.ok) {
          setReindexError(`The request was refused (status ${res.status}).`);
          return;
        }
      }
      setReindex(null);
    } catch {
      setReindexError("The request did not reach the server.");
    } finally {
      setBusy(false);
      // Reloaded whatever happened: a project's members are requested one
      // by one, and the ones queued before a refusal are queued on the
      // record and have to show as such.
      setVersion((v) => v + 1);
    }
  }
  const modal = reindex && (
    <ReindexModal
      scope={reindex}
      busy={busy}
      error={reindexError}
      onCancel={() => {
        setReindex(null);
        setReindexError(null);
      }}
      onConfirm={confirmReindex}
    />
  );
  const ask = admin ? (scope: ReindexScope) => setReindex(scope) : undefined;

  if (state.kind === "loading") {
    return <p className="text-muted">Loading…</p>;
  }

  if (state.kind === "failed") {
    return (
      <p role="alert" className="text-accent-strong">
        The repository status cannot be fetched ({state.message}).
      </p>
    );
  }

  if (state.repos.length === 0) {
    return (
      <p className="text-muted">
        No repositories in <code className="font-mono">repos.yaml</code> yet.
      </p>
    );
  }

  // Everything parked. Kept apart from the empty state above for the same
  // reason "failed" is kept apart from "empty": "nothing is configured" and
  // "all of it is switched off" are different facts with different fixes, and
  // the stat block would otherwise render six zeros with no word of why.
  if (!state.repos.some((r) => r.enabled)) {
    const all = parkedSummary(state.repos)!;
    return (
      <p className="text-muted">
        {all.count} {all.note}
      </p>
    );
  }

  // A parked repository leaves the page entirely — no panel, no row, and out of
  // every count. The stat block describes what is drawn beneath it, so counting
  // what is hidden would leave the totals disagreeing with the panels, which is
  // the one job that block has. The line below carries what the totals dropped.
  const shown = state.repos.filter((r) => r.enabled);
  const parked = parkedSummary(state.repos);
  // A library is a project of one the grouping already yields; it is set
  // apart here so the Projects count says products and the libraries follow
  // them, each saying which products are built on it.
  const libraries = libraryNames(shown);
  const grouped = byProject(shown);
  const projects = grouped.filter((p) => !libraries.has(p.name));
  const shared = grouped.filter((p) => libraries.has(p.name));
  const failed = shown.filter((r) => r.last_error);

  return (
    <>
      {/* The poll, not the index: one health signal for the whole corpus.
          Each row says when its own index was last written. Beside it the
          page's one action, for an administrator: a full re-index, of every
          active repository from here, of one project or library from its
          heading. Never per row: a project is what a reader chooses between.
          The one exception is a failing repository's own notice. Each asks
          first and says what it costs. */}
      <div className="-mt-2 mb-5 flex flex-wrap items-center justify-between gap-3 text-sm text-muted">
        <span title="The last time every repository was fetched and compared with its indexed commit.">
          Last checked {relative(lastRunAt(shown))}.
        </span>
        {ask && (
          <button
            type="button"
            className={actionButton}
            onClick={() => ask({ kind: "all", count: shown.length })}
          >
            <ReindexLabel text="Re-index all" />
          </button>
        )}
      </div>
      {failed.map((r) => (
        <FailureNotice key={r.name} repo={r} ask={ask} />
      ))}
      {projects.map((p) => (
        <ProjectPanel
          key={p.name}
          project={p}
          libraries={libraries}
          ask={ask}
        />
      ))}
      {shared.map((p) => (
        <ProjectPanel
          key={p.name}
          project={p}
          libraries={libraries}
          usedBy={usedBy(p.name, shown)}
          ask={ask}
        />
      ))}
      {/* Faint and last, because an absence is not news. */}
      {parked && (
        <p className="mt-8 text-[13px] text-faint">
          {parked.count} {parked.note}
        </p>
      )}
      {modal}
    </>
  );
}

/** Wiring is the project graph drawn. Nothing while the renderer works and
 * nothing when it refuses the source: the list under it names every
 * repository anyway, and a "could not be drawn" notice belongs to an answer,
 * where the model wrote the picture, not to a page drawing its own config. */
function Wiring({ spec }: { spec: FlowSpec }) {
  const out = useDrawn(toDrawing(spec));
  if (out === null || "error" in out) return null;
  return <DiagramSvg svg={out.svg} title="Project wiring" />;
}

/** ProjectPanel is one product: what it is made of, how its repositories are
 * wired together, and the index status of each.
 *
 * A project of one gets a header and a single row and no wiring, because there
 * is none. That is rongo's own shape and almost every setup's, so it is the
 * case that has to stay quiet. */
function ProjectPanel({
  project,
  libraries,
  usedBy,
  ask,
}: {
  project: Project;
  libraries: Set<string>;
  /** Set for a library's own panel: the repositories naming it. */
  usedBy?: string[];
  /** Set for an administrator: opens the re-index confirmation. */
  ask?: (scope: ReindexScope) => void;
}) {
  const spec = wiringSpec(project, libraries);
  const loose = unconnected(project, libraries);
  // Folded: the picture is config anybody can read once, and drawn open it
  // pushed the next project's rows off the screen.
  const [wiring, setWiring] = useState(false);
  const wiringId = useId();
  const quiet =
    "inline-flex h-8 items-center gap-1.5 text-[13.5px] text-muted hover:text-ink disabled:opacity-50 disabled:hover:text-muted";

  return (
    <section className="mt-7">
      <header className="mb-1.5 flex flex-wrap items-center gap-x-4">
        <h3 className="font-serif text-[19px] font-medium leading-tight tracking-tight text-ink">
          {project.name}
        </h3>
        {usedBy && (
          <span className="text-[13px] text-muted">
            Library
            {usedBy.length > 0 && `, used by ${usedBy.join(", ")}`}
          </span>
        )}
        <span className="ml-auto flex items-center gap-4">
          {spec && (
            <button
              type="button"
              aria-expanded={wiring}
              aria-controls={wiring ? wiringId : undefined}
              className={quiet}
              onClick={() => setWiring((v) => !v)}
            >
              How they connect
              <Chevron open={wiring} />
            </button>
          )}
          {ask && (
            <button
              type="button"
              aria-label={`Re-index ${project.name}`}
              className={quiet}
              // Rests while every member waits for the poller: asking again
              // queues nothing new, and the rows say so.
              disabled={project.repos.every((r) => r.reindex_queued)}
              onClick={() => ask(reindexScope(project))}
            >
              Re-index
            </button>
          )}
        </span>
      </header>

      {spec && wiring && (
        <div id={wiringId} className="mb-3">
          <Wiring spec={spec} />
          <p className="mt-1.5 text-[12px] text-faint">
            Arrows are <code className="font-mono">uses:</code> entries from{" "}
            <code className="font-mono">repos.yaml</code>. A repository with no
            arrow is reached from outside the project — a browser, a queue,
            another product. A node marked library is a shared repository
            outside it.
          </p>
          {loose.length > 0 && (
            <p className="mt-1 text-[12px] text-faint">
              No declared connection:{" "}
              <span className="font-mono text-muted">
                {loose.map((r) => r.name).join(", ")}
              </span>
            </p>
          )}
        </div>
      )}

      {/* No column headings on screen: every cell says what it is ("indexed
          3 h ago", "412 files"), and a heading row per project would outweigh
          the one or two rows under it. They are there for a screen reader. A
          healthy row carries no badge either; only what is off the ordinary
          gets a word. */}
      <table className="w-full table-fixed border-separate border-spacing-0 text-sm">
        {/* Fixed widths, so the columns line up from one project's table to the
            next. On the cols: the hidden heading row would set them otherwise.
            Not on a phone: the stacked rows would all sit in the first one. */}
        <colgroup className="max-sm:hidden">
          <col className="w-[24%]" />
          <col />
          <col className="w-[150px]" />
          <col className="w-[96px]" />
        </colgroup>
        <thead className="sr-only">
          <tr>
            <th scope="col">Repository</th>
            <th scope="col">What it does</th>
            <th scope="col">Indexed</th>
            <th scope="col">Files</th>
          </tr>
        </thead>
        <tbody>
          {project.repos.map((r) => (
            <tr
              key={r.name}
              data-state={rowState(r)}
              // Stacked on a phone, columns from sm.
              className="align-baseline max-sm:block max-sm:border-t max-sm:border-border-soft max-sm:py-2.5 sm:[&>*]:border-t sm:[&>*]:border-border-soft sm:[&>*]:py-2.5"
            >
              <th
                scope="row"
                title={[r.part, r.snapshot ? "" : `branch ${r.branch}`, r.image]
                  .filter(Boolean)
                  .join(", ")}
                className="text-left font-mono text-[13.5px] font-normal break-words text-ink-dim max-sm:block sm:w-[24%] sm:pr-4"
              >
                {r.name}
              </th>
              <td className="text-muted max-sm:block sm:pr-4">
                {r.description}
              </td>
              {/* When the index was last written, never the poll: that moved
                  every half hour whether or not anything was indexed, and
                  read as "indexed just now". The commit is in the tooltip,
                  for comparing against the forge. */}
              <td
                className={
                  "max-sm:inline-block max-sm:pr-4 sm:w-[150px] sm:pr-4 " +
                  (r.last_error ? "text-danger-ink" : "text-muted")
                }
                title={`Indexed ${ago(r.last_indexed_at)} at ${shortSha(r.last_sha)}. Last poll ${ago(r.last_run_at)}. ${historyLine(r)}`}
              >
                {r.last_indexed_at
                  ? `indexed ${relative(r.last_indexed_at)}`
                  : "not indexed yet"}
                {/* A snapshot's commit never moves on its own, so without the
                    word a correct one-off index reads like a stopped poller. */}
                {r.snapshot && (
                  <span
                    className="block"
                    title="Extracted by hand into the repository root. There is no remote, so this commit only changes when the archive is extracted again."
                  >
                    Snapshot
                  </span>
                )}
                {/* From the record, so a reload shows it too. */}
                {r.reindex_queued && (
                  <span
                    className="block text-ink-dim"
                    title="A full re-index was requested and runs with the next poll cycle."
                  >
                    Re-index queued
                  </span>
                )}
              </td>
              <td className="tabular-nums text-muted max-sm:inline-block sm:w-[96px] sm:text-right">
                {r.files.toLocaleString("en-GB")}{" "}
                {r.files === 1 ? "file" : "files"}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

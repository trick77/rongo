import { useEffect, useState } from "react";
import { useOpenUntil } from "./hooks";
import { Chevron } from "./icons";
import { locateSummary, type LocateFile } from "./locateTrace";
import { roleName, type Audience } from "./turns";
import { str, strs } from "./wire";

/**
 * The activity trace has more than two states: a turn that ended by asking
 * a clarification closes on an ochre "waiting" node, never the check — a
 * person is still being waited on. Once that person has chosen, the node
 * loses its colour ("decided"): ochre means "your move", and the move has
 * been made. A turn that broke closes on the failure node.
 */
export type TraceState = "running" | "done" | "waiting" | "decided" | "failed";

/** What a step found, as the backend reports it once the step is done. */
type StepDetail = Record<string, unknown>;

/** One status event, with the moment it arrived, and what the step found. */
// at is on the browser's clock. serverAt, on a live step, is the server's time
// for it: the gaps between steps come from it, so buffering on the way cannot
// move time from one step into another.
export type Step = {
  step: string;
  at: number;
  serverAt?: number;
  detail?: StepDetail;
};

/** The turn in one line: what came of it, for whom. */
function closingLabel(state: TraceState, audience: Audience): string {
  const reader = (audience === "dev" ? "a " : "an ") + roleName(audience);
  switch (state) {
    case "waiting":
      return `Searched for ${reader}`;
    case "decided":
      return "Asked back, choice made";
    case "failed":
      return "The turn failed";
    default:
      return `Answered for ${reader}`;
  }
}

/** A whole turn's length, in the words of a sentence. */
function took(ms: number): string {
  const s = Math.max(Math.round(ms / 1000), 1);
  return s < 60 ? `${s} s` : `${Math.floor(s / 60)} min ${s % 60} s`;
}

/**
 * The backend reports a step as one word. The label is what a person reads,
 * and an unknown word is shown as it came rather than hidden.
 */
const stepLabels: Record<string, string> = {
  understanding: "Understanding the question",
  searching: "Searching the index",
  routing: "Deciding whether to ask back",
  gathering: "Reading the code",
  // Two steps, not one: "answering" is reported before the model is called, so
  // for as long as it reasons nothing is being written yet. Calling that stretch
  // "writing" was a claim the empty answer pane contradicted. The backend emits
  // "writing" on the first token.
  answering: "Thinking about the answer",
  writing: "Writing the answer",
  // After the answer, not during it: the questions are written from it.
  suggesting: "Suggesting follow-ups",
  // Before the search: a standing instruction in the question is offered on
  // a card, never kept on its own. "remembering" is what turns recorded
  // before that say, when a rule was kept with no card.
  proposing: "Offering to remember the instruction",
  remembering: "Remembering the instruction",
};

export function stepLabel(step: string): string {
  return stepLabels[step] ?? step;
}

/**
 * The routing rung, as the reader should hear it. The backend's names are the
 * ladder's own (route.go); a reader is told what the rung looked at, never
 * its identifier.
 */
const rungSentences: Record<string, Record<string, string>> = {
  answer: {
    named_repos:
      "Answering directly: the question named the project, so there is nothing to choose.",
    all_repos: "Answering across every project, as the question asked.",
    repo_deps:
      "Answering directly: the matching repositories depend on each other, so they are one mechanism.",
    margin: "Answering directly: one module matched far ahead of the rest.",
    judge: "Answering directly: the matches are parts of one mechanism.",
    role: "Answering directly: the options could only be told apart by code.",
  },
  ask: {
    repository:
      "Asking back: the matches span several projects and the question named none.",
    judge: "Asking back: the matches are independent alternatives.",
    margin: "Asking back: no module matched clearly ahead of the others.",
  },
  too_broad: {
    too_broad:
      "Asking for a narrower question: more projects matched than a card can offer.",
  },
};

function rungSentence(decision: string, rung: string): string {
  return (
    rungSentences[decision]?.[rung] ??
    (decision === "ask" ? "Asking back." : "Answering directly.")
  );
}

function seconds(ms: number): string {
  return (Math.max(ms, 0) / 1000).toFixed(1) + "s";
}

const asNumber = (v: unknown): number | null =>
  typeof v === "number" ? v : null;

function Chips({ values, dim }: { values: string[]; dim?: boolean }) {
  return (
    <>
      {values.map((v, i) => (
        <span
          key={i + v}
          className={"trace-chip" + (dim ? " trace-chip-dim" : "")}
        >
          {v}
        </span>
      ))}
    </>
  );
}

/** Per-key counts — hits per repository, notes — as dim chips after a
 * separator, or nothing when there are none. */
function Counts({ of }: { of: Record<string, number> }) {
  if (Object.keys(of).length === 0) return null;
  return (
    <>
      {" · "}
      <Chips dim values={Object.entries(of).map(([k, n]) => `${k} ${n}`)} />
    </>
  );
}

/** A file named by the locate loop: the base name, repository and path on hover. */
function LocateFileName({ file }: { file: LocateFile }) {
  return (
    <span className="trace-file" title={file.title}>
      {file.name}
    </span>
  );
}

function tokens(n: number): string {
  return n >= 1000 ? (n / 1000).toFixed(1) + "k" : String(n);
}

/**
 * What a step found, drawn under its label. Every fact here is one the backend
 * already held for the step; nothing is a claim about the answer. A step
 * without a detail draws no row, which is every turn stored before the
 * detail existed.
 */
function Detail({ step, detail }: { step: string; detail: StepDetail }) {
  switch (step) {
    case "understanding": {
      // A rework searches nothing: its scope is the previous answer's own
      // sources, and "every indexed project" would claim a search that
      // never ran.
      if (detail.intent === "rework") {
        return (
          <div className="trace-detail">
            <span className="trace-k">Reworks</span> the previous answer from
            its own sources
          </div>
        );
      }
      const terms = strs(detail.terms);
      const code = strs(detail.code_terms);
      const repos = strs(detail.repos);
      const unknown = strs(detail.unknown_repos);
      const outside = strs(detail.outside_repos);
      let scope: string;
      if (repos.length > 0) {
        scope =
          repos.join(", ") +
          (detail.pinned ? ", the thread's scope" : ", named by the question");
      } else if (detail.all_repos) {
        scope = "every indexed project, as the question asked";
      } else {
        scope = "every indexed project (none named)";
      }
      return (
        <div className="trace-detail">
          {terms.length > 0 && (
            <>
              <span className="trace-k">Looking for</span>{" "}
              <Chips values={terms} />
            </>
          )}
          {code.length > 0 && (
            <>
              {" "}
              <span className="trace-k">in the code as</span>{" "}
              <Chips values={code} />
            </>
          )}
          <br />
          <span className="trace-k">Scope</span> {scope}
          {unknown.length > 0 && <>; not indexed: {unknown.join(", ")}</>}
          {outside.length > 0 && (
            <>; outside this thread: {outside.join(", ")}</>
          )}
        </div>
      );
    }
    case "searching": {
      const perRepo = (detail.per_repo ?? {}) as Record<string, number>;
      // A release turn read the infrastructure repository's overlays and the
      // commits between two deployed versions: the pair, the images, the
      // commits per component, and the verdicts that yielded no range.
      const between = strs(detail.between);
      if (between.length === 2) {
        const commits = asNumber(detail.commits) ?? 0;
        const images = asNumber(detail.images) ?? 0;
        const notes = (detail.notes ?? {}) as Record<string, number>;
        const infra = str(detail.infrastructure);
        return (
          <div className="trace-detail">
            {commits} {commits === 1 ? "commit" : "commits"}{" "}
            <span className="trace-k">between</span> {between[0]}{" "}
            <span className="trace-k">and</span> {between[1]}
            {" · "}
            {images} {images === 1 ? "image" : "images"}
            {infra && (
              <>
                {" "}
                <span className="trace-k">in</span> <Chips values={[infra]} />
              </>
            )}
            <Counts of={perRepo} />
            <Counts of={notes} />
          </div>
        );
      }
      // A changes turn searched the commit lane, not the index: a window
      // and a count, with the topic when the question had one.
      if (detail.since_days != null) {
        const commits = asNumber(detail.commits) ?? 0;
        const days = asNumber(detail.since_days) ?? 0;
        const topic = str(detail.topic);
        return (
          <div className="trace-detail">
            {commits} {commits === 1 ? "commit" : "commits"}{" "}
            <span className="trace-k">in the last</span> {days}{" "}
            {days === 1 ? "day" : "days"}
            {topic && (
              <>
                {" "}
                <span className="trace-k">about</span>{" "}
                <Chips values={[topic]} />
              </>
            )}
            <Counts of={perRepo} />
          </div>
        );
      }
      const hits = asNumber(detail.hits) ?? 0;
      const best = (detail.best ?? null) as {
        repo?: string;
        path?: string;
        lanes?: string[];
      } | null;
      const lanes = strs(best?.lanes).map((l) =>
        l.replace("keyword:", "keyword ").replace(/^semantic:\d+$/, "semantic"),
      );
      return (
        <div className="trace-detail">
          {hits} {hits === 1 ? "hit" : "hits"}
          <Counts of={perRepo} />
          {best?.path && (
            <>
              {" · best "}
              <span className="trace-chip">
                {best.repo}/{best.path}
              </span>
              {lanes.length > 0 && (
                <>
                  {" "}
                  <span className="trace-k">found by</span>{" "}
                  <Chips dim values={[...new Set(lanes)]} />
                </>
              )}
            </>
          )}
        </div>
      );
    }
    case "routing": {
      const decision = String(detail.decision ?? "answer");
      const rung = String(detail.rung ?? "");
      const candidates = strs(detail.candidates);
      return (
        <div className="trace-detail">
          {rungSentence(decision, rung)}
          {decision !== "answer" && candidates.length > 0 && (
            <>
              {" "}
              <Chips values={candidates} />
            </>
          )}
          {rung !== "judge" && rung !== "role" && decision !== "answer" && (
            <> · decided by rule, no model</>
          )}
        </div>
      );
    }
    case "gathering": {
      const hits = asNumber(detail.hits) ?? 0;
      const refs = asNumber(detail.references) ?? 0;
      const crossings = asNumber(detail.crossings) ?? 0;
      const sources = asNumber(detail.sources) ?? 0;
      const repos = asNumber(detail.repos) ?? 0;
      const used = asNumber(detail.tokens);
      const budget = asNumber(detail.budget);
      const crossed = (Array.isArray(detail.crossed) ? detail.crossed : []) as {
        from?: string;
        to?: string;
        via?: string;
      }[];
      // The link census: how many navigation sites the index holds for the
      // repository, and how many of them landed as sources. Absent on every
      // turn that ran none.
      const linkSites = asNumber(detail.link_sites) ?? 0;
      const links = asNumber(detail.links) ?? 0;
      // The locate loop, told as sentences: each lookup and what came of it,
      // then what its conclusion did to the sources. Absent on every turn it
      // did not run.
      const locate = locateSummary(detail);
      return (
        <div className="trace-detail">
          {hits} hits
          {refs > 0 && (
            <>
              {" → "}
              <span className="trace-chip">+{refs} referenced</span>
            </>
          )}
          {crossings > 0 && (
            <>
              {" "}
              <span className="trace-chip trace-chip-edge">
                +{crossings} across a boundary
              </span>
            </>
          )}
          {linkSites > 0 && (
            <>
              {" "}
              <span className="trace-chip trace-chip-edge">
                +{links} of {linkSites} link sites
              </span>
            </>
          )}
          {" · "}
          {sources} sources in {repos}{" "}
          {repos === 1 ? "repository" : "repositories"}
          {used !== null && budget !== null && (
            <>
              {" · "}
              {tokens(used)} of {tokens(budget)} tokens
            </>
          )}
          {crossed.map((c, i) => (
            <span key={i}>
              <br />
              <span className="trace-k">Crossed</span> {c.from} → {c.to}{" "}
              <span className="trace-k">on the</span> {c.via}
            </span>
          ))}
          {locate && (
            <div>
              <div>
                {locate.header}
                {locate.steps.length > 0 && ":"}
              </div>
              {locate.steps.length > 0 && (
                <ul className="trace-locate-steps">
                  {locate.steps.map((s, i) => (
                    <li key={i}>
                      {s.lead}
                      {s.file && <LocateFileName file={s.file} />}
                      {s.tail} <span className="trace-k">— {s.result}</span>
                    </li>
                  ))}
                </ul>
              )}
              {locate.stopped && <div>{locate.stopped}</div>}
              {locate.outcome && (
                <div className="trace-locate-outcome">
                  {locate.outcome.lead}
                  {locate.outcome.file && (
                    <LocateFileName file={locate.outcome.file} />
                  )}
                  {locate.outcome.tail}
                </div>
              )}
            </div>
          )}
        </div>
      );
    }
    case "proposing": {
      if (detail.refused === "failed") {
        return (
          <div className="trace-detail">
            <span className="trace-k">Not offered</span> the rule could not be
            stored; say it again
          </div>
        );
      }
      const offered = str(detail.memory);
      const scope = str(detail.scope);
      const unindexed = str(detail.scope_dropped);
      const replaced = strs(detail.replaced);
      const removed = strs(detail.removed);
      return (
        <div className="trace-detail">
          {offered && (
            <>
              <span className="trace-k">Offered</span>{" "}
              <Chips values={[offered]} />
              {scope && (
                <>
                  {" "}
                  <span className="trace-k">for</span> {scope}
                </>
              )}
              {unindexed && (
                <>
                  {" "}
                  <span className="trace-k">everywhere:</span> {unindexed} is
                  not indexed
                </>
              )}
            </>
          )}
          {replaced.length > 0 && (
            <>
              {offered ? " · " : ""}
              <span className="trace-k">would replace</span>{" "}
              <Chips dim values={replaced} />
            </>
          )}
          {removed.length > 0 && (
            <>
              {offered || replaced.length > 0 ? " · " : ""}
              <span className="trace-k">would forget</span>{" "}
              <Chips dim values={removed} />
            </>
          )}
        </div>
      );
    }
    // Turns recorded before rules were offered: what was kept on its own.
    case "remembering": {
      if (detail.refused === "full") {
        return (
          <div className="trace-detail">
            <span className="trace-k">Refused</span> the memory is full; delete
            a rule on the Memory page
          </div>
        );
      }
      if (detail.refused === "failed") {
        return (
          <div className="trace-detail">
            <span className="trace-k">Not kept</span> the rule could not be
            written; say it again
          </div>
        );
      }
      const memoryText = str(detail.memory);
      const scope = str(detail.scope);
      const dropped = str(detail.scope_dropped);
      const replaced = strs(detail.replaced);
      const removed = strs(detail.removed);
      return (
        <div className="trace-detail">
          {memoryText && (
            <>
              <span className="trace-k">Kept</span>{" "}
              <Chips values={[memoryText]} />
              {scope && (
                <>
                  {" "}
                  <span className="trace-k">for</span> {scope}
                </>
              )}
              {dropped && (
                <>
                  {" "}
                  <span className="trace-k">everywhere:</span> {dropped} is not
                  indexed
                </>
              )}
            </>
          )}
          {replaced.length > 0 && (
            <>
              {memoryText ? " · " : ""}
              <span className="trace-k">replaces</span>{" "}
              <Chips dim values={replaced} />
            </>
          )}
          {removed.length > 0 && (
            <>
              {memoryText || replaced.length > 0 ? " · " : ""}
              <span className="trace-k">forgot</span>{" "}
              <Chips dim values={removed} />
            </>
          )}
        </div>
      );
    }
    case "writing": {
      const inTok = asNumber(detail.prompt_tokens);
      const outTok = asNumber(detail.completion_tokens);
      const cited = asNumber(detail.cited);
      const sources = asNumber(detail.sources);
      const cached = asNumber(detail.cached_tokens);
      const system = asNumber(detail.prompt_system);
      const sourceTok = asNumber(detail.prompt_sources);
      const attempts = asNumber(detail.attempts);
      const memories = asNumber(detail.memories);
      const readAt = strs(detail.read_at);
      return (
        <div className="trace-detail">
          {inTok !== null && <>{tokens(inTok)} tokens in</>}
          {/* The cached share sits next to the figure it is part of, never
              added to it: the endpoint read this much of the prompt before
              and charged a fraction for it. */}
          {cached !== null && cached > 0 && (
            <span className="trace-k"> ({tokens(cached)} cached)</span>
          )}
          {outTok !== null && (
            <>
              {inTok !== null ? " · " : ""}
              {tokens(outTok)} tokens out
            </>
          )}
          {cited !== null && sources !== null && (
            <>
              {" · "}
              {cited} of {sources} sources cited
            </>
          )}
          {/* A rework or re-explain answers from the record, re-read from
              git at the commit each repository was read at - not from the
              index as it stands now. */}
          {readAt.length > 0 && (
            <>
              {" · "}
              <span className="trace-k">read at</span>{" "}
              <Chips dim values={readAt} />
            </>
          )}
          {/* The second call the answer took. A call is retried at most once
              (`llm.Client`, attempts is 1 or 2) and the pipeline sends the key
              only past one, so a turn that went through first time says
              nothing at all. */}
          {attempts !== null && attempts > 1 && (
            <span className="trace-k"> · retried once</span>
          )}
          {/* Where the prompt went. Measured at four characters per token
              rather than billed, which is why it is said in the same breath
              rather than dressed as another exact figure. */}
          {system !== null && sourceTok !== null && (
            <span className="trace-k">
              {" · about "}
              {tokens(system)} of rules, {tokens(sourceTok)} of code
            </span>
          )}
          {/* The reader's own rules in the prompt. Only past zero: a reader
              with none is every reader before memory. */}
          {memories !== null && memories > 0 && (
            <span className="trace-k">
              {" · "}
              {memories}{" "}
              {memories === 1
                ? "standing instruction"
                : "standing instructions"}
            </span>
          )}
        </div>
      );
    }
    default:
      return null;
  }
}

/**
 * The timeline is expanded and grows as the steps arrive for as long as the turn
 * runs: progress is something the reader watches, and while it is moving there is
 * no toggle on screen at all. Every step is a node on one continuous line with the
 * time it took, and the running one carries the spinner. A step that has reported
 * what it found carries that under its label.
 *
 * The closing row is the state the turn ended in, and it is also the toggle: when
 * the turn closes, the steps roll up under it and the finished trace is one quiet
 * line saying who was answered and how long it took. A chevron opens it again, and
 * once the reader has opened it nothing closes it behind their back - the roll-up
 * fires on the running -> closed transition, once. A turn whose steps were never
 * kept, or never sent (a shared page), has the line and nothing to open.
 *
 * `role="status"` and `aria-live="polite"` while the turn is this session's, so
 * progress is read out as it happens and the row it closes on is announced. A
 * turn read back out of the record gets neither: nothing there is happening,
 * and a thread of ten stored turns would be ten live regions announcing
 * themselves as the page loads.
 */
export default function Trace({
  steps,
  state,
  startedAt,
  endedAt = null,
  live = true,
  audience = "ba",
  language = "",
}: {
  steps: Step[];
  state: TraceState;
  /** Whom the turn was answered for. */
  audience?: Audience;
  /** The answer's language by name, when it is not the page's own. */
  language?: string;
  /** When the turn was sent; the total on the closing row counts from here. */
  startedAt: number;
  /** When the turn closed, or null while it runs. */
  endedAt?: number | null;
  /** Whether this turn is one THIS session watched, rather than a record of
   * one. Only a turn being watched is announced. */
  live?: boolean;
}) {
  // A running step's duration ticks; once the turn has closed nothing moves.
  const [now, setNow] = useState(() => Date.now());
  // Open only while the turn is still running. A trace that mounts already
  // closed has no roll-up to wait for: a superseded attempt reopened with Show
  // remounts finished, and so does a turn read back out of the record.
  // Shuts when the run ends and never reopens by itself: a reader who opened
  // a finished trace keeps it open, and a later state change (waiting ->
  // decided) does not shut it under them.
  const [open, setOpen] = useOpenUntil(state !== "running", false);
  useEffect(() => {
    if (state !== "running") return;
    const id = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(id);
  }, [state]);

  const closedAt = endedAt ?? now;
  const told = steps.length > 0;
  const label =
    closingLabel(state, audience) +
    // Without steps the span is not known either: the record has none. After a
    // choice it would read as how long the reader took to make it.
    (told && state !== "decided"
      ? ` ${state === "failed" ? "after" : "in"} ${took(closedAt - startedAt)}`
      : "");

  return (
    <div
      role={live ? "status" : undefined}
      aria-live={live ? "polite" : undefined}
      className="trace mt-2 text-[13px] text-muted"
    >
      {state !== "running" && (
        <div className="flex min-h-7 flex-wrap items-center gap-x-3">
          {told ? (
            <button
              type="button"
              aria-expanded={open}
              onClick={() => setOpen((v) => !v)}
              className="flex min-h-7 items-center gap-1.5 text-left hover:text-ink pointer-coarse:min-h-11"
            >
              {label}
              <Chevron open={open} />
            </button>
          ) : (
            <span>{label}</span>
          )}
          {language && <span className="text-faint">{language}</span>}
          {/* The card under this says it to the eye. */}
          {live && state === "waiting" && (
            <span className="sr-only">Waiting for a choice</span>
          )}
        </div>
      )}
      <div
        className={"trace-steps" + (open ? " trace-steps-open" : "")}
        aria-hidden={open ? undefined : true}
      >
        <div className="trace-steps-inner">
          <ol className="steps text-sm text-muted">
            {steps.map((s, i) => {
              const last = i === steps.length - 1;
              const running = last && state === "running";
              const until = last ? closedAt : steps[i + 1].at;
              return (
                <li key={i}>
                  <span
                    className={"node " + (running ? "node-now" : "")}
                    aria-hidden="true"
                  />
                  <span
                    className={
                      "leading-7 " + (running ? "font-medium text-ink" : "")
                    }
                  >
                    {stepLabel(s.step)}
                  </span>
                  {/* The running step's clock ticks; in a live region every
                      tick would be announced. */}
                  <time
                    aria-hidden={running ? true : undefined}
                    className="font-mono text-[11.5px] leading-7 tabular-nums text-faint"
                  >
                    {seconds(until - s.at)}
                  </time>
                  {s.detail && <Detail step={s.step} detail={s.detail} />}
                </li>
              );
            })}
          </ol>
        </div>
      </div>
    </div>
  );
}

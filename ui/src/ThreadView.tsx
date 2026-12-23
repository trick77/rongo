import {
  memo,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useCallback,
} from "react";
import { iconButton } from "./chip";
import { useFlash, useRoom } from "./hooks";
import { threadRail } from "./page";
import { notesGutter } from "./SourceNotes";
import Question from "./Question";
import PasteChip from "./PasteChip";
import { strip } from "./pastes";
import TurnAttempt from "./TurnAttempt";
import ThreadFeedback, { finished } from "./ThreadFeedback";
import { CheckIcon, CopyIcon } from "./icons";
import { groupByQuestion, stageLabel, type Citation, type Turn } from "./turns";

/**
 * The reading half of a thread: the turns, and the sources they were written
 * from. It was Ask's own render until the share page needed the same thing
 * without a composer, a stream or a way to change anything.
 *
 * `actions` is the whole difference between the two callers. Ask passes every
 * one of them; the share page passes null, and the footer, the follow-up
 * chips, Retry and the candidate buttons are simply not rendered — a reader
 * with no session has no move to make, and offering one would be a lie.
 *
 * What the view remembers about itself — which failure is unfolded, which
 * answers have their sources open and which turn has just been copied — lives
 * here rather than in the caller: none of it is any of Ask's business. The
 * source viewer is the exception, and is the caller's: a page-level overlay.
 *
 * The view lays out its own rail, because the rail's width depends on whether
 * there are notes in the margin.
 */
export type ThreadActions = {
  onRetry: (i: number) => void;
  onReexplain: (i: number) => void;
  /** Reports whether the clipboard took it: the label must not say so if not. */
  onCopy: (i: number) => Promise<boolean>;
  onCopyQuestion: (i: number) => Promise<boolean>;
  onFollowup: (i: number, question: string) => void;
  onChoose: (i: number, idx: number) => void;
  // The too-broad panel's move: the repositories the reader picked off it.
  onNarrow: (i: number, repos: string[]) => void;
  // The rule card's two moves: keep the rule the turn offered, or not —
  // which on a turn that was only the instruction asks it as a question.
  onRemember: (i: number) => void;
  onDeclineRule: (i: number) => void;
};

type ThreadViewProps = {
  turns: Turn[];
  /** Locks every action while a turn is in flight. Always false read-only. */
  busy?: boolean;
  actions?: ThreadActions | null;
  /** Opens a cited file in the caller's viewer. */
  onOpenSource: (c: Citation) => void;
  /** Where a note in the margin reads its lines from. The share page passes
   * its own endpoint; see readSource. */
  sourceEndpoint?: string;
  /**
   * Which thread these turns are. Most of what this view remembers is an INDEX
   * into them, and the same index in the next thread is a different turn — so
   * a change here drops it rather than opening a breakdown nobody clicked.
   * Null is the unasked new question.
   */
  threadKey?: number | string | null;
};

/**
 * The head of one question: the words and the pastes folded under them. Whom
 * it was answered for is on the line below, the answer's own. Memoized for the reason TurnAttempt is — it is the other
 * half of what a streamed token used to redraw for every question in the
 * thread, peeling the pastes off each question again as it went.
 */
const TurnHeader = memo(function TurnHeader({
  question,
  pastes,
  head,
  canCopy,
  copied,
  onCopy,
}: {
  /** The question's own fields, not the turn that carried it: that turn is
   * replaced on every token while its answer streams, and its question is
   * not. */
  question: string;
  pastes: Turn["pastes"];
  /** The index of that turn, which is what copying addresses it by. */
  head: number;
  canCopy: boolean;
  copied: boolean;
  onCopy: (i: number) => void;
}) {
  // The typed words, with the pastes peeled off the tail to be drawn as
  // chips. A block that is not where the fold put it stays in the prose and
  // gets no chip.
  const { typed, matched } = strip(question, pastes);
  return (
    <>
      <div className="flex items-start gap-3">
        {/* Once, because it was asked once. Everything below is what
          came of it — a card, a failure, the answer, the same answer
          for the other audience — and each of those is a row in the
          record carrying a copy of these words. Printing the copies
          would say the reader typed the question again, which they
          did not. */}
        <div className="min-w-0 flex-1">
          {typed && <Question text={typed} />}
        </div>
        {/* The question's own copy, next to the words it copies.
          The answer's row copies the whole turn as Markdown, which is
          the wrong thing to paste into a ticket or the composer of
          another thread; and selecting the prose by hand fights a
          question folded at three lines.

          Always drawn, never revealed on hover: a phone has no hover,
          the same reason the diagram toolbar gives. Not on a shared
          page, where the answer's copy is gone too — one copy control
          without the other would read as an oversight rather than as
          a decision. */}
        {canCopy && (
          <button
            type="button"
            onClick={() => onCopy(head)}
            aria-label={copied ? "Question copied" : "Copy the question"}
            title={copied ? "Question copied" : "Copy the question"}
            className={iconButton + " text-faint pointer-coarse:-my-1.5"}
          >
            {copied ? <CheckIcon /> : <CopyIcon />}
          </button>
        )}
      </div>
      {/* Each paste folded to a line under the words, the way it
        stood in the composer. Folded: the reader knows what
        they pasted, and the answer is what they came for. */}
      {matched.some(Boolean) && (
        <div className="mt-2 flex flex-wrap gap-1.5">
          {pastes.map((p, i) =>
            matched[i] ? (
              <PasteChip key={i} text={p.text} lines={p.lines} />
            ) : null,
          )}
        </div>
      )}
    </>
  );
});

/** How wide the column has to be for notes beside the text: the notes and
 * their gap, and a text measure still worth reading. */
const notesRoom = 820;

/** What the reader said about an answer's sources, by that very list of
 * sources: turns are held by position, and the same position in the next
 * thread is a different answer. */
type Shown = ReadonlyMap<Citation[], boolean>;

/**
 * Whether an answer's sources are on screen. Until the reader says, only a
 * Developer's are, and only in the margin: an Analyst was given an explanation
 * with no paths in it on purpose, and a list opened unasked under the answer
 * would push what follows it off the screen.
 */
function sourcesShown(turn: Turn, shown: Shown, wide: boolean): boolean {
  return shown.get(turn.citations) ?? (turn.audience === "dev" && wide);
}

export default function ThreadView({
  turns,
  busy = false,
  actions = null,
  onOpenSource,
  sourceEndpoint,
  threadKey = null,
}: ThreadViewProps) {
  const [column, wide] = useRoom(notesRoom);
  const [shown, setShown] = useState<Shown>(new Map());
  const [copied, flashCopied, clearCopied] = useFlash<number>();
  // The question copied, by the index of the turn it was asked in. Its own
  // state: copying the question and copying the answer are two controls, and
  // one flag would light both.
  const [copiedQuestion, flashCopiedQuestion, clearCopiedQuestion] =
    useFlash<number>();
  // The superseded failures the reader has unfolded. A failure stays in the
  // record and stays on the page, but a turn that went on to answer should
  // not open with the attempt that broke — so it folds to a line, and the
  // line says what it is.
  const [openFailure, setOpenFailure] = useState<Set<number>>(new Set());
  // Everything handed to a turn is held steady across renders: a turn is
  // memoized (TurnAttempt), and one fresh function among its props would have
  // every turn drawn again for every streamed token.
  const toggleFailure = useCallback((i: number) => {
    setOpenFailure((prev) => {
      const next = new Set(prev);
      if (!next.delete(i)) next.add(i);
      return next;
    });
  }, []);

  // What the caller passed on its newest render, for the steady functions
  // below to call through to. The callers' own handlers are fresh arrows.
  const latest = useRef({ actions, onOpenSource, turns, wide });
  useLayoutEffect(() => {
    latest.current = { actions, onOpenSource, turns, wide };
  });
  const toggleSources = useCallback((i: number) => {
    const { turns, wide } = latest.current;
    const turn = turns[i];
    if (!turn) return;
    setShown((cur) =>
      new Map(cur).set(turn.citations, !sourcesShown(turn, cur, wide)),
    );
  }, []);
  const openSource = useCallback(
    (c: Citation) => latest.current.onOpenSource(c),
    [],
  );

  // Another thread: the indices this view is holding mean something else now.
  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- a reset keyed on the thread, once per switch
    setOpenFailure(new Set());
    clearCopied();
    clearCopiedQuestion();
    // eslint-disable-next-line react-hooks/exhaustive-deps -- the clears are stable; the thread is the trigger
  }, [threadKey]);

  // The thread's verdict sits among the buttons of the newest finished answer,
  // where the reader stops reading. The owner's view only — a shared page has
  // no actions — and never while a turn runs: the answer it would sit under is
  // about to stop being the newest. Held in a memo so the one turn carrying it
  // is not drawn again for every keystroke in the composer.
  const owner = actions !== null;
  // In the order the page draws them: a re-explain of an older question is
  // drawn under that question, so the newest row is not the answer at the
  // bottom of the page.
  const rated = useMemo(() => {
    if (!owner || typeof threadKey !== "string" || turns.some((t) => !t.done))
      return -1;
    const drawn = groupByQuestion(turns).flat();
    for (let k = drawn.length - 1; k >= 0; k--)
      if (finished(turns[drawn[k]])) return drawn[k];
    return -1;
  }, [owner, threadKey, turns]);
  const feedback = useMemo(
    // Keyed by the thread: a fresh instance per thread, so a write still out
    // for the last one can never be applied to this one.
    () =>
      rated >= 0 && typeof threadKey === "string" ? (
        <ThreadFeedback key={threadKey} threadId={threadKey} turns={turns} />
      ) : null,
    [rated, threadKey, turns],
  );

  // Markdown is memoized, and a fresh arrow per render would defeat it on
  // every turn at once. One handler per turn index is kept instead, and it
  // reads the turns through a ref so it never goes stale: the index is the
  // position in the thread on screen, which is what the reader clicked in.
  const markerOpen = useRef(new Map<number, (marker: number) => void>());
  function openMarker(i: number) {
    let f = markerOpen.current.get(i);
    if (!f) {
      f = (marker: number) => {
        const c = latest.current.turns[i]?.citations.find(
          (x) => x.marker === marker,
        );
        if (c) latest.current.onOpenSource(c);
      };
      markerOpen.current.set(i, f);
    }
    return f;
  }

  // The same for the set of backed markers: it is derived from a turn's
  // citations, so it is cached against that very array and only rebuilt when
  // the citations themselves are replaced.
  const backedSets = useRef(new WeakMap<Citation[], Set<number>>());
  function backedMarkers(turn: Turn) {
    if (!turn.done) return undefined;
    let s = backedSets.current.get(turn.citations);
    if (!s) {
      s = new Set(turn.citations.map((c) => c.marker));
      backedSets.current.set(turn.citations, s);
    }
    return s;
  }

  const copy = useCallback(
    async (turnIndex: number) => {
      const actions = latest.current.actions;
      if (!actions) return;
      // Only on a clipboard that actually took it. In an insecure context, or
      // with the permission refused, the button saying "Copied" would be a
      // plain lie — and the reader would paste whatever was there before.
      if (!(await actions.onCopy(turnIndex))) return;
      flashCopied(turnIndex);
    },
    [flashCopied],
  );

  const copyQuestion = useCallback(
    async (turnIndex: number) => {
      const actions = latest.current.actions;
      if (!actions) return;
      if (!(await actions.onCopyQuestion(turnIndex))) return;
      flashCopiedQuestion(turnIndex);
    },
    [flashCopiedQuestion],
  );

  // One article per question. The list itself stays flat — every action here
  // addresses a turn by its position in it — and only the rendering groups.
  const groups = useMemo(() => groupByQuestion(turns), [turns]);

  // The margin is there for the whole thread as soon as one answer uses it, so
  // the text keeps one left edge down the page. The running turn counts:
  // citations arrive after the last token, and a margin that opened then would
  // rewrap the column the reader is mid-sentence in.
  const margin =
    wide &&
    turns.some(
      (t) =>
        sourcesShown(t, shown, wide) &&
        (t.citations.length > 0 || (!t.done && !t.clarification)),
    );

  return (
    <div ref={column} className="w-full">
      <div
        className={
          margin ? `mx-auto max-w-[1040px] ${notesGutter}` : threadRail
        }
      >
        {/* eslint-disable-next-line react-hooks/refs -- openMarker and backedMarkers are per-turn caches that keep Markdown's props stable */}
        {groups.map((group, g) => {
          const asked = turns[group[0]];
          return (
            <article
              key={group[0]}
              // Counted in questions, not in rows: a turn asked twice because
              // the first attempt broke is still the first turn. The stats and
              // the verdict name turns by this number.
              aria-label={`Turn ${g + 1}`}
              className="mb-8 border-b border-border-soft pb-8 last:mb-0 last:border-b-0 [@media(max-height:500px)]:mb-4 [@media(max-height:500px)]:pb-4"
            >
              <TurnHeader
                question={asked.question}
                pastes={asked.pastes}
                head={group[0]}
                canCopy={!!actions}
                copied={copiedQuestion === group[0]}
                onCopy={copyQuestion}
              />

              {/* One entry per attempt. A turn answered on the first try has
                    exactly one and looks as it always did: no rail, no label,
                    nothing added for a thread that never needed grouping. */}
              <div
                className={
                  group.length > 1
                    ? "mt-3.5 grid gap-5 border-l-2 border-border pl-4"
                    : ""
                }
              >
                {group.map((i, k) => {
                  const turn = turns[i];
                  // A failure the reader has already moved past folds to a
                  // line. The last one in a turn never folds: its Retry button
                  // is the only way on from there.
                  const superseded = !!turn.error && k < group.length - 1;
                  // The turn's own answer: the first attempt that neither
                  // asked back, broke, nor only offered a rule. Everything
                  // answered after it is a re-explain of it.
                  const firstAnswer =
                    group.find(
                      (j) =>
                        !turns[j].clarification &&
                        !turns[j].error &&
                        !turns[j].instruction,
                    ) === i;
                  const folded = superseded && !openFailure.has(i);
                  const open = sourcesShown(turn, shown, wide);
                  return (
                    <TurnAttempt
                      key={i}
                      turn={turn}
                      i={i}
                      label={
                        group.length > 1 ? stageLabel(turn, firstAnswer) : null
                      }
                      superseded={superseded}
                      folded={folded}
                      busy={busy}
                      actions={actions}
                      isLast={i === turns.length - 1}
                      onMarkerOpen={openMarker(i)}
                      // Known once the turn is done: the citations event is
                      // the last thing before done, so a finished turn with
                      // none has none.
                      backed={backedMarkers(turn)}
                      sourcesOpen={open}
                      notes={
                        wide && open && turn.done && turn.citations.length > 0
                      }
                      // Without a margin a Developer's markers are the way to
                      // a source, list open or not.
                      showMarkers={open || (turn.audience === "dev" && !wide)}
                      sourceEndpoint={sourceEndpoint}
                      onOpenSource={openSource}
                      onToggleSources={toggleSources}
                      copied={copied === i}
                      onCopy={copy}
                      onToggleFailure={toggleFailure}
                      feedback={i === rated ? feedback : null}
                    />
                  );
                })}
              </div>
            </article>
          );
        })}
      </div>
    </div>
  );
}

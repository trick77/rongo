import { memo, useId, useRef, useState, type ReactNode } from "react";
import { chip, iconButton, quietButton } from "./chip";
import { CheckIcon, Chevron, CopyIcon, FollowUpIcon } from "./icons";
import { SourceList, SourceNotes } from "./SourceNotes";
import Markdown from "./markdown";
import Clarify from "./Clarify";
import Narrow from "./Narrow";
import Trace from "./Trace";
import MemoryChip from "./memory/MemoryChip";
import MemoryProposal from "./memory/MemoryProposal";
import {
  clock,
  languages,
  traceState,
  type Citation,
  type Turn,
} from "./turns";
import type { ThreadActions } from "./ThreadView";

/**
 * One attempt at a turn: its trace, its card or its answer, and the actions
 * on it. Cut out of ThreadView so that it can be memoized.
 *
 * A streamed token replaces the list of turns and the one turn being written;
 * every other turn is the object it was. Drawn inline, all of them were drawn
 * again for every token anyway — the trace, the card, the chips, the footer of
 * each — and a long thread was redrawn sixty times a second to append a word
 * to its last answer. Memoized, a turn is drawn again when something of its
 * own changed.
 *
 * Which is why every prop here is either a value of this turn or a function
 * that stays the same between renders: ThreadView holds the handlers steady
 * and passes the index for them to be called with. A fresh arrow in the
 * parent would undo the whole thing, silently —
 * ThreadViewRenders.test.tsx is what would say so.
 */
type TurnAttemptProps = {
  turn: Turn;
  /** The turn's position in the thread: what every action addresses it by. */
  i: number;
  /** What this attempt was, when its turn took more than one; else null. */
  label: string | null;
  /** A failure the reader has moved past, and whether it is folded away. */
  superseded: boolean;
  folded: boolean;
  busy: boolean;
  /** Null on a shared page: nothing to do, so nothing is offered. */
  actions: ThreadActions | null;
  /** The newest turn of the thread: the only one that offers what to ask next. */
  isLast: boolean;
  onMarkerOpen: (marker: number) => void;
  backed?: Set<number>;
  /** This answer's sources are on screen, and whether they are notes in the
   * margin (there is room) or a list under the answer. */
  sourcesOpen: boolean;
  notes: boolean;
  /** The text draws its citation markers. */
  showMarkers: boolean;
  /** Where a note reads its lines from; see readSource. */
  sourceEndpoint?: string;
  onOpenSource: (c: Citation) => void;
  onToggleSources: (i: number) => void;
  /** This turn's answer has just been copied. */
  copied: boolean;
  onCopy: (i: number) => void;
  onToggleFailure: (i: number) => void;
  /** The thread's verdict, among this answer's buttons. ThreadView hands it
   * to the newest answer only, and holds the element steady across renders. */
  feedback?: ReactNode;
};

/** "4 sources in billing-core and billing-ui": what the answer rests on, before
 * anything is opened. Where, only as long as it is a phrase, and not on a
 * phone, where the row has to hold the glyphs too. */
function SourcesLabel({ citations }: { citations: Citation[] }) {
  const n = citations.length;
  const repos = [...new Set(citations.map((c) => c.repo))];
  return (
    <span>
      {n} {n === 1 ? "source" : "sources"}{" "}
      <span className="max-sm:hidden">
        in{" "}
        {repos.length <= 2
          ? repos.join(" and ")
          : `${repos.length} repositories`}
      </span>
    </span>
  );
}

function TurnAttempt({
  turn,
  i,
  label,
  superseded,
  folded,
  busy,
  actions,
  isLast,
  onMarkerOpen,
  backed,
  sourcesOpen,
  showMarkers,
  notes,
  sourceEndpoint,
  onOpenSource,
  onToggleSources,
  copied,
  onCopy,
  onToggleFailure,
  feedback = null,
}: TurnAttemptProps) {
  // The marker under the pointer, whose note in the margin lights up.
  const [hot, setHot] = useState<number | null>(null);
  const prose = useRef<HTMLDivElement>(null);
  const listId = useId();
  const cites = turn.done && turn.citations.length > 0;
  const acts =
    actions !== null &&
    turn.done &&
    !!turn.messageId &&
    !turn.error &&
    !turn.clarification;
  return (
    <div>
      {label !== null && (
        <div className="flex items-center gap-2 text-[13px] font-medium text-ink-dim">
          <span className="-ml-[21px] h-1.5 w-1.5 rounded-full bg-muted outline-3 outline-bg" />
          {label}
          {turn.askedAt && (
            <time className="font-normal text-faint">
              {clock(turn.askedAt)}
            </time>
          )}
          {superseded && (
            <button
              type="button"
              onClick={() => onToggleFailure(i)}
              className="font-normal text-muted underline decoration-border underline-offset-2 hover:text-ink"
            >
              {folded ? "Show" : "Hide"}
            </button>
          )}
        </div>
      )}
      {!folded && (
        <>
          {/* A turn read back out of the record has the same timeline a live
                    one drew. `live` keeps its own meaning below, where it
                    decides whether the answer fades in as it arrives. */}
          {/* None for a row with nothing on it: the record also holds a turn
              still being answered in another window, and "Answered" above
              nothing would be untrue. */}
          {(turn.live ||
            turn.steps.length > 0 ||
            turn.text !== "" ||
            turn.error !== "" ||
            turn.clarification) && (
            <Trace
              steps={turn.steps}
              state={traceState(turn)}
              startedAt={turn.startedAt}
              endedAt={turn.endedAt}
              live={turn.live}
              audience={turn.audience}
              language={
                turn.language === "en"
                  ? ""
                  : (languages.find((l) => l.code === turn.language)?.name ??
                    turn.language)
              }
            />
          )}

          {/* Above the answer, and not ochre: ochre means "your move",
                    and there is no move to make here - the turn already did
                    what it could and is saying what it could not. */}
          {turn.notice && (
            <div
              role="note"
              className="mt-4 flex items-start gap-2.5 rounded-ui-sm border border-border border-l-2 border-l-elevated-border bg-panel px-3.5 py-2.5"
            >
              <span aria-hidden="true" className="font-mono text-muted">
                !
              </span>
              <p className="m-0 text-[13.5px] text-muted">{turn.notice}</p>
            </div>
          )}

          {turn.clarification &&
            (turn.clarification.tooBroad ? (
              <Narrow
                repos={turn.clarification.candidates}
                narrowedTo={turn.narrowedTo}
                onAsk={(repos) => actions?.onNarrow(i, repos)}
                readOnly={!actions}
              />
            ) : (
              <Clarify
                candidates={turn.clarification.candidates}
                chosenIdx={turn.chosenIdx}
                onChoose={(idx) => actions?.onChoose(i, idx)}
                readOnly={!actions}
              />
            ))}

          {/* One grid cell for the answer and everything under it, shared
                    with the notes in the margin: see SourceNotes. */}
          <div className="relative mt-4 grid grid-cols-[minmax(0,1fr)]">
            <div ref={prose} className="self-start [grid-area:1/1]">
              {/* ui-markdown carries the prose typography (index.css), the
                    same block ../loom uses; ui-answer sets the first
                    paragraph as the lead.

                    streaming marks an answer still arriving, and comes off
                    with the done event; nothing styles it any more. The text
                    fade is Markdown's fade prop, and the caret it once drew is
                    gone. */}
              {turn.text && (
                <div
                  className={`ui-markdown ui-answer${turn.done ? "" : " streaming"}`}
                >
                  <Markdown
                    text={turn.text}
                    onMarkerHover={notes ? setHot : undefined}
                    onMarkerOpen={onMarkerOpen}
                    // Known once the turn is done: the citations event is
                    // the last thing before done, so a finished turn with
                    // none has none.
                    backed={backed}
                    // Only a turn of THIS session fades its text in: it is
                    // the one whose words are arriving. A stored thread is
                    // mounted whole, and fading it would replay a
                    // conversation that was written long ago.
                    //
                    // Kept on for the rest of the turn's life rather than
                    // dropped at `done`: turning it off unwraps the
                    // segments, and the last ones - younger than the fade
                    // itself - would snap to full brightness at the moment
                    // the answer ends. Nothing re-fades, because the
                    // segments keep their keys and never remount.
                    fade={turn.live}
                    // The markers stay in the text either way; see showMarkers.
                    hideMarkers={!showMarkers}
                  />
                </div>
              )}

              {/* The retry sits beside the error, not in the footer below:
                    the footer only renders for a turn that has usage, and a
                    turn whose first call never reached the upstream has none.
                    It stays for the life of the turn — a second click is a
                    third turn, which is honest, and a "already retried" flag
                    would not survive a reload anyway. */}
              {turn.error && (
                <div className="mt-3 flex flex-wrap items-center gap-3">
                  <p role="alert" className="m-0 text-accent-strong">
                    {turn.error}
                  </p>
                  {turn.retry && actions && (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => actions.onRetry(i)}
                      className={chip + " disabled:opacity-50"}
                    >
                      Retry
                    </button>
                  )}
                </div>
              )}

              {/* What this turn did to the reader's memory, under the
                    answer it applies to. Undo only where there are actions:
                    a shared page never carries it anyway. */}
              {turn.memory && (
                <MemoryChip memory={turn.memory} readOnly={!actions} />
              )}

              {/* The rule this turn offers to keep, where the chip lands once
                    the reader says Remember. Only on a finished turn: No may
                    ask the words again, which waits on the stream. Never on a
                    page without actions: nobody there can decide it. */}
              {turn.proposal && actions && turn.done && !turn.error && (
                <MemoryProposal
                  proposal={turn.proposal}
                  busy={busy}
                  onRemember={() => actions.onRemember(i)}
                  onDecline={() => actions.onDeclineRule(i)}
                />
              )}

              {/* One row under the answer: what it rests on at the left, what to
                    do with it at the right. The sources are on a shared page
                    too; the rest is the owner's.

                    The actions need a stored answer to build from — never on a
                    turn that failed or ended by asking. Re-explain needs
                    sources besides: a turn answered by a template (nothing
                    found, no commits, a rule kept) has none, and offering it
                    would answer "the sources are no longer indexed" about
                    sources that never were. Copy stays. */}
              {(cites || acts) && (
                <div className="mt-6 border-y border-border-soft">
                  <div className="flex flex-wrap items-center gap-x-1 py-1.5">
                    {cites && (
                      <button
                        type="button"
                        aria-expanded={sourcesOpen}
                        aria-controls={
                          sourcesOpen && !notes ? listId : undefined
                        }
                        onClick={() => onToggleSources(i)}
                        className={quietButton + " -ml-2"}
                      >
                        {notes ? (
                          "Hide sources"
                        ) : (
                          <>
                            <SourcesLabel citations={turn.citations} />
                            <Chevron open={sourcesOpen} />
                          </>
                        )}
                      </button>
                    )}
                    <span className="ml-auto" />
                    {acts && !turn.sourceless && (
                      // On a phone a row of its own under the glyphs: beside them
                      // the words wrap.
                      <button
                        type="button"
                        disabled={busy}
                        onClick={() => actions.onReexplain(i)}
                        className={
                          quietButton +
                          " max-sm:order-last max-sm:-ml-2 max-sm:basis-full"
                        }
                      >
                        {turn.audience === "dev"
                          ? "Explain as Analyst"
                          : "Explain as Developer"}
                      </button>
                    )}
                    {acts && (
                      <button
                        type="button"
                        aria-label={copied ? "Copied" : "Copy as Markdown"}
                        title={copied ? "Copied" : "Copy as Markdown"}
                        onClick={() => onCopy(i)}
                        className={iconButton}
                      >
                        {copied ? <CheckIcon /> : <CopyIcon />}
                      </button>
                    )}
                    {acts && feedback}
                  </div>
                  {cites && sourcesOpen && !notes && (
                    <div className="border-t border-border-soft">
                      <SourceList
                        id={listId}
                        citations={turn.citations}
                        onOpen={onOpenSource}
                      />
                    </div>
                  )}
                </div>
              )}

              {/* What to ask next, last, where the reader is once the answer is
                    read. Only on the newest turn: an older answer's offers are
                    spent, and a card or a failed turn below means the reader's
                    move is there, not here.

                    Never ochre — ochre is "your move", and nothing here is
                    waiting on the reader. */}
              {actions && isLast && turn.done && turn.followups.length > 0 && (
                <nav aria-label="Follow-up questions" className="mt-3">
                  {turn.followups.map((q) => (
                    <button
                      key={q}
                      type="button"
                      disabled={busy}
                      onClick={() => actions.onFollowup(i, q)}
                      className="-mx-2 flex w-[calc(100%+1rem)] items-start gap-3 rounded-ui-sm px-2 py-2.5 text-left text-[15px] leading-6 text-ink-dim hover:bg-active hover:text-ink disabled:opacity-50"
                    >
                      <span className="grid h-6 place-items-center text-faint">
                        <FollowUpIcon />
                      </span>
                      {q}
                    </button>
                  ))}
                </nav>
              )}
            </div>
            {notes && (
              <SourceNotes
                citations={turn.citations}
                prose={prose}
                hot={hot}
                endpoint={sourceEndpoint}
                onOpen={onOpenSource}
              />
            )}
          </div>
        </>
      )}
    </div>
  );
}

export default memo(TurnAttempt);

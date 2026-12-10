import {
  useEffect,
  useId,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
} from "react";
import { ThumbDownIcon, ThumbUpIcon } from "./icons";
import { cancelButton, saveButton } from "./ThreadModals";
import { groupByQuestion, type Turn } from "./turns";

/** The reader's verdict on a thread as the server keeps it. A thumbs down
 * carries what the answer should have done instead. */
type Feedback = { verdict: 1 | -1; expected: string; upToMessageId: number };

function asFeedback(v: unknown): Feedback | null {
  if (!v || typeof v !== "object" || Array.isArray(v)) return null;
  const f = v as Partial<Feedback>;
  if (
    (f.verdict !== 1 && f.verdict !== -1) ||
    typeof f.upToMessageId !== "number"
  )
    return null;
  return {
    verdict: f.verdict,
    expected: typeof f.expected === "string" ? f.expected : "",
    upToMessageId: f.upToMessageId,
  };
}

/** The stored verdict on a thread: null for none, undefined when the server
 * would not say. */
async function readFeedback(
  threadId: string,
): Promise<Feedback | null | undefined> {
  const res = await fetch(`/api/threads/${threadId}/feedback`);
  if (!res.ok) return undefined;
  return asFeedback(await res.json());
}

/** A turn the server counts as a finished answer, the one thing a verdict can
 * cover: written, not failed, not a card asking back. */
export const finished = (t: Turn) =>
  t.done &&
  t.text !== "" &&
  !t.error &&
  !t.clarification &&
  t.messageId !== null;

/** The first turn holding an answer written after the verdict, or null when
 * the verdict covers everything on screen. By message id, not by position:
 * a re-explain of an older turn is newer than the turns below it, so the
 * newest answer the verdict covered can sit in turn 1 while turn 2 was on
 * screen too. Turns as the view counts them — a re-explain or a retry belongs
 * to the question it answers. */
function firstUncovered(turns: Turn[], upTo: number): number | null {
  const at = groupByQuestion(turns).findIndex((g) =>
    g.some((i) => finished(turns[i]) && (turns[i].messageId ?? 0) > upTo),
  );
  return at < 0 ? null : at + 1;
}

// The same face as the buttons beside them (Explain as…, Copy as Markdown,
// the follow-up chips): ink-dim at 13.5px on the panel, active on hover.
const thumb =
  "inline-flex h-7 w-6.5 items-center justify-center rounded-full text-ink-dim hover:bg-active hover:text-ink aria-pressed:bg-elevated aria-pressed:text-ink";
// A thumbs down waiting for its text: the reader's move, so ochre.
const waitingThumb =
  "inline-flex h-7 w-6.5 items-center justify-center rounded-full bg-ochre-wash text-ochre";

/** What a write sends, and the answer it was pinned to. */
type Want = { verdict: 1 | -1; expected: string; at: number };

/**
 * The reader's verdict on the whole thread, drawn among the buttons under the
 * newest answer — where the reader stops reading. ThreadView puts it on that
 * one answer only, never while a turn runs, never on a shared page. Its pieces
 * are flex items of that button row: the form a thumbs down opens and the
 * reason it stored take a row of their own beneath it.
 */
export default function ThreadFeedback({
  threadId,
  turns,
}: {
  threadId: string;
  turns: Turn[];
}) {
  const [fb, setFb] = useState<Feedback | null>(null);
  // The form belongs to the newest answer on screen when it was opened, and
  // shows only while that is still the newest. Text sent after the next
  // answer landed would pin the verdict to an answer the reader never judged
  // — whatever order the save, the running turn and the answer arrive in, a
  // newer answer closes it.
  const [pickingAt, setPickingAt] = useState<number | null>(null);
  // What the reader is writing; the stored text stays in fb until sent.
  const [draft, setDraft] = useState("");
  const [failed, setFailed] = useState(false);
  const newest = turns.reduce(
    (m, t) => (finished(t) ? Math.max(m, t.messageId ?? 0) : m),
    0,
  );
  const picking = pickingAt !== null && pickingAt === newest;
  // The thread the state on screen belongs to; a reply for another one is late.
  const shown = useRef(threadId);
  // Set by the reader's first write on this thread. The load's reply can be
  // older than that write, and must not undo what the reader just did.
  const touched = useRef(false);
  const box = useRef<HTMLTextAreaElement>(null);
  const form = useRef<HTMLFormElement>(null);
  const downButton = useRef<HTMLButtonElement>(null);
  const boxId = useId();
  // Whether the form is on screen, for a write's reply that lands later than
  // the render it started from.
  const isOpen = useRef(false);
  // Set by the reader's own open: only that takes focus and scrolls. A form
  // a failed save reopens leaves the reader where they are.
  const focusOnOpen = useRef(false);

  useEffect(() => {
    isOpen.current = picking;
  }, [picking]);

  useEffect(() => {
    shown.current = threadId;
    touched.current = false;
    // eslint-disable-next-line react-hooks/set-state-in-effect -- a reset keyed on the thread, before its read
    setFb(null);
    setPickingAt(null);
    setDraft("");
    setFailed(false);
    (async () => {
      try {
        const got = await readFeedback(threadId);
        if (got !== undefined && shown.current === threadId && !touched.current)
          setFb(got);
      } catch {
        // No verdict on screen is what a failed read leaves: the thumbs still
        // work, and the next click writes the truth.
      }
    })();
  }, [threadId]);

  // Into the text on the reader's open, the caret after what is already
  // there, the whole form in view: on a phone its foot otherwise lands under
  // the composer.
  useEffect(() => {
    const el = box.current;
    if (!picking || !el || !focusOnOpen.current) return;
    focusOnOpen.current = false;
    el.focus();
    el.setSelectionRange(el.value.length, el.value.length);
    const f = form.current;
    if (f && typeof f.scrollIntoView === "function")
      f.scrollIntoView({ block: "nearest" });
  }, [picking]);

  // A click shows at once; the server is told afterwards. Writes go one at a
  // time — two in flight can come back in the other order from the one the
  // server stored them in — and while one is out, further clicks only move
  // `want`, so the next write sends the reader's latest choice and the ones
  // in between are never sent. undefined: nothing waiting; null: clear.
  const want = useRef<Want | null | undefined>(undefined);
  const inflight = useRef(false);

  // The stored verdict, put on screen unless the reader clicked again while
  // it was out: then the next write sets the screen right. undefined when
  // the server would not say or the reply is no longer wanted.
  const reload = async (): Promise<Feedback | null | undefined> => {
    try {
      const got = await readFeedback(threadId);
      if (
        got === undefined ||
        shown.current !== threadId ||
        want.current !== undefined
      )
        return undefined;
      setFb(got);
      return got;
    } catch {
      // Nothing better to show than what is on screen.
      return undefined;
    }
  };

  const sync = async () => {
    if (inflight.current) return;
    inflight.current = true;
    try {
      while (want.current !== undefined) {
        const target = want.current;
        want.current = undefined;
        try {
          const res = await fetch(
            `/api/threads/${threadId}/feedback`,
            target === null
              ? { method: "DELETE" }
              : {
                  method: "PUT",
                  headers: { "Content-Type": "application/json" },
                  body: JSON.stringify({
                    verdict: target.verdict,
                    expected: target.expected,
                  }),
                },
          );
          if (!res.ok) throw new Error(`feedback ${res.status}`);
          // The server's own figures, unless the reader has moved on since.
          if (want.current === undefined && target !== null)
            setFb(asFeedback(await res.json()));
        } catch {
          // The reader moved on while it was out: the newer choice is
          // written next, and that write sets the screen right.
          if (want.current !== undefined) continue;
          // A write the server refused leaves the screen claiming what it
          // does not hold: read the truth back.
          const got = await reload();
          if (want.current !== undefined) continue;
          // Nothing to hand back for a thumbs up or a clear, for another
          // thread, or for text the server stored after all — only its reply
          // was lost.
          if (
            target?.verdict !== -1 ||
            shown.current !== threadId ||
            (got?.verdict === -1 && got.expected === target.expected)
          )
            continue;
          // Text the reader wrote is handed back to them, not lost — unless
          // they are already writing again, which stays as it is.
          setFailed(true);
          if (!isOpen.current) {
            focusOnOpen.current = false;
            setDraft(target.expected);
            setPickingAt(target.at);
          }
        }
      }
    } finally {
      inflight.current = false;
    }
  };

  const close = () => {
    setPickingAt(null);
    setFailed(false);
  };

  const cancel = () => {
    close();
    downButton.current?.focus();
  };

  const open = (text: string) => {
    focusOnOpen.current = true;
    setDraft(text);
    setFailed(false);
    setPickingAt(newest);
  };

  const up = () => {
    touched.current = true;
    close();
    setDraft("");
    if (fb?.verdict === 1) {
      setFb(null);
      want.current = null;
    } else {
      // Pinned to the newest answer, as the server will pin it.
      setFb({ verdict: 1, expected: "", upToMessageId: newest });
      want.current = { verdict: 1, expected: "", at: newest };
    }
    void sync();
  };

  // A thumbs down is stored only with its text: the click asks for it.
  const down = () => {
    if (picking) return cancel();
    if (fb?.verdict !== -1) return open("");
    touched.current = true;
    setFb(null);
    want.current = null;
    void sync();
  };

  const send = () => {
    const text = draft.trim();
    if (text === "") return;
    touched.current = true;
    setFb({ verdict: -1, expected: text, upToMessageId: newest });
    want.current = { verdict: -1, expected: text, at: newest };
    close();
    downButton.current?.focus();
    void sync();
  };

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    send();
  };

  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key === "Escape" && !e.nativeEvent.isComposing) {
      e.preventDefault();
      e.stopPropagation();
      cancel();
    } else if (
      e.key === "Enter" &&
      (e.ctrlKey || e.metaKey) &&
      !e.nativeEvent.isComposing
    ) {
      e.preventDefault();
      send();
    }
  };

  const uncovered = fb ? firstUncovered(turns, fb.upToMessageId) : null;
  const waiting = picking && fb?.verdict !== -1;
  const label =
    fb?.verdict === 1
      ? "Helpful"
      : fb?.verdict === -1
        ? "Not helpful"
        : "Helpful?";

  return (
    <>
      <span className="inline-flex items-center rounded-full border border-border bg-panel py-0.5 pr-0.5 pl-3.5">
        <span className="pr-1 text-[13.5px] text-ink-dim">{label}</span>
        <button
          type="button"
          aria-label="Helpful"
          title="Helpful"
          aria-pressed={fb?.verdict === 1}
          className={thumb}
          onClick={up}
        >
          <ThumbUpIcon />
        </button>
        <button
          ref={downButton}
          type="button"
          aria-label="Not helpful"
          title="Not helpful"
          aria-pressed={fb?.verdict === -1}
          aria-expanded={picking}
          className={waiting ? waitingThumb : thumb}
          onClick={down}
        >
          <ThumbDownIcon />
        </button>
      </span>
      {uncovered !== null && (
        <span className="text-[13.5px] text-muted">
          rated before turn {uncovered}
        </span>
      )}
      {/* order-last + basis-full: a row of its own under the buttons, below
          the usage pill that ends the row above. As wide as the answer: its
          68ch is counted in the prose's serif 16px, so the form takes that
          font and its content goes back to the body's. scroll-mb clears the
          composer stuck to the scroller's foot (156px on a phone) when the
          open scrolls the form into view. */}
      {picking && (
        <form
          ref={form}
          aria-label="Reason for negative feedback"
          className="order-last mt-1 max-w-[68ch] basis-full scroll-mb-44 rounded-ui-sm border border-l-2 border-border border-l-ochre bg-panel px-3.5 py-3 font-serif text-base"
          onSubmit={onSubmit}
          onKeyDown={onKeyDown}
        >
          <div className="font-sans text-[15px]">
            <div className="mb-2 flex flex-col gap-0.5 sm:flex-row sm:items-baseline sm:justify-between sm:gap-3">
              <label
                htmlFor={boxId}
                className="text-[13.5px] font-medium text-ink"
              >
                What should the answer have done instead?
              </label>
              <span className="text-xs whitespace-nowrap text-ochre">
                Required for negative feedback
              </span>
            </div>
            <textarea
              ref={box}
              id={boxId}
              rows={3}
              maxLength={2000}
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              placeholder="Describe the answer you expected…"
              // 16px on a touch screen or a phone: iOS Safari zooms in on a
              // focused field under 16px and never zooms back out. Grows with
              // its text, so no line is cut off; rows is the height where
              // field-sizing is not supported.
              className="field-sizing-content block max-h-[40vh] min-h-[calc(3lh+1rem+2px)] w-full resize-none rounded-ui-sm border border-border bg-bg px-2.5 py-2 text-sm text-ink outline-none placeholder:text-faint focus:border-accent max-sm:text-base pointer-coarse:text-base"
            />
            {failed && (
              <p role="alert" className="mt-2 text-xs text-danger">
                Could not save your feedback. Try again.
              </p>
            )}
            <div className="mt-2.5 flex items-center justify-end gap-2">
              <span className="mr-auto text-xs text-faint max-sm:hidden pointer-coarse:hidden">
                Ctrl+Enter to send, Esc to cancel
              </span>
              <button
                type="button"
                className={`${cancelButton} shrink-0 whitespace-nowrap max-sm:h-11`}
                onClick={cancel}
              >
                Cancel
              </button>
              <button
                type="submit"
                className={`${saveButton} shrink-0 whitespace-nowrap max-sm:h-11 max-sm:px-4.5`}
                disabled={draft.trim() === ""}
              >
                Send feedback
              </button>
            </div>
          </div>
        </form>
      )}
      {!picking && fb?.verdict === -1 && fb.expected !== "" && (
        <div className="order-last mt-0.5 flex max-w-[68ch] min-w-0 basis-full items-center gap-2 text-[13.5px] text-muted">
          <span className="min-w-0 truncate" title={fb.expected}>
            Your reason: {fb.expected}
          </span>
          <button
            type="button"
            className="shrink-0 text-[12.5px] text-muted underline decoration-border underline-offset-2 hover:text-ink"
            onClick={() => open(fb.expected)}
          >
            Edit
          </button>
        </div>
      )}
    </>
  );
}

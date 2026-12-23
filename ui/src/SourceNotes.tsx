import {
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";
import { highlightLines, languageForPath } from "./highlight";
import { useLoaded } from "./hooks";
import { Chevron } from "./icons";
import { shortSha, splitPath } from "./paths";
import { isCommit, readSource } from "./SourceView";
import { commitDay, type Citation } from "./turns";

/** The margin a note needs beside the text: its own 296px and the 44px gap.
 * ThreadView reserves it as padding, the notes hang into it. */
export const notesGutter = "pr-[340px]";

/** Between two notes that would otherwise overlap. */
const gap = 14;

/** What a citation is called and where it lives: the file name and its lines,
 * or a commit's subject and its day. */
function describe(c: Citation): { name: string; where: string; mono: boolean } {
  if (isCommit(c))
    return {
      name: c.subject ?? shortSha(c.sha),
      where: `${c.repo}, ${shortSha(c.sha)}, ${commitDay(c)}`,
      mono: false,
    };
  return {
    name: splitPath(c.path).base,
    where: `${c.repo}, lines ${c.start_line}–${c.end_line}`,
    mono: true,
  };
}

function Face({ c, end }: { c: Citation; end?: ReactNode }) {
  const { name, where, mono } = describe(c);
  return (
    <>
      <span className="w-5 shrink-0 font-mono text-[12.5px] leading-5 font-semibold text-accent-strong">
        {c.marker}
      </span>
      <span className="min-w-0 flex-1">
        <span
          className={
            "block text-[13px] leading-5 break-words text-ink-dim " +
            (mono ? "font-mono" : "")
          }
        >
          {name}
        </span>
        <span className="block text-[12.5px] leading-5 break-words text-faint">
          {where}
        </span>
      </span>
      {end}
    </>
  );
}

const title = (c: Citation) =>
  isCommit(c) ? undefined : `${c.path} (${c.branch})`;

/** The cited lines and nothing around them, read when the note is opened. */
function CitedLines({ c, endpoint }: { c: Citation; endpoint?: string }) {
  const [loaded] = useLoaded(() => readSource(c, endpoint), [c, endpoint]);
  const lines = loaded.state === "ready" ? loaded.lines : null;
  // Coloured as a whole file: a grammar started mid-comment colours the rest
  // of the range as if it were code.
  const cited = useMemo(
    () =>
      lines
        ? highlightLines(lines.join("\n"), languageForPath(c.path)).slice(
            c.start_line - 1,
            c.end_line,
          )
        : [],
    [lines, c],
  );
  if (loaded.state === "loading")
    return <p className="p-3 text-[12.5px] text-muted">Reading the file…</p>;
  if (loaded.state === "error")
    return (
      <p role="alert" className="p-3 text-[12.5px] text-muted">
        {loaded.message}
      </p>
    );
  if (cited.length === 0)
    return (
      <p className="p-3 text-[12.5px] text-muted">
        The file has changed since the answer was written and no longer has
        these lines.
      </p>
    );
  return (
    <pre className="max-h-80 overflow-auto py-2 font-mono text-[12px] leading-[1.55] text-ink-dim">
      {cited.map((line, k) => (
        <div key={k} className="grid w-max min-w-full grid-cols-[36px_1fr]">
          <span
            aria-hidden="true"
            className="pr-2 text-right text-faint select-none"
          >
            {c.start_line + k}
          </span>
          <span className="pr-3">{line}</span>
        </div>
      ))}
    </pre>
  );
}

function Note({
  c,
  hot,
  endpoint,
  onOpen,
}: {
  c: Citation;
  hot: boolean;
  endpoint?: string;
  onOpen: (c: Citation) => void;
}) {
  const [open, setOpen] = useState(false);
  const id = useId();
  const row =
    "flex w-full items-start gap-1.5 rounded-ui-sm px-2 py-1.5 text-left " +
    (hot ? "bg-active" : "hover:bg-active");
  // A commit has no lines to unfold; it opens where its diff is.
  if (isCommit(c))
    return (
      <button type="button" className={row} onClick={() => onOpen(c)}>
        <Face c={c} />
      </button>
    );
  return (
    <>
      <button
        type="button"
        title={title(c)}
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        className={row}
        onClick={() => setOpen((v) => !v)}
      >
        <Face
          c={c}
          end={
            <span className="leading-5 text-faint">
              <Chevron open={open} />
            </span>
          }
        />
      </button>
      {open && (
        <div
          id={id}
          className="mt-1 mb-1 overflow-hidden rounded-ui-sm border border-border bg-panel"
        >
          <CitedLines c={c} endpoint={endpoint} />
          <button
            type="button"
            onClick={() => onOpen(c)}
            className="w-full border-t border-border px-3 py-1.5 text-left text-[12.5px] text-muted hover:bg-active hover:text-ink"
          >
            Open the whole file
          </button>
        </div>
      )}
    </>
  );
}

/**
 * An answer's sources in the margin, each beside the first claim it backs.
 *
 * Placed by measuring: a note goes to the height of its marker, or under the
 * note above when two claims stand too close. Measured again whenever the text
 * reflows (a narrower window, a diagram that finished drawing) or a note grows
 * by being opened. A source with no marker left in the text goes to the end.
 *
 * `prose` holds the markers. Its top edge must be the top edge of the notes'
 * positioned ancestor, a one-cell grid the answer shares with them.
 */
export function SourceNotes({
  citations,
  prose,
  hot,
  endpoint,
  onOpen,
}: {
  citations: Citation[];
  prose: RefObject<HTMLDivElement | null>;
  /** The marker under the pointer. */
  hot: number | null;
  endpoint?: string;
  onOpen: (c: Citation) => void;
}) {
  const box = useRef<HTMLDivElement>(null);
  const [tops, setTops] = useState<Record<number, number>>({});
  const [height, setHeight] = useState(0);

  useLayoutEffect(() => {
    const text = prose.current;
    const aside = box.current;
    if (!text || !aside) return;
    const measure = () => {
      const zero = text.getBoundingClientRect().top;
      const notes = [...aside.querySelectorAll<HTMLElement>("[data-note]")].map(
        (el) => {
          const marker = text.querySelector(
            `[data-marker="${el.dataset.note}"]`,
          );
          return {
            n: Number(el.dataset.note),
            height: el.offsetHeight,
            want: marker
              ? marker.getBoundingClientRect().top - zero - 6
              : Infinity,
          };
        },
      );
      notes.sort((a, b) => (a.want === b.want ? a.n - b.n : a.want - b.want));
      const next: Record<number, number> = {};
      let free = 0;
      for (const note of notes) {
        const top = Number.isFinite(note.want)
          ? Math.max(note.want, free)
          : free;
        next[note.n] = top;
        free = top + note.height + gap;
      }
      setTops((cur) =>
        notes.every((note) => cur[note.n] === next[note.n]) ? cur : next,
      );
      setHeight(Math.max(free - gap, 0));
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(text);
    aside.querySelectorAll("[data-note]").forEach((el) => ro.observe(el));
    return () => ro.disconnect();
  }, [citations, prose]);

  // In the order they are drawn, so Tab walks down the margin.
  const drawn = [...citations].sort(
    (a, b) => (tops[a.marker] ?? 0) - (tops[b.marker] ?? 0),
  );
  return (
    <>
      <aside
        ref={box}
        aria-label="Sources"
        className="absolute top-0 left-[calc(100%+44px)] w-[296px]"
      >
        {drawn.map((c) => (
          <div
            key={c.marker}
            data-note={c.marker}
            className="absolute inset-x-0"
            style={{ top: tops[c.marker] ?? 0 }}
          >
            <Note
              c={c}
              hot={hot === c.marker}
              endpoint={endpoint}
              onOpen={onOpen}
            />
          </div>
        ))}
      </aside>
      {/* The notes are out of flow. In the answer's own grid cell this holds
          the row open to their foot, so more notes than there is text do not
          run into the next question. */}
      <div
        aria-hidden="true"
        className="pointer-events-none [grid-area:1/1]"
        style={{ height }}
      />
    </>
  );
}

/** The same sources as a list under the answer, where there is no margin to
 * put them in. A row opens the file. */
export function SourceList({
  id,
  citations,
  onOpen,
}: {
  id: string;
  citations: Citation[];
  onOpen: (c: Citation) => void;
}) {
  return (
    <ul id={id} aria-label="Sources" className="py-1.5">
      {citations.map((c) => (
        <li key={c.marker}>
          <button
            type="button"
            title={title(c)}
            onClick={() => onOpen(c)}
            className="-mx-2 flex w-[calc(100%+1rem)] items-start gap-1.5 rounded-ui-sm px-2 py-1.5 text-left hover:bg-active"
          >
            <Face c={c} />
          </button>
        </li>
      ))}
    </ul>
  );
}

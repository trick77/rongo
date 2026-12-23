import { memo } from "react";
import type { JSX, ReactNode } from "react";
import { highlightBlock, highlightFinished, languageOf } from "./highlight";
import Diagram, { DiagramPending, diagramSource } from "./diagram";

/**
 * A small Markdown renderer covering exactly what the answer prompt produces:
 * headings, paragraphs, bold, inline code, fenced code (coloured by its
 * language tag, see highlight.tsx), lists, pipe tables, and the one fence that
 * is not code: a `mermaid` fence, drawn by diagram.tsx.
 *
 * It builds React nodes and never HTML. The text is model output, and
 * dangerouslySetInnerHTML would turn a prompt injection into a script tag.
 * The one exception is the diagram, and diagram.tsx says what guards it.
 *
 * There is deliberately NO link syntax. Citation markers like [1] are what
 * makes an answer checkable; a renderer that consumed one — link parsing,
 * "tidy up stray brackets" — would break the evidence trail while looking
 * like it worked. A complete marker is STYLED as a superscript, never
 * consumed: the brackets stay in the text (visually hidden), so the rendered
 * text still reads "[1]" to a screen reader, a copy, or a test, and a
 * half-written "[1" mid-stream stays plain text until the bracket arrives.
 * A grouped marker "[1, 2]" is split into one complete "[n]" per number with
 * the separators kept between them, so it reads "[1], [2]"; a group with no
 * backed number at all is left verbatim, as any other unbacked marker.
 *
 * Which markers are real is the backend's call (citationsFor drops the ones
 * no source backs — from the citation list, not from the text). Once the
 * citations are known, a marker among them is a citation and an invented [7]
 * drops back to plain text, because a chip that looks checkable but leads
 * nowhere is the failure this renderer exists to prevent. While the answer
 * still streams and the list has not arrived, every marker already wears the
 * citation look: the list arrives last, and markers that change colour all at
 * once when the answer finishes read as a glitch, not as a verdict. Only the
 * hover hand-off to the Sources pane and the tap that opens the source wait
 * for the list, because until then there is no row to point at and no file
 * to open.
 *
 * An Analyst answer is drawn with its markers taken out (hideMarkers). The
 * stored text, the prompt and the citation list keep them - they are what
 * keeps the model honest - but a reader given an explanation with no paths
 * gets no chips pointing at paths either, until they ask for them under the
 * answer. Copy as Markdown strips them for every reader.
 *
 * Unterminated markup renders as text rather than swallowing the rest. The
 * answer is re-rendered on every streamed token, so half-written markup is the
 * normal case here, not an edge case.
 */

/** How long a segment of the streaming fade runs before it is closed. Text
 * arrives token by token, but fading per token would flicker, so segments end
 * at a clause character or once they are long enough — the same coarse
 * granularity ../loom uses (ui/src/chat/streamFade.ts). */
const maxSegChars = 28;

/** splitIntoSegments cuts one run of prose into the pieces that fade in
 * separately. Whitespace stays attached to the word before it, so joining the
 * segments returns the text unchanged. */
export function splitIntoSegments(value: string): string[] {
  const tokens = value.match(/\S+\s*|\s+/g);
  if (!tokens) return [value];
  const out: string[] = [];
  let current = "";
  for (const tok of tokens) {
    current += tok;
    if (/[.!?,;:—)\]]$/.test(tok.trimEnd()) || current.length >= maxSegChars) {
      out.push(current);
      current = "";
    }
  }
  if (current !== "") out.push(current);
  return out;
}

/** faded wraps one run of prose in the spans that carry the fade.
 *
 * Keyed by where the segment starts in the run its caller was given, never by
 * its position among the segments. The answer re-renders on every token, and
 * a span that remounted would restart its animation, so settled text would
 * flicker for as long as the answer keeps growing. An offset survives the
 * event that shifts the pieces around: the moment a marker's closing bracket
 * arrives, the prose before it stops being the tail of the run and becomes a
 * piece of its own, and only an offset keeps those segments the same
 * elements. The caller's own key namespaces the runs against each other.
 *
 * Code and citation chips are deliberately NOT wrapped: a chip re-fading on
 * every token flickers, and a span inside a highlighted block would fight
 * the grammar's own colouring. */
function faded(src: string, key: string, base: number): ReactNode[] {
  let at = base;
  return splitIntoSegments(src).map((seg) => {
    const span = (
      <span key={`${key}-w${at}`} className="stream-seg">
        {seg}
      </span>
    );
    at += seg.length;
    return span;
  });
}

/** One marker, or a grouped one: the prompt asks for [1][2], but a claim
 * resting on several sources still comes out as [1, 2] often enough. Read as
 * a single marker it matched nothing and stayed plain text next to chips. */
const markerBody = String.raw`\[(\d{1,3}(?:\s*,\s*\d{1,3})*)\]`;
const markerRe = new RegExp(markerBody, "g");

/** A marker taken out of prose takes one side's spaces with it: the ones
 * before it ("total [1]." → "total."), or, heading a line, the ones after
 * ("[1] The cart" → "The cart") - never the line's indentation, which nests
 * a list item. */
const leadMarkerRe = new RegExp(String.raw`^([ \t]*)${markerBody}[ \t]*`);
const markerSpaceRe = new RegExp(String.raw`[ \t]*${markerBody}`, "g");

/** A marker still being written at the very end of a streaming answer: an
 * opening bracket and as much of a number list as has arrived. */
const partialMarkerRe = /[ \t]*\[(?:\d{1,3}(?:\s*,\s*\d{0,3})*)?$/;

/** stripMarkers takes the citation markers out of an answer's prose and
 * leaves code as written: a fenced block, and an inline span - an unclosed
 * one to the end of its line, as the renderer shows it. "Copy as Markdown"
 * carries no markers, and an Analyst answer is drawn without them.
 *
 * backed, once the citations are known, limits it to markers a source
 * stands behind, as the chips are: "[200, 201]" with no source is a list of
 * status codes, and stays. A group with one backed number is a marker. */
export function stripMarkers(src: string, backed?: Set<number>): string {
  const cited = (nums: string) =>
    backed === undefined || nums.split(/\s*,\s*/).some((n) => backed.has(+n));
  const lead = (piece: string): string => {
    const m = leadMarkerRe.exec(piece);
    return m && cited(m[2]) ? lead(m[1] + piece.slice(m[0].length)) : piece;
  };
  // Between two words a space survives, or "Cart [1]and" reads "Cartand".
  const word = (ch: string | undefined) => !!ch && /[\p{L}\p{N}]/u.test(ch);
  let fenced = false;
  return src
    .split("\n")
    .flatMap((line) => {
      if (fenceRe.test(line)) {
        fenced = !fenced;
        return [line];
      }
      if (fenced) return [line];
      const out = line
        .split(/(`[^`]*`|`[^`]*$)/)
        .map((piece, p) => {
          if (p % 2 === 1) return piece;
          const rest = p === 0 ? lead(piece) : piece;
          return rest.replace(
            markerSpaceRe,
            (m, nums: string, at: number, all: string) => {
              if (!cited(nums)) return m;
              return word(all[at - 1]) && word(all[at + m.length]) ? " " : "";
            },
          );
        })
        .join("");
      // A line that was nothing but a marker goes whole: left empty, it
      // would end the paragraph it sat in.
      return out.trim() === "" && line.trim() !== "" ? [] : [out];
    })
    .join("\n");
}

/** holdBack drops a marker still being written from the end of a streaming
 * answer whose markers are hidden, so "[1" never flashes on screen until its
 * bracket arrives. Code still arriving is shown as it comes: inside an open
 * fence or an open inline span, "[1" is code. */
function holdBack(src: string): string {
  const lines = src.split("\n");
  if (lines.filter((l) => fenceRe.test(l)).length % 2 === 1) return src;
  const last = lines[lines.length - 1];
  if ((last.match(/`/g)?.length ?? 0) % 2 === 1) return src;
  return src.replace(partialMarkerRe, "");
}

/** text renders one run of plain text, with complete citation markers as
 * superscripts, one per number of a grouped marker. onMarker lets the view
 * react to a marker being pointed at.
 *
 * fade says whether the prose carries the streaming fade, and is off unless
 * the caller asks for it: text that is not arriving right now — a thread
 * being opened — must never fade, so the default is the safe one.
 *
 * Bold turns it off too:
 * until the closing ** arrives the words render as the literal text they came
 * as, at full brightness, and the <strong> that replaces them is a new
 * element whose children mount fresh whatever their keys. Segments inside it
 * would start their fade at that moment, so a phrase the reader had already
 * read would drop to a fifth of its brightness and climb back. */
function text(
  src: string,
  key: string,
  hooks: MarkerHooks,
  fade = false,
): ReactNode[] {
  const out: ReactNode[] = [];
  let last = 0;
  let n = 0;
  const known = hooks.backed !== undefined;
  for (const m of src.matchAll(markerRe)) {
    const i = m.index ?? 0;
    if (i > last) {
      const run = src.slice(last, i);
      if (fade) out.push(...faded(run, key, last));
      else out.push(run);
    }
    // Every number becomes a complete marker of its own, brackets included,
    // with the separators kept between them: a group [1, 2] reads "[1], [2]"
    // to a screen reader, a copy, or a test - each piece checkable alone.
    // On screen the chips sit side by side, as [1][2] would; a separator
    // stays visible only where a chip would otherwise touch plain text.
    const parts = m[1].split(/(\s*,\s*)/);
    const plain = (part: string) => known && !hooks.backed!.has(Number(part));
    if (parts.every((part, p) => p % 2 === 1 || plain(part))) {
      // Nothing behind any of it: plain text, as it came. Answers stored
      // before groups were read have no rows for their numbers.
      out.push(m[0]);
      last = i + m[0].length;
      continue;
    }
    parts.forEach((part, p) => {
      if (p % 2 === 1) {
        const visible = plain(parts[p - 1]) || plain(parts[p + 1]);
        out.push(
          visible ? (
            part
          ) : (
            <span key={`${key}-s${i}-${p}`} className="sr-only">
              {part}
            </span>
          ),
        );
        return;
      }
      const marker = Number(part);
      if (plain(part)) {
        // No source behind it: plain text.
        out.push(`[${part}]`);
        return;
      }
      // Once its source is known the chip is a button that opens it: on a
      // tablet there is no hover and no pane, and a chip that cannot be
      // tapped leaves the reader no way to a source but a collapsed list
      // under the answer. The brackets stay in the text either way.
      //
      // nowrap: the sr-only bracket after the button is a break opportunity,
      // and a chip whose number fits the line but whose right padding does
      // not gets split - the number at the end of one line, a 4px sliver of
      // background at the start of the next.
      const open = known && hooks.onOpen;
      out.push(
        <sup
          key={`${key}-m${n++}`}
          // What SourceNotes finds the claim's height by.
          data-marker={marker}
          className="mx-px whitespace-nowrap rounded bg-accent-dim px-1 font-mono text-[10px] font-semibold text-accent-strong"
          onMouseEnter={() => known && hooks.onHover?.(marker)}
          onMouseLeave={() => known && hooks.onHover?.(null)}
        >
          <span className="sr-only">[</span>
          {open ? (
            <button
              type="button"
              onClick={() => hooks.onOpen?.(marker)}
              // sup resets line-height to 0, which would give the button no
              // height at all; the padding widens the hit area for a finger
              // without moving the text around it.
              className="-mx-1 -my-2 cursor-pointer px-1 py-2 leading-none text-inherit hover:underline"
            >
              {part}
            </button>
          ) : (
            part
          )}
          <span className="sr-only">]</span>
        </sup>,
      );
    });
    last = i + m[0].length;
  }
  if (last < src.length) {
    const run = src.slice(last);
    if (fade) out.push(...faded(run, key, last));
    else out.push(run);
  }
  return out;
}

/** inline renders bold and inline code inside one block of text. `fade`
 * rides along to the prose runs; see text(). */
function inline(
  src: string,
  key: string,
  hooks: MarkerHooks,
  fade: boolean,
): ReactNode[] {
  const out: ReactNode[] = [];
  let rest = src;
  let n = 0;
  while (rest.length > 0) {
    const code = rest.indexOf("`");
    const bold = rest.indexOf("**");
    if (code < 0 && bold < 0) {
      out.push(...text(rest, `${key}-t${n}`, hooks, fade));
      break;
    }
    const first = code < 0 ? bold : bold < 0 ? code : Math.min(code, bold);
    if (first > 0)
      out.push(...text(rest.slice(0, first), `${key}-t${n++}`, hooks, fade));
    if (first === code) {
      const end = rest.indexOf("`", first + 1);
      if (end < 0) {
        out.push(rest.slice(first));
        break;
      }
      out.push(
        <code
          key={`${key}-c${n++}`}
          // Surface only: the mono family and the size come from .ui-markdown.
          className="rounded-[5px] border border-border bg-active"
        >
          {rest.slice(first + 1, end)}
        </code>,
      );
      rest = rest.slice(end + 1);
    } else {
      const end = rest.indexOf("**", first + 2);
      if (end < 0) {
        out.push(rest.slice(first));
        break;
      }
      out.push(
        <strong key={`${key}-b${n++}`}>
          {text(rest.slice(first + 2, end), `${key}-bt${n}`, hooks, false)}
        </strong>,
      );
      rest = rest.slice(end + 2);
    }
  }
  return out;
}

// The info string after the opening fence names the language; a closing fence
// has none and the group stays empty.
/** fenceRe opens or closes a fenced block; the capture is the info string.
 * Exported for diagramExport.ts, which walks the same fences to rewrite a
 * diagram for the clipboard. */
export const fenceRe = /^\s*```\s*([\w+#-]*)/;
const headingRe = /^(#{1,6})\s+(.*)$/;
const bulletRe = /^\s*[-*]\s+(.*)$/;
const orderedRe = /^\s*\d+[.)]\s+(.*)$/;

/** sepRe is a table's second line: the dashes under the header row, with or
 * without the outer pipes and with GFM's alignment colons (which are read as
 * syntax and then ignored - the columns are left-aligned either way). */
const sepRe = /^\s*\|?\s*:?-+:?\s*(?:\|\s*:?-+:?\s*)*\|?\s*$/;

/** tableAt says a table starts at `at`. It is the dashes that make a table,
 * never the pipes above them: a sentence about `a | b` is prose, and a header
 * row whose separator has not arrived yet is prose too, until it does.
 *
 * This is a lookahead over two lines rather than a line test, which is why it
 * is not part of startsBlock - and why the paragraph loop below has to ask it
 * the same question. A single-line "starts with a pipe" test there would let
 * the paragraph branch consume nothing while the table branch still waited for
 * the separator, and renderMarkdown would spin on every streamed token. */
function tableAt(lines: string[], at: number): boolean {
  return (
    at + 1 < lines.length &&
    lines[at].includes("|") &&
    !fenceRe.test(lines[at]) &&
    lines[at + 1].includes("|") &&
    sepRe.test(lines[at + 1])
  );
}

/** cellsOf cuts one row into its cells.
 *
 * The split respects inline code and GFM's escaped \|, because a cell holding
 * `a | b` is one cell and not two - an answer about a shell pipeline or a
 * regex holds exactly that. The outer pipes of `| a | b |` delimit, so the
 * empty pieces outside them are dropped; an empty cell written INSIDE the row
 * survives. */
function cellsOf(row: string): string[] {
  const out: string[] = [];
  let cur = "";
  let code = false;
  for (let i = 0; i < row.length; i++) {
    const ch = row[i];
    if (ch === "\\" && row[i + 1] === "|") {
      cur += "|";
      i++;
      continue;
    }
    if (ch === "`") code = !code;
    if (ch === "|" && !code) {
      out.push(cur);
      cur = "";
      continue;
    }
    cur += ch;
  }
  out.push(cur);
  if (row.trim().startsWith("|")) out.shift();
  // The trailing piece goes only when the closing pipe really delimited: it is
  // then empty. Reading the row's LAST CHARACTER instead loses the whole row
  // whenever a backtick is still unbalanced - the pipe was swallowed into the
  // code span, the piece holds the row's only text, and every streamed table
  // with a pipe inside inline code passes through exactly that state.
  if (out.length > 0 && out[out.length - 1].trim() === "") out.pop();
  return out.map((cell) => cell.trim());
}

function startsBlock(line: string): boolean {
  return (
    fenceRe.test(line) ||
    headingRe.test(line) ||
    bulletRe.test(line) ||
    orderedRe.test(line)
  );
}

type MarkerHooks = {
  onHover?: (marker: number | null) => void;
  /** Opens the source behind a marker; the chip is a button only once
   * `backed` says there is one. */
  onOpen?: (marker: number) => void;
  /** The markers a source backs, once the citations have arrived; undefined
   * while they are still unknown. */
  backed?: Set<number>;
};

/** renderMarkdown turns one answer into block-level nodes. */
export function renderMarkdown(
  src: string,
  hooks: MarkerHooks = {},
  fade = false,
): ReactNode[] {
  const lines = src.split("\n");
  const out: ReactNode[] = [];
  let i = 0;
  let k = 0;

  while (i < lines.length) {
    const line = lines[i];

    const fence = fenceRe.exec(line);
    if (fence) {
      const body: string[] = [];
      i++;
      while (i < lines.length && !fenceRe.test(lines[i])) body.push(lines[i++]);
      // Past the end when the stream stopped inside the block. The content is
      // still code and is shown as code.
      const closed = i < lines.length;
      i++;
      let tag = fence[1];
      const src = closed ? diagramSource(tag, body.join("\n")) : null;
      if (src !== null) {
        // A diagram fence is drawn once it is complete; the card draws it,
        // says so while the renderer works, and says so when the renderer
        // refuses it, keeping the source underneath.
        out.push(<Diagram key={k++} src={src} />);
        continue;
      }
      if (tag === "diagram" || tag === "mermaid") {
        // While the fence is still arriving the reader sees that a picture
        // is on its way, not the source flashing by. Once the citations are
        // known the turn is over: a fence still open then (a stream cut, or
        // a stored answer holding one) is shown as the text it is, never a
        // placeholder that waits for nothing.
        if (!closed && hooks.backed === undefined) {
          out.push(<DiagramPending key={k++} />);
          continue;
        }
        tag = "";
      }
      // A fence still arriving ends on the newline its last line was written
      // with, and that empty line is not content yet — the next token fills
      // it. Kept, it opens a blank line inside the block that the next token
      // then closes again, and the code block jumps by a line on every fence
      // that streams.
      if (!closed && body.length > 0 && body[body.length - 1] === "")
        body.pop();
      // Coloured straight from the grammar, never through text(): a marker-
      // shaped a[1] inside code is code, as the backend's splitFences agrees.
      out.push(
        <pre
          key={k++}
          // Surface and layout only. The block keeps its own mono size —
          // the syntax colouring and the source viewer are tuned to it.
          className="overflow-x-auto rounded-ui-sm border border-border bg-panel p-3 font-mono text-[13px] leading-relaxed"
        >
          <code>
            {(closed ? highlightFinished : highlightBlock)(
              body.join("\n"),
              languageOf(tag),
            )}
          </code>
        </pre>,
      );
      continue;
    }

    const h = headingRe.exec(line);
    if (h) {
      // The page already owns h1, so # starts at h2 and the outline stays sane.
      const level = Math.min(h[1].length + 1, 4);
      const Tag = `h${level}` as keyof JSX.IntrinsicElements;
      out.push(<Tag key={k++}>{inline(h[2], `h${k}`, hooks, fade)}</Tag>);
      i++;
      continue;
    }

    if (line.trim() === "") {
      i++;
      continue;
    }

    const ordered = orderedRe.test(line);
    if (ordered || bulletRe.test(line)) {
      const items: ReactNode[] = [];
      while (i < lines.length) {
        const m = ordered ? orderedRe.exec(lines[i]) : bulletRe.exec(lines[i]);
        if (!m) break;
        items.push(
          <li key={items.length}>
            {inline(m[1], `li${k}-${items.length}`, hooks, fade)}
          </li>,
        );
        i++;
      }
      const List = ordered ? "ol" : "ul";
      out.push(<List key={k++}>{items}</List>);
      continue;
    }

    if (tableAt(lines, i)) {
      const head = cellsOf(lines[i]);
      const key = k++;
      i += 2;
      const rows: string[][] = [];
      while (
        i < lines.length &&
        lines[i].trim() !== "" &&
        !startsBlock(lines[i]) &&
        lines[i].includes("|")
      ) {
        // The header decides the width. A row that came up short or long is
        // normal model output, and columns that stopped lining up would be a
        // worse table than a padded one. A row of nothing but its opening pipe
        // is not a row yet - the first token of one still arriving - and an
        // empty band would flash under the header for as long as it took the
        // rest to come.
        const cells = cellsOf(lines[i]);
        i++;
        if (cells.length === 0) continue;
        while (cells.length < head.length) cells.push("");
        rows.push(cells.slice(0, head.length));
      }
      // Cells run through inline(), so a marker in one is a chip and a cell of
      // code is code. The fade is off for the same reason bold turns it off:
      // the cell mounts fresh the moment the separator row arrives, and text
      // the reader had already read would drop to a fifth of its brightness
      // and climb back.
      out.push(
        // A table wider than the column scrolls inside its own box rather
        // than pushing the answer sideways.
        <div key={key} className="overflow-x-auto">
          <table>
            <thead>
              <tr>
                {head.map((cell, c) => (
                  <th key={c}>
                    {inline(cell, `tb${key}-h${c}`, hooks, false)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row, r) => (
                <tr key={r}>
                  {row.map((cell, c) => (
                    <td key={c}>
                      {inline(cell, `tb${key}-${r}-${c}`, hooks, false)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>,
      );
      continue;
    }

    const para: string[] = [];
    while (
      i < lines.length &&
      lines[i].trim() !== "" &&
      !startsBlock(lines[i]) &&
      !tableAt(lines, i)
    ) {
      para.push(lines[i++]);
    }
    out.push(
      <p key={k++} className="whitespace-pre-wrap">
        {inline(para.join("\n"), `p${k}`, hooks, fade)}
      </p>,
    );
  }

  return out;
}

/** Markdown renders one answer. */
function Markdown({
  text: src,
  onMarkerHover,
  onMarkerOpen,
  backed,
  fade = false,
  hideMarkers = false,
}: {
  text: string;
  onMarkerHover?: (marker: number | null) => void;
  /** Called with the marker when a backed chip is clicked or tapped. */
  onMarkerOpen?: (marker: number) => void;
  /** Markers with a source behind them; leave undefined while unknown. */
  backed?: Set<number>;
  /** Whether this answer's prose fades in segment by segment. The fade shows
   * text ARRIVING, so it belongs to an answer streaming into this session and
   * to nothing else: a thread being opened mounts its answers all at once,
   * and fading them would wash a conversation the reader had already read
   * back in as if it were being written now. Off unless asked for. */
  fade?: boolean;
  /** Draws the answer without its citation markers: an Analyst's view. The
   * text keeps them; see the header comment. */
  hideMarkers?: boolean;
}) {
  if (hideMarkers) {
    src = stripMarkers(src, backed);
    if (backed === undefined) src = holdBack(src);
  }
  return (
    <>
      {renderMarkdown(
        src,
        { onHover: onMarkerHover, onOpen: onMarkerOpen, backed },
        fade,
      )}
    </>
  );
}

/**
 * Memoized, because rendering an answer is not cheap: every fenced block is
 * run through lowlight here, synchronously, and a thread on screen holds a
 * dozen of them. Without this the whole conversation was highlighted again on
 * every re-render of the shell — including the two renders of the thread being
 * LEFT that a rail click causes, before the new one has even been fetched.
 *
 * The props are stable by construction: the text and the citation set belong
 * to a turn, and the callers hand over callbacks that keep their identity
 * (see ThreadView's markerOpen).
 */
export default memo(Markdown);

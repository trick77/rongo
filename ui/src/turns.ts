/**
 * A turn, and everything that shapes one into what the page shows.
 *
 * Split out of Ask so the reading half of a thread has a home of its own:
 * ThreadView draws these, Ask streams into them, and the share page — which
 * has no composer and no stream at all — reads them straight off the record.
 * Nothing here talks to the network; that stays in the views.
 */
import { isoDay, shortSha } from "./paths";
import { type ClarifyCandidate } from "./Clarify";
import { type Step, type TraceState } from "./Trace";
import { isCommit, type SourceRef } from "./SourceView";
import { mermaidize } from "./diagramExport";
import { stripMarkers } from "./markdown";
import { fold, strip, type PastedText } from "./pastes";

export type Citation = SourceRef;

export type Audience = "ba" | "dev";

/** The languages the answer can be written in; the backend's allowlist. */
export const languages: { code: string; name: string }[] = [
  { code: "en", name: "English" },
  { code: "de", name: "Deutsch" },
  { code: "fr", name: "Français" },
  { code: "it", name: "Italiano" },
];
/** The clarification a turn ended with, as this view needs it: the id of the
 * message that carries the card (used to resume it) and its candidates. */
type TurnClarification = {
  messageId: number;
  candidates: ClarifyCandidate[];
  // True when the turn ended by asking for a NARROWER question rather than by
  // offering a choice. The rows look the same either way — a repository and a
  // branch — so the panel and the card cannot be told apart without it.
  tooBroad: boolean;
};

/** What a failed turn is asked again with: the endpoint and the body of the
 * request that failed, kept so a retry re-issues exactly that. Null on a turn
 * that has nothing to offer — one still running, one that answered, and a
 * resume, whose card is its own retry. */
type RetryRequest = {
  url: string;
  body: Record<string, unknown>;
};

export type Turn = {
  // The question as asked and as the record has it: what was typed, then
  // every paste folded onto its tail (see pastes.ts). This is what every
  // resend carries and what "Copy the question" copies.
  question: string;
  // Which trailing blocks of question were pasted rather than typed. The
  // view strips them off to draw the typed words as prose and each paste as
  // a chip. Empty on a turn that carried none.
  pastes: PastedText[];
  audience: Audience;
  language: string;
  text: string;
  citations: Citation[];
  // Every "status" event in order, for the timeline: on the server's time
  // shifted onto the browser's clock (withStep), or the arrival time when
  // the server sent none.
  steps: Step[];
  // The smallest (arrival - server time) seen this turn: the clock offset,
  // since buffering only ever adds delay.
  clockSkew?: number;
  error: string;
  // The request this turn was made with, kept so a failure can be asked
  // again. Set while the turn streams, so it is there whichever way the turn
  // ends; only a turn that also carries an error ever shows the button.
  retry: RetryRequest | null;
  done: boolean;
  // The id of the message this turn was recorded as, once known. Reexplain
  // needs it; a turn still in flight has none yet.
  messageId: number | null;
  // The id the thread event filed the question under, while the turn still
  // streams. Apart from messageId on purpose: an id there would regroup the
  // turn mid-answer. A stream that drops before its error or done could say
  // the id again hands it to messageId on failing, so Retry asks again as
  // another attempt at this row instead of filing the question twice.
  recordedAs?: number;
  // Whether the server has a row for this turn. A turn that failed before the
  // record was written is on screen but not in the thread, and must not pin
  // the thread's language — the reader has to be able to pick another one and
  // try again.
  recorded: boolean;
  // The question this turn is an attempt at: the message id of the turn that
  // carried it, or null when this turn IS that one. A resume, a retry and a
  // re-explain all repeat the question text of the turn they continue — the
  // thread is a record and nothing in it is rewritten — so this link is the
  // only thing that says the question was asked once, and it is what the view
  // groups by. Without it the page would print the same question three times
  // and claim it was typed three times.
  headId: number | null;
  clarification: TurnClarification | null;
  // What the turn had to say about its own scope - a repository the question
  // named that the index does not carry. Empty on every ordinary turn, and
  // shown above the answer rather than inside it: it is about the answer, not
  // part of it.
  notice: string;
  // The candidate picked on this turn's card, or null before a choice. Once
  // set it stays — picking a different candidate later starts a NEW turn,
  // never rewriting this one.
  chosenIdx: number | null;
  // The repositories a too-broad panel was narrowed to, once the turn it
  // started has run. Null on every other turn, and on the panel itself until
  // the reader picks.
  narrowedTo: string[] | null;
  // True for a turn created in this session. A turn restored from the
  // record carries no live trace — it is finished by definition.
  live: boolean;
  // When the turn was sent and when it closed, for the timeline's totals.
  startedAt: number;
  endedAt: number | null;
  // What the turn paid for — every call it made, summed, and priced when
  // the server has prices. Null until the usage event arrives, and for a
  // stored turn older than the record of it.
  usage: Usage | null;
  // The moment the question was asked, as the record has it, or now.
  askedAt: string;
  // The questions this answer offers to ask next. Only the newest answered
  // turn shows them: the older ones are a record of what was asked, and a
  // thread of stale offers would compete with the answer in front of the
  // reader.
  followups: string[];
  // True for a turn answered from no sources: nothing found, an empty
  // commit window, an instruction kept. There is nothing to re-explain
  // from, so the footer hides that action. Said by the server, on the done
  // event and on the record; a turn still running is not yet known.
  sourceless: boolean;
  // The standing instruction this turn saved ("never draw flowcharts"),
  // what it replaced and what the reader asked to forget, for the chip under
  // the answer. Null on every other turn. A stored turn carries only the rule
  // it saved, and only while that rule exists: a deleted rule leaves no chip.
  memory: TurnMemory | null;
  // The rule this turn offers to keep, while the reader has not said
  // Remember or No: the ochre card under the answer. rongo never keeps one
  // on its own. Null on every other turn and once decided.
  proposal: TurnProposal | null;
  // True for a turn that was only a standing instruction, nothing asked.
  // Its answer is the question the card asks; an attempt after it — the
  // reader said No and had the words asked as a question — is the turn's
  // answer, not a re-explain of it.
  instruction: boolean;
};

/** The rule a turn offers to keep, as the memory_proposal event and the
 * record carry it. */
export type TurnProposal = {
  text: string;
  // The project or repository the rule would be limited to; empty is
  // everywhere.
  scope: string;
  // The reader's rules Remember would take away: contradicted, or asked to
  // be forgotten.
  replaced: string[];
  removed: string[];
  // The turn was only this instruction: No asks it as a question.
  alone: boolean;
  // A scope the reader named that the index does not carry: Remember would
  // keep the rule for everywhere, and the card says so first.
  scopeDropped: string;
  // Why the last Remember was refused (a full memory), shown on the card.
  error?: string;
};

/** What a turn did to the reader's memory, as Remember answers it and the
 * record carries it. */
export type TurnMemory = {
  // The rule's id, for the undo; null when the turn only forgot rules.
  id: number | null;
  text: string;
  // The project or repository the rule is limited to; empty is everywhere.
  scope: string;
  replaced: string[];
  removed: string[];
  // A scope the reader named that the index does not carry: the rule holds
  // everywhere, and the chip says so.
  scopeDropped: string;
};
/** One paid call of a turn, as the usage event and the record carry it. */
export type UsageCall = {
  step: string;
  model: string;
  prompt_tokens: number;
  completion_tokens: number;
  cost_usd?: number;
  // The part of prompt_tokens the endpoint served from its cache, and the
  // part of completion_tokens spent thinking. Both are subsets of the count
  // above them, never additions. Absent on a turn answered before they were
  // recorded, which is not the same as a call that cached nothing.
  cached_tokens?: number;
  reasoning_tokens?: number;
  // How long the call took, wall clock. Absent for the same reason.
  ms?: number;
  // The window of the model this call went to, when the registry sizes it.
  context_tokens?: number;
};

/** Usage is the usage event's payload and a stored message's `usage`. */
export type Usage = {
  calls: UsageCall[];
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  // Present as soon as the server has any price configured, absent when it
  // has none. Absent and zero are different things: zero is "priced, and it
  // cost nothing", absent is "not priced here".
  cost_usd?: number;
  // The turn's cached share, summed over the calls that reported one.
  cached_tokens?: number;
};

/**
 * The turn with one more step. With the server's time for it, every
 * server-timed step keeps the server's gaps and is placed on the browser's
 * clock by the least delayed arrival so far, so a running step still ticks
 * against Date.now(). Without it, the arrival time, as before.
 */
export function withStep(
  t: Turn,
  step: string,
  now: number,
  serverAt?: number,
): Turn {
  if (serverAt === undefined) {
    return { ...t, steps: [...t.steps, { step, at: now }] };
  }
  const skew = Math.min(t.clockSkew ?? Infinity, now - serverAt);
  const steps = [...t.steps, { step, at: now, serverAt }].map((s) =>
    s.serverAt === undefined ? s : { ...s, at: s.serverAt + skew },
  );
  return { ...t, clockSkew: skew, steps };
}

/** tokens formats a count the way the pill shows it. */
export function tokens(n: number): string {
  return n.toLocaleString("en-GB") + " tok";
}

/** money formats a USD figure at the resolution a turn costs: a turn is
 * fractions of a cent, a thread whole cents, so three decimals until a
 * dollar and two beyond. */
export function money(usd: number): string {
  return "$" + (usd >= 1 ? usd.toFixed(2) : usd.toFixed(3));
}

/** A whole thread's figure: tokens always, cost only when something was priced. */
export type ThreadTotal = { tokens: number; cost: number | null };

/** The one figure a header has room for: the price, or the token count when
 * no call was priced. Two places, never money()'s third below a dollar: a
 * running total is read at a glance; the stats keep the finer figure. */
export function usageFigure(total: ThreadTotal): string {
  return total.cost == null
    ? tokens(total.tokens)
    : `$${total.cost.toFixed(2)}`;
}

/** threadUsage sums every turn that has usage. Cost is a number only when
 * some turn carried one, so a thread on an unpriced server shows no money. */
export function threadUsage(turns: Turn[]): ThreadTotal | null {
  let total = 0;
  let cost: number | null = null;
  let any = false;
  for (const t of turns) {
    if (!t.usage) continue;
    any = true;
    total += t.usage.total_tokens;
    if (t.usage.cost_usd != null) cost = (cost ?? 0) + t.usage.cost_usd;
  }
  return any ? { tokens: total, cost } : null;
}

/** Message is one stored turn, as GET /api/threads/{id} serves it. */
export type Message = {
  id: number;
  ordinal: number;
  audience: string;
  language?: string;
  question: string;
  // The trailing blocks of question the reader pasted. Absent on a turn that
  // carried none and on every turn older than the column.
  pasted_texts?: PastedText[] | null;
  answer: string;
  error: string;
  citations: Citation[] | null;
  // The scope sentence, rendered by the backend in this message's own
  // language. Empty on every turn that named nothing the index lacked.
  notice?: string;
  clarification: {
    id: number;
    candidates: ClarifyCandidate[];
    too_broad?: boolean;
  } | null;
  // The repositories THIS turn was narrowed to off a too-broad panel. Absent
  // on every other turn; the panel above reads it back to say what it
  // narrowed to after a reload.
  narrowed_to?: string[];
  from_candidate_idx: number;
  // The clarification this message resolved, or 0 when it did not resume
  // one. The link the backend actually stored — matching on it, not on
  // position, is what tells two clarifications open in the same thread
  // apart.
  from_clarification_id: number;
  // The turn this row is an attempt at, or 0 when the row IS the turn. Absent
  // on a row written before the column existed, which stays its own turn.
  head_message_id?: number;
  created_at?: string;
  // What this answer offered to ask next. Absent on a turn that ended in a
  // card, a failure or a nothing-found, and on every turn older than the
  // column.
  followups?: string[] | null;
  // Absent for a turn with nothing on record: older than the usage table,
  // or one that paid for nothing.
  usage?: Usage | null;
  // The rule this turn saved, while it exists. Absent on every other turn
  // and on a shared thread.
  memory?: { id: number; text: string } | null;
  // The rule this turn offers to keep, until the reader decides. Absent on
  // every other turn and on a shared thread.
  memory_proposal?: {
    text?: string;
    scope?: string;
    replaced?: string[];
    removed?: string[];
    alone?: boolean;
    scope_dropped?: string;
  } | null;
  // A turn that was only a standing instruction, nothing asked.
  instruction?: boolean;
  // Absent on a turn that has sources: only the templated turns say it.
  sourceless?: boolean;
  // The activity timeline this turn was watched through, as the server timed
  // it. Absent on a turn that announced nothing, on every turn older than the
  // column, and on a shared thread, which carries no machinery.
  steps?: StoredTrace | null;
};

/**
 * A turn's timeline as it comes back out of the record: the instants, in epoch
 * milliseconds, exactly as the browser holds them for a live turn. The turn's
 * own start and close are stored beside the steps rather than taken from the
 * first and last of them - the turn begins before it announces anything and
 * closes after the last step, and the total on the closing row is the span the
 * reader was actually shown.
 */
type StoredTrace = {
  started_at: number;
  ended_at: number;
  steps: Step[];
};

/**
 * A stored turn renders exactly as it was answered — including the failure,
 * which stays in the record, and including the timeline it was watched
 * through: the trace is part of what the reader saw, and a card whose ochre
 * "your move" row vanished on a reload while the card itself came back was
 * the record contradicting itself.
 *
 * A turn written before the timeline was stored has none, and shows none.
 */
export function storedTurn(m: Message): Turn {
  return {
    question: m.question,
    pastes: m.pasted_texts ?? [],
    audience: m.audience === "dev" ? "dev" : "ba",
    language: m.language ?? "en",
    text: m.answer ?? "",
    citations: m.citations ?? [],
    notice: m.notice ?? "",
    steps: m.steps?.steps ?? [],
    error: m.error ?? "",
    // Filled in by storedRetries, which needs the turn's neighbours.
    retry: null,
    done: true,
    messageId: m.id,
    recorded: true,
    headId: m.head_message_id || null,
    clarification: m.clarification
      ? {
          messageId: m.id,
          candidates: m.clarification.candidates,
          tooBroad: m.clarification.too_broad ?? false,
        }
      : null,
    chosenIdx: null,
    narrowedTo: null,
    live: false,
    startedAt: m.steps?.started_at ?? 0,
    endedAt: m.steps?.ended_at ?? 0,
    usage: m.usage ?? null,
    askedAt: m.created_at ?? "",
    followups: m.followups ?? [],
    sourceless: m.sourceless === true,
    memory: m.memory
      ? {
          id: m.memory.id,
          text: m.memory.text,
          scope: "",
          replaced: [],
          removed: [],
          scopeDropped: "",
        }
      : null,
    proposal: m.memory_proposal ? toProposal(m.memory_proposal) : null,
    instruction: m.instruction === true,
  };
}

/** The proposal as the event and the record carry it, read field by field:
 * a newer or older backend must not break the card. */
// eslint-disable-next-line @typescript-eslint/no-explicit-any -- read defensively, field by field, see above
export function toProposal(p: any): TurnProposal {
  return {
    text: p?.text ?? "",
    scope: p?.scope ?? "",
    replaced: p?.replaced ?? [],
    removed: p?.removed ?? [],
    alone: p?.alone === true,
    scopeDropped: p?.scope_dropped ?? "",
  };
}

/**
 * A fresh, in-flight turn — asked, resumed from a candidate, or
 * re-explained. All three start the same way: no answer yet, no steps yet.
 *
 * headId is the question this one is another attempt at. Null only when the
 * reader typed it: a resume, a retry and a re-explain all name the turn they
 * belong to, because the words are the same and nothing else would tell the
 * record they are one question.
 */
export function freshTurn(
  question: string,
  audience: Audience,
  language: string,
  headId: number | null = null,
  pastes: PastedText[] = [],
): Turn {
  const now = Date.now();
  return {
    question,
    pastes,
    audience,
    language,
    text: "",
    citations: [],
    notice: "",
    steps: [],
    error: "",
    retry: null,
    recorded: false,
    done: false,
    messageId: null,
    headId,
    clarification: null,
    chosenIdx: null,
    narrowedTo: null,
    live: true,
    startedAt: now,
    endedAt: null,
    usage: null,
    askedAt: new Date(now).toISOString(),
    followups: [],
    sourceless: false,
    memory: null,
    proposal: null,
    instruction: false,
  };
}
/**
 * Marks each clarification's chosen candidate from the link the backend
 * actually stored (from_clarification_id → from_candidate_idx), never from
 * position: two clarifications can be open in the same thread at once, and
 * the older one can be the one resolved second, so "the next message"
 * points at the wrong card.
 */
export function linkChosenCandidates(list: Message[], turns: Turn[]): Turn[] {
  const chosenByClarification = new Map<number, number>();
  // What the answering turn narrowed to, for the panel that asked. A card
  // names its own choice by title and needs nothing here.
  const narrowedByClarification = new Map<number, string[]>();
  for (const m of list) {
    if (!m.from_clarification_id) continue;
    chosenByClarification.set(m.from_clarification_id, m.from_candidate_idx);
    if (m.narrowed_to?.length)
      narrowedByClarification.set(m.from_clarification_id, m.narrowed_to);
  }
  return turns.map((t, i) => {
    const clarId = list[i].clarification?.id;
    if (clarId == null) return t;
    const idx = chosenByClarification.get(clarId);
    if (idx === undefined) return t;
    return {
      ...t,
      chosenIdx: idx,
      narrowedTo: narrowedByClarification.get(clarId) ?? null,
    };
  });
}

/** headOf is the turn a stored turn belongs to: the question it is an attempt
 * at, or its own id when it IS that question. Null only while a turn asked in
 * this session has no id yet. */
export function headOf(t: Turn): number | null {
  return t.headId ?? t.messageId;
}

/** The turns of a stored thread, as the record is read back: each message a
 * turn, every card linked to the choice made on it, every failed turn given
 * its retry. */
export function turnsFromRecord(list: Message[]): Turn[] {
  return storedRetries(linkChosenCandidates(list, list.map(storedTurn)));
}

/**
 * Gives every failed turn in a restored thread the request that asks it
 * again, and points that request at the turn it retries so the record keeps
 * saying the question was asked once.
 *
 * The card exception keeps the resume rule holding across a reload: a failed
 * turn belonging to a card nobody has answered IS that card's resume. Its
 * retry is the card, which is still open, so it gets no request and no button
 * — two ways of spending the same resume on screen would be one too many.
 *
 * For a turn that carries the link the group is asked, not inferred. A turn
 * written before the column existed carries none, and never will: a resume is
 * linked to its card only when an answer lands, so a resume that FAILED back
 * then left nothing behind at all and no backfill can reach it. Those keep the
 * old rule — walk back for an open card on the same question, skipping the
 * failures in between, because a card can be tried more than once. It is the
 * guess it always was, and it stays only where there is nothing to read.
 */
export function storedRetries(turns: Turn[]): Turn[] {
  return turns.map((t, i) => {
    if (!t.error) return t;
    const head = headOf(t);
    const openCard = t.headId
      ? turns.some(
          (o) => headOf(o) === head && o.clarification && o.chosenIdx == null,
        )
      : (() => {
          let j = i - 1;
          while (
            j >= 0 &&
            turns[j].error &&
            !turns[j].clarification &&
            turns[j].question === t.question
          )
            j--;
          const card = j >= 0 ? turns[j] : null;
          return (
            !!card &&
            !!card.clarification &&
            card.chosenIdx == null &&
            card.question === t.question
          );
        })();
    if (openCard) return t;
    return {
      ...t,
      retry: {
        url: "/api/ask",
        body: {
          question: t.question,
          audience: t.audience,
          language: t.language,
          // The turn this asks again, so the retry lands in it rather than
          // filing the same question a second time.
          head_message_id: head,
          ...pastedField(t.pastes),
        },
      },
    };
  });
}

/** The trace's states — the turn does not merely finish or not: it can end
 * by asking (and that closes on the waiting node, not the check), lose the
 * colour once the reader has chosen, or break. */
export function traceState(turn: Turn): TraceState {
  if (turn.error) return "failed";
  if (turn.clarification) return turn.chosenIdx == null ? "waiting" : "decided";
  return turn.done ? "done" : "running";
}

/** How a citation reads on one line: in the list under an answer, and in the
 * Markdown a turn is copied as. */
export function forgeLine(c: Citation): string {
  if (isCommit(c))
    return `${c.repo} · ${shortSha(c.sha)} ${commitDay(c)} ${c.subject ?? ""} (${c.branch})`;
  return `${c.repo} · ${c.path}:${c.start_line}-${c.end_line} (${c.branch})`;
}

/** The day a commit citation was made, as YYYY-MM-DD, or "" when unknown. */
export function commitDay(c: Citation): string {
  return isoDay(c.committed_at);
}

export function roleName(a: Audience): string {
  return a === "dev" ? "Developer" : "Analyst";
}

/**
 * What one attempt inside a turn is called. Only ever shown for a turn that
 * took more than one: the label answers "why is there a second block under
 * the same question", and there is nothing to answer when there is only one.
 *
 * The audience rides on the attempt rather than on the turn, because a
 * re-explain is the same question answered for the other reader — not a new
 * question, and the eyebrow above already said who asked.
 *
 * first is whether this is the turn's own answer, the one every re-explain is
 * built from. Read off position rather than off the audience: explaining a
 * Developer answer for the Analyst and then back again lands on the audience
 * the turn started with, and that third block is still a re-explain.
 */
export function stageLabel(turn: Turn, first: boolean): string {
  if (turn.clarification) return "Clarification";
  if (turn.error) return "Failed";
  // A turn that was only a standing instruction answered with the card's
  // question; what follows it is the turn's own answer, not a re-explain.
  if (turn.instruction) return "Instruction";
  if (!first) return `Re-explained · ${roleName(turn.audience)}`;
  return `Answer · ${roleName(turn.audience)}`;
}

/**
 * Groups the turns by the question they are attempts at, keeping the order
 * they were recorded in. One group is one article: the question printed once,
 * with everything that came of it under it.
 *
 * A turn asked in this session has no id until the server answers, so it
 * keys on its position until then. Nothing can join it before it has one —
 * the actions that would are all disabled while a turn is in flight.
 */
export function groupByQuestion(turns: Turn[]): number[][] {
  const at = new Map<number | string, number>();
  const out: number[][] = [];
  turns.forEach((t, i) => {
    const key = headOf(t) ?? `live-${i}`;
    const g = at.get(key);
    if (g === undefined) {
      at.set(key, out.length);
      out.push([i]);
    } else {
      out[g].push(i);
    }
  });
  return out;
}

export function clock(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return d.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
}

/** asMarkdown is what "Copy as Markdown" puts on the clipboard: the answer
 * without its markers, for every reader, and its sources under it, each
 * once and unnumbered - with nothing pointing at them, a number would only
 * suggest it did.
 *
 * A diagram travels as mermaid rather than as the `diagram` fence it is
 * written in. The fence is rongo's own shape and draws nowhere else, so a
 * pasted answer used to carry a block of JSON where its picture had been. */
export function asMarkdown(turn: Turn): string {
  // The typed words are the heading; a paste is a fenced block under it,
  // never a heading of two hundred lines. A paste-only turn has no heading.
  const { typed, matched } = strip(turn.question, turn.pastes);
  const lines = typed ? [`# ${typed}`] : [];
  turn.pastes.forEach((p, i) => {
    if (matched[i])
      lines.push(...(lines.length ? [""] : []), "```", p.text, "```");
  });
  const backed = new Set(turn.citations.map((c) => c.marker));
  lines.push("", stripMarkers(mermaidize(turn.text.trim()), backed));
  if (turn.citations.length > 0) {
    const sources = new Set(turn.citations.map(forgeLine));
    lines.push("", "Sources:", ...[...sources].map((s) => `- ${s}`));
  }
  return lines.join("\n") + "\n";
}

/**
 * The pasted_texts field of a request body, or nothing: a body with no pastes
 * carries no key, so a turn that never saw one is sent exactly as before.
 */
export function pastedField(pastes: PastedText[]): {
  pasted_texts?: PastedText[];
} {
  return pastes.length > 0 ? { pasted_texts: pastes } : {};
}

/** The body of a fresh /api/ask, the question folded from what was typed and what was pasted. */
export function askBody(
  typed: string,
  pastes: PastedText[],
  audience: Audience,
  language: string,
  threadId: string,
) {
  return {
    question: fold(typed, pastes),
    audience,
    language,
    thread_id: threadId,
    ...pastedField(pastes),
  };
}

export const pill = "rounded-full px-2.5 py-0.5 text-xs whitespace-nowrap";

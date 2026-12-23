import {
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useCallback,
} from "react";
import ThreadView from "./ThreadView";
import CitationViewer from "./CitationViewer";
import { threadRail } from "./page";
import { copyText, serverMessage } from "./http";
import { StatsPane } from "./StatsPane";
import LanguageSelect from "./LanguageSelect";
import PasteChip from "./PasteChip";
import {
  MAX_QUESTION_BYTES,
  byteLength,
  fold,
  pasteKey,
  shouldCollapse,
  stagePaste,
  type PastedText,
} from "./pastes";
import {
  askBody,
  asMarkdown,
  freshTurn,
  headOf,
  languages,
  pastedField,
  roleName,
  threadUsage,
  type Audience,
  type Citation,
  type Message,
  type ThreadTotal,
  type Turn,
  turnsFromRecord,
} from "./turns";
import { applyEvent, endsTurn } from "./turnEvents";
import { acceptMemory, declineMemory } from "./memory/api";

/** What the empty page and the composer say, in the language the select is
 * set to: the two pieces of chrome a reader meets before any answer, so they
 * follow the answer language too. The rest of the chrome stays English.
 *
 * The placeholder is an example of a question, in the place one is typed.
 * Once the thread has a turn it reads `followUp`: the box no longer takes a
 * first question but the next turn of the same discussion. While a card waits
 * for a choice it reads `precise`, the other way past the card.
 *
 * A role is chosen by what its answer reads like: one line on what it is, and
 * the same fact told that way.
 *
 * The role names are NOT translated: they are the labels on the controls
 * in the composer of a running thread too, and one control has one name. */
const welcome: Record<
  string,
  {
    title: string;
    placeholder: string;
    followUp: string;
    precise: string;
    who: string;
    roles: Record<Audience, { what: string; sample: string }>;
  }
> = {
  en: {
    title: "Ask about the code.",
    placeholder: "When is an order cancelled automatically?",
    followUp: "Continue the discussion…",
    precise: "Or ask it more precisely…",
    who: "Who is the answer for?",
    roles: {
      ba: {
        what: "How it works, in the words of the business.",
        sample:
          "“The nightly run skips invoices that belong to a running payment plan.”",
      },
      dev: {
        what: "Types, functions and files, with sources beside them.",
        sample:
          "“`DunningScheduler.run()` skips invoices whose plan is active.”",
      },
    },
  },
  de: {
    title: "Frag den Code.",
    placeholder: "Wann wird eine Bestellung automatisch storniert?",
    followUp: "Diskussion weiterführen …",
    precise: "Oder frag genauer …",
    who: "Für wen ist die Antwort?",
    roles: {
      ba: {
        what: "Wie es funktioniert, in den Worten des Geschäfts.",
        sample:
          "«Der nächtliche Lauf überspringt Rechnungen mit einer laufenden Ratenzahlung.»",
      },
      dev: {
        what: "Typen, Funktionen und Dateien, mit den Quellen daneben.",
        sample:
          "«`DunningScheduler.run()` überspringt Rechnungen mit aktivem Plan.»",
      },
    },
  },
  fr: {
    title: "Interrogez le code.",
    placeholder: "Quand une commande est-elle annulée automatiquement ?",
    followUp: "Poursuivez la discussion …",
    precise: "Ou posez une question plus précise …",
    who: "À qui s'adresse la réponse ?",
    roles: {
      ba: {
        what: "Comment ça marche, dans les mots du métier.",
        sample:
          "« Le traitement de nuit ignore les factures liées à un échéancier en cours. »",
      },
      dev: {
        what: "Types, fonctions et fichiers, avec les sources à côté.",
        sample:
          "« `DunningScheduler.run()` ignore les factures dont le plan est actif. »",
      },
    },
  },
  it: {
    title: "Chiedi al codice.",
    placeholder: "Quando viene annullato automaticamente un ordine?",
    followUp: "Continua la discussione …",
    precise: "Oppure fai una domanda più precisa …",
    who: "Per chi è la risposta?",
    roles: {
      ba: {
        what: "Come funziona, con le parole del business.",
        sample:
          "«L'elaborazione notturna salta le fatture con un piano rateale in corso.»",
      },
      dev: {
        what: "Tipi, funzioni e file, con le fonti accanto.",
        sample:
          "«`DunningScheduler.run()` salta le fatture con un piano attivo.»",
      },
    },
  },
};

const roles = ["ba", "dev"] as const;

/** The two roles on the unasked question, each as what its answer reads like.
 * Under a thread the same choice is two words in the composer. */
function RoleCards({
  words,
  audience,
  onPick,
}: {
  words: (typeof welcome)[string];
  audience: Audience;
  onPick: (a: Audience) => void;
}) {
  const id = useId();
  return (
    <fieldset className="mt-9">
      <legend className="mb-3 text-sm text-muted">{words.who}</legend>
      <div className="grid gap-3 sm:grid-cols-2">
        {roles.map((role) => {
          const { what, sample } = words.roles[role];
          return (
            <button
              key={role}
              type="button"
              aria-label={roleName(role)}
              aria-describedby={`${id}-${role}`}
              aria-pressed={audience === role}
              onClick={() => onPick(role)}
              className={
                // A column, so the shorter card starts at the top too: a
                // button centres its content.
                "flex flex-col justify-start rounded-ui-lg border px-4 py-3.5 text-left " +
                (audience === role
                  ? "border-[#8b877c] bg-elevated"
                  : "border-border hover:border-elevated-border hover:bg-panel")
              }
            >
              <span className="block text-[15px] font-medium text-ink">
                {roleName(role)}
              </span>
              <span id={`${id}-${role}`} className="text-sm text-muted">
                <span className="mt-0.5 block">{what}</span>
                <span className="mt-2.5 block font-serif text-[15px] leading-[1.45] text-ink-prose">
                  {sample.split("`").map((part, i) =>
                    i % 2 ? (
                      <code key={i} className="font-mono text-[13px]">
                        {part}
                      </code>
                    ) : (
                      part
                    ),
                  )}
                </span>
              </span>
            </button>
          );
        })}
      </div>
    </fieldset>
  );
}

/** What is indexed, as a sentence: the first few projects by name. */
function knownProjects(names: string[]): string {
  const said = names.length > 4 ? names.slice(0, 3) : names;
  const rest = names.length - said.length;
  const parts = rest > 0 ? [...said, `${rest} more`] : said;
  return parts.length > 1
    ? `${parts.slice(0, -1).join(", ")} and ${parts[parts.length - 1]}`
    : parts[0];
}

/**
 * Parses an SSE body incrementally. The whole point of streaming is that the
 * reader sees the first sentence before the last one exists, so this consumes
 * whatever has arrived and keeps the remainder for the next chunk.
 */
function drain(
  buffer: string,
  onEvent: (name: string, data: string) => void,
): string {
  const blocks = buffer.split("\n\n");
  const rest = blocks.pop() ?? "";
  for (const block of blocks) {
    let name = "";
    let data = "";
    for (const line of block.split("\n")) {
      if (line.startsWith("event: ")) name = line.slice(7);
      else if (line.startsWith("data: ")) data = line.slice(6);
    }
    if (name) onEvent(name, data);
  }
  return rest;
}

/**
 * The composer's answer language, remembered across reloads — someone who
 * works in German re-picked it on every reload otherwise. Only the default for
 * a NEW thread: once a thread has a turn it is answered in that turn's
 * language, and the select shows it without offering a change.
 *
 * Guarded like App's thread bookmark, because Safari's private mode throws on
 * storage access, and a blank page is worse than a forgotten preference. A
 * code outside the backend's allowlist falls back to English rather than
 * sending the server something it will reject.
 */
const langKey = "rongo.language";

function storedLanguage(): string {
  try {
    const raw = localStorage.getItem(langKey);
    return raw && languages.some((l) => l.code === raw) ? raw : "en";
  } catch {
    return "en";
  }
}

function rememberLanguage(code: string) {
  try {
    localStorage.setItem(langKey, code);
  } catch {
    // See storedLanguage.
  }
}

export default function Ask({
  threadId: openThread = null,
  onThread = () => {},
  onActivity = () => {},
  onBusy = () => {},
  onUsage = () => {},
  threadStatsOpen = false,
  onCloseThreadStats = () => {},
  version = "",
  index = null,
  onOpenProjects = () => {},
}: {
  /** What the index holds, for the line under the unasked question; null
   * while it is not known. */
  index?: { projects: string[]; when: string } | null;
  onOpenProjects?: () => void;
  /** The thread to show, or null for a fresh one. */
  threadId?: string | null;
  /** Reports the thread this view is on; null means the id led nowhere. */
  onThread?: (id: string | null) => void;
  /** The thread badge in the shell opens the stats pane on the thread. The
   * badge lives in the header and the turns live here, so the shell holds
   * the flag and this holds the pane. */
  threadStatsOpen?: boolean;
  onCloseThreadStats?: () => void;
  /** Something changed that the thread list should see. */
  onActivity?: () => void;
  /** Whether a turn is running, and the thread it is being written into. */
  onBusy?: (busy: boolean, threadId: string | null) => void;
  /** Reports the thread's running total — every turn on screen summed, the
   * ones that asked back or failed included — or null when nothing is
   * known yet. The header shows it next to the title. */
  onUsage?: (total: ThreadTotal | null) => void;
  /** The build answering, from /api/me. Empty or "dev" when the binary was
   * built without a version stamped into it, and then the footer under a
   * thread does not name one. */
  version?: string;
}) {
  const [question, setQuestion] = useState("");
  // The blocks pasted into the composer past the threshold, staged as chips
  // beside the textarea rather than dropped into it. Sent folded onto the
  // question's tail, and described again beside it so the turn can fold them
  // back. See pastes.ts.
  const [pastes, setPastes] = useState<PastedText[]>([]);
  // Whether the last paste, or the last Ask, was refused for weight: the
  // notice under the composer says so until the draft changes.
  const [tooLong, setTooLong] = useState(false);
  const [audience, setAudience] = useState<Audience>("ba");
  const [language, setLanguage] = useState(storedLanguage);
  const [turns, setTurns] = useState<Turn[]>([]);
  // Whether a thread's turns are on their way. Distinct from busy, which is a
  // turn being answered: this is the record being fetched, and it is what
  // tells the empty column to hold the shape of a thread instead of offering
  // the welcome to a reader who has just opened a conversation.
  // True from the first render on a thread's own address: the effects of that
  // render already read it, and would take the empty list for the arrival.
  const [loading, setLoading] = useState(openThread !== null);
  // The address in the bar names no thread of this reader's: deleted, never
  // real, or somebody else's. Said out loud rather than answered with the
  // welcome — the composer under a dead URL is a soft 404, and it tells the
  // reader their link worked.
  const [gone, setGone] = useState(false);
  const [busy, setBusy] = useState(false);
  // The source open in the viewer, or null while it is closed. Page-level:
  // the overlay covers the whole app.
  const [viewing, setViewing] = useState<Citation | null>(null);
  const threadId = useRef<string | null>(openThread);
  // shown is the thread whose turns are already on screen. Without it the
  // stream's own thread event — which travels up to the parent and back down as
  // a prop — would re-trigger the loader and replace the half-written answer
  // with the stored record, which does not have it yet.
  //
  // It starts undefined rather than at openThread: a thread restored from the
  // last session has to be LOADED on the first render, not assumed present.
  const shown = useRef<string | null | undefined>(undefined);
  // Which load is the current one. StrictMode mounts every effect twice, so a
  // cleanup that cancelled the in-flight request would cancel the ONLY request
  // — the second run sees the id as already shown and starts none. Cancelling
  // by sequence instead of by cleanup also settles the real race: switching
  // threads while a slower load is in the air.
  const loadSeq = useRef(0);
  // The scrolling column, and whether the view is currently following what
  // arrives into it. It follows from the moment a turn is asked and lets go
  // for the rest of that turn as soon as the reader touches the column —
  // scrolling it, taking hold of the text, opening a source. Coming back to
  // the foot does not hand the view back: the answer is theirs to read at
  // their own pace until the next question is asked.
  const view = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  // Where this view put itself last. A reader's scroll is told from the
  // view's own by the position it lands at, not by the distance to the foot:
  // the answer grows between the scroll and its event, so a measured distance
  // reads as "they left" on a batch of tokens nobody touched.
  const selfTop = useRef(0);
  function stopFollowing() {
    following.current = false;
  }
  // Every scroll this view makes itself goes through here, so the event it
  // provokes is recognised when it arrives.
  function scrollSelf(el: HTMLDivElement, top: number) {
    el.scrollTop = top;
    selfTop.current = el.scrollTop;
  }
  // Where a touch began, so a drag can be read as a direction. Only a drag
  // back UP the thread is the reader leaving: a finger travelling up the
  // glass takes the column towards the foot, which is where the answer is
  // being written anyway — and at the foot iOS answers a downward pull with
  // a rubber-band bounce that moves nothing at all.
  const touchY = useRef(0);
  function noteTouch(e: React.TouchEvent) {
    touchY.current = e.touches[0]?.clientY ?? 0;
  }
  function touchLeaves(e: React.TouchEvent) {
    // A few pixels of slack: a finger resting on the glass jitters, and a tap
    // that happens to wobble is not a scroll.
    if ((e.touches[0]?.clientY ?? 0) - touchY.current > 4) stopFollowing();
  }
  // A wheel only counts upwards. Asking for more of what is arriving — a
  // nudge down at the foot, the commonest gesture of all — moves nothing and
  // must not cost the reader the follow, and a horizontal wheel belongs to a
  // code block inside the answer, not to the column.
  function wheelLeaves(e: React.WheelEvent) {
    if (e.deltaY < 0) stopFollowing();
  }
  // A source can be opened from the keyboard too, which reaches none of the
  // column's own handlers.
  function showSource(c: Citation) {
    stopFollowing();
    setViewing(c);
  }
  // Set when the turns on screen come from opening a thread rather than from
  // asking. A record is read from its beginning: the question and the answer
  // it was opened for are at the top, so the view lands there and stays until
  // the reader moves it.
  const opened = useRef(false);

  // Markdown is memoized, and a fresh arrow per render would defeat it on
  // every turn at once. One handler per turn index is kept instead, and it
  // reads the turns through a ref so it never goes stale: the index is the
  // position in the thread on screen, which is what the reader clicked in.
  const live = useRef(turns);
  live.current = turns;
  // The per-turn marker handlers that used to sit here are ThreadView's now,
  // with the rest of the reading half. `live` stays: appendTurn and patchLast
  // read it to write into the turn being streamed.

  // Retires a thread load still in the air, with everything that was waiting
  // on it. The record must not land on top of what the reader is doing — and
  // the skeleton would otherwise sit above their new turn for good, with the
  // scroll effects still sitting the load out, so the answer they are watching
  // would write itself off the bottom edge.
  function retireLoad() {
    loadSeq.current++;
    setLoading(false);
    opened.current = false;
  }

  /**
   * The thread a turn is being written into, and its whole conversation as the
   * stream has it so far. The pair is what lets the reader walk away from an
   * answer and come back to it: the tokens keep landing in this list whether or
   * not it is the one on screen, and opening that thread again restores it
   * instead of fetching a record the turn has not reached yet.
   *
   * A ref, not state: every token patches it, and the arrival has to be there
   * for the next patch in the same tick rather than after a commit.
   */
  const liveThread = useRef<string | null>(null);
  const liveTurns = useRef<Turn[] | null>(null);

  /**
   * Appends a turn and hands the new list to the stream that is about to write
   * into it. Every path that asks something goes through here — a question, a
   * resumed card, a re-explain, a retry, a suggestion — because every one of
   * them is a turn the reader may walk away from.
   */
  function appendTurn(t: Turn, edit: (list: Turn[]) => Turn[] = (l) => l) {
    const next = [...edit(live.current), t];
    // live mirrors the rendered turns and is what the next patch reads, so it
    // is moved on now rather than at the commit this schedules.
    live.current = next;
    liveTurns.current = next;
    liveThread.current = threadId.current;
    setTurns(next);
  }

  function patchLast(patch: (t: Turn) => Turn) {
    const parked = liveTurns.current;
    // Only a running turn is ever patched, and a running turn always has its
    // parked list: every path into stream() appends through appendTurn first,
    // and the list is dropped only once the stream is over.
    if (!parked) return;
    const last = parked[parked.length - 1];
    const patched = patch(last);
    // An event that says nothing about the turn changes nothing on screen.
    if (patched === last) return;
    const next = parked.map((t, i) => (i === parked.length - 1 ? patched : t));
    liveTurns.current = next;
    // Only the thread on screen is repainted. The reader may be reading
    // another conversation entirely, and writing this turn into it is exactly
    // what the old lock existed to prevent.
    if (shown.current === liveThread.current) {
      live.current = next;
      setTurns(next);
    }
  }

  // Announced upwards with the thread it belongs to: the rail withholds that
  // one row's actions, and the composer says an answer is still arriving even
  // when the reader has moved to a thread where nothing is happening.
  function markBusy(b: boolean, id: string | null = null) {
    setBusy(b);
    onBusy(b, id);
  }

  useEffect(() => {
    // The gone panel belongs to the address that was refused, and any change
    // of address takes it down — including the two that change nothing else
    // below: leaving for the unasked question after the refusal, and the
    // thread this composer just opened from under the panel, which the
    // stream adopted before its id came back down as a prop.
    // eslint-disable-next-line react-hooks/set-state-in-effect -- a reset keyed on the address
    setGone(false);
    if (openThread === shown.current) return;
    // Bumped FIRST, on every run — including the one that opens a fresh thread.
    // A load already in the air belongs to the thread that was just left, and
    // without this it would still be applied when it lands, putting the
    // previous conversation on screen under a different thread id.
    const seq = ++loadSeq.current;
    shown.current = openThread;
    threadId.current = openThread;
    // The total in the header belongs to the old thread until the new one has
    // loaded. The per-turn state that is also an index into the thread being
    // left — the open breakdown, the unfolded failure — is ThreadView's, and
    // it drops with the turns it belonged to.
    onUsage(null);
    // The thread being written comes back from the parked copy, never from the
    // server: the record has no answer on it yet — the row is only finished
    // when the turn is — so a fetch would replace a half-written answer with
    // an empty one and the rest of the tokens would land out of sight.
    if (
      openThread !== null &&
      openThread === liveThread.current &&
      liveTurns.current
    ) {
      const parked = liveTurns.current;
      live.current = parked;
      setTurns(parked);
      setLoading(false);
      onUsage(threadUsage(parked));
      // Not an opened record but an answer in flight: the view belongs at the
      // foot, following what is still arriving, exactly as it did when the
      // reader left it.
      opened.current = false;
      following.current = true;
      return;
    }
    // The body empties in the same commit as the header, not a beat behind
    // it: the conversation that was just left used to stand under the new
    // thread's title for as long as the load took, which is the whole of the
    // stagger a reader sees when switching threads. The turns go now and the
    // skeleton holds their place — an empty list alone would offer the
    // welcome to someone who has just opened a thread.
    setTurns([]);
    // The pane may hold an INDEX into the turns that were just dropped, and
    // the same index in the next thread is a different turn. Browser Back
    // switches threads without a click reaching the pane's own overlay, so
    // closing it here is the only thing that stops it redrawing itself
    // around someone else's figures.
    onCloseThreadStats();
    opened.current = true;
    if (openThread === null) {
      setLoading(false);
      opened.current = false;
      return;
    }
    setLoading(true);
    // The whole arrival in one commit: the turns, the header's running total
    // and the end of the skeleton. Leaving the total to the effect that
    // watches `turns` painted the thread first and the total a frame later,
    // which is the last of the steps a reader could see.
    // The address named no thread of this reader's. The panel goes up and the
    // id is dropped: the composer under it is still live, and a question typed
    // there opens a new thread rather than posting an address the server
    // refuses — which came back as "the server answered with 403" and a Retry
    // that resent the same dead id.
    //
    // The address itself stays in the bar. Correcting it to /new would be a
    // soft 404: the reader's link would have "worked".
    const closed = () => {
      setGone(true);
      threadId.current = null;
      // The screen is not standing in that thread any more either: the next
      // question's thread event adopts its new id only when nothing is
      // shown, and the stream repaints only the thread on screen. Left on
      // the dead id, the answer streamed into a turn nobody could see.
      shown.current = null;
    };
    const arrive = (next: Turn[]) => {
      setTurns(next);
      setLoading(false);
      onUsage(threadUsage(next));
    };
    (async () => {
      try {
        const res = await fetch(`/api/threads/${openThread}`);
        if (!res.ok) {
          // 503, 500 and 401 mean "not right now", not "not yours". Treating
          // them as a dead thread would drop the bookmark on a passing blip and
          // the conversation would be gone on the next reload.
          //
          // 404 is the one that does mean gone: an address that resolves to no
          // thread at all. The server cannot answer that one — the SPA handler
          // has no session and no database, and a 404 from there would tell
          // anyone which addresses are real — so this is where it is said.
          if (seq === loadSeq.current) {
            arrive([]);
            if (res.status === 404) closed();
          }
          return;
        }
        const list = (await res.json()) as Message[];
        if (seq !== loadSeq.current) return;
        // A thread that is not this reader's comes back as an empty list with
        // status 200 — the owner check sits inside the query — and reads the
        // same way as one that is gone.
        if (!Array.isArray(list) || list.length === 0) {
          arrive([]);
          closed();
          return;
        }
        arrive(turnsFromRecord(list));
      } catch {
        // The turns are cleared rather than left standing: the ids have already
        // moved to the new thread, and a visible conversation that belongs to
        // the old one would send the next question somewhere the reader is not
        // looking.
        if (seq === loadSeq.current) arrive([]);
      }
    })();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [openThread]);

  // A new turn puts the reader at the foot of the thread — that is where the
  // answer will appear. A thread that was just OPENED is exempt: its turns
  // arrive in one go and belong to the top of the view, not the bottom.
  useEffect(() => {
    if (opened.current) return;
    following.current = true;
    // To the scroller's own end, not scrollIntoView on a marker: block "end"
    // aligns with the scrollport's edge, which the stuck composer covers.
    if (view.current) scrollSelf(view.current, view.current.scrollHeight);
  }, [turns.length]);

  // The answer grows downwards while it streams, so the view follows it —
  // otherwise the reader watches an answer write itself off the bottom edge
  // and has to chase it. Every token patches the turn, so this runs on each
  // one; it does nothing while the reader is reading further up. A thread
  // that has just loaded lands here too, and goes to its first line instead:
  // it is a record being read, not an answer being written.
  useEffect(() => {
    const el = view.current;
    if (!el) return;
    // The emptying that precedes a load is not an arrival: consuming
    // `opened` here would spend it on the skeleton, and the turns that follow
    // would then be taken for a new question and scrolled to the foot.
    if (loading) return;
    if (opened.current) {
      opened.current = false;
      following.current = false;
      scrollSelf(el, 0);
      return;
    }
    if (following.current) scrollSelf(el, el.scrollHeight);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- runs per token; loading only gates it
  }, [turns]);

  // The running total follows the turns: it grows when a usage event lands
  // and resets when another thread is opened.
  useEffect(() => {
    onUsage(threadUsage(turns));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [turns]);

  // Nothing asked yet and nothing on its way: the welcome, centred with the
  // composer under it.
  const fresh = turns.length === 0 && !loading && !gone;
  const hasPastes = pastes.length > 0;
  // On a phone an idle composer under a thread is one line, and opens to its
  // full shape with the role choice once the reader is writing.
  const [writing, setWriting] = useState(false);
  const slim = !fresh && !writing && question === "" && !hasPastes;

  // The composer grows with the question up to a few lines, so a multi-line
  // question can be read back before it is sent.
  const box = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    const el = box.current;
    if (!el) return;
    // A composer with no layout box measures zero, and writing that back
    // pinned it at 0px: padding alone, the placeholder sliced through the
    // middle, the textarea's own scrollbar showing as a grey pill above the
    // button row. Ask stays mounted while another page is on screen, so a
    // load straight onto /projects or /shared ran this effect under
    // display:none — and nothing re-measured when the pane came back,
    // because only the question is watched. It stayed collapsed until the
    // first keystroke healed it, which is what made it look random.
    if (!el.scrollHeight) return;
    el.style.height = "auto";
    el.style.height = Math.min(el.scrollHeight, 200) + "px";
    // Re-measured whenever a class the height depends on changes, not only
    // the words: the empty composer is 76px on the unasked question and 56px
    // under a thread (a thread opened from the welcome kept 76px), and a paste
    // chip shrinks the textarea's top padding from pt-5 to pt-2.
  }, [question, fresh, hasPastes, slim]);

  /**
   * Streams one turn's SSE response into the LAST entry of `turns`. Shared by
   * asking, resuming a clarification and re-explaining — all three post,
   * stream the same event vocabulary, and land in a turn appended just
   * before the call.
   *
   * Returns whether the turn produced an answer. A caller that changed
   * something on an earlier turn before streaming — picking a candidate —
   * needs that to undo it: a turn that failed left the server's record
   * untouched.
   */
  async function stream(
    url: string,
    body: Record<string, unknown>,
    retryable = true,
  ): Promise<boolean> {
    markBusy(true, liveThread.current);
    let ok = true;
    // Terminal events, the two ways a turn is meant to end. A stream that
    // closes without one of them — a proxy FIN, a backend restart mid-answer —
    // used to leave the turn running forever: the loop below simply exits and
    // nothing patched the turn, so the trace ticked on with no answer, no
    // error and no way out.
    let closed = false;
    // A turn the record already holds keeps its id when it fails, the way the
    // error event hands it over: Retry is then another attempt at that row.
    const fail = (error: string) =>
      patchLast((t) => ({
        ...t,
        error,
        done: true,
        endedAt: Date.now(),
        messageId: t.messageId ?? t.recordedAs ?? null,
      }));
    // The request the turn was made with, so a failure can be asked again. A
    // resume passes retryable false: its card unlocks itself on failure, and a
    // button beside the error would be a second way to spend the same call.
    if (retryable) patchLast((t) => ({ ...t, retry: { url, body } }));
    try {
      const res = await fetch(url, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      if (!res.ok || !res.body) {
        // The refusal says why — too long, being answered, no such thread —
        // and the reader can act on that, not on a bare status. A body that
        // cannot be read falls back to the status rather than to "lost".
        const status = `The server answered with ${res.status}.`;
        fail(res.ok ? status : await serverMessage(res).catch(() => status));
        ok = false;
        return false;
      }
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buffer = "";
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        buffer = drain(buffer, (name, data) => {
          const payload = data ? JSON.parse(data) : {};
          if (name === "thread") {
            // The turn was appended before the thread existed, so this is
            // where it learns which conversation it is parked under. Always,
            // whatever the reader is looking at: the parking is what keeps
            // the tokens out of the thread in front of them.
            liveThread.current = payload.thread_id;
            markBusy(true, payload.thread_id);
            // The rest only if the reader is still standing where they asked.
            // A first question whose thread id arrives after they have opened
            // another conversation must not drag them back to it — and
            // threadId, which is where the NEXT question is filed, belongs to
            // the thread they are in, not to the one they left.
            if (shown.current === null) {
              threadId.current = payload.thread_id;
              shown.current = payload.thread_id;
              // A live thread is on screen now, so the panel of the address
              // refused before it comes down here, not only when the id
              // comes back as a prop.
              setGone(false);
              onThread(payload.thread_id);
            }
            // The placeholder title is written by Create, so the entry can
            // appear in the list the moment the question is sent.
            onActivity();
          } else if (name === "title") {
            // The model's title, the moment it exists rather than at the end
            // of the turn. The text itself is not kept here: the rail and the
            // header read the list, so refreshing it is the whole update.
            onActivity();
          } else if (name === "done") {
            // The model-written title replaces the placeholder in a background
            // goroutine that has no way to push it here. Without this the
            // sidebar shows the truncated question until the next reload.
            onActivity();
          }
          if (name === "error") ok = false;
          if (endsTurn(name)) closed = true;
          // What the event does to the turn itself is applyEvent's; the three
          // branches above are what it does to the page around the turn.
          const now = Date.now();
          patchLast((t) => applyEvent(t, name, payload, now));
        });
      }
      // The stream ended without saying how. From the reader's side that is
      // the same thing as losing the connection, so it reads the same.
      if (!closed) {
        ok = false;
        fail("The connection was lost.");
      }
    } catch {
      ok = false;
      fail("The connection was lost.");
    } finally {
      // The turn is over, so the parked copy is dropped: from here the record
      // is complete — answer, citations, suggestions and all — and coming back
      // to the thread reads it from the server like any other.
      liveTurns.current = null;
      liveThread.current = null;
      markBusy(false);
    }
    return ok;
  }

  /**
   * A thread is answered in one language: the one its first question was asked
   * in. Everything else in the thread already works that way — the title is
   * written once from the first turn, and follow-up pills, re-explains, retries
   * and resumed cards all replay the language of the turn they continue — so a
   * mid-thread switch produced a German answer under an English title beside
   * English suggestions. The backend pins the same way when the record is
   * written; this is what keeps the composer from promising otherwise.
   *
   * Null until a turn is on record — a first question that failed before the
   * server wrote its row left a turn on screen but nothing in the thread, and
   * locking the composer to it would strand the reader in a language they
   * cannot change.
   */
  const threadLanguage = turns.find((t) => t.recorded)?.language ?? null;
  // What the next question will actually be answered in.
  const asking = threadLanguage ?? language;
  const words = welcome[asking] ?? welcome.en;
  const last = turns[turns.length - 1];
  const asksBack =
    !!last?.done &&
    !!last.clarification &&
    last.chosenIdx == null &&
    !last.narrowedTo;
  const invite = !last
    ? words.placeholder
    : asksBack
      ? words.precise
      : words.followUp;

  /**
   * A paste past the threshold is a chip, not text. Native insertion is
   * stopped, whatever the paste replaced is taken out of the draft — select
   * all and paste is how a draft is replaced, and keeping the old one under
   * the chip would send both — and the block is staged. Under the threshold
   * nothing here runs and the browser pastes as it always has.
   *
   * Weighed before it is staged: a paste that would take the question past
   * the cap is refused whole, with the notice, and the draft stands. The
   * server would refuse it too; refusing here keeps the chips.
   */
  function onPaste(e: React.ClipboardEvent<HTMLTextAreaElement>) {
    const text = e.clipboardData.getData("text/plain");
    if (!shouldCollapse(text)) return;
    e.preventDefault();
    const el = e.currentTarget;
    const start = el.selectionStart ?? 0;
    const end = el.selectionEnd ?? 0;
    const typed =
      end > start ? question.slice(0, start) + question.slice(end) : question;
    const staged = stagePaste(text);
    if (byteLength(fold(typed, [...pastes, staged])) > MAX_QUESTION_BYTES) {
      setTooLong(true);
      return;
    }
    if (typed !== question) setQuestion(typed);
    setPastes((prev) => [...prev, staged]);
    setTooLong(false);
  }

  function removePaste(i: number) {
    setPastes((prev) => prev.filter((_, k) => k !== i));
    setTooLong(false);
  }

  async function submit(e?: React.FormEvent) {
    e?.preventDefault();
    const typed = question.trim();
    if ((!typed && pastes.length === 0) || busy) return;
    // Weighed again here: typing after a large paste can cross the cap
    // without another paste to catch it, and the server would answer the
    // turn with a 400 nobody can act on.
    const body = askBody(
      question,
      pastes,
      audience,
      asking,
      threadId.current ?? "",
    );
    if (byteLength(body.question) > MAX_QUESTION_BYTES) {
      setTooLong(true);
      return;
    }

    // A thread load still in the air would replace the whole turn list when it
    // lands, dropping the turn appended just below — and every token after that
    // would be patched into the last STORED answer instead, corrupting a
    // finished turn on screen while this question disappeared. Retiring the
    // load is what the reader expects anyway: they have moved on.
    retireLoad();

    appendTurn(freshTurn(body.question, audience, asking, null, pastes));
    setQuestion("");
    setPastes([]);
    setTooLong(false);

    await stream("/api/ask", body);
  }

  /**
   * A choice on a clarification card does two things: it marks the card that
   * asked, and it starts a NEW turn for the answer. Nothing about the card is
   * overwritten, but it is answered once: a card that already carries a choice
   * takes no further one, and the backend refuses a second resume with 409.
   *
   * The mark is put on before the answer arrives, so the ochre goes the moment
   * the reader decides. A turn that fails takes it back off: the server records
   * the choice only when the answer lands, so a card left locked here would
   * strand the reader with no way to retry.
   */
  async function chooseCandidate(turnIndex: number, idx: number) {
    if (busy) return;
    await resumeCard(turnIndex, { chosenIdx: idx }, { choice: idx });
  }

  /**
   * A card or panel answered: the turn goes on from the same words, marked on
   * the card the reader decided on. The card belongs to the thread it was
   * asked in, and turnIndex is an index into that thread's turns — in another
   * one it points at a different turn entirely. A failed turn hands the card
   * back by setting every mark to null; a reader who has moved on gets the
   * unlock from the record instead, since the decision is stored only when an
   * answer lands.
   */
  async function resumeCard(
    turnIndex: number,
    mark: Partial<Turn>,
    extra: Record<string, unknown>,
  ) {
    const turn = turns[turnIndex];
    if (!turn.clarification || turn.chosenIdx != null) return;

    retireLoad();
    appendTurn(
      freshTurn(
        turn.question,
        turn.audience,
        turn.language,
        headOf(turn),
        turn.pastes,
      ),
      (list) => list.map((t, i) => (i === turnIndex ? { ...t, ...mark } : t)),
    );

    const cardThread = threadId.current;
    const ok = await stream(
      "/api/ask",
      {
        thread_id: threadId.current ?? "",
        question: turn.question,
        audience: turn.audience,
        language: turn.language,
        clarification_message_id: turn.clarification.messageId,
        ...extra,
        ...pastedField(turn.pastes),
      },
      false,
    );
    if (!ok && shown.current === cardThread) {
      // Every mark set back to null: the card is open again.
      const unmark = Object.fromEntries(
        Object.keys(mark).map((k) => [k, null]),
      );
      setTurns((prev) =>
        prev.map((t, i) => (i === turnIndex ? { ...t, ...unmark } : t)),
      );
    }
  }

  /**
   * Narrowing is the too-broad panel's own move: the reader picks the
   * repositories they meant and the turn goes on across those.
   *
   * It is a resume, not a new question — the same words, joining the same
   * turn — but it resumes from the panel as a whole rather than from a row on
   * it, which is why it sends repositories instead of a choice. The panel is
   * answered once, exactly as a card is, and a failed turn hands it back.
   */
  async function narrowTo(turnIndex: number, repos: string[]) {
    if (busy || repos.length === 0) return;
    await resumeCard(
      turnIndex,
      { chosenIdx: -1, narrowedTo: repos },
      { repos },
    );
  }

  /**
   * Re-explaining is a NEW turn for the other audience, from sources a prior
   * turn already gathered — never a rewrite, and never a fresh /api/ask
   * question. The language is inherited on the server from the turn it
   * re-answers.
   */
  async function reexplain(turnIndex: number) {
    if (busy) return;
    const turn = turns[turnIndex];
    if (!turn.messageId) return;
    const nextAudience: Audience = turn.audience === "dev" ? "ba" : "dev";

    retireLoad();
    appendTurn(
      freshTurn(
        turn.question,
        nextAudience,
        turn.language,
        headOf(turn),
        turn.pastes,
      ),
    );

    await stream(`/api/messages/${turn.messageId}/reexplain`, {
      audience: nextAudience,
    });
  }

  /**
   * A suggested question is asked like any other, in this thread. It carries
   * the ANSWERING turn's role and language, not whatever the composer is set
   * to now: the pill was written for that reader in that language, and a
   * German suggestion answered in English reads as a different product.
   *
   * The thread is a record — this appends a turn, and the answer the pill
   * came from is left exactly as it was.
   */
  async function askFollowup(turnIndex: number, question: string) {
    if (busy) return;
    const turn = turns[turnIndex];

    retireLoad();
    appendTurn(freshTurn(question, turn.audience, turn.language));

    await stream("/api/ask", {
      question,
      audience: turn.audience,
      language: turn.language,
      thread_id: threadId.current ?? "",
    });
  }

  /**
   * Asks a failed turn again. Like every other action here it is a NEW turn
   * appended at the end, never a rewrite: the failed one stays in the thread
   * with its error and what it cost. The reader starts it; nothing re-runs on
   * its own.
   */
  async function retry(turnIndex: number) {
    if (busy) return;
    const turn = turns[turnIndex];
    const req = turn.retry;
    if (!req) return;

    const head = headOf(turn);

    retireLoad();
    appendTurn(
      freshTurn(turn.question, turn.audience, turn.language, head, turn.pastes),
    );

    // The thread id is taken now, not from the stored body: the thread may
    // have been created by the very turn that failed, and a stored turn's
    // request carries none at all.
    //
    // The head is taken now too. A turn that failed on a freshly typed
    // question was sent without one — there was nothing to join yet — and it
    // only learned its own id when the failure came back. Asking again is
    // another attempt at that same question, so it says so.
    await stream(
      req.url,
      req.url === "/api/ask"
        ? {
            ...req.body,
            thread_id: threadId.current ?? "",
            head_message_id: head,
          }
        : req.body,
    );
  }

  // A rule card being decided. busy covers a stream, not the card's own
  // request: a second click on No while the first was in flight answered
  // 404, read as "gone", and asked the question twice.
  const deciding = useRef(false);

  /** Patches one turn of the thread on screen, if the reader is still on
   * the thread the request was made in: turnIndex means nothing in another. */
  function patchTurn(
    thread: string | null,
    turnIndex: number,
    patch: (t: Turn) => Turn,
  ) {
    const apply = (list: Turn[]) =>
      list.map((t, i) => (i === turnIndex ? patch(t) : t));
    // A turn may have started streaming while the card's request was in
    // flight: its parked list is what every token is written into, and a
    // patch to the rendered state alone would be painted over by the next
    // one — the card back, the chip gone.
    if (liveTurns.current && liveThread.current === thread)
      liveTurns.current = apply(liveTurns.current);
    if (shown.current !== thread) return;
    live.current = apply(live.current);
    setTurns(live.current);
  }

  /**
   * Remember on the card a turn offered: the rule is kept, and the chip with
   * its undo takes the card's place. A refusal (a full memory) stays on the
   * card, which stays open for the reader to make room and try again.
   */
  async function remember(turnIndex: number) {
    if (busy || deciding.current) return;
    const turn = turns[turnIndex];
    if (!turn.proposal || !turn.messageId) return;
    const thread = threadId.current;
    deciding.current = true;
    let got: Awaited<ReturnType<typeof acceptMemory>>;
    try {
      got = await acceptMemory(turn.messageId);
    } catch {
      return;
    } finally {
      deciding.current = false;
    }
    patchTurn(thread, turnIndex, (t) => {
      if ("error" in got)
        return t.proposal
          ? { ...t, proposal: { ...t.proposal, error: got.error } }
          : t;
      // A rule deleted elsewhere since the offer: Remember had nothing left
      // to do, and an empty chip would say something happened.
      const m = got.memory;
      const changed =
        m.id !== null || m.replaced.length > 0 || m.removed.length > 0;
      return { ...t, proposal: null, memory: changed ? m : t.memory };
    });
  }

  /**
   * No on the card: nothing is kept and the card goes. A turn that was only
   * the instruction is then asked again as a question — another attempt of
   * the same turn, with no_memory so the same rule is not offered twice.
   */
  async function declineRule(turnIndex: number) {
    if (busy || deciding.current) return;
    const turn = turns[turnIndex];
    if (!turn.proposal || !turn.messageId) return;
    const thread = threadId.current;
    deciding.current = true;
    let gone: boolean;
    try {
      gone = await declineMemory(turn.messageId);
    } catch {
      return;
    } finally {
      deciding.current = false;
    }
    if (!gone || shown.current !== thread) return;
    if (!turn.proposal.alone) {
      patchTurn(thread, turnIndex, (t) => ({ ...t, proposal: null }));
      return;
    }
    const head = headOf(turn);
    retireLoad();
    appendTurn(
      freshTurn(turn.question, turn.audience, turn.language, head, turn.pastes),
      (list) =>
        list.map((t, i) => (i === turnIndex ? { ...t, proposal: null } : t)),
    );
    await stream("/api/ask", {
      question: turn.question,
      audience: turn.audience,
      language: turn.language,
      thread_id: threadId.current ?? "",
      head_message_id: head,
      no_memory: true,
      ...pastedField(turn.pastes),
    });
  }

  // The six things a reader can do to a turn. ThreadView draws the turns and
  // knows nothing about the stream; this is the whole of what it can set off.
  // One object for the life of the page, so no turn re-renders because of it.
  //
  // Each entry calls through to the handler of the newest render. Handing the
  // handlers themselves down pinned whatever `busy` they closed over: the done
  // event repaints with the turn still running, the end of the stream then
  // clears busy without touching the turns, and a memo keyed on the turns kept
  // the handlers that still refused — enabled buttons that did nothing.
  //
  // Stable, so the overlays' keydown listeners are attached once rather
  // than on every streamed token.
  const closeViewer = useCallback(() => setViewing(null), []);
  // Through a ref, because the parent's handler is a fresh arrow and the
  // pane's Escape listener hangs on this.
  const closeThreadStats = useRef(onCloseThreadStats);
  useLayoutEffect(() => {
    closeThreadStats.current = onCloseThreadStats;
  });
  const closeStats = useCallback(() => {
    closeThreadStats.current();
  }, []);

  // Moved on at the commit, not during render: a render React discards must
  // not leave its handlers behind for the next click.
  const handlers = useRef({
    retry,
    reexplain,
    askFollowup,
    chooseCandidate,
    narrowTo,
    remember,
    declineRule,
  });
  useLayoutEffect(() => {
    handlers.current = {
      retry,
      reexplain,
      askFollowup,
      chooseCandidate,
      narrowTo,
      remember,
      declineRule,
    };
  });

  const actions = useMemo(
    () => ({
      onRetry: (i: number) => handlers.current.retry(i),
      onReexplain: (i: number) => handlers.current.reexplain(i),
      onCopy: (i: number) => copyText(asMarkdown(live.current[i])),
      // The question alone, as it was typed. Not asMarkdown's heading: this
      // is for quoting the question somewhere else — a ticket, a message, the
      // composer of another thread — and a `# ` in front of it is rongo's
      // formatting, not the reader's words. The full text is always in the
      // DOM, so a folded question copies whole.
      onCopyQuestion: (i: number) => copyText(live.current[i].question),
      onFollowup: (i: number, question: string) =>
        handlers.current.askFollowup(i, question),
      onChoose: (i: number, idx: number) =>
        handlers.current.chooseCandidate(i, idx),
      onNarrow: (i: number, repos: string[]) =>
        handlers.current.narrowTo(i, repos),
      onRemember: (i: number) => handlers.current.remember(i),
      onDeclineRule: (i: number) => handlers.current.declineRule(i),
    }),
    [],
  );

  return (
    <div className="grid h-full min-h-0 grid-cols-1">
      <div className="relative flex min-h-0 min-w-0 flex-col">
        <div
          ref={view}
          // The reader's own intent, caught as it happens: a scroll event is
          // delivered a beat later, and by then the next token has already
          // pulled the view back to the foot, so the reader watches their
          // scroll being undone. Wheel and touch are the two ways of moving
          // the column, and only away from the foot counts; a pointer going
          // down in it is a text selection, a scrollbar drag, or a chip or
          // diagram being opened — all of them reasons to stop writing under
          // the reader's hands.
          onWheel={wheelLeaves}
          onTouchStart={noteTouch}
          onTouchMove={touchLeaves}
          onPointerDown={stopFollowing}
          // The net under all of it: find-in-page, a scroll restored by the
          // browser, anything that moves the column without an intent event.
          // It only ever lets go — the view's own scrolls land at the
          // position recorded for them, and nothing here takes the view back.
          // A scroll that comes to rest at the foot is never the reader
          // leaving it: markdown resolving mid-stream (a fence closing, a row
          // becoming a table) shortens the column, and the browser's own
          // clamp arrives as a scroll nobody asked for. Latched, that would
          // stop the follow for good on a turn the reader never touched.
          onScroll={() => {
            const el = view.current;
            if (!el || el.scrollTop === selfTop.current) return;
            // A few pixels of foot rather than none: scrollHeight and
            // clientHeight are whole numbers while scrollTop is snapped to
            // device pixels, so at a fractional device ratio the true foot
            // reads a pixel or two short of it.
            if (el.scrollHeight - el.scrollTop - el.clientHeight > 4)
              stopFollowing();
          }}
          // No stacking context on the scroller, deliberately: the full-screen
          // diagram view is rendered from inside a card in this column, and
          // isolating the column would trap that overlay under the composer.
          // A flex column so the composer at its end is held at the foot while
          // the thread is short; a stable gutter so the composer keeps its
          // width when the thread grows a scrollbar.
          className="flex min-h-0 flex-1 flex-col overflow-auto [scrollbar-gutter:stable]"
        >
          {/* ../loom's transcript edges: prose dissolves into the background as
              it leaves the column rather than being cut off by it. This is the
              head; the foot's strip rides above the composer, further down.
              INSIDE the scroller, stuck to its top, like the composer at the
              foot: laid over the scroller from outside, the strip spanned the
              scrollbar gutter too and dimmed the top of the thumb. Sticky
              takes a row of flow, so the negative margin gives it back and
              the column's own top padding is what clears the fade — content
              has to clear it, or the first line sits half dimmed with the
              column at rest. z-20 over the diagram card's z-10 toolbar: first
              in tree order, so a tie would be settled against it. */}
          <div
            aria-hidden="true"
            className="pointer-events-none sticky top-0 z-20 h-5 shrink-0 -mb-5 bg-gradient-to-b from-bg to-transparent lg:h-8 lg:-mb-8 [@media(max-height:500px)]:h-3 [@media(max-height:500px)]:-mb-3"
          />
          {/* The unasked question, ../loom's StartPanel: the welcome and the
              composer sit together in the middle of the screen rather than a
              heading at the top and the form at the foot. The gap above is
              tied to the screen, never to the content, so the composer does
              not jump while a long question grows: half of what is left over
              ~500px of welcome, composer and roles, at least 2rem, at most
              18svh. */}
          {fresh && (
            <div
              aria-hidden="true"
              className="min-h-8 w-full shrink basis-[clamp(2rem,calc((100svh_-_500px)/2),18svh)]"
            />
          )}
          {/* ../loom's transcript rail: 720px, centred, the padding outside
              it. The composer below sits on the same axis at 754px, so it
              stands out past the text by the same 17px on either side; the
              text runs the rail's full width, no measure of its own. pb-8 and
              the form's pt-4 are loom's gap from the last line to the
              composer. */}
          <div
            className={
              "w-full px-4 sm:px-6 lg:px-10 " +
              (fresh
                ? "flex-none pb-6"
                : "flex-1 pt-5 pb-8 lg:pt-8 [@media(max-height:500px)]:pt-3")
            }
          >
            <div className={threadRail}>
              {gone && !loading && (
                <div className="max-w-[52ch]" role="alert">
                  <h2 className="font-serif text-[22px] font-medium leading-tight tracking-tight text-ink sm:text-[28px]">
                    This thread is no longer available.
                  </h2>
                  <p className="mt-3 text-muted">
                    It was deleted, or the address leads nowhere. Your other
                    threads are in the rail.
                  </p>
                </div>
              )}

              {fresh && (
                // On the composer's left edge and its width.
                <h2 className="mx-auto max-w-[674px] font-serif text-[28px] leading-[1.2] font-light text-ink sm:text-[34px]">
                  {words.title}
                </h2>
              )}

              {/* The thread that is being fetched, in outline: the question,
                its line and a few lines of answer, in the places they will
                land in. It is the shape of a turn, not a spinner — the column
                does not move again when the text replaces it. */}
              {loading && (
                // role="status": a bare div may carry no accessible name, so a
                // reader who does not see the shape would be told nothing at all
                // while the thread is on its way.
                <div
                  role="status"
                  aria-busy="true"
                  aria-label="Opening the thread"
                >
                  <div className="skeleton h-8 w-[min(34ch,100%)] rounded-ui-sm" />
                  <div className="skeleton mt-3.5 h-3.5 w-[26ch] rounded-ui-sm" />
                  <div className="mt-6 space-y-2.5">
                    <div className="skeleton h-3.5 w-full rounded-ui-sm" />
                    <div className="skeleton h-3.5 w-full rounded-ui-sm" />
                    <div className="skeleton h-3.5 w-[86%] rounded-ui-sm" />
                    <div className="skeleton h-3.5 w-[62%] rounded-ui-sm" />
                  </div>
                </div>
              )}

              {threadStatsOpen && (
                <StatsPane
                  // A fresh pane per thread: a turn it was drilled into is
                  // an index, meaningless in the next thread.
                  key={openThread ?? ""}
                  turns={turns}
                  onClose={closeStats}
                />
              )}
            </div>
            {/* Lays out its own rail: wider with notes in the margin. */}
            <ThreadView
              turns={turns}
              busy={busy}
              actions={actions}
              onOpenSource={showSource}
              threadKey={openThread}
            />
          </div>
          {/* The composer lives INSIDE the scroller, stuck to its foot: the
              scrollbar then runs the full height of the column instead of
              stopping where the composer begins, and at the end of the thread
              the form sits in flow, so the last line is wholly above it with
              nothing to measure. Sticky only ever pushes up; the scroller's
              flex column is what holds the form at the foot while the thread
              is shorter than the window. z-10 against the diagram card's own
              z-10 toolbar, settled by tree order in the form's favour.

              The form spans the scroller with the column's padding, and the
              composer inside it is centred on the rail's axis; a width of its
              own on the form put the composer on another axis than the text.
              pb-3 matches the footer's mt-3 below, so under a thread the line
              under the composer sits with the same gap above it as below it;
              on the new question, which has no line, it is the only gap under
              the form.

              Inside the scroller, the composer's pointer and touch events
              would bubble to the column's own handlers: a click into the
              textarea to draft the next question mid-stream is not the reader
              leaving the answer, so they stop here. The wheel is not stopped:
              a wheel over the stuck form genuinely scrolls the thread. */}
          <form
            onSubmit={submit}
            onPointerDown={(e) => e.stopPropagation()}
            onTouchStart={(e) => e.stopPropagation()}
            onTouchMove={(e) => e.stopPropagation()}
            className={
              // In flow on the unasked question: with the roles under it the
              // form can be taller than a small screen, and stuck it would
              // hold its own head out of reach.
              (fresh
                ? "relative pt-0 pb-8 "
                : "sticky bottom-0 z-10 pt-4 pb-3 ") +
              "w-full bg-bg px-4 sm:px-6 lg:px-10 [@media(max-height:500px)]:pt-1.5 [@media(max-height:500px)]:pb-2"
            }
          >
            {/* The foot of the column, ../loom's way round: the composer is
                opaque and the fade is a strip immediately above it, so prose
                dissolves as it reaches the composer instead of being cut by it.
                With the form stuck over the scrolled text the strip fades what
                is actually passing under it.
                h-8 against the column's pb-8, so the last line clears the strip
                once the reader is at the foot. */}
            {/* Nothing passes under it on the unasked question, and the
                strip would dim the welcome right above. */}
            {!fresh && (
              <div
                aria-hidden="true"
                className="pointer-events-none absolute inset-x-0 bottom-full z-10 h-8 bg-gradient-to-t from-bg to-transparent"
              />
            )}
            {/* The question gets the whole width; the controls sit under it in
                their own row, so a long question and its settings never fight
                for the same line. */}
            {/* ../loom's Composer: 20px round, its border, ground and cast,
                no focus ring; 674px wide on the unasked question, 754px under
                a thread, as loom's StartPanel and ThreadPanel have it. Its
                geometry too: no padding on the box, the textarea and the
                controls row carry their own px-6 (px-4 on a phone, so the row fits one line), the row 44px, so
                the empty composer is loom's 102px under a thread. */}
            <div
              className={
                // The one departure from loom: a border that lightens on
                // focus, since the textarea has no outline of its own.
                "mx-auto w-full rounded-[20px] border border-[#4b4a46] bg-[#2a2a28] shadow-[0_14px_24px_rgba(0,0,0,0.22)] focus-within:border-[#77736a] " +
                (fresh ? "max-w-[674px]" : "max-w-[754px]")
              }
            >
              {/* The pastes, each folded to a line, above the words they will
                  follow. Before the textarea rather than after: the question
                  is sent typed text first, and the composer reads in that
                  order too. */}
              {pastes.length > 0 && (
                <div className="flex flex-wrap gap-1.5 px-4 sm:px-6 pt-4">
                  {pastes.map((p, i) => (
                    <PasteChip
                      key={pasteKey(p)}
                      text={p.text}
                      lines={p.lines}
                      onRemove={() => removePaste(i)}
                    />
                  ))}
                </div>
              )}
              <div
                className={slim ? "max-sm:flex max-sm:items-center" : undefined}
                // Focus anywhere in the composer keeps it open: moving on to
                // the role or the language must not hide them.
                onFocus={() => setWriting(true)}
                onBlur={(e) => {
                  if (!e.currentTarget.contains(e.relatedTarget))
                    setWriting(false);
                }}
              >
                <textarea
                  value={question}
                  onChange={(e) => {
                    setQuestion(e.target.value);
                    setTooLong(false);
                  }}
                  onPaste={onPaste}
                  onKeyDown={(e) => {
                    if (
                      e.key === "Enter" &&
                      !e.shiftKey &&
                      !e.nativeEvent.isComposing
                    ) {
                      e.preventDefault();
                      void submit();
                    }
                  }}
                  ref={box}
                  rows={1}
                  aria-label="Question"
                  placeholder={invite}
                  // Never under 16px, and the language select below holds the
                  // same on a touch screen: iOS Safari zooms the page in when a
                  // focused field renders smaller and never zooms back out,
                  // leaving the app wider than the viewport. Never an inline
                  // fontSize.
                  // loom's composer text, 16/22.4, and its empty heights: 76px
                  // on the unasked question, 56px under a thread.
                  className={
                    "block w-full resize-none bg-transparent px-4 sm:px-6 pb-3 text-base/[1.4rem] text-elevated-ink outline-none placeholder:text-[#aaa79e] " +
                    (hasPastes ? "pt-2 " : "pt-5 ") +
                    (fresh ? "min-h-[76px]" : "min-h-[56px]") +
                    (slim
                      ? // h-auto over the measured inline height: one row,
                        // whatever the placeholder wrapped to when it was
                        // measured.
                        " max-sm:h-auto! max-sm:min-h-0 max-sm:min-w-0 max-sm:flex-1 max-sm:overflow-hidden max-sm:py-3.5 max-sm:placeholder:whitespace-nowrap"
                      : "")
                  }
                />
                {/* min-h, not h: on a touch screen the controls grow to 16px
                  text and 38px pills, and a row that wraps on a
                  narrow one must not clip its second line. py-1 keeps that
                  line off the border; on one line at a desktop it sits inside
                  the 44px. */}
                <div
                  className={
                    "flex min-h-11 flex-wrap items-center gap-1.5 px-4 py-1 sm:gap-2 sm:px-6" +
                    (slim ? " max-sm:pr-2 max-sm:pl-0" : "")
                  }
                  // A tap keeps the focus in the question. Safari focuses no
                  // button on a tap, so the blur would name no target, fold
                  // the composer and take this row away before the tap lands.
                  onMouseDown={(e) => e.preventDefault()}
                >
                  {/* On the unasked question the role is chosen below, where
                    there is room to say what it means. */}
                  {!fresh && (
                    <fieldset
                      className={
                        "inline-flex gap-0.5 rounded-full border border-border bg-bg p-0.5" +
                        (slim ? " max-sm:hidden" : "")
                      }
                      aria-label="Role"
                    >
                      {roles.map((role) => (
                        <button
                          key={role}
                          type="button"
                          aria-pressed={audience === role}
                          onClick={() => setAudience(role)}
                          className={
                            // pointer-coarse:text-base for the same reason the select
                            // beside it carries one — not to stop a zoom, a button
                            // never triggers that, but so the two pills stay the same
                            // control on a touch screen instead of matching only on a
                            // desktop.
                            "rounded-full px-2.5 py-1 sm:px-3 text-xs font-medium pointer-coarse:text-base " +
                            (audience === role
                              ? // Raised, not orange: the one orange thing in the
                                // composer is Ask.
                                "bg-[#454540] text-ink"
                              : "text-muted hover:text-ink")
                          }
                        >
                          {roleName(role)}
                        </button>
                      ))}
                    </fieldset>
                  )}
                  {/* Only while the choice is still open. A thread answers in the
                    language of its first question, so from the second turn on
                    this offered nothing: it stood there pinned and dimmed, a
                    control that refused every hand laid on it. The line above
                    each answer says which language the thread is in, and it
                    says it where the answer is. */}
                  {!threadLanguage && (
                    <div className={slim ? "max-sm:hidden" : undefined}>
                      <LanguageSelect
                        value={asking}
                        onChange={(code) => {
                          setLanguage(code);
                          rememberLanguage(code);
                        }}
                      />
                    </div>
                  )}
                  <div className="ml-auto flex items-center">
                    {/* On a touch screen the role pills and the language select
                      go to text-base at 38px; the button follows, else it
                      stands taller with smaller type than the controls it
                      lines up with. 24px line + 2x7px = 38px. An invisible
                      inset 3px above and below keeps the tap area at 44px. */}
                    <button
                      type="submit"
                      disabled={busy}
                      className="relative rounded-full bg-accent-fill px-4 py-1.5 sm:px-4.5 text-sm font-medium text-ink hover:bg-accent-strong disabled:opacity-50 pointer-coarse:py-1.75 pointer-coarse:text-base pointer-coarse:before:absolute pointer-coarse:before:inset-x-0 pointer-coarse:before:-inset-y-0.75"
                    >
                      Ask
                    </button>
                  </div>
                </div>
              </div>
              {/* The Ask button is dead here and the reason is somewhere else
                  entirely — a turn still being written in another thread. A
                  dimmed button with no explanation is the thing this whole
                  change is about. Only when the answer is out of sight: in the
                  thread being written, the running turn is right above. */}
              {busy && liveThread.current !== shown.current && (
                <p className="px-4 sm:px-6 pb-3 text-xs text-muted">
                  Another thread is still being answered — the next question
                  waits for it.
                </p>
              )}
              {/* Refused for weight, said where the refusal happened. The
                  figure is the cap the server holds too, in the unit it
                  counts: a paste this size is a file, not a question. */}
              {tooLong && (
                <p
                  role="alert"
                  className="px-4 sm:px-6 pb-3 text-xs text-ochre"
                >
                  That is too much to ask at once — a question and its pasted
                  text can be {MAX_QUESTION_BYTES / 1024} KB in all.
                </p>
              )}
            </div>
            {/* Under the composer, the way ../loom carries its own caveat —
                but only under a thread. The new question has no answer on
                screen yet: there is nothing to doubt, and a build number means
                nothing to someone who has not asked anything. The gap above it
                is the form's pb-3 and the gap below it is this mt-3, so the
                line sits centred between the composer and the foot of the
                window. Dropped where the window is short: the form already
                halves its padding there, and this is the first thing that can
                go. Which build answered is on hover, and omitted rather than
                shown as "dev" when the binary was not stamped — see App's
                Me. */}
            {!fresh && (
              <p
                title={
                  version !== "" && version !== "dev"
                    ? `Rongo v${version}`
                    : undefined
                }
                className="mt-3 text-center text-xs text-faint [@media(max-height:500px)]:hidden"
              >
                Rongo can make mistakes. Check the sources before you rely on an
                answer.
              </p>
            )}
            {fresh && (
              <div className="mx-auto max-w-[674px]">
                <RoleCards
                  words={words}
                  audience={audience}
                  onPick={setAudience}
                />
                {index && index.projects.length > 0 && (
                  <button
                    type="button"
                    onClick={onOpenProjects}
                    className="mt-7 text-left text-[13px] text-faint hover:text-ink pointer-coarse:min-h-11"
                  >
                    Rongo knows {knownProjects(index.projects)}. Last checked{" "}
                    {index.when}.
                  </button>
                )}
              </div>
            )}
          </form>
        </div>
      </div>

      <CitationViewer
        viewing={viewing}
        onClose={closeViewer}
        onOpenFile={setViewing}
      />
    </div>
  );
}

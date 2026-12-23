import { useOpenUntil } from "./hooks";
import DecisionCard from "./DecisionCard";

/** One entry on the clarification card, as the SSE event and the stored
 * thread both send it (a stored candidate may also carry module_key, which
 * this view has no use for). */
export type ClarifyCandidate = {
  idx: number;
  title: string;
  summary: string;
  repo: string;
  branch: string;
  /** The repositories behind a project entry, so the reader can see what
   * choosing it will search. Absent on a module entry and on a project of one,
   * whose single repository is the name already shown. */
  members?: string[];
};

/**
 * What stands behind a candidate, at the end of its row: the project, or the
 * one repository, when its name says something the title does not, and how many
 * repositories a project searches. The title is domain wording, so without the
 * name two rows can read alike. The "all of them" entry has none to name.
 */
function Where({ candidate: c }: { candidate: ClarifyCandidate }) {
  const many = c.members && c.members.length > 1 ? c.members : null;
  const named = !!c.repo && c.repo.toLowerCase() !== c.title.toLowerCase();
  if (!many && !named) return null;
  return (
    <span className="flex flex-wrap gap-x-2">
      {named && (
        <span
          className="font-mono"
          title={many ? undefined : `branch ${c.branch}`}
        >
          {c.repo}
        </span>
      )}
      {many && <span title={many.join(", ")}>{many.length} repositories</span>}
    </span>
  );
}

/**
 * The clarification card: the turn ended by asking which mechanism was
 * meant. Ochre while open — that colour means "your move" — and lost for
 * good the moment a choice is made, even if the card is reopened later.
 *
 * The decision belongs to the thread's record, not to a dialog: after a
 * choice the card collapses to one line but never disappears, and reopening
 * it still names every candidate with the chosen one marked. It is a record
 * of what was decided, not a second chance to decide it — one card, one
 * answer, so the candidates are inert from then on and a correction is a new
 * question. The backend refuses a second resume with the same card too.
 */
export default function Clarify({
  candidates,
  chosenIdx = null,
  onChoose,
  readOnly = false,
}: {
  candidates: ClarifyCandidate[];
  chosenIdx?: number | null;
  onChoose: (idx: number) => void;
  /**
   * On a shared page the card is a record and nothing more: the candidates are
   * inert, and it never wears the ochre. Ochre means "your move", and a reader
   * following a link has none — the choice was, and stays, the owner's.
   */
  readOnly?: boolean;
}) {
  // Collapses the instant a choice lands, and opens again if that choice is
  // taken back because the turn it started failed — the card is "your move"
  // once more.
  const [open, setOpen] = useOpenUntil(chosenIdx != null);

  const chosen =
    chosenIdx != null ? candidates.find((c) => c.idx === chosenIdx) : undefined;

  return (
    <DecisionCard
      ochre={chosenIdx == null && !readOnly}
      pinned={chosenIdx == null && !readOnly}
      open={open}
      onToggle={() => setOpen((o) => !o)}
      title={
        <>
          {chosenIdx == null ? (
            readOnly ? (
              // Not a question here: nobody on this page can answer it, and
              // asking anyway would leave a reader looking for a button.
              <span className="text-muted">
                Asked back: which one was meant
              </span>
            ) : (
              <span className="font-medium text-ochre">
                Which one do you mean?
              </span>
            )
          ) : (
            <span>Chosen: {chosen?.title}</span>
          )}
        </>
      }
    >
      {() => (
        <>
          {chosenIdx == null && !readOnly && (
            <p className="px-5 pt-0.5 pb-4 text-sm text-muted">
              Your question fits more than one. Pick one and the answer starts.
            </p>
          )}
          <ul>
            {candidates.map((c) => (
              <li key={c.idx} className="border-t border-border">
                <button
                  type="button"
                  onClick={() => onChoose(c.idx)}
                  disabled={chosenIdx != null || readOnly}
                  aria-pressed={c.idx === chosenIdx}
                  className="flex w-full flex-wrap items-center justify-between gap-x-6 gap-y-1 px-5 py-3.5 text-left enabled:hover:bg-active"
                >
                  <span className="min-w-0 flex-1 basis-64">
                    <span className="block text-base font-medium text-ink">
                      {c.title}
                    </span>
                    <span className="mt-0.5 block text-sm text-muted">
                      {c.summary}
                    </span>
                  </span>
                  <span className="flex flex-wrap items-baseline gap-x-3 text-[13px] text-faint">
                    <Where candidate={c} />
                    {c.idx === chosenIdx && (
                      <span className="font-medium text-ink">Chosen</span>
                    )}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        </>
      )}
    </DecisionCard>
  );
}

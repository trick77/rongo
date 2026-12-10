import { useState } from "react";

import { chip } from "../chip";
import DecisionCard from "../DecisionCard";
import type { TurnProposal } from "../turns";

/**
 * The card a turn offers a standing instruction on. rongo never keeps a rule
 * on its own: a list of words judging "this lasts" saved corrections as
 * rules and missed real ones, silently either way. The reader decides here.
 *
 * Ochre, because it is the reader's move. Remember turns it into the chip
 * under the answer; No drops it, and on a turn that was only the instruction
 * asks the words again as a question. Either way the card is gone: the
 * decision is the chip, or nothing.
 */
export default function MemoryProposal({
  proposal,
  busy,
  onRemember,
  onDecline,
}: {
  proposal: TurnProposal;
  busy: boolean;
  onRemember: () => void;
  onDecline: () => void;
}) {
  const [open, setOpen] = useState(true);
  const keeps = proposal.text !== "";
  return (
    <DecisionCard
      ochre
      open={open}
      onToggle={() => setOpen((o) => !o)}
      title={
        <span className="font-medium text-ochre">
          {keeps ? "Remember this rule?" : "Forget this rule?"}
        </span>
      }
    >
      {() => (
        <div className="px-4 pb-4 text-[13.5px]">
          {keeps && (
            <p className="m-0 flex flex-wrap items-baseline gap-2 text-ink">
              {proposal.text}
              {proposal.scope && (
                <span className="rounded-full bg-active px-2 text-[11.5px] text-muted">
                  {proposal.scope}
                </span>
              )}
            </p>
          )}
          {keeps && proposal.scopeDropped && (
            <p className="m-0 mt-1 text-faint">
              {proposal.scopeDropped} is not indexed, so it would apply
              everywhere
            </p>
          )}
          {proposal.replaced.length > 0 && (
            <p className="m-0 mt-1 text-faint">
              replaces {proposal.replaced.map((r) => `"${r}"`).join(", ")}
            </p>
          )}
          {proposal.removed.length > 0 && (
            <p className={"m-0 text-faint" + (keeps ? " mt-1" : "")}>
              {keeps ? "forgets" : "Forgets"}{" "}
              {proposal.removed.map((r) => `"${r}"`).join(", ")}
            </p>
          )}
          {proposal.error && (
            <p role="alert" className="m-0 mt-2 text-accent-strong">
              {proposal.error}
            </p>
          )}
          <div className="mt-3 flex flex-wrap gap-2">
            <button
              type="button"
              disabled={busy}
              onClick={onRemember}
              className={chip + " disabled:opacity-50"}
            >
              {keeps ? "Remember" : "Forget"}
            </button>
            <button
              type="button"
              disabled={busy}
              onClick={onDecline}
              className={chip + " disabled:opacity-50"}
            >
              No
            </button>
          </div>
        </div>
      )}
    </DecisionCard>
  );
}

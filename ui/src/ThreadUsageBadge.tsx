import { tokens, type ThreadTotal } from "./turns";

/**
 * The whole thread's figure beside the title: the app's header and the shared
 * page draw the same one, so a restyle lands in both or neither.
 *
 * Below sm one figure, the price or else the count: both beside a serif
 * title do not fit 360px, and in the app this is the one way into the stats,
 * so it stays. A shared page has nothing behind it; there it goes below sm.
 *
 * `onOpen` is what separates the two callers. The app passes it and the badge
 * becomes the way into the thread's stats; the shared page passes none and it
 * stays a label, because a share carries the total and nothing behind it.
 */
export default function ThreadUsageBadge({
  total,
  onOpen,
}: {
  total: ThreadTotal;
  onOpen?: () => void;
}) {
  const word = <span className="hidden sm:inline">thread </span>;
  const count = <span className="text-muted">{tokens(total.tokens)}</span>;
  const figures =
    total.cost == null ? (
      <>
        {word}
        {count}
      </>
    ) : (
      <>
        <span className="hidden sm:inline">
          thread {count}
          <span className="mx-1.5 opacity-50">·</span>
        </span>
        {/* Two places, never money()'s third below a dollar: a running
            total at the head is read at a glance; the stats keep the
            finer figure. */}
        <span className="text-muted">${total.cost.toFixed(2)}</span>
      </>
    );
  const shape =
    "ml-2 shrink-0 whitespace-nowrap font-mono text-xs text-faint " +
    (onOpen ? "inline-block" : "hidden sm:inline-block");
  if (!onOpen) {
    return (
      <span aria-label="Thread usage" className={shape}>
        {figures}
      </span>
    );
  }
  return (
    <button
      type="button"
      aria-label="Thread token stats"
      onClick={onOpen}
      className={shape + " hover:text-muted"}
    >
      {figures}
    </button>
  );
}

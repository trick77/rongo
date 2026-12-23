import { tokens, usageFigure, type ThreadTotal } from "./turns";

/**
 * The whole thread's figure beside the title: the app's header and the shared
 * page draw the same one, so a restyle lands in both or neither.
 *
 * One figure: the price, or the token count when no call was priced. The other
 * is in the stats, and on hover. A shared page has nothing behind it and drops
 * the badge below sm, where the title needs the width.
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
  const figures = usageFigure(total);
  const shape =
    "ml-2 shrink-0 whitespace-nowrap text-[13px] tabular-nums text-muted " +
    (onOpen ? "inline-block" : "hidden sm:inline-block");
  if (!onOpen) {
    return (
      <span
        aria-label="Thread usage"
        title={tokens(total.tokens)}
        className={shape}
      >
        {figures}
      </span>
    );
  }
  return (
    <button
      type="button"
      aria-label="Thread token stats"
      title={tokens(total.tokens)}
      onClick={onOpen}
      className={shape + " hover:text-ink"}
    >
      {figures}
    </button>
  );
}

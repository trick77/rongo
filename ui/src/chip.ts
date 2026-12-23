/** A round secondary button: a retry, a choice on a card. */
export const chip =
  "rounded-full border border-border bg-panel px-3.5 py-1.5 text-[13.5px] text-ink-dim hover:border-elevated-border hover:bg-active";

/** A quiet button in the row under an answer: words, no frame. 44px under a
 * finger, 32px under a pointer. */
export const quietButton =
  "inline-flex h-8 items-center gap-2 rounded-ui-sm px-2 text-[13.5px] text-muted hover:bg-active hover:text-ink disabled:opacity-50 pointer-coarse:h-11";

/** The same for a glyph alone; it needs an aria-label and a title. */
export const iconButton =
  "grid h-8 w-8 shrink-0 place-items-center rounded-ui-sm text-muted hover:bg-active hover:text-ink pointer-coarse:h-11 pointer-coarse:w-11";

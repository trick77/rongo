import type { ReactNode } from "react";

/** pageColumn is the one measure every page is laid out in: 900px, centred.
 * One cap and one centring keeps the pages' first lines on a single rule;
 * a page that carried its own would drift the moment one was edited. The
 * padding differs per page (a page with a composer clears its fades), so
 * only the column is shared. */
export const pageColumn = "mx-auto max-w-[900px]";

/** threadRail is what a thread is read in, answering or shared: ../loom's
 * 720px transcript rail, centred, the padding outside it. The text runs its
 * full width, and the composer sits on the same axis at 754px. */
export const threadRail = "mx-auto w-full max-w-[720px]";

/** PageShell is the column with a title and an optional intro, the shape of
 * every page but the thread and the share. leading-tight like Ask's welcome
 * heading: without it the taller line box puts the title 3px below the other
 * page's. */
export function PageShell({
  title,
  intro,
  children,
  badge,
}: {
  title: string;
  intro?: ReactNode;
  /** A count beside the title ("2 rules"); null while it is not known. */
  badge?: string | null;
  children: ReactNode;
}) {
  // pt-12 below lg: the shell pins the way to the rail into the page's
  // top-left corner, and the title must clear it.
  return (
    <div className="h-full overflow-auto">
      <div className={`${pageColumn} px-4 pt-12 pb-6 sm:px-6 lg:px-10 lg:py-8`}>
        <div className={"flex items-center gap-2.5" + (intro ? "" : " mb-6")}>
          <h2 className="font-serif text-[22px] font-medium leading-tight tracking-tight text-ink sm:text-[28px]">
            {title}
          </h2>
          {badge != null && (
            <span className="rounded-full bg-active px-2.5 py-0.5 text-xs text-muted">
              {badge}
            </span>
          )}
        </div>
        {intro && <p className="mt-1 mb-6 text-[14.5px] text-muted">{intro}</p>}
        {children}
      </div>
    </div>
  );
}

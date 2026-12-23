import { useCallback, useEffect, useState } from "react";
import ThreadView from "../ThreadView";

import { type SourceRef } from "../SourceView";
import CitationViewer from "../CitationViewer";
import ThreadUsageBadge from "../ThreadUsageBadge";
import {
  type Message,
  type ThreadTotal,
  type Turn,
  turnsFromRecord,
} from "../turns";

/**
 * A shared thread, as someone without a rongo account sees it.
 *
 * Mounted instead of the app rather than inside it (see main.tsx): the app's
 * session gate redirects a 401 to the identity provider, and the one audience
 * this page exists for has no session at all.
 *
 * It is the record and nothing else. No rail, no composer, no account row, and
 * ThreadView is handed no actions — so there is no Retry, no Explain as, no
 * Copy as Markdown, no follow-up chip, and no per-turn usage or cost. The
 * server does not send those last two either; this is the second half of the
 * same rule, not the whole of it. What the thread cost as a whole is the one
 * figure that does arrive, and it sits in the header as it does in the app.
 */
type State =
  | { s: "loading" }
  | { s: "gone" }
  | { s: "failed" }
  | { s: "ready"; title: string; turns: Turn[]; usage: ThreadTotal | null };

export default function SharePage({ token }: { token: string }) {
  const [state, setState] = useState<State>({ s: "loading" });
  const [viewing, setViewing] = useState<SourceRef | null>(null);
  // Stable, so the viewer's keydown listener is attached once.
  const closeViewer = useCallback(() => setViewing(null), []);

  // Belt and braces with the X-Robots-Tag the two public endpoints set: a
  // crawler that reaches the page rather than the API sees this one. Removed
  // on unmount so a tab that navigates away is not left marked.
  useEffect(() => {
    const meta = document.createElement("meta");
    meta.name = "robots";
    meta.content = "noindex, nofollow";
    document.head.appendChild(meta);
    return () => {
      meta.remove();
    };
  }, []);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const res = await fetch(`/api/shares/${encodeURIComponent(token)}`);
        if (cancelled) return;
        // Revoked, mistyped and deleted all arrive as the same 404 — the
        // server refuses to tell them apart — so the page does not either.
        if (res.status === 404) {
          setState({ s: "gone" });
          return;
        }
        if (!res.ok) {
          setState({ s: "failed" });
          return;
        }
        const body = (await res.json()) as {
          title: string;
          messages: Message[];
          total_tokens?: number;
          cost_usd?: number;
        };
        if (cancelled) return;
        const list = body.messages ?? [];
        setState({
          s: "ready",
          title: body.title,
          // The same three passes the app runs over a stored thread: retries
          // and re-explains fold under the question they belong to, and a
          // card shows which candidate was chosen.
          turns: turnsFromRecord(list),
          // No total means the thread paid for nothing: show nothing, not a
          // zero. A total without a cost means no call was priced.
          usage:
            body.total_tokens == null
              ? null
              : { tokens: body.total_tokens, cost: body.cost_usd ?? null },
        });
      } catch {
        if (!cancelled) setState({ s: "failed" });
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [token]);

  // The tab is named after the thread, so a reader with several links open can
  // tell them apart.
  useEffect(() => {
    if (state.s === "ready" && state.title)
      document.title = `${state.title} · Rongo`;
  }, [state]);

  if (state.s !== "ready") {
    return (
      <div className="grid h-dvh place-items-center px-6 text-center">
        <div className="max-w-[44ch]">
          {state.s === "loading" && (
            <p className="text-muted">Opening the thread …</p>
          )}
          {state.s === "gone" && (
            <>
              <h1 className="font-serif text-[22px] font-medium leading-tight text-ink">
                This link is no longer available.
              </h1>
              <p className="mt-2 text-muted">
                It may have been revoked, or the thread it pointed at was
                deleted.
              </p>
            </>
          )}
          {state.s === "failed" && (
            <p role="alert" className="text-accent-strong">
              The thread could not be loaded. Try again in a moment.
            </p>
          )}
        </div>
      </div>
    );
  }

  // The share's own endpoints, never /api/source: that one takes any
  // repo/path/sha and would be a reader for the whole indexed corpus.
  const endpoints = {
    source: `/api/shares/${encodeURIComponent(token)}/source`,
    commit: `/api/shares/${encodeURIComponent(token)}/commit`,
  };

  return (
    // The app's own shell: a 56px header over the thread. The chrome stays
    // English — the answers keep the language they were written in, as
    // everywhere else.
    <div className="grid h-dvh grid-rows-[56px_1fr] [@media(max-height:500px)]:grid-rows-[44px_1fr]">
      <header className="grid grid-cols-[auto_1fr_auto] items-center border-b border-border bg-panel">
        <div className="flex h-full items-center gap-2.5 px-2 lg:px-5">
          <span className="sr-only font-serif text-[21px] leading-7 font-medium text-wordmark sm:not-sr-only">
            Rongo
          </span>
        </div>
        <div className="flex min-w-0 items-baseline gap-2.5 px-2 lg:px-6">
          <h1 className="truncate font-serif text-[19px] font-medium text-accent-strong">
            {state.title}
          </h1>
          {/* The app's own badge, in the app's own place. */}
          {state.usage && <ThreadUsageBadge total={state.usage} />}
        </div>
        {/* Says what this page is, and by saying "read-only" says why there is
            nothing on it to press. */}
        <div className="flex items-center px-2 lg:px-5">
          <span className="rounded-full bg-active px-2.5 py-0.5 text-xs whitespace-nowrap text-muted">
            Shared · read-only
          </span>
        </div>
      </header>

      <div className="grid min-h-0 grid-cols-1">
        {/* The same edges the answering column has, and both of them here:
            there is no composer under a share, so the foot runs into the
            window rather than into a gradient someone else already paints.
            Each strip is the padding on its own side, so text clears the fade
            at rest. */}
        <div className="relative min-h-0 min-w-0">
          {/* The gutter stays: the margin for the sources comes and goes with
              the column's width, and a scrollbar that took some of it would
              switch the two layouts back and forth. */}
          <div className="h-full overflow-auto [scrollbar-gutter:stable]">
            <div className="px-4 pt-5 pb-8 sm:px-6 lg:px-10 lg:pt-8 lg:pb-10">
              <ThreadView
                turns={state.turns}
                actions={null}
                onOpenSource={setViewing}
                sourceEndpoint={endpoints.source}
                threadKey={token}
              />
            </div>
          </div>
          {/* Both strips AFTER the scroller: at z-10 they tie with the diagram
              toolbar inside it, and a tie is settled by tree order. */}
          <div
            aria-hidden="true"
            className="pointer-events-none absolute inset-x-0 top-0 z-10 h-5 bg-gradient-to-b from-bg to-transparent lg:h-8"
          />
          <div
            aria-hidden="true"
            className="pointer-events-none absolute inset-x-0 bottom-0 z-10 h-8 bg-gradient-to-t from-bg to-transparent lg:h-10"
          />
        </div>
      </div>

      <CitationViewer
        viewing={viewing}
        onClose={closeViewer}
        endpoints={endpoints}
      />
    </div>
  );
}

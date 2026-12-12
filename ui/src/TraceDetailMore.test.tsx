import { StrictMode } from "react";
import { strict } from "./__tests__/helpers";
import { describe, it, expect } from "vitest";
import { screen } from "@testing-library/react";
import Trace from "./Trace";

const t0 = 1_000_000;

describe("Trace, the remaining step details", () => {
  it("says what the answer cost and how much of the material it cited", () => {
    strict(
      <Trace
        steps={[
          {
            step: "writing",
            at: t0,
            detail: {
              prompt_tokens: 26300,
              completion_tokens: 897,
              cited: 10,
              sources: 155,
            },
          },
        ]}
        state="done"
        startedAt={t0}
        endedAt={t0 + 100}
      />,
    );
    expect(
      screen.getByText(
        /26.3k tokens in · 897 tokens out · 10 of 155 sources cited/,
      ),
    ).toBeTruthy();
    expect(screen.queryByText(/retried/)).toBeNull();
  });

  it("names a pinned thread's scope, a corpus-wide ask, and the repositories left out", () => {
    const { rerender } = strict(
      <Trace
        steps={[
          {
            step: "understanding",
            at: t0,
            detail: {
              repos: ["peeq"],
              pinned: true,
              unknown_repos: ["loom"],
              outside_repos: ["rongo"],
            },
          },
        ]}
        state="running"
        startedAt={t0}
      />,
    );
    expect(screen.getByText(/peeq, the thread's scope/)).toBeTruthy();
    expect(screen.getByText(/not indexed: loom/)).toBeTruthy();
    expect(screen.getByText(/outside this thread: rongo/)).toBeTruthy();

    rerender(
      <StrictMode>
        <Trace
          steps={[
            { step: "understanding", at: t0, detail: { all_repos: true } },
          ]}
          state="running"
          startedAt={t0}
        />
      </StrictMode>,
    );
    expect(
      screen.getByText(/every indexed project, as the question asked/),
    ).toBeTruthy();
  });
});

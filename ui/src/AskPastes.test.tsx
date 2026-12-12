import { ev, strict } from "./__tests__/helpers";
import { describe, it, expect, vi, afterEach } from "vitest";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import Ask from "./Ask";
import { asMarkdown, freshTurn, type Turn } from "./turns";
import { PASTE_LINE_THRESHOLD, MAX_QUESTION_BYTES } from "./pastes";

/**
 * The paste path of the composer. Kept apart from Ask.test.tsx, which is
 * long already and knows nothing about pastes: every body it asserts with
 * toEqual stays exactly as it was, because a turn without a paste sends no
 * pasted_texts key at all.
 */

function queuedFetch(responses: string[][], threadsJson: unknown = []) {
  const encoder = new TextEncoder();
  let next = 0;
  const mock = vi.fn(async (url: string, _opts?: RequestInit) => {
    if (String(url).startsWith("/api/threads/")) {
      return { ok: true, status: 200, json: async () => threadsJson };
    }
    const frames = responses[next++] ?? [];
    return {
      ok: true,
      status: 200,
      body: {
        getReader() {
          let i = 0;
          return {
            async read() {
              if (i >= frames.length) return { done: true, value: undefined };
              return { done: false, value: encoder.encode(frames[i++]) };
            },
          };
        },
      },
    };
  });
  vi.stubGlobal("fetch", mock);
  return mock;
}

const posts = (mock: ReturnType<typeof vi.fn>) =>
  mock.mock.calls
    .filter((c) => c[1]?.method === "POST")
    .map((c) => [c[0], JSON.parse(String(c[1]?.body))] as const);

/** A paste event as a browser fires it; false back means the composer took it. */
function paste(text: string) {
  return fireEvent.paste(screen.getByLabelText("Question"), {
    clipboardData: { getData: () => text },
  });
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

const trace = Array.from(
  { length: PASTE_LINE_THRESHOLD + 5 },
  (_, i) => `main.go:${i + 1}`,
).join("\n");

describe("Ask, pasting", () => {
  it("stages a wall of lines as a chip and leaves the textarea alone", () => {
    queuedFetch([]);
    strict(<Ask />);

    expect(paste(trace + "\n")).toBe(false);

    expect(
      (screen.getByLabelText("Question") as HTMLTextAreaElement).value,
    ).toBe("");
    const chip = screen.getByRole("button", {
      name: `Pasted text · ${PASTE_LINE_THRESHOLD + 5} lines`,
    });
    expect(chip.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText(/main\.go:1/)).toBeNull();
  });

  it("lets a short paste through to the browser", () => {
    queuedFetch([]);
    strict(<Ask />);

    expect(paste("just a sentence")).toBe(true);

    expect(screen.queryByRole("button", { name: /Pasted text/ })).toBeNull();
  });

  it("takes a chip back on its ×", async () => {
    queuedFetch([]);
    strict(<Ask />);
    paste(trace);

    await userEvent
      .setup()
      .click(screen.getByRole("button", { name: "Remove pasted text" }));

    expect(screen.queryByRole("button", { name: /Pasted text/ })).toBeNull();
  });

  it("sends a paste-only question folded, and says which part was pasted", async () => {
    const mock = queuedFetch([
      [
        ev("thread", { thread_id: "1", message_id: 5 }),
        ev("done", { message_id: 5 }),
      ],
    ]);
    strict(<Ask />);
    paste(trace + "\n");

    await userEvent.setup().click(screen.getByRole("button", { name: "Ask" }));

    await waitFor(() => expect(posts(mock).length).toBe(1));
    expect(posts(mock)[0][1]).toEqual({
      question: trace,
      audience: "ba",
      language: "en",
      thread_id: "",
      pasted_texts: [{ text: trace, lines: PASTE_LINE_THRESHOLD + 5 }],
    });
    // The composer is clear for the next question, chips included.
    expect(
      screen.queryByRole("button", { name: "Remove pasted text" }),
    ).toBeNull();
    // The turn shows the chip, folded, and no prose above it: nothing was typed.
    expect(
      screen.getByRole("button", {
        name: `Pasted text · ${PASTE_LINE_THRESHOLD + 5} lines`,
      }),
    ).toBeTruthy();
    expect(screen.queryByText(/main\.go:1/)).toBeNull();
  });

  it("puts the typed words first and the paste after them", async () => {
    const mock = queuedFetch([
      [
        ev("thread", { thread_id: "1", message_id: 5 }),
        ev("done", { message_id: 5 }),
      ],
    ]);
    strict(<Ask />);
    const user = userEvent.setup();
    paste(trace);
    await user.type(screen.getByLabelText("Question"), "Why does this fail?");

    await user.click(screen.getByRole("button", { name: "Ask" }));

    await waitFor(() => expect(posts(mock).length).toBe(1));
    expect(posts(mock)[0][1].question).toBe("Why does this fail?\n\n" + trace);
    expect(await screen.findByText("Why does this fail?")).toBeTruthy();
    expect(
      screen.getByRole("button", {
        name: `Pasted text · ${PASTE_LINE_THRESHOLD + 5} lines`,
      }),
    ).toBeTruthy();
  });

  it("refuses a paste that would take the question over the cap and keeps the draft", async () => {
    queuedFetch([]);
    strict(<Ask />);
    const user = userEvent.setup();
    await user.type(screen.getByLabelText("Question"), "Why?");
    paste(trace);

    // Two bytes a character: half the cap in umlauts is the whole cap in
    // bytes, and the question and the first chip are already on the scale.
    expect(paste("ä".repeat(MAX_QUESTION_BYTES / 2))).toBe(false);

    expect(screen.getByRole("alert").textContent).toContain("32 KB");
    expect(
      (screen.getByLabelText("Question") as HTMLTextAreaElement).value,
    ).toBe("Why?");
    expect(screen.getAllByRole("button", { name: /Pasted text/ }).length).toBe(
      1,
    );
    expect(globalThis.fetch).not.toHaveBeenCalled();

    // Typing clears the notice.
    await user.type(screen.getByLabelText("Question"), " Really.");
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

const stored = {
  id: 9,
  ordinal: 0,
  audience: "ba",
  language: "en",
  question: "Why does this fail?\n\n" + trace,
  pasted_texts: [{ text: trace, lines: PASTE_LINE_THRESHOLD + 5 }],
  answer: "Because.",
  error: "",
  citations: [],
  from_candidate_idx: -1,
  from_clarification_id: 0,
  created_at: "2026-09-16T10:00:00Z",
};

describe("Ask, a stored turn with a paste", () => {
  it("draws the typed words as prose and the paste as a chip", async () => {
    queuedFetch([], [stored]);
    strict(<Ask threadId="7" />);

    expect(await screen.findByText("Why does this fail?")).toBeTruthy();
    const chip = screen.getByRole("button", {
      name: `Pasted text · ${PASTE_LINE_THRESHOLD + 5} lines`,
    });
    expect(chip.getAttribute("aria-expanded")).toBe("false");
    expect(
      screen.queryByRole("button", { name: "Remove pasted text" }),
    ).toBeNull();

    await userEvent.setup().click(chip);
    expect(screen.getByText(trace, { collapseWhitespace: false }).tagName).toBe(
      "PRE",
    );
  });
});

describe("asMarkdown with a paste", () => {
  it("heads with the typed words and fences the paste", () => {
    const turn = {
      ...freshTurn("Why?\n\npanic: boom", "ba", "en", null, [
        { text: "panic: boom", lines: 1 },
      ]),
      text: "Because.",
    };
    expect(asMarkdown(turn)).toBe(
      "# Why?\n\n```\npanic: boom\n```\n\nBecause.\n",
    );
  });
});

describe("asMarkdown with citations", () => {
  const cite = (marker: number, path: string) => ({
    marker,
    repo: "peeq",
    branch: "master",
    path,
    start_line: 1,
    end_line: 9,
    sha: "0123abc",
  });

  it("carries no markers and lists each source once, unnumbered", () => {
    const turn = {
      ...freshTurn("Why?", "dev", "en"),
      text: "Because [1] of `a[1]` [2, 3]. Codes [200].",
      citations: [cite(1, "a.go"), cite(2, "b.go"), cite(3, "a.go")],
    } as Turn;
    expect(asMarkdown(turn)).toBe(
      "# Why?\n\nBecause of `a[1]`. Codes [200].\n\nSources:\n" +
        "- peeq · a.go:1-9 (master)\n- peeq · b.go:1-9 (master)\n",
    );
  });
});

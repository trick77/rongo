import { StrictMode } from "react";
import { ask, ev, pickLanguage, streamFrames } from "./__tests__/helpers";
import { describe, it, expect, vi, afterEach } from "vitest";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import Ask from "./Ask";

// The language list is a listbox, not a native select: the pill opens it and
// the row is clicked, as the reader does it.
afterEach(() => {
  vi.unstubAllGlobals();
  // The composer's language survives a reload now, so it survives a test too.
  localStorage.clear();
});

// Mounted under StrictMode, like every test in this file and like main.tsx
// mounts the real app: StrictMode runs each effect twice, and a component
// that only tolerates a single run passes here while coming back empty on a
// real reload.
// The pane is shut on an Analyst turn, and `ask` asks as an Analyst — that is
// the default the composer opens with. A test that wants the pane says so, by
// pressing the same chip the reader presses.
async function openSources(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole("button", { name: /Sources/ }));
  return screen.getByRole("complementary", { name: "Sources" });
}

describe("Ask", () => {
  it("greets in the answer language", async () => {
    // The select says Deutsch and the page still says "Ask about the code."
    render(<Ask />);
    expect(
      screen.getByRole("heading", { name: "Ask about the code." }),
    ).toBeTruthy();
    const user = userEvent.setup();
    await pickLanguage(user, "de");
    expect(
      screen.getByRole("heading", { name: "Frag den Code." }),
    ).toBeTruthy();
    expect(screen.queryByText(/Ask about the code/)).toBeNull();
    await pickLanguage(user, "en");
    expect(
      screen.getByRole("heading", { name: "Ask about the code." }),
    ).toBeTruthy();
  });

  // The composer sits next to the language select and is the place the answer
  // is asked for, so an English invitation under a German setting is the one
  // piece of chrome that reads as a bug rather than as a convention.
  it("invites the question in the answer language", async () => {
    render(<Ask />);
    const box = screen.getByLabelText("Question");
    expect(box.getAttribute("placeholder")).toBe("Ask about the code…");
    const user = userEvent.setup();
    await pickLanguage(user, "de");
    expect(box.getAttribute("placeholder")).toBe("Frag den Code …");
  });

  it("shows the answer as it arrives, not only at the end", async () => {
    streamFrames([
      ev("thread", { thread_id: "1", title: "x" }),
      ev("token", { text: "Shipping " }),
      ev("token", { text: "runs through a job [1]." }),
      ev("citations", [
        {
          marker: 1,
          repo: "peeq",
          branch: "master",
          path: "a.go",
          start_line: 1,
          end_line: 9,
        },
      ]),
      ev("done", { message_id: 1 }),
    ]);

    await ask("How does shipping work?");

    await screen.findByText(/Shipping runs through a job/);
  });

  // The model's title is written by a background goroutine with no way to
  // push, so before this event the header and the rail kept the placeholder
  // until the turn was over — and, if the title landed after that refresh,
  // until the next reload.
  it("refreshes the list the moment the title lands, not at the end of the turn", async () => {
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("title", { thread_id: "1", title: "Shipping, end to end" }),
      ev("token", { text: "Still writing…" }),
    ]);
    const onActivity = vi.fn();
    const user = userEvent.setup();
    render(<Ask onActivity={onActivity} />);
    await user.type(
      screen.getByLabelText("Question"),
      "How does shipping work?",
    );
    await user.click(screen.getByRole("button", { name: "Ask" }));

    await screen.findByText(/Still writing/);
    // Twice: the thread event, then the title — both before `done`.
    expect(onActivity.mock.calls.length).toBeGreaterThan(1);
  });

  it("shows the running step while nothing is finished", async () => {
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("status", { step: "gathering" }),
    ]);

    await ask("How?");

    await waitFor(() => {
      expect(screen.getByRole("status").textContent).toContain(
        "Reading the code",
      );
    });
  });

  it("draws what a step found under it once the detail arrives", async () => {
    // The detail lands on the latest step of its name: it is sent when the
    // step is done, and a comparison turn announces "searching" twice.
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("status", { step: "searching" }),
      ev("status", { step: "gathering" }),
      ev("detail", {
        step: "searching",
        detail: { hits: 20, per_repo: { orders: 12, payment: 8 } },
      }),
    ]);

    await ask("How?");

    await waitFor(() => {
      const status = screen.getByRole("status").textContent ?? "";
      expect(status).toContain("20 hits");
      expect(status).toContain("orders 12");
    });
  });

  it("lists the sources with their branch - without it a forge link leads nowhere", async () => {
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("token", { text: "So ist es [1]." }),
      ev("citations", [
        {
          marker: 1,
          repo: "peeq",
          branch: "release-2024.3",
          path: "backend/internal/playbackgrant/store.go",
          start_line: 3,
          end_line: 40,
        },
      ]),
      ev("done", {}),
    ]);

    const user = await ask("How?");

    // The chip under the answer counts them; the pane is where they are read.
    const chip = await screen.findByRole("button", { name: /Sources/ });
    expect(chip.textContent).toContain("1");
    const pane = await openSources(user);
    expect(pane.textContent).toContain("release-2024.3");
    expect(pane.textContent).toContain("store.go:3-40");
  });

  it("opens the cited file, at the cited commit, when a source is clicked", async () => {
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("token", { text: "So [1]." }),
      ev("citations", [
        {
          marker: 1,
          repo: "peeq",
          branch: "master",
          path: "internal/a.go",
          start_line: 2,
          end_line: 3,
          sha: "0123abcdef",
        },
      ]),
      ev("done", {}),
    ]);
    const user = await ask("How?");
    await screen.findByRole("button", { name: /Sources/ });

    // From here on fetch serves the file, not the stream.
    const fetchMock = vi.fn(async () => ({
      ok: true,
      status: 200,
      json: async () => ({
        repo: "peeq",
        branch: "master",
        path: "internal/a.go",
        sha: "0123abcdef",
        content: "a\nb\nc\n",
      }),
      text: async () => "",
    }));
    vi.stubGlobal("fetch", fetchMock);

    const pane = await openSources(user);
    // By name, not the first button in the pane — that one is the close ×.
    await user.click(within(pane).getByRole("button", { name: /a\.go/ }));

    const dialog = await screen.findByRole("dialog");
    expect(dialog.textContent).toContain("a.go");
    expect(sourceRequest(fetchMock)).toBe(
      "/api/source?repo=peeq&path=internal%2Fa.go&sha=0123abcdef",
    );
    await screen.findByText("b");
    expect(
      Array.from(dialog.querySelectorAll("[data-hit]")).map((h) =>
        h.getAttribute("data-line"),
      ),
    ).toEqual(["2", "3"]);

    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("shows an error as an error, not as an empty answer", async () => {
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("error", { message: "The turn failed." }),
    ]);

    await ask("How?");

    await waitFor(() => {
      expect(screen.getByRole("alert").textContent).toContain("failed");
    });
  });

  it("sends the chosen role along", async () => {
    streamFrames([ev("thread", { thread_id: "1" }), ev("done", {})]);
    const user = userEvent.setup();
    render(<Ask />);
    await user.click(screen.getByRole("button", { name: "Developer" }));
    await user.type(screen.getByLabelText("Question"), "How?");
    await user.click(screen.getByRole("button", { name: "Ask" }));

    await waitFor(() => {
      const body = JSON.parse(
        (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls[0][1].body,
      );
      expect(body.audience).toBe("dev");
    });
  });

  it("sends the chosen answer language along", async () => {
    streamFrames([ev("thread", { thread_id: "1" }), ev("done", {})]);
    const user = userEvent.setup();
    render(<Ask />);
    await pickLanguage(user, "de");
    await user.type(screen.getByLabelText("Question"), "Wie?");
    await user.click(screen.getByRole("button", { name: "Ask" }));

    await waitFor(() => {
      const body = JSON.parse(
        (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls[0][1].body,
      );
      expect(body.language).toBe("de");
    });
  });

  it("asks on Enter and keeps Shift+Enter for a new line", async () => {
    streamFrames([ev("thread", { thread_id: "1" }), ev("done", {})]);
    const user = userEvent.setup();
    render(<Ask />);
    await user.type(
      screen.getByLabelText("Question"),
      "First line{Shift>}{Enter}{/Shift}second",
    );
    expect(globalThis.fetch).not.toHaveBeenCalled();
    await user.type(screen.getByLabelText("Question"), "{Enter}");
    await waitFor(() => expect(globalThis.fetch).toHaveBeenCalledTimes(1));
    const body = JSON.parse(
      (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls[0][1].body,
    );
    expect(body.question).toBe("First line\nsecond");
  });

  it("appends the second question to the same thread", async () => {
    // The thread is a record: a follow-up continues it rather than starting a
    // second conversation about the same subject.
    streamFrames([ev("thread", { thread_id: "42" }), ev("done", {})]);
    const user = await ask("First question?");

    await waitFor(() => expect(globalThis.fetch).toHaveBeenCalledTimes(1));
    streamFrames([ev("thread", { thread_id: "42" }), ev("done", {})]);
    await user.type(screen.getByLabelText("Question"), "And then?");
    await user.click(screen.getByRole("button", { name: "Ask" }));

    await waitFor(() => {
      const body = JSON.parse(
        (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls[0][1].body,
      );
      expect(body.thread_id).toBe("42");
    });
  });
});

describe("Ask, the Sources pane", () => {
  // One citation is all any of these need: what is under test is whether the
  // pane is on screen, never what it holds.
  const cited = [
    {
      marker: 1,
      repo: "peeq",
      branch: "master",
      path: "internal/a.go",
      start_line: 2,
      end_line: 3,
      sha: "0123abcdef",
    },
  ];
  const answered = () => [
    ev("thread", { thread_id: "1" }),
    ev("token", { text: "So [1]." }),
    ev("citations", cited),
    ev("done", {}),
  ];

  const pane = () => screen.queryByRole("complementary", { name: "Sources" });
  const chip = () => screen.queryByRole("button", { name: /Sources/ });

  it("stays shut on an Analyst answer, and the chip says how many there are", async () => {
    streamFrames(answered());
    await ask("How?");
    await screen.findByRole("button", { name: /Sources/ });

    // The Analyst was given an explanation with no paths in it on purpose;
    // the file list is not what that reader came for.
    expect(pane()).toBeNull();
    expect(chip()!.textContent).toContain("1");
    expect(chip()!.getAttribute("aria-expanded")).toBe("false");
  });

  it("opens on a Developer answer, unasked", async () => {
    streamFrames(answered());
    const user = userEvent.setup();
    render(
      <StrictMode>
        <Ask />
      </StrictMode>,
    );
    await user.click(screen.getByRole("button", { name: "Developer" }));
    await user.type(screen.getByLabelText("Question"), "How?");
    await user.click(screen.getByRole("button", { name: "Ask" }));

    await screen.findByRole("button", { name: /Sources/ });
    expect(pane()).toBeTruthy();
    expect(chip()!.getAttribute("aria-expanded")).toBe("true");
  });

  it("closes on the × and comes back on the chip", async () => {
    streamFrames(answered());
    const user = await ask("How?");
    await screen.findByRole("button", { name: /Sources/ });

    await user.click(chip()!);
    expect(pane()).toBeTruthy();

    await user.click(within(pane()!).getByRole("button", { name: "Close" }));
    expect(pane()).toBeNull();

    await user.click(chip()!);
    expect(pane()).toBeTruthy();
  });

  it("every citing turn has a chip, and each points the pane at its own turn", async () => {
    streamFrames(answered());
    const user = await ask("How?");
    await screen.findByRole("button", { name: /Sources/ });

    const later = [
      {
        marker: 1,
        repo: "peeq",
        branch: "master",
        path: "internal/b.go",
        start_line: 5,
        end_line: 6,
        sha: "0123abcdef",
      },
    ];
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("token", { text: "And so [1]." }),
      ev("citations", later),
      ev("done", {}),
    ]);
    await user.type(screen.getByLabelText("Question"), "And then?");
    await user.click(screen.getByRole("button", { name: "Ask" }));
    await screen.findByText(/And so/);

    const chips = screen.getAllByRole("button", { name: /Sources/ });
    expect(chips).toHaveLength(2);

    // The older chip lists the older answer's file, not the newest turn's.
    await user.click(chips[0]);
    expect(pane()!.textContent).toContain("a.go");
    expect(pane()!.textContent).not.toContain("b.go");
    expect(chips[0].getAttribute("aria-expanded")).toBe("true");
    expect(chips[1].getAttribute("aria-expanded")).toBe("false");

    // The newer chip moves the pane rather than shutting it.
    await user.click(chips[1]);
    expect(pane()!.textContent).toContain("b.go");
    expect(chips[1].getAttribute("aria-expanded")).toBe("true");

    // The same chip again shuts it.
    await user.click(chips[1]);
    expect(pane()).toBeNull();
  });

  it("opens while a Developer answer is still being written, not after it", async () => {
    // Citations arrive after the last token. Deciding on the newest CITING
    // turn alone would leave the pane shut for the whole stream and snap it in
    // on the final frame, narrowing the column mid-sentence.
    const stream = pushableStream();
    const user = userEvent.setup();
    render(<Ask />);
    await user.click(screen.getByRole("button", { name: "Developer" }));
    await user.type(screen.getByLabelText("Question"), "How?");
    await user.click(screen.getByRole("button", { name: "Ask" }));

    await stream.push(ev("thread", { thread_id: "1" }));
    await stream.push(ev("token", { text: "Half an answer" }));
    await screen.findByText(/Half an answer/);

    // Open already, with nothing in it yet but the line saying what will be.
    expect(pane()).toBeTruthy();
    expect(pane()!.textContent).toContain("appear here");

    await stream.push(ev("citations", cited));
    await stream.push(ev("done", {}));
    await waitFor(() => expect(pane()!.textContent).toContain("a.go"));
  });

  it("the reader's choice outlives a follow-up", async () => {
    streamFrames(answered());
    const user = await ask("How?");
    await screen.findByRole("button", { name: /Sources/ });
    await user.click(chip()!);
    expect(pane()).toBeTruthy();

    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("token", { text: "And so [1]." }),
      ev("citations", cited),
      ev("done", {}),
    ]);
    await user.type(screen.getByLabelText("Question"), "And then?");
    await user.click(screen.getByRole("button", { name: "Ask" }));
    await screen.findByText(/And so/);

    // Still open, though the new turn is an Analyst turn too: once the reader
    // has said, the audience stops deciding.
    expect(pane()).toBeTruthy();
  });
});

/**
 * Routes by URL, because Ask now talks to two endpoints: it streams from
 * /api/ask and reads a stored thread from /api/threads/{id}. A stub that
 * answered both the same way would let a component that confuses them pass.
 */
/** The URL the source viewer asked for. By URL, never by position: the turn
 * and the thread go on fetching after the stub is in place (the feedback,
 * the rail after done), and under load one of those lands first. */
function sourceRequest(fetchMock: { mock: { calls: unknown[][] } }): string {
  return (
    fetchMock.mock.calls
      .map((c) => String(c[0]))
      .find((u) => u.startsWith("/api/source")) ?? ""
  );
}

function routedFetch(messages: unknown, frames: string[] = []) {
  const encoder = new TextEncoder();
  const mock = vi.fn(async (url: string, _opts?: RequestInit) => {
    if (String(url).startsWith("/api/threads/")) {
      return { ok: true, status: 200, json: async () => messages };
    }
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

const storedTurn = {
  id: 9,
  ordinal: 0,
  audience: "dev",
  question: "How does an Apple TV get at the file?",
  answer: "Through a grant [1].",
  error: "",
  citations: [
    {
      marker: 1,
      repo: "peeq",
      branch: "master",
      path: "backend/internal/playbackgrant/store.go",
      start_line: 3,
      end_line: 40,
    },
  ],
  created_at: "2026-08-17T10:00:00Z",
};

describe("Ask, a stored thread", () => {
  // Rendered the way main.tsx mounts the app. StrictMode runs every effect
  // twice, and the first version of the loader cancelled its own only request
  // in the cleanup between the two runs: the tests passed, the real app came
  // back from a reload with an empty thread.
  const strict = (ui: React.ReactNode) => render(<StrictMode>{ui}</StrictMode>);

  // Once a thread has a turn the composer no longer asks the first question:
  // what it takes now is the next turn of the same discussion, in the
  // thread's language, which the record decides.
  it("invites the next turn once the thread has one", async () => {
    routedFetch([storedTurn]);
    strict(<Ask threadId="7" />);
    await screen.findByText(/Through a grant/);
    expect(screen.getByLabelText("Question").getAttribute("placeholder")).toBe(
      "Continue the discussion…",
    );
  });

  it("invites the next turn in the thread's language", async () => {
    routedFetch([{ ...storedTurn, language: "de" }]);
    strict(<Ask threadId="7" />);
    await screen.findByText(/Through a grant/);
    expect(screen.getByLabelText("Question").getAttribute("placeholder")).toBe(
      "Diskussion weiterführen …",
    );
  });

  it("restores an old turn including its sources from the record", async () => {
    routedFetch([storedTurn]);
    strict(<Ask threadId="7" />);

    expect(await screen.findByText(/Through a grant/)).toBeTruthy();
    expect(
      screen.getByText(/How does an Apple TV get at the file/),
    ).toBeTruthy();
    // A Developer's turn: the pane is open with it, and lists the file.
    expect(
      screen.getByRole("button", { name: /Sources/ }).textContent,
    ).toContain("1");
    expect(
      screen.getByRole("complementary", { name: "Sources" }).textContent,
    ).toContain("store.go:3-40");
    // A turn written before timelines were stored has none, and draws none:
    // an empty frame under an old answer would be a claim about a turn nobody
    // watched.
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("lists a commit citation by sha, day and subject, and opens it in the commit view", async () => {
    const mock = routedFetch([
      {
        ...storedTurn,
        question: "What changed in the last 2 days?",
        answer: "Test sources are labelled now [1].",
        citations: [
          {
            marker: 1,
            repo: "rongo",
            branch: "master",
            path: "",
            start_line: 0,
            end_line: 0,
            sha: "7f2a492abcdef",
            kind: "commit",
            subject: "Test sources are labelled",
            committed_at: "2026-09-17T10:00:00Z",
          },
        ],
      },
    ]);
    strict(<Ask threadId="7" />);

    expect(
      await screen.findByText(/Test sources are labelled now/),
    ).toBeTruthy();
    const pane = screen.getByRole("complementary", { name: "Sources" });
    expect(pane.textContent).toContain("7f2a492 · 2026-09-17");
    expect(pane.textContent).toContain("Test sources are labelled");
    expect(pane.textContent).not.toContain(":0-0");

    // The row opens the commit, not a file: the request goes to /api/commit.
    await userEvent.click(
      within(pane).getByRole("button", { name: /Test sources are labelled/ }),
    );
    const dialog = await screen.findByRole("dialog", { name: /Commit 1/ });
    expect(dialog).toBeTruthy();
    const urls = mock.mock.calls.map((c) => String(c[0]));
    expect(
      urls.some(
        (u) => u.startsWith("/api/commit?") && u.includes("sha=7f2a492abcdef"),
      ),
    ).toBe(true);
    expect(urls.some((u) => u.startsWith("/api/source"))).toBe(false);
  });

  it("brings the timeline back with the turn, rolled up onto its closing row", async () => {
    // The trace is part of the record the reader saw. Losing it on the way out
    // of the thread made the thread say less about the turn than the turn did.
    routedFetch([
      {
        ...storedTurn,
        steps: {
          started_at: 1_700_000_000_000,
          ended_at: 1_700_000_003_400,
          steps: [
            { step: "understanding", at: 1_700_000_000_100 },
            { step: "writing", at: 1_700_000_001_900 },
          ],
        },
      },
    ]);
    strict(<Ask threadId="7" />);

    expect(await screen.findByText(/Through a grant/)).toBeTruthy();
    // Queried by class, not by role: a record announces nothing, so a stored
    // trace is deliberately not a live region.
    const trace = document.querySelector(".trace")!;
    expect(trace.getAttribute("role")).toBeNull();
    expect(trace.textContent).toContain("Understanding the question");
    // The turn's own span, not the gap between its first and last step.
    expect(trace.textContent).toContain("3.4s");
    // Finished when it mounts, so it comes back closed rather than expanded.
    expect(trace.querySelector(".trace-steps-open")).toBeNull();
  });

  it("copies a diagram as mermaid, not as the fence rongo writes it in", async () => {
    // The fence is rongo's own shape and draws nowhere else: pasted, the
    // reader used to get a block of JSON where the picture had been.
    const spec = JSON.stringify({
      type: "sequence",
      actors: [{ id: "ui", label: "Ask.tsx" }],
      steps: [
        { from: "ui", to: "ui", label: "render", kind: "call", src: [1] },
      ],
    });
    const written: string[] = [];
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: (t: string) => (written.push(t), Promise.resolve()) },
    });
    routedFetch([
      {
        ...storedTurn,
        answer: "Through a grant [1].\n\n```diagram\n" + spec + "\n```",
      },
    ]);
    strict(<Ask threadId="7" />);

    fireEvent.click(await screen.findByText("Copy as Markdown"));
    await screen.findByText("Copied");
    expect(written[0]).toContain("```mermaid");
    expect(written[0]).toContain("ui->>ui: render\n");
    expect(written[0]).not.toContain("```diagram");
    // No markers anywhere a paste carries them, for any reader; the sources
    // still travel under the answer, unnumbered.
    expect(written[0]).toContain("Through a grant.");
    expect(written[0]).not.toMatch(/\[\d+\]/);
    expect(written[0]).toContain(
      "- peeq · backend/internal/playbackgrant/store.go:3-40 (master)",
    );
  });

  it("copies the question as it was typed, from the question's own control", async () => {
    // The answer's footer copies the whole turn as Markdown. Quoting the
    // question elsewhere means selecting prose that folds at three lines, so
    // the question carries its own copy: the text, verbatim, nothing around it.
    const written: string[] = [];
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: (t: string) => (written.push(t), Promise.resolve()) },
    });
    routedFetch([storedTurn]);
    strict(<Ask threadId="7" />);

    fireEvent.click(
      await screen.findByRole("button", { name: "Copy the question" }),
    );
    await screen.findByRole("button", { name: "Question copied" });
    expect(written).toEqual([storedTurn.question]);
  });

  it("opens a source from a chip in an older turn, not only from the pane", async () => {
    // On a tablet the pane is not there and hover does not exist. The chip
    // is the way to the source, in every turn, from that turn's own list.
    const newer = {
      ...storedTurn,
      id: 10,
      ordinal: 1,
      question: "And the token?",
      answer: "From the header [1].",
      citations: [
        {
          ...storedTurn.citations[0],
          path: "backend/internal/httpapi/token.go",
        },
      ],
    };
    routedFetch([storedTurn, newer]);
    strict(<Ask threadId="7" />);
    await screen.findByText(/From the header/);

    const fetchMock = vi.fn(async () => ({
      ok: true,
      status: 200,
      json: async () => ({
        repo: "peeq",
        branch: "master",
        path: "backend/internal/playbackgrant/store.go",
        sha: "",
        content: "a\n",
      }),
      text: async () => "",
    }));
    vi.stubGlobal("fetch", fetchMock);

    const older = screen.getByText(/Through a grant/).closest("article")!;
    const user = userEvent.setup();
    await user.click(older.querySelector("sup button")!);

    const dialog = await screen.findByRole("dialog");
    expect(dialog.getAttribute("aria-label")).toContain(
      "playbackgrant/store.go",
    );
    expect(sourceRequest(fetchMock)).toContain("playbackgrant%2Fstore.go");
  });

  it("restores the role the question was answered in", async () => {
    routedFetch([storedTurn]);
    strict(<Ask threadId="7" />);
    // The eyebrow over the question, not the composer's toggle button.
    await screen.findByText(/Through a grant/);
    expect(
      screen.getAllByText("Developer").some((el) => el.tagName !== "BUTTON"),
    ).toBe(true);
  });

  // Messages() puts the subject inside the WHERE clause and returns an empty
  // list for a thread that is not yours or no longer exists — 200, not 403.
  // It is said on the page rather than swapped for the composer: the address
  // in the bar is one the reader followed, and answering it with "ask me
  // something" is a soft 404 that tells them their link worked.
  it("says a thread is gone instead of showing an empty one", async () => {
    routedFetch([]);
    strict(<Ask threadId="999" onThread={() => {}} />);
    expect(await screen.findByText(/no longer available/)).toBeTruthy();
    expect(screen.queryByRole("heading", { name: /New question/ })).toBeNull();
  });

  // An address of the right shape that names no thread at all: the SPA handler
  // cannot answer that one — no session, no database, and a 404 there would
  // tell anyone which addresses are real — so the API does, and this is where
  // it is read.
  it("says the same for an address the API answers 404", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({ ok: false, status: 404, json: async () => null })),
    );
    strict(<Ask threadId="AAAAAAAAAAAAAAAAAAAAAA" onThread={() => {}} />);
    expect(await screen.findByText(/no longer available/)).toBeTruthy();
  });

  // The composer under the panel is still live. A question typed there opens a
  // NEW thread: sent with the dead address it comes back 403, and the Retry on
  // that failure resends the same dead address for ever.
  it("asks into a new thread from a thread that is gone", async () => {
    const mock = routedFetch(
      [],
      [ev("thread", { thread_id: "42" }), ev("done", {})],
    );
    strict(<Ask threadId="999" onThread={() => {}} />);
    await screen.findByText(/no longer available/);

    await userEvent.type(
      screen.getByRole("textbox"),
      "How does shipping work?",
    );
    await userEvent.click(screen.getByRole("button", { name: "Ask" }));

    const post = mock.mock.calls.find((c) => String(c[0]) === "/api/ask");
    await waitFor(() => expect(post).toBeTruthy());
    expect(JSON.parse(String(post![1]?.body)).thread_id).toBe("");
  });

  // And the new thread is the one on screen: its id is adopted and the turn
  // is drawn. With the screen still standing in the dead thread, the thread
  // event was ignored and every token streamed into a turn nobody saw.
  it("shows the answer of the new thread asked from a thread that is gone", async () => {
    routedFetch(
      [],
      [
        ev("thread", {
          thread_id: "v76BBy2b1nMYOFl2Lnm9JQ",
          message_id: 7,
          language: "en",
        }),
        ev("token", { text: "Shipping is " }),
        ev("token", { text: "by boat." }),
        ev("done", {}),
      ],
    );
    const onThread = vi.fn();
    strict(<Ask threadId="999" onThread={onThread} />);
    await screen.findByText(/no longer available/);

    await userEvent.type(
      screen.getByRole("textbox"),
      "How does shipping work?",
    );
    await userEvent.click(screen.getByRole("button", { name: "Ask" }));

    await waitFor(() =>
      expect(onThread).toHaveBeenCalledWith("v76BBy2b1nMYOFl2Lnm9JQ"),
    );
    expect(await screen.findByText(/by boat/)).toBeTruthy();
    expect(screen.queryByText(/no longer available/)).toBeNull();
  });

  // Leaving for the unasked question has to take the panel with it, or it
  // stands over the welcome — and then over the next answer, because the
  // thread event makes the effect return before anything clears it.
  it("takes the panel away when the reader leaves for a new question", async () => {
    routedFetch([]);
    const { rerender } = render(<Ask threadId="999" onThread={() => {}} />);
    await screen.findByText(/no longer available/);

    rerender(<Ask threadId={null} onThread={() => {}} />);

    await waitFor(() =>
      expect(screen.queryByText(/no longer available/)).toBeNull(),
    );
  });

  it("does not reload its own running thread mid-stream", async () => {
    // The stream's thread event reports the id back upwards; if that round trip
    // re-triggered the loader, the half-written answer would be replaced by the
    // stored record, which does not have it yet.
    const mock = routedFetch(
      [storedTurn],
      [
        ev("thread", { thread_id: "42" }),
        ev("token", { text: "Shipping runs." }),
        ev("done", {}),
      ],
    );
    const user = userEvent.setup();
    const { rerender } = render(<Ask threadId={null} onThread={() => {}} />);
    await user.type(screen.getByLabelText("Question"), "How?");
    await user.click(screen.getByRole("button", { name: "Ask" }));
    await screen.findByText(/Shipping runs/);

    rerender(<Ask threadId="42" onThread={() => {}} />);
    // The verdict under the composer reads its own route; only the thread
    // itself would replace the half-written answer.
    await waitFor(() =>
      expect(
        mock.mock.calls.filter(
          (c) =>
            String(c[0]).startsWith("/api/threads/") &&
            !String(c[0]).endsWith("/feedback"),
        ).length,
      ).toBe(0),
    );
    expect(screen.getByText(/Shipping runs/)).toBeTruthy();
  });

  /**
   * Like routedFetch, but the thread load only resolves when the test releases
   * it. Every bug below lives in the window between sending that request and
   * its answer arriving, and a fake that resolves immediately closes exactly
   * that window.
   */
  function slowThreadFetch(
    messages: unknown,
    frames: string[] = [],
    status = 200,
  ) {
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    const encoder = new TextEncoder();
    const mock = vi.fn(async (url: string) => {
      if (String(url).startsWith("/api/threads/")) {
        await gate;
        return {
          ok: status >= 200 && status < 300,
          status,
          json: async () => messages,
        };
      }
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
    return { mock, release: () => release() };
  }

  it("does not put a deselected thread on screen after the fact", async () => {
    // Pick a thread, then «New question» before the answer is there. The
    // arriving answer belongs to a thread that is no longer open.
    const { release } = slowThreadFetch([storedTurn]);
    const { rerender } = render(<Ask threadId="7" onThread={() => {}} />);
    rerender(<Ask threadId={null} onThread={() => {}} />);
    // Released and then flushed: a plain waitFor can poll before the resolved
    // promise's continuation has run and pass on a component that is about to
    // render the wrong thread.
    release();
    await act(async () => {});
    expect(screen.queryByText(/Through a grant/)).toBeNull();
  });

  it("empties the column the moment another thread is picked", async () => {
    // The rail changes the title at once, and the load takes as long as it
    // takes. What used to stand in the column for that whole window was the
    // conversation just left, under the new thread's name — the stagger a
    // reader sees when switching threads.
    let hold: Promise<void> | null = null;
    let release!: () => void;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (String(url).startsWith("/api/threads/8")) {
          await hold;
          return {
            ok: true,
            status: 200,
            json: async () => [
              { ...storedTurn, id: 11, answer: "A different record [1]." },
            ],
          };
        }
        return { ok: true, status: 200, json: async () => [storedTurn] };
      }),
    );

    const { rerender } = render(<Ask threadId="7" onThread={() => {}} />);
    await screen.findByText(/Through a grant/);

    hold = new Promise<void>((r) => (release = r));
    rerender(<Ask threadId="8" onThread={() => {}} />);

    expect(screen.queryByText(/Through a grant/)).toBeNull();
    // A shape in its place, and not the welcome: nobody who has just opened a
    // thread is being invited to ask their first question.
    expect(screen.getByLabelText("Opening the thread")).toBeTruthy();
    expect(screen.queryByText("Ask about the code.")).toBeNull();

    release();
    await screen.findByText(/A different record/);
    expect(screen.queryByLabelText("Opening the thread")).toBeNull();
  });

  it("does not overwrite a running turn with the stored record", async () => {
    // A reload onto a remembered thread while the backend is slow: the question
    // is already sent when the record arrives. Without a guard the running turn
    // is dropped and the remaining tokens land in a finished, stored answer.
    const { release } = slowThreadFetch(
      [storedTurn],
      [
        ev("thread", { thread_id: "7" }),
        ev("token", { text: "The new answer." }),
        ev("done", {}),
      ],
    );
    const user = userEvent.setup();
    render(<Ask threadId="7" onThread={() => {}} />);
    await user.type(screen.getByLabelText("Question"), "And now?");
    await user.click(screen.getByRole("button", { name: "Ask" }));
    await screen.findByText(/The new answer/);

    // And the skeleton goes with the load that was retired: it would
    // otherwise sit above the turn being written for the rest of the session,
    // with the view refusing to follow the answer down.
    expect(screen.queryByLabelText("Opening the thread")).toBeNull();

    release();
    await act(async () => {});
    expect(screen.getByText(/The new answer/)).toBeTruthy();
    expect(screen.getByText("And now?")).toBeTruthy();
    expect(screen.queryByLabelText("Opening the thread")).toBeNull();
  });

  it("does not forget the thread when the server stumbles briefly", async () => {
    // 503 means «not right now», not «does not exist». Only a 200 with an empty
    // list means the thread is not yours or is gone.
    const { release } = slowThreadFetch(null, [], 503);
    const onThread = vi.fn();
    render(<Ask threadId="7" onThread={onThread} />);
    release();
    await act(async () => {});
    expect(onThread).not.toHaveBeenCalledWith(null);
  });

  it("does not keep showing the old thread after a failed switch", async () => {
    // Switch from thread 7 to 8 while the network drops. If thread 7 stays on
    // screen, the next question silently goes into thread 8.
    routedFetch([storedTurn]);
    const { rerender } = render(<Ask threadId="7" onThread={() => {}} />);
    await screen.findByText(/Through a grant/);

    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        throw new Error("offline");
      }),
    );
    rerender(<Ask threadId="8" onThread={() => {}} />);
    await waitFor(() =>
      expect(screen.queryByText(/Through a grant/)).toBeNull(),
    );
  });

  it("reports the thread upwards as soon as it exists, and when the turn is done", async () => {
    routedFetch(
      [],
      [
        ev("thread", { thread_id: "42" }),
        ev("token", { text: "So." }),
        ev("done", {}),
      ],
    );
    const onActivity = vi.fn();
    const user = userEvent.setup();
    render(<Ask threadId={null} onActivity={onActivity} />);
    await user.type(screen.getByLabelText("Question"), "How?");
    await user.click(screen.getByRole("button", { name: "Ask" }));

    // Twice: once so the placeholder title appears immediately, once at the end
    // so the model-written title replaces it.
    await waitFor(() => expect(onActivity).toHaveBeenCalledTimes(2));
  });
});

/**
 * Answers several POSTs in a row, one SSE stream per call, while routing
 * /api/threads/{id} to a fixed stored record. Choosing a candidate and
 * re-explaining both post a SECOND time in the same test, and the queue is
 * what tells the two calls apart.
 */
/**
 * Like queuedPostFetch, but the frames are chosen from the request body rather
 * than from the position in a queue. Use it where a test asks a turn and then
 * resumes it: the two POSTs are told apart by what they say, so nothing
 * depends on which other request the page happened to make in between.
 */
function postFetchByRequest(
  frames: (body: Record<string, unknown>) => string[],
  threadsJson: unknown = [],
) {
  const encoder = new TextEncoder();
  const mock = vi.fn(async (_url: string, opts?: RequestInit) => {
    if (opts?.method !== "POST") {
      return { ok: true, status: 200, json: async () => threadsJson };
    }
    const chosen = frames(JSON.parse(String(opts?.body ?? "{}")));
    return {
      ok: true,
      status: 200,
      body: {
        getReader() {
          let i = 0;
          return {
            async read() {
              if (i >= chosen.length) return { done: true, value: undefined };
              return { done: false, value: encoder.encode(chosen[i++]) };
            },
          };
        },
      },
    };
  });
  vi.stubGlobal("fetch", mock);
  return mock;
}

function queuedPostFetch(responses: string[][], threadsJson: unknown = []) {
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

describe("Ask, what a turn cost", () => {
  const usage = {
    calls: [
      {
        step: "understand",
        model: "mimo-v2.6-flash",
        prompt_tokens: 400,
        completion_tokens: 40,
      },
      {
        step: "embed",
        model: "text-embedding-3-small",
        prompt_tokens: 12,
        completion_tokens: 0,
      },
      {
        step: "answer",
        model: "mimo-v2.6-pro",
        prompt_tokens: 2000,
        completion_tokens: 500,
      },
    ],
    prompt_tokens: 2412,
    completion_tokens: 540,
    total_tokens: 2952,
  };

  /** Asks, then opens the shell's thread pane and drills into turn 1: the
   * one way into a turn's own ledger. */
  async function askAndOpenTurn() {
    const user = userEvent.setup();
    const { rerender } = render(
      <StrictMode>
        <Ask />
      </StrictMode>,
    );
    await user.type(screen.getByLabelText("Question"), "How?");
    await user.click(screen.getByRole("button", { name: "Ask" }));
    rerender(
      <StrictMode>
        <Ask threadStatsOpen />
      </StrictMode>,
    );
    const pane = await screen.findByRole("dialog", { name: "Token stats" });
    await user.click(
      await within(pane).findByRole("button", { name: "Turn 1" }),
    );
    return user;
  }

  it("draws no figure under a turn: the head carries the thread's", async () => {
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("token", { text: "The answer." }),
      ev("usage", { ...usage, cost_usd: 0.0081 }),
      ev("done", { message_id: 1 }),
    ]);
    await ask("How?");
    await screen.findByRole("button", { name: "Copy as Markdown" });
    expect(screen.queryByText(/tok$/)).toBeNull();
    expect(screen.queryByText(/\$0\.008/)).toBeNull();
  });

  it("opens a turn's per-call breakdown from the thread pane's per-turn row", async () => {
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("token", { text: "The answer." }),
      ev("citations", []),
      ev("usage", usage),
      ev("done", { message_id: 1 }),
    ]);

    await askAndOpenTurn();

    // The pane, on this turn: every call it made, the gates included, with
    // its deployment.
    const pane = await screen.findByRole("dialog", { name: "Token stats" });
    expect(pane.textContent).toContain("understand");
    expect(pane.textContent).toContain("mimo-v2.6-pro");
    expect(pane.textContent).toContain("embed");
    // And the counts, split by what was paid for.
    expect(pane.textContent).toContain("model calls");
    expect(pane.textContent).toContain("embedding calls");
  });

  it("shows what was cached, what each call took, and what filled the answer", async () => {
    // Given a turn whose endpoint reported the two details objects, and a
    // trace carrying the prompt split
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("token", { text: "The answer." }),
      // The detail attaches to the step of that name, so the step has to have
      // been announced — which is what the pipeline does.
      ev("status", { step: "writing" }),
      ev("detail", {
        step: "writing",
        detail: {
          prompt_tokens: 2000,
          completion_tokens: 500,
          cited: 3,
          sources: 4,
          cached_tokens: 1800,
          prompt_system: 700,
          prompt_sources: 1200,
          prompt_question: 100,
        },
      }),
      ev("usage", {
        ...usage,
        cost_usd: 0.004,
        cached_tokens: 1800,
        calls: [
          {
            step: "understand",
            model: "mimo-v2.6-flash",
            prompt_tokens: 400,
            completion_tokens: 40,
            ms: 900,
            cached_tokens: 0,
          },
          {
            step: "embed",
            model: "text-embedding-3-small",
            prompt_tokens: 12,
            completion_tokens: 0,
            ms: 120,
          },
          {
            step: "answer",
            model: "mimo-v2.6-pro",
            prompt_tokens: 2000,
            completion_tokens: 500,
            ms: 38600,
            cached_tokens: 1800,
            context_tokens: 1048576,
            cost_usd: 0.004,
          },
        ],
      }),
      ev("done", { message_id: 1 }),
    ]);

    // When
    await askAndOpenTurn();

    // Then the figures the old table had nowhere to put
    const pane = await screen.findByRole("dialog", { name: "Token stats" });
    expect(pane.textContent).toContain("1,800"); // cached
    expect(pane.textContent).toContain("38.6 s"); // the answer call's duration
    // The window is a number, never a bar: a 1M window against a 2k prompt
    // draws the same sliver on every turn there has ever been.
    expect(pane.textContent).toContain("2,000 of 1,048,576");
    expect(pane.textContent).toContain("system prompt");
    expect(pane.textContent).toContain("gathered sources");
  });

  it("the ⓘ opens one line and closes it again", async () => {
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("token", { text: "The answer." }),
      ev("usage", usage),
      ev("done", { message_id: 1 }),
    ]);
    const user = await askAndOpenTurn();

    const info = await screen.findByRole("button", {
      name: "What an embedding call means",
    });
    expect(screen.queryByText(/turned into a vector/)).toBeNull();

    await user.click(info);
    expect(screen.getByText(/turned into a vector/)).toBeTruthy();

    await user.click(info);
    expect(screen.queryByText(/turned into a vector/)).toBeNull();
  });

  it("a turn that never recorded the newer figures simply does not draw them", async () => {
    // Given a stored turn from before the columns existed: tokens, nothing else
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("token", { text: "The answer." }),
      ev("usage", usage),
      ev("done", { message_id: 1 }),
    ]);
    await askAndOpenTurn();

    // Then no empty scaffolding: no duration column, no cache column, and no
    // context section at all.
    const pane = await screen.findByRole("dialog", { name: "Token stats" });
    expect(pane.textContent).not.toContain("took");
    expect(pane.textContent).not.toContain("cached");
    expect(pane.textContent).not.toContain("What filled the answer call");
  });

  it("the shell's badge opens the pane on the thread, and closing it tells the shell", async () => {
    // Given a stored thread and the shell reporting that its badge was pressed
    const onClose = vi.fn();
    routedFetch([{ ...storedTurn, usage }]);
    render(
      <StrictMode>
        <Ask threadId="7" threadStatsOpen onCloseThreadStats={onClose} />
      </StrictMode>,
    );

    // Then the pane opens on the thread, not on a turn
    const pane = await screen.findByRole("dialog", { name: "Token stats" });
    expect(within(pane).getByRole("heading", { level: 2 }).textContent).toBe(
      "Thread",
    );

    // And closing it is reported up: the flag lives in the shell.
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Close token stats" }));
    expect(onClose).toHaveBeenCalled();
  });

  it("closes the pane when the thread underneath it changes", async () => {
    // Given the pane open on turn 1 of one thread
    const onClose = vi.fn();
    routedFetch([{ ...storedTurn, usage }]);
    const { rerender } = render(
      <Ask threadId="7" threadStatsOpen onCloseThreadStats={onClose} />,
    );
    const user = userEvent.setup();
    const pane = await screen.findByRole("dialog", { name: "Token stats" });
    await user.click(
      await within(pane).findByRole("button", { name: "Turn 1" }),
    );
    expect(within(pane).getByRole("heading", { level: 2 }).textContent).toBe(
      "Turn 1",
    );

    // When the reader moves to another thread - Back, or the rail - and
    // the shell has not yet let go of its flag
    rerender(<Ask threadId="8" threadStatsOpen onCloseThreadStats={onClose} />);

    // Then the shell is told to close it, and the pane meanwhile holds no
    // turn: the index it held means a different turn now.
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(
      within(screen.getByRole("dialog", { name: "Token stats" })).getByRole(
        "heading",
        { level: 2 },
      ).textContent,
    ).toBe("Thread");
  });

  it("lists a turn that asked back or failed in the thread pane - the gates were paid for", async () => {
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("usage", {
        ...usage,
        calls: usage.calls.slice(0, 2),
        total_tokens: 452,
      }),
      ev("error", { message: "The turn failed." }),
    ]);

    await askAndOpenTurn();

    const pane = screen.getByRole("dialog", { name: "Token stats" });
    expect(pane.textContent).toContain("452");
    // But no actions: there is no answer to re-explain or copy.
    expect(screen.queryByRole("button", { name: /Explain as/ })).toBeNull();
  });

  it("reports the thread's running total upwards, every turn summed", async () => {
    const onUsage = vi.fn();
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("token", { text: "The answer." }),
      ev("usage", { ...usage, cost_usd: 0.01 }),
      ev("done", { message_id: 1 }),
    ]);
    const user = userEvent.setup();
    render(
      <StrictMode>
        <Ask onUsage={onUsage} />
      </StrictMode>,
    );
    await user.type(screen.getByLabelText("Question"), "How?");
    await user.click(screen.getByRole("button", { name: "Ask" }));

    await waitFor(() =>
      expect(onUsage).toHaveBeenLastCalledWith({ tokens: 2952, cost: 0.01 }),
    );

    // A second turn adds to it.
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("token", { text: "More." }),
      ev("usage", { ...usage, cost_usd: 0.02 }),
      ev("done", { message_id: 2 }),
    ]);
    await user.type(screen.getByLabelText("Question"), "And then?");
    await user.click(screen.getByRole("button", { name: "Ask" }));
    await waitFor(() =>
      expect(onUsage).toHaveBeenLastCalledWith({ tokens: 5904, cost: 0.03 }),
    );
  });

  it("restores a stored turn's usage from the record", async () => {
    const onUsage = vi.fn();
    routedFetch([{ ...storedTurn, usage: { ...usage, cost_usd: 0.005 } }]);
    render(
      <StrictMode>
        <Ask threadId="7" onUsage={onUsage} />
      </StrictMode>,
    );

    await waitFor(() =>
      expect(onUsage).toHaveBeenLastCalledWith({ tokens: 2952, cost: 0.005 }),
    );
  });
});

describe("Ask, the clarification and re-explaining", () => {
  const strict = (ui: React.ReactNode) => render(<StrictMode>{ui}</StrictMode>);

  const loginCandidate = {
    idx: 0,
    title: "Through the login service",
    summary: "Sign-in runs through the central login service.",
    repo: "peeq",
    branch: "master",
  };
  const legacyCandidate = {
    idx: 1,
    title: "Through the legacy adapter",
    summary: "The old adapter signs users in straight against LDAP.",
    repo: "peeq-legacy",
    branch: "master",
  };

  it("renders the card on a clarification and ends the turn's trace in the waiting state", async () => {
    queuedPostFetch([
      [
        ev("thread", { thread_id: "1", message_id: 5 }),
        ev("status", { step: "understanding" }),
        ev("clarification", {
          message_id: 5,
          candidates: [loginCandidate, legacyCandidate],
        }),
        ev("done", { message_id: 5 }),
      ],
    ]);

    await ask("How is sign-in done?");

    expect(await screen.findByText("Which one do you mean?")).toBeTruthy();
    expect(screen.getByText("Through the login service")).toBeTruthy();
    expect(screen.getByText("Through the legacy adapter")).toBeTruthy();
    // The waiting node, not the check: a person is being waited on.
    expect(screen.getByRole("status").textContent).toContain(
      "Waiting for a choice",
    );
    expect(screen.getByRole("status").textContent).not.toContain("Done");
  });

  it("sends the choice when a candidate is picked and streams the answer into a new turn", async () => {
    const mock = queuedPostFetch([
      [
        ev("thread", { thread_id: "7", message_id: 5 }),
        ev("clarification", {
          message_id: 5,
          candidates: [loginCandidate, legacyCandidate],
        }),
        ev("done", { message_id: 5 }),
      ],
      [
        ev("thread", { thread_id: "7", message_id: 6 }),
        ev("token", { text: "Sign-in runs through the login service." }),
        ev("done", { message_id: 6 }),
      ],
    ]);

    const user = await ask("How is sign-in done?");
    await screen.findByText("Through the login service");

    await user.click(screen.getByText("Through the login service"));

    // The answer's prose is cut into segments for the streaming fade, so the
    // sentence spans several elements and only the paragraph holds it whole.
    await screen.findByText(
      (_, el) =>
        el?.tagName === "P" &&
        (el.textContent ?? "").includes(
          "Sign-in runs through the login service",
        ),
    );
    // The card itself is marked, not overwritten — it still shows both
    // candidates when reopened, the chosen one included.
    expect(
      await screen.findByText(/Chosen: Through the login service/),
    ).toBeTruthy();

    const postBodies = mock.mock.calls
      .filter((c) => c[1]?.method === "POST")
      .map((c) => JSON.parse(String(c[1]?.body)));
    expect(postBodies[1]).toMatchObject({
      thread_id: "7",
      clarification_message_id: 5,
      choice: 0,
    });
  });

  it("renders the narrowing panel, not a card, when the question was too broad", async () => {
    queuedPostFetch([
      [
        ev("thread", { thread_id: "1", message_id: 5 }),
        ev("clarification", {
          message_id: 5,
          too_broad: true,
          candidates: [
            { idx: 0, title: "", summary: "", repo: "peeq", branch: "master" },
            { idx: 1, title: "", summary: "", repo: "loom", branch: "main" },
            { idx: 2, title: "", summary: "", repo: "ledger", branch: "main" },
            { idx: 3, title: "", summary: "", repo: "gateway", branch: "main" },
            { idx: 4, title: "", summary: "", repo: "ingest", branch: "main" },
          ],
        }),
        ev("done", { message_id: 5 }),
      ],
    ]);

    await ask("How is retry done?");

    expect(
      await screen.findByText("That is too broad to ask about."),
    ).toBeTruthy();
    expect(screen.queryByText("Which one do you mean?")).toBeNull();
    expect(screen.getByRole("button", { name: /gateway/ })).toBeTruthy();
    expect(screen.getByRole("status").textContent).toContain(
      "Waiting for a choice",
    );
  });

  it("sends the picked repositories and streams the answer into a new turn", async () => {
    // Keyed on the request, not on call order: the answer belongs to the
    // resume, and a queue hands it to whichever call happens to come second.
    const mock = postFetchByRequest((body) =>
      body.clarification_message_id
        ? [
            ev("thread", { thread_id: "7", message_id: 6 }),
            ev("token", {
              text: "Both retry with capped exponential backoff.",
            }),
            ev("done", { message_id: 6 }),
          ]
        : [
            ev("thread", { thread_id: "7", message_id: 5 }),
            ev("clarification", {
              message_id: 5,
              too_broad: true,
              candidates: [
                {
                  idx: 0,
                  title: "",
                  summary: "",
                  repo: "peeq",
                  branch: "master",
                },
                {
                  idx: 1,
                  title: "",
                  summary: "",
                  repo: "loom",
                  branch: "main",
                },
                {
                  idx: 2,
                  title: "",
                  summary: "",
                  repo: "ledger",
                  branch: "main",
                },
              ],
            }),
            ev("done", { message_id: 5 }),
          ],
    );

    const user = await ask("How is retry done?");
    await screen.findByText("That is too broad to ask about.");
    // Waited for, not assumed: narrowing is refused while a turn is still
    // streaming, and clicking into that window loses the click in silence.
    await waitFor(() =>
      expect(screen.getByRole("status").textContent).toContain(
        "Waiting for a choice",
      ),
    );

    await user.click(screen.getByRole("button", { name: /peeq/ }));
    await user.click(screen.getByRole("button", { name: /ledger/ }));
    const askThese = screen.getByRole("button", { name: /^Ask these/ });
    expect(askThese.textContent).toContain("2");
    await user.click(askThese);

    // What this test is actually about, asserted first so a slow render never
    // reads as a request that was never sent.
    const posted = () => mock.mock.calls.filter((c) => c[1]?.method === "POST");
    await waitFor(() => expect(posted()).toHaveLength(2));
    const body = JSON.parse(String(posted()[1][1]?.body));
    expect(body).toMatchObject({
      thread_id: "7",
      clarification_message_id: 5,
      repos: ["peeq", "ledger"],
    });
    expect(body.choice).toBeUndefined();

    // And the answer lands in a turn of its own. The prose is cut into
    // segments for the streaming fade, so only the paragraph holds it whole.
    await screen.findByText(
      (_, el) =>
        el?.tagName === "P" &&
        (el.textContent ?? "").includes("capped exponential backoff"),
    );
    // The panel stays, collapsed to what it narrowed to — the answer only
    // reads correctly beside the repositories it came from.
    expect(
      await screen.findByRole("button", { name: /Narrowed to/ }),
    ).toBeTruthy();
  });

  it("sends nothing when an answered card is clicked again", async () => {
    // One card, one answer: a second choice would be a second answer to a
    // question already decided, and the backend refuses it with 409 anyway.
    const mock = queuedPostFetch([
      [
        ev("thread", { thread_id: "7", message_id: 5 }),
        ev("clarification", {
          message_id: 5,
          candidates: [loginCandidate, legacyCandidate],
        }),
        ev("done", { message_id: 5 }),
      ],
      [
        ev("thread", { thread_id: "7", message_id: 6 }),
        ev("token", { text: "Sign-in runs through the login service." }),
        ev("done", { message_id: 6 }),
      ],
    ]);

    const user = await ask("How is sign-in done?");
    await screen.findByText("Through the login service");
    await user.click(screen.getByText("Through the login service"));
    await screen.findByText(/Chosen: Through the login service/);

    // Reopened, the card is a record: neither candidate posts anything.
    await user.click(screen.getByRole("button", { name: /Chosen/ }));
    await user.click(screen.getByText("Through the legacy adapter"));
    await user.click(screen.getByText("Through the login service"));

    const posts = mock.mock.calls.filter((c) => c[1]?.method === "POST");
    expect(posts.length).toBe(2);
  });

  it("unlocks the card again when the resumed turn fails", async () => {
    // The choice is recorded by the answer, so a turn that never produced one
    // leaves the card open on the server. A card locked in the browser would
    // strand the reader with no way to retry.
    queuedPostFetch([
      [
        ev("thread", { thread_id: "7", message_id: 5 }),
        ev("clarification", {
          message_id: 5,
          candidates: [loginCandidate, legacyCandidate],
        }),
        ev("done", { message_id: 5 }),
      ],
      [
        ev("thread", { thread_id: "7", message_id: 6 }),
        ev("error", { message: "The turn failed." }),
      ],
    ]);

    const user = await ask("How is sign-in done?");
    await screen.findByText("Through the login service");
    await user.click(screen.getByText("Through the login service"));

    expect(await screen.findByText("Which one do you mean?")).toBeTruthy();
    expect(
      screen
        .getByText("Through the legacy adapter")
        .closest("button")
        ?.hasAttribute("disabled"),
    ).toBe(false);
  });

  it("unlocks the card again when the server refuses the choice", async () => {
    // The card may have been answered in another tab. The refusal must put the
    // card back the way it was, not leave it locked on a choice that never
    // happened.
    const encoder = new TextEncoder();
    const frames = [
      ev("thread", { thread_id: "7", message_id: 5 }),
      ev("clarification", {
        message_id: 5,
        candidates: [loginCandidate, legacyCandidate],
      }),
      ev("done", { message_id: 5 }),
    ];
    let posts = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (String(url).startsWith("/api/threads/"))
          return { ok: true, status: 200, json: async () => [] };
        if (posts++ > 0) return { ok: false, status: 409 };
        let i = 0;
        return {
          ok: true,
          status: 200,
          body: {
            getReader: () => ({
              async read() {
                if (i >= frames.length) return { done: true, value: undefined };
                return { done: false, value: encoder.encode(frames[i++]) };
              },
            }),
          },
        };
      }),
    );

    const user = await ask("How is sign-in done?");
    await screen.findByText("Through the login service");
    await user.click(screen.getByText("Through the login service"));

    expect(await screen.findByText("Which one do you mean?")).toBeTruthy();
    expect(
      screen
        .getByText("Through the login service")
        .closest("button")
        ?.hasAttribute("disabled"),
    ).toBe(false);
  });

  const clarifyingMessage = {
    id: 5,
    ordinal: 0,
    audience: "ba",
    question: "How is sign-in done?",
    answer: "",
    error: "",
    citations: [],
    clarification: { id: 50, candidates: [loginCandidate, legacyCandidate] },
    from_candidate_idx: -1,
    from_clarification_id: 0,
    created_at: "2026-08-17T10:00:00Z",
  };
  const resumedMessage = {
    id: 6,
    ordinal: 1,
    audience: "ba",
    question: "How is sign-in done?",
    answer: "Sign-in runs through the login service.",
    error: "",
    citations: [],
    clarification: null,
    from_candidate_idx: 0,
    from_clarification_id: 50,
    created_at: "2026-08-17T10:01:00Z",
  };

  it("renders a stored card collapsed after a reload", async () => {
    // GET /api/threads/{id} carries the clarification; without this a reload
    // shows a turn that looks stuck forever.
    routedFetch([clarifyingMessage, resumedMessage]);
    strict(<Ask threadId="7" />);

    expect(
      await screen.findByText(/Chosen: Through the login service/),
    ).toBeTruthy();
    expect(screen.queryByText("Which one do you mean?")).toBeNull();
    // This fixture predates stored timelines, so there is none to draw.
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("brings a stored card's ochre waiting row back with the card", async () => {
    // The card survived a reload and the row that said "your move" did not, so
    // the record contradicted itself: a question still open, with nothing
    // saying anyone was being waited on.
    routedFetch([
      {
        ...clarifyingMessage,
        steps: {
          started_at: 1_700_000_000_000,
          ended_at: 1_700_000_002_000,
          steps: [{ step: "routing", at: 1_700_000_000_500 }],
        },
      },
    ]);
    strict(<Ask threadId="7" />);

    expect(await screen.findByText("Which one do you mean?")).toBeTruthy();
    const trace = document.querySelector(".trace")!;
    expect(trace.textContent).toContain("Waiting for a choice");
    expect(trace.querySelector(".node-ochre")).toBeTruthy();
  });

  it("marks the right card with two clarifications open, even when the OLDER one is resolved last", async () => {
    // c1 opens, c2 opens, then r1 resolves c1 — the OLDER one, resolved
    // SECOND. A heuristic that reads "the next message" would look at c2 for
    // c1's answer and never find it, leaving c1 stuck open forever, and would
    // never notice c2 was left open at all.
    const c1 = {
      id: 10,
      ordinal: 0,
      audience: "ba",
      question: "How is sign-in done?",
      answer: "",
      error: "",
      citations: [],
      clarification: { id: 100, candidates: [loginCandidate, legacyCandidate] },
      from_candidate_idx: -1,
      from_clarification_id: 0,
      created_at: "2026-08-17T10:00:00Z",
    };
    const c2 = {
      id: 11,
      ordinal: 1,
      audience: "ba",
      question: "How is the invoice created?",
      answer: "",
      error: "",
      citations: [],
      clarification: {
        id: 101,
        candidates: [
          {
            idx: 0,
            title: "Through the billing job",
            summary: "A batch job.",
            repo: "peeq",
            branch: "master",
          },
          {
            idx: 1,
            title: "Through checkout",
            summary: "Directly at checkout.",
            repo: "peeq",
            branch: "master",
          },
        ],
      },
      from_candidate_idx: -1,
      from_clarification_id: 0,
      created_at: "2026-08-17T10:01:00Z",
    };
    const r1 = {
      id: 12,
      ordinal: 2,
      audience: "ba",
      question: "How is sign-in done?",
      answer: "Sign-in runs through the login service.",
      error: "",
      citations: [],
      clarification: null,
      from_candidate_idx: 0,
      from_clarification_id: 100,
      created_at: "2026-08-17T10:02:00Z",
    };
    routedFetch([c1, c2, r1]);
    strict(<Ask threadId="7" />);

    // c1's card is collapsed and marked with the choice r1 recorded.
    expect(
      await screen.findByText(/Chosen: Through the login service/),
    ).toBeTruthy();
    // c2 was never resolved, so its card is still open, asking.
    expect(screen.getByText("Which one do you mean?")).toBeTruthy();
    expect(screen.getByText("Through the billing job")).toBeTruthy();
  });

  it("posts a re-explain to the reexplain route and never to /api/ask", async () => {
    // thread_id 7, the thread being read: a stream that named a different one
    // is a turn the reader walked away from, and its tokens deliberately stop
    // repainting the conversation in front of them.
    const mock = routedFetch(
      [storedTurn],
      [
        ev("thread", { thread_id: "7", message_id: 20 }),
        ev("token", { text: "An answer for the BA." }),
        ev("done", { message_id: 20 }),
      ],
    );
    strict(<Ask threadId="7" />);
    await screen.findByText(/Through a grant/);

    const user = userEvent.setup();
    // storedTurn is audience "dev", so the button offers the Analyst re-explain.
    await user.click(
      screen.getByRole("button", { name: "Explain as Analyst" }),
    );

    await screen.findByText(/An answer for the BA/);

    const postCalls = mock.mock.calls.filter((c) => c[1]?.method === "POST");
    expect(postCalls.length).toBe(1);
    expect(String(postCalls[0][0])).toBe("/api/messages/9/reexplain");
    expect(JSON.parse(String(postCalls[0][1]?.body))).toEqual({
      audience: "ba",
    });
    expect(
      mock.mock.calls.some((c) => String(c[0]).startsWith("/api/ask")),
    ).toBe(false);
  });
});

/**
 * A stream the test drives frame by frame: each read waits until the test
 * pushes the next one. The reader who scrolls away mid-answer only exists in
 * the gap between two frames, and a fake that hands over every frame at once
 * has no such gap.
 */
function pushableStream(messages: unknown = null) {
  const encoder = new TextEncoder();
  const queue: string[] = [];
  let wake: (() => void) | null = null;
  let ended = false;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      // A stored thread, when the test opens one before asking. Routed like
      // routedFetch: the two endpoints must not answer the same way.
      if (messages !== null && String(url).startsWith("/api/threads/")) {
        return { ok: true, status: 200, json: async () => messages };
      }
      // A second question opens a second stream, and it is live again: the
      // end of the previous answer does not end the one being asked for now.
      ended = false;
      return {
        ok: true,
        status: 200,
        body: {
          getReader() {
            return {
              async read() {
                while (queue.length === 0 && !ended)
                  await new Promise<void>((r) => (wake = r));
                const frame = queue.shift();
                if (frame === undefined)
                  return { done: true, value: undefined };
                return { done: false, value: encoder.encode(frame) };
              },
            };
          },
        },
      };
    }),
  );
  const bump = () => {
    const w = wake;
    wake = null;
    w?.();
  };
  return {
    async push(frame: string) {
      queue.push(frame);
      await act(async () => bump());
    },
    async end() {
      ended = true;
      await act(async () => bump());
    },
  };
}

/** The scrolling element, given the heights jsdom never lays out. */
function scroller(container: HTMLElement, height = 2000) {
  const el = container.querySelector(".overflow-auto") as HTMLElement;
  Object.defineProperty(el, "scrollHeight", {
    configurable: true,
    value: height,
  });
  Object.defineProperty(el, "clientHeight", { configurable: true, value: 500 });
  return el;
}

async function askInto(
  container: HTMLElement,
  role: "Analyst" | "Developer" = "Analyst",
) {
  const user = userEvent.setup();
  if (role !== "Analyst")
    await user.click(screen.getByRole("button", { name: role }));
  await user.type(screen.getByLabelText("Question"), "How?");
  await user.click(screen.getByRole("button", { name: "Ask" }));
  return container;
}

describe("Ask, the edges of the reading column", () => {
  it("fades the head against the column and the foot against the composer", async () => {
    const { container } = render(<Ask />);

    const head = container.querySelector(".bg-gradient-to-b") as HTMLElement;
    expect(head.getAttribute("aria-hidden")).toBe("true");
    expect(head.className).toContain("top-0");
    expect(head.className).toContain("pointer-events-none");
    // Inside the scroller, stuck to its top: laid over the scroller from
    // outside, the strip spanned the scrollbar gutter and dimmed the top of
    // the thumb. First in tree order, so it needs to out-rank the diagram
    // card's z-10 toolbar rather than tie with it. Sticky takes a row of
    // flow, and the negative margin gives it back at every height.
    // The scroller itself must NOT isolate: the full-screen diagram view is
    // rendered from inside a card in it, and a stacking context here would
    // trap that overlay under the composer.
    expect(head.className).toContain("sticky");
    expect(head.className).toContain("z-20");
    expect(head.className).toContain("h-5 shrink-0 -mb-5");
    expect(head.className).toContain("lg:h-8 lg:-mb-8");
    expect(head.className).toContain(
      "[@media(max-height:500px)]:h-3 [@media(max-height:500px)]:-mb-3",
    );
    const scroll = container.querySelector(".overflow-auto") as HTMLElement;
    expect(scroll.className).not.toContain("isolate");
    expect(scroll.firstElementChild).toBe(head);

    // The composer is the scroller's last child, stuck to its foot: the
    // scrollbar runs the column's full height, and at the end of the thread
    // the form sits in flow with the last line wholly above it. The foot's
    // strip belongs to the composer and sits immediately above it.
    const form = container.querySelector("form") as HTMLElement;
    expect(scroll.contains(form)).toBe(true);
    expect(form.className).toContain("sticky");
    expect(form.className).toContain("bottom-0");
    // On the unasked question nothing passes under the composer, and the
    // strip would dim the centred welcome right above it.
    expect(container.querySelector(".bg-gradient-to-t")).toBeNull();
    pushableStream();
    await askInto(container);
    const foot = container.querySelector(".bg-gradient-to-t") as HTMLElement;
    expect(foot.getAttribute("aria-hidden")).toBe("true");
    expect(foot.className).toContain("bottom-full");
    expect(foot.closest("form")).toBe(form);
  });
});

describe("Ask, following the answer", () => {
  it("scrolls the arriving answer into view", async () => {
    const stream = pushableStream();
    const { container } = render(<Ask />);
    await askInto(container);
    const view = scroller(container);

    await stream.push(ev("token", { text: "Shipping runs through a job." }));
    await screen.findByText(/Shipping runs/);

    expect(view.scrollTop).toBe(2000);
  });

  it("leaves the reader alone for the rest of the turn once they scrolled up", async () => {
    const stream = pushableStream();
    const { container } = render(<Ask />);
    await askInto(container);
    const view = scroller(container);

    await stream.push(ev("token", { text: "One. " }));
    // The reader scrolls back to read what has already arrived.
    view.scrollTop = 0;
    fireEvent.scroll(view);

    await stream.push(ev("token", { text: "Two. " }));
    await screen.findByText(/Two/);
    expect(view.scrollTop).toBe(0);

    // Back at the bottom by their own hand — still their view until the next
    // turn. Coming to rest near the foot is not a request to be moved again.
    view.scrollTop = 1500;
    fireEvent.scroll(view);
    await stream.push(ev("token", { text: "Three." }));
    await screen.findByText(/Three/);
    expect(view.scrollTop).toBe(1500);
  });

  it("stops following on the wheel, before any scroll event arrives", async () => {
    const stream = pushableStream();
    const { container } = render(<Ask />);
    await askInto(container);
    const view = scroller(container);

    await stream.push(ev("token", { text: "One. " }));
    // The wheel turns and the browser moves the view; the scroll event that
    // follows is delivered a beat later, and the next token must not undo it.
    fireEvent.wheel(view, { deltaY: -300 });
    view.scrollTop = 800;

    await stream.push(ev("token", { text: "Two. " }));
    await screen.findByText(/Two/);
    expect(view.scrollTop).toBe(800);
  });

  // Asking for more of what is already arriving is not leaving: a wheel down
  // at the foot moves nothing, and a horizontal wheel over a code block moves
  // the block, not the column.
  it("keeps following a wheel that asks for what comes next", async () => {
    const stream = pushableStream();
    const { container } = render(<Ask />);
    await askInto(container);
    const view = scroller(container);

    await stream.push(ev("token", { text: "One. " }));
    view.scrollTop = 0;
    fireEvent.wheel(view, { deltaY: 120 });
    fireEvent.wheel(view, { deltaX: -90, deltaY: 0 });

    await stream.push(ev("token", { text: "Two. " }));
    await screen.findByText(/Two/);
    expect(view.scrollTop).toBe(2000);
  });

  it("keeps following a finger that drags towards the foot", async () => {
    const stream = pushableStream();
    const { container } = render(<Ask />);
    await askInto(container);
    const view = scroller(container);

    await stream.push(ev("token", { text: "One. " }));
    view.scrollTop = 0;
    // The finger travels up the glass, which takes the column downwards.
    fireEvent.touchStart(view, { touches: [{ clientY: 500 }] });
    fireEvent.touchMove(view, { touches: [{ clientY: 380 }] });

    await stream.push(ev("token", { text: "Two. " }));
    await screen.findByText(/Two/);
    expect(view.scrollTop).toBe(2000);
  });

  it("stops following a finger that drags back up the thread", async () => {
    const stream = pushableStream();
    const { container } = render(<Ask />);
    await askInto(container);
    const view = scroller(container);

    await stream.push(ev("token", { text: "One. " }));
    fireEvent.touchStart(view, { touches: [{ clientY: 300 }] });
    fireEvent.touchMove(view, { touches: [{ clientY: 460 }] });
    view.scrollTop = 700;

    await stream.push(ev("token", { text: "Two. " }));
    await screen.findByText(/Two/);
    expect(view.scrollTop).toBe(700);
  });

  it("stops following when the reader takes hold of the text", async () => {
    const stream = pushableStream();
    const { container } = render(<Ask />);
    await askInto(container);
    const view = scroller(container);

    await stream.push(ev("token", { text: "One. " }));
    fireEvent.pointerDown(view);
    view.scrollTop = 600;

    await stream.push(ev("token", { text: "Two. " }));
    await screen.findByText(/Two/);
    expect(view.scrollTop).toBe(600);
  });

  // The composer sits inside the scrolling column now, so a click into it
  // would reach the column's handlers: drafting the next question while the
  // answer arrives is not leaving it.
  it("keeps following when the reader clicks into the composer", async () => {
    const stream = pushableStream();
    const { container } = render(<Ask />);
    await askInto(container);
    const view = scroller(container);

    await stream.push(ev("token", { text: "One. " }));
    view.scrollTop = 0;
    const box = container.querySelector("textarea") as HTMLTextAreaElement;
    fireEvent.pointerDown(box);
    fireEvent.touchStart(box, { touches: [{ clientY: 300 }] });
    fireEvent.touchMove(box, { touches: [{ clientY: 460 }] });

    await stream.push(ev("token", { text: "Two. " }));
    await screen.findByText(/Two/);
    expect(view.scrollTop).toBe(2000);
  });

  it("stops following when a source is opened from the Sources pane", async () => {
    const stream = pushableStream();
    const { container } = render(<Ask />);
    // Asked as a Developer, so the pane is open of its own accord: the chip
    // that would open it sits INSIDE the scrolling column, and pressing it
    // would stop the follow by itself — the test would pass without ever
    // touching the pane.
    await askInto(container, "Developer");
    const view = scroller(container);

    await stream.push(ev("token", { text: "One. " }));
    await stream.push(ev("citations", storedTurn.citations));
    // The pane sits outside the scrolling column, so its click never reaches
    // the column's own handlers.
    const pane = await screen.findByRole("complementary", { name: "Sources" });
    fireEvent.click(within(pane).getByRole("button", { name: /store\.go/ }));
    view.scrollTop = 400;

    await stream.push(ev("token", { text: "Two. " }));
    await screen.findByText(/Two/);
    expect(view.scrollTop).toBe(400);
  });

  it("follows again once the next question is asked", async () => {
    const stream = pushableStream();
    const { container } = render(<Ask />);
    await askInto(container);
    const view = scroller(container);

    await stream.push(ev("token", { text: "One. " }));
    view.scrollTop = 0;
    fireEvent.scroll(view);
    await stream.push(ev("done", {}));
    await stream.end();

    await askInto(container);
    await stream.push(ev("token", { text: "Shipping runs through a job." }));
    await screen.findByText(/Shipping runs/);
    expect(view.scrollTop).toBe(2000);
  });

  it("opens a stored thread at its top, never at the foot", async () => {
    routedFetch([storedTurn]);
    const { container, rerender } = render(
      <Ask threadId={null} onThread={() => {}} />,
    );
    const view = scroller(container);
    view.scrollTop = 1500;

    rerender(<Ask threadId="7" onThread={() => {}} />);
    await screen.findByText(/Through a grant/);

    // The record lands from a fetch outside act: findByText sees the commit,
    // the effect that scrolls to the top runs a scheduler task later.
    await waitFor(() => expect(view.scrollTop).toBe(0));
    // And stays there once every pending effect has run: never at the foot.
    await act(async () => {});
    expect(view.scrollTop).toBe(0);
  });

  it("follows the answer again once a question is asked in the opened thread", async () => {
    const stream = pushableStream([storedTurn]);
    const { container, rerender } = render(
      <Ask threadId={null} onThread={() => {}} />,
    );
    const view = scroller(container);
    view.scrollTop = 1500; // off the top, so reaching 0 is the opened thread's doing
    rerender(<Ask threadId="7" onThread={() => {}} />);
    await screen.findByText(/Through a grant/);
    await waitFor(() => expect(view.scrollTop).toBe(0)); // the scroll effect runs after the commit

    await askInto(container);
    await stream.push(ev("token", { text: "Shipping runs through a job." }));
    await screen.findByText(/Shipping runs/);

    expect(view.scrollTop).toBe(2000);
  });

  it("fades the text that streams in", async () => {
    const stream = pushableStream();
    const { container } = render(<Ask />);
    await askInto(container);

    await stream.push(ev("token", { text: "Shipping runs through a job." }));
    await screen.findByText(/Shipping runs/);
    expect(container.querySelectorAll(".stream-seg").length).toBeGreaterThan(0);
    await stream.end();
  });

  it("does not fade a stored thread: its answers were read long ago", async () => {
    // Opening a thread mounts every answer at once. A fade there would wash
    // the whole conversation in, as if it were arriving now.
    routedFetch([storedTurn]);
    const { container } = render(
      <StrictMode>
        <Ask threadId="7" />
      </StrictMode>,
    );
    await screen.findByText(/Through a grant/);
    expect(container.querySelector(".stream-seg")).toBeNull();
  });
});

describe("Ask, the answer language across a reload", () => {
  // The composer's default only: a turn keeps the language it was asked in.
  it("opens on the language last picked", async () => {
    const user = userEvent.setup();
    const { unmount } = render(<Ask />);
    await pickLanguage(user, "de");
    expect(localStorage.getItem("rongo.language")).toBe("de");

    unmount();
    render(<Ask />);
    expect(
      screen.getByRole("combobox", { name: "Answer language" }).textContent,
    ).toBe("Deutsch");
  });

  // A code the backend's allowlist does not carry would be rejected on the
  // next question, and the reader would never learn why.
  it("falls back to English on a stored code that is not on the allowlist", () => {
    localStorage.setItem("rongo.language", "kl");
    render(<Ask />);
    expect(
      screen.getByRole("combobox", { name: "Answer language" }).textContent,
    ).toBe("English");
  });

  // Safari's private mode throws on storage access. A forgotten preference is
  // a small annoyance; a blank page instead of the composer is not.
  it("still renders where storage throws", () => {
    const get = vi
      .spyOn(Storage.prototype, "getItem")
      .mockImplementation(() => {
        throw new Error("denied");
      });
    render(<Ask />);
    expect(
      screen.getByRole("combobox", { name: "Answer language" }).textContent,
    ).toBe("English");
    get.mockRestore();
  });
});

describe("Ask, the language a thread is answered in", () => {
  // The thread is answered in the language its first question was asked in,
  // so from the second question on there is no choice left to offer and the
  // control goes. What it used to say is said where it belongs: on the turn's
  // own pill, beside the answer written in that language.
  it("takes the language control away once the thread has one", async () => {
    streamFrames([ev("thread", { thread_id: "1" }), ev("done", {})]);
    const user = userEvent.setup();
    render(<Ask />);
    await pickLanguage(user, "de");
    await user.type(screen.getByLabelText("Question"), "Wie?");
    await user.click(screen.getByRole("button", { name: "Ask" }));

    await waitFor(() =>
      expect(screen.queryByLabelText("Answer language")).toBeNull(),
    );
    expect(screen.getByText("Deutsch")).toBeTruthy();
  });

  // A thread opened from the sidebar is answered in ITS language, whatever the
  // composer happens to remember from the last new thread.
  it("shows the opened thread's language, not the remembered one", async () => {
    localStorage.setItem("rongo.language", "en");
    routedFetch([{ ...storedTurn, language: "fr" }]);
    render(
      <StrictMode>
        <Ask threadId="7" />
      </StrictMode>,
    );

    await screen.findByText(/Through a grant/);
    expect(screen.queryByLabelText("Answer language")).toBeNull();
    expect(screen.getByText("Français")).toBeTruthy();
  });

  // The composer sends the thread's language even when storage remembers
  // another one: the request must match what the record will file the turn as.
  it("asks a follow-up in the thread's language", async () => {
    localStorage.setItem("rongo.language", "en");
    const mock = routedFetch(
      [{ ...storedTurn, language: "fr" }],
      [ev("thread", { thread_id: "7" }), ev("done", {})],
    );
    const user = userEvent.setup();
    render(
      <StrictMode>
        <Ask threadId="7" />
      </StrictMode>,
    );
    await screen.findByText(/Through a grant/);

    await user.type(screen.getByLabelText("Question"), "Et ensuite?");
    await user.click(screen.getByRole("button", { name: "Ask" }));

    await waitFor(() => {
      const post = mock.mock.calls.find((c) => c[0] === "/api/ask");
      expect(JSON.parse(String(post?.[1]?.body)).language).toBe("fr");
    });
  });
});

describe("Ask, a language the record decided", () => {
  // The composer can guess wrong: a question sent while the thread is still
  // loading carries the remembered language, and the server answers in the
  // thread's. The stream says which one it took, and the turn - with it the
  // pill it carries - follows the record rather than the guess.
  it("follows the language the stream reports", async () => {
    streamFrames([
      ev("thread", { thread_id: "3", message_id: 4, language: "fr" }),
      ev("done", { message_id: 4 }),
    ]);
    const user = userEvent.setup();
    render(<Ask />);
    await user.type(screen.getByLabelText("Question"), "How?");
    await user.click(screen.getByRole("button", { name: "Ask" }));

    await waitFor(() =>
      expect(screen.queryByLabelText("Answer language")).toBeNull(),
    );
    expect(screen.getByText("Français")).toBeTruthy();
  });

  // A first question that failed before the server wrote its row left a turn
  // on screen and nothing in the thread. Locking the composer to it would
  // strand the reader in a language they never got an answer in.
  it("stays switchable when the first turn never reached the record", async () => {
    streamFrames([ev("error", { message: "The turn failed." })]);
    const user = userEvent.setup();
    render(<Ask />);
    await user.type(screen.getByLabelText("Question"), "How?");
    await user.click(screen.getByRole("button", { name: "Ask" }));

    await screen.findByRole("alert");
    const pill = screen.getByRole("combobox", { name: "Answer language" });
    expect((pill as HTMLButtonElement).disabled).toBe(false);
    await pickLanguage(user, "de");
    expect(pill.textContent).toBe("Deutsch");
  });
});

describe("Ask, the streaming mark on an answer", () => {
  // The `streaming` class marks an answer still arriving and comes off with
  // the done event; nothing styles it, the text fade is Markdown's fade prop.
  // It once also drew a caret on the last block, and that is gone: no
  // `.caret` element, no ::after rule.
  // The connection stays open for the assertions: a stream that closes with
  // no `done` is a lost connection now, and the turn ends with an error rather
  // than sitting there mid-answer.
  it("marks the answer block as streaming while text arrives, with no caret element", async () => {
    const stream = pushableStream();
    const user = userEvent.setup();
    render(
      <StrictMode>
        <Ask />
      </StrictMode>,
    );
    await user.type(
      screen.getByLabelText("Question"),
      "How does indexing work?",
    );
    await user.click(screen.getByRole("button", { name: "Ask" }));
    await stream.push(ev("thread", { thread_id: "1", message_id: 2 }));
    await stream.push(ev("token", { text: "Indexing walks the repo." }));

    const para = await screen.findByText(
      (_, el) =>
        el?.tagName === "P" &&
        (el.textContent ?? "").includes("Indexing walks the repo"),
    );
    const block = document.querySelector(".ui-markdown.streaming");
    expect(block).toBeTruthy();
    expect(block?.lastElementChild).toBe(para);
    expect(block?.querySelector(".caret")).toBe(null);
  });

  it("drops the streaming mark once the answer is done", async () => {
    streamFrames([
      ev("thread", { thread_id: "1", message_id: 2 }),
      ev("token", { text: "Indexing walks the repo." }),
      ev("done", { message_id: 2 }),
    ]);
    await ask("How does indexing work?");

    await screen.findByText(
      (_, el) =>
        el?.tagName === "P" &&
        (el.textContent ?? "").includes("Indexing walks the repo"),
    );
    await waitFor(() =>
      expect(document.querySelector(".ui-markdown.streaming")).toBe(null),
    );
    expect(document.querySelector(".ui-markdown")).toBeTruthy();
  });
});

describe("Ask, the composer on a phone", () => {
  // A field rendering under 16px makes iOS Safari zoom the page in on focus
  // and never zoom back out: the whole app is then permanently wider than the
  // viewport. Both fields, not just the textarea — the language select is
  // text-xs by inheritance and is one tap away.
  it("gives both fields 16px on a touch screen", () => {
    render(<Ask />);
    const box = screen.getByLabelText("Question");
    // 16px at every width now, ../loom's composer text, so the touch screen
    // needs no variant of its own.
    expect(box.className).toContain("text-base/");
    // An inline fontSize would out-specify the variant and put the zoom back.
    // (The textarea does carry an inline height — that is the autosize.)
    expect((box as HTMLTextAreaElement).style.fontSize).toBe("");
    const lang = screen.getByRole("combobox", { name: "Answer language" });
    const word = lang.querySelector("span");
    expect(word?.className).toContain("pointer-coarse:text-base");
    expect((lang as HTMLButtonElement).style.fontSize).toBe("");
  });

  // On a touch screen the role pills and the language select go to 16px at
  // 38px; Ask at 14px and 40px stood out beside them. Its tap area still
  // reaches 44px through an invisible inset.
  it("sizes Ask like the pills beside it on a touch screen", () => {
    render(<Ask />);
    const ask = screen.getByRole("button", { name: "Ask" });
    expect(ask.className).toContain("pointer-coarse:text-base");
    expect(ask.className).toContain("pointer-coarse:py-1.75");
    expect(ask.className).toContain("pointer-coarse:before:-inset-y-0.75");
    const role = screen.getByRole("button", { name: "Analyst" });
    expect(role.className).toContain("pointer-coarse:text-base");
  });

  it("wraps the controls instead of crushing them", () => {
    const { container } = render(<Ask />);
    const row = container.querySelector("form .flex.flex-wrap");
    expect(row).toBeTruthy();
    expect(screen.getByRole("group", { name: "Role" }).parentElement).toBe(row);
  });

  // ml-auto used to sit on the hint itself, which is hidden below sm — so on a
  // phone the hint was display:none and the Ask button lost its push to the
  // right edge and sat against the language pill.
  it("keeps Ask on the right edge where the hint is not rendered", () => {
    render(<Ask />);
    const hint = screen.getByText("Shift+Enter for a new line");
    expect(hint.className).not.toContain("ml-auto");
    expect(hint.parentElement?.className).toContain("ml-auto");
    expect(
      hint.parentElement?.contains(screen.getByRole("button", { name: "Ask" })),
    ).toBe(true);
  });
});

/**
 * A turn that ends badly must not be a dead end: the error stays in the
 * record and a Retry beside it asks the same question again as a NEW turn.
 * A failed resume is the one exception — its card unlocks itself, and that
 * is the retry.
 */
describe("Ask, retrying a failed turn", () => {
  const strict = (ui: React.ReactNode) => render(<StrictMode>{ui}</StrictMode>);

  it("asks again as a new turn, leaving the failed one in the record", async () => {
    const mock = queuedPostFetch([
      [
        ev("thread", { thread_id: "1", message_id: 5 }),
        ev("error", { message: "The turn failed.", message_id: 5 }),
      ],
      [
        ev("thread", { thread_id: "1", message_id: 6 }),
        ev("token", { text: "The answer." }),
        ev("done", { message_id: 6 }),
      ],
    ]);

    const user = await ask("How?");
    const retry = await screen.findByRole("button", { name: "Retry" });
    await user.click(retry);

    await screen.findByText("The answer.");
    // One question, so one article and the question printed once.
    expect(screen.getAllByRole("article").length).toBe(1);
    // The failed attempt is still there: the thread is a record. It folds
    // rather than opening the turn with the attempt that broke.
    const show = await screen.findByRole("button", { name: "Show" });
    await user.click(show);
    expect(screen.getByRole("alert").textContent).toContain("The turn failed.");
    const posts = mock.mock.calls.filter((c) => c[0] === "/api/ask");
    expect(posts.length).toBe(2);
    // It asks the SAME question again rather than filing it a second time.
    expect(JSON.parse(String(posts[1][1]?.body))).toEqual({
      question: "How?",
      audience: "ba",
      language: "en",
      thread_id: "1",
      head_message_id: 5,
    });
  });

  it("asks again as the same question when the stream dropped after the record", async () => {
    // A proxy FIN after the thread event: no error, no done, so the id came
    // only with the thread event.
    const mock = queuedPostFetch([
      [
        ev("thread", { thread_id: "1", message_id: 5 }),
        ev("status", { step: "answering" }),
      ],
      [
        ev("thread", { thread_id: "1", message_id: 6 }),
        ev("token", { text: "The answer." }),
        ev("done", { message_id: 6 }),
      ],
    ]);

    const user = await ask("How?");
    await user.click(await screen.findByRole("button", { name: "Retry" }));

    await screen.findByText("The answer.");
    expect(screen.getAllByRole("article").length).toBe(1);
    const posts = mock.mock.calls.filter((c) => c[0] === "/api/ask");
    expect(JSON.parse(String(posts[1][1]?.body)).head_message_id).toBe(5);
  });

  it("holds the retry while another turn is streaming", async () => {
    const stream = pushableStream();
    const user = userEvent.setup();
    render(
      <StrictMode>
        <Ask />
      </StrictMode>,
    );
    await user.type(screen.getByLabelText("Question"), "How?");
    await user.click(screen.getByRole("button", { name: "Ask" }));
    await stream.push(ev("error", { message: "The turn failed." }));

    // The error has landed but the connection is still open: nothing may be
    // started on top of it.
    expect(
      (await screen.findByRole("button", { name: "Retry" })).hasAttribute(
        "disabled",
      ),
    ).toBe(true);
    await stream.end();
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Retry" }).hasAttribute("disabled"),
      ).toBe(false),
    );
  });

  it("ends a turn whose stream closes with neither done nor error", async () => {
    // A proxy FIN or a backend restart mid-answer closes the stream cleanly.
    // Without a terminal event the turn used to tick forever with no error
    // and no way out.
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("status", { step: "answering" }),
    ]);

    await ask("How?");

    await waitFor(() =>
      expect(screen.getByRole("alert").textContent).toContain(
        "The connection was lost.",
      ),
    );
    expect(screen.getByRole("button", { name: "Retry" })).toBeTruthy();
  });

  it("says what the server said when it refuses the question", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({
        ok: false,
        status: 400,
        text: async () => '{"error":"the question is too long"}',
      })),
    );

    await ask("How?");

    await waitFor(() =>
      expect(screen.getByRole("alert").textContent).toContain(
        "the question is too long",
      ),
    );
  });

  it("says the status, not a proxy's error page, when the backend is not there", async () => {
    // A restart behind the proxy: a 502 whose body is the proxy's HTML.
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({
        ok: false,
        status: 502,
        text: async () =>
          "<html><head><title>502 Bad Gateway</title></head></html>",
      })),
    );

    await ask("How?");

    await waitFor(() =>
      expect(screen.getByRole("alert").textContent).toContain(
        "The server answered with 502.",
      ),
    );
    expect(screen.getByRole("alert").textContent).not.toContain("<html>");
  });

  it("offers no retry on a turn that answered", async () => {
    streamFrames([
      ev("thread", { thread_id: "1" }),
      ev("token", { text: "The answer." }),
      ev("done", { message_id: 1 }),
    ]);

    await ask("How?");

    await screen.findByText("The answer.");
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("offers the retry on a failed turn restored from the record", async () => {
    const failed = {
      id: 9,
      ordinal: 0,
      audience: "dev",
      language: "en",
      question: "How does the grant work?",
      answer: "",
      error: "The turn failed.",
      citations: [],
      clarification: null,
      from_candidate_idx: -1,
      from_clarification_id: 0,
      created_at: "2026-08-17T10:00:00Z",
    };
    const mock = routedFetch(
      [failed],
      [
        ev("thread", { thread_id: "7", message_id: 10 }),
        ev("done", { message_id: 10 }),
      ],
    );
    strict(<Ask threadId="7" />);

    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Retry" }));

    await waitFor(() => {
      const post = mock.mock.calls.find((c) => c[0] === "/api/ask");
      expect(post).toBeTruthy();
      expect(JSON.parse(String(post?.[1]?.body))).toEqual({
        question: "How does the grant work?",
        audience: "dev",
        language: "en",
        thread_id: "7",
        head_message_id: 9,
      });
    });
  });

  it("leaves a failed resume to its card, live", async () => {
    queuedPostFetch([
      [
        ev("thread", { thread_id: "7", message_id: 5 }),
        ev("clarification", {
          message_id: 5,
          candidates: [
            {
              idx: 0,
              title: "Through the login service",
              summary: "A service.",
              repo: "peeq",
              branch: "master",
            },
            {
              idx: 1,
              title: "Through the legacy adapter",
              summary: "An adapter.",
              repo: "peeq",
              branch: "master",
            },
          ],
        }),
        ev("done", { message_id: 5 }),
      ],
      [
        ev("thread", { thread_id: "7", message_id: 6 }),
        ev("error", { message: "The turn failed." }),
      ],
    ]);

    const user = await ask("How is sign-in done?");
    await user.click(await screen.findByText("Through the login service"));

    await waitFor(() =>
      expect(screen.getByRole("alert").textContent).toContain(
        "The turn failed.",
      ),
    );
    // The card took the choice back; a Retry button beside the error would be
    // a second way to spend the same resume.
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
    expect(
      screen
        .getByText("Through the legacy adapter")
        .closest("button")
        ?.hasAttribute("disabled"),
    ).toBe(false);
  });

  it("leaves a failed resume to its card after a reload", async () => {
    const card = {
      id: 10,
      ordinal: 0,
      audience: "ba",
      language: "en",
      question: "How is sign-in done?",
      answer: "",
      error: "",
      citations: [],
      clarification: {
        id: 100,
        candidates: [
          {
            idx: 0,
            title: "Through the login service",
            summary: "A service.",
            repo: "peeq",
            branch: "master",
          },
          {
            idx: 1,
            title: "Through the legacy adapter",
            summary: "An adapter.",
            repo: "peeq",
            branch: "master",
          },
        ],
      },
      from_candidate_idx: -1,
      from_clarification_id: 0,
      created_at: "2026-08-17T10:00:00Z",
    };
    // The resume never linked its choice — the server records it only when the
    // answer lands — so the row is the same question, failed, right after a
    // card that is still open.
    const failedResume = {
      id: 11,
      ordinal: 1,
      audience: "ba",
      language: "en",
      question: "How is sign-in done?",
      answer: "",
      error: "The turn failed.",
      citations: [],
      clarification: null,
      from_candidate_idx: -1,
      // The choice is linked only when an answer lands, so a failed resume
      // carries none. The head link is written when the row is inserted,
      // which is what still puts it under the question it belongs to.
      from_clarification_id: 0,
      head_message_id: 10,
      created_at: "2026-08-17T10:01:00Z",
    };
    routedFetch([card, failedResume]);
    strict(<Ask threadId="7" />);

    await waitFor(() =>
      expect(screen.getByRole("alert").textContent).toContain(
        "The turn failed.",
      ),
    );
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
    expect(
      screen
        .getByText("Through the legacy adapter")
        .closest("button")
        ?.hasAttribute("disabled"),
    ).toBe(false);
  });

  it("retries a failed re-explain as a re-explain, never as a fresh question", async () => {
    // A re-explain answers from sources the earlier turn already gathered.
    // Retrying it as /api/ask would search again and answer from different
    // code than the reader was shown.
    const mock = queuedPostFetch(
      [
        [
          ev("thread", { thread_id: "7", message_id: 20 }),
          ev("error", { message: "The turn failed." }),
        ],
        [
          ev("thread", { thread_id: "7", message_id: 21 }),
          ev("token", { text: "An answer for the BA." }),
          ev("done", { message_id: 21 }),
        ],
      ],
      [storedTurn],
    );
    strict(<Ask threadId="7" />);
    await screen.findByText(/Through a grant/);

    const user = userEvent.setup();
    await user.click(
      screen.getByRole("button", { name: "Explain as Analyst" }),
    );
    await user.click(await screen.findByRole("button", { name: "Retry" }));

    await screen.findByText(/An answer for the BA/);
    const posts = mock.mock.calls.filter((c) =>
      String(c[0]).startsWith("/api/messages/"),
    );
    expect(posts.length).toBe(2);
    expect(String(posts[1][0])).toBe("/api/messages/9/reexplain");
    expect(JSON.parse(String(posts[1][1]?.body))).toEqual({ audience: "ba" });
    expect(mock.mock.calls.some((c) => String(c[0]) === "/api/ask")).toBe(
      false,
    );
  });

  it("leaves a second failed resume to the same card after a reload", async () => {
    // A card can be tried more than once: pick, fail, pick again, fail again.
    // Both failures sit under the one card that is still open, and reading
    // only the turn directly above would give the second one a button that
    // posts a fresh question and opens a second card beside the first.
    const card = {
      id: 10,
      ordinal: 0,
      audience: "ba",
      language: "en",
      question: "How is sign-in done?",
      answer: "",
      error: "",
      citations: [],
      clarification: {
        id: 100,
        candidates: [
          {
            idx: 0,
            title: "Through the login service",
            summary: "A service.",
            repo: "peeq",
            branch: "master",
          },
          {
            idx: 1,
            title: "Through the legacy adapter",
            summary: "An adapter.",
            repo: "peeq",
            branch: "master",
          },
        ],
      },
      from_candidate_idx: -1,
      from_clarification_id: 0,
      created_at: "2026-08-17T10:00:00Z",
    };
    const failedResume = (id: number, at: string) => ({
      id,
      ordinal: id - 9,
      audience: "ba",
      language: "en",
      question: "How is sign-in done?",
      answer: "",
      error: "The turn failed.",
      citations: [],
      clarification: null,
      from_candidate_idx: -1,
      from_clarification_id: 0,
      head_message_id: 10,
      created_at: at,
    });
    routedFetch([
      card,
      failedResume(11, "2026-08-17T10:01:00Z"),
      failedResume(12, "2026-08-17T10:02:00Z"),
    ]);
    strict(<Ask threadId="7" />);

    // Both failures are in the record and both are on the page — the newest
    // in full, the one the reader already moved past folded to a line.
    await waitFor(() => expect(screen.getAllByRole("alert").length).toBe(1));
    expect(screen.getAllByRole("button", { name: "Show" }).length).toBe(1);
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
    expect(
      screen
        .getByText("Through the legacy adapter")
        .closest("button")
        ?.hasAttribute("disabled"),
    ).toBe(false);
  });
});

describe("Ask, one question and its attempts", () => {
  afterEach(() => vi.restoreAllMocks());
  const strict = (ui: React.ReactNode) => render(<StrictMode>{ui}</StrictMode>);

  const question = "Wie unterscheidet sich das von reinem RAG?";

  // The record keeps one row per attempt and copies the question onto each,
  // because nothing in a thread is ever rewritten. head_message_id is what
  // says they are one turn, and the page reads it rather than reprinting the
  // copies as if the reader had typed them again.
  const card = {
    id: 10,
    ordinal: 0,
    audience: "ba",
    language: "de",
    question,
    answer: "",
    error: "",
    citations: [],
    clarification: {
      id: 100,
      candidates: [
        {
          idx: 0,
          title: "Codefragen mit Quellenangaben",
          summary: "A.",
          repo: "rongo",
          branch: "master",
        },
        {
          idx: 1,
          title: "Freitext",
          summary: "B.",
          repo: "rongo",
          branch: "master",
        },
      ],
    },
    from_candidate_idx: -1,
    from_clarification_id: 0,
    created_at: "2026-09-05T13:59:00Z",
  };
  const resumed = {
    id: 11,
    ordinal: 1,
    audience: "ba",
    language: "de",
    question,
    answer: "Reines RAG sucht Ausschnitte.",
    error: "",
    citations: [],
    clarification: null,
    from_candidate_idx: 0,
    from_clarification_id: 100,
    head_message_id: 10,
    created_at: "2026-09-05T14:00:00Z",
  };
  const reexplained = {
    id: 12,
    ordinal: 2,
    audience: "dev",
    language: "de",
    question,
    answer: "Der Unterschied sitzt im Indexpfad.",
    error: "",
    citations: [],
    clarification: null,
    from_candidate_idx: -1,
    from_clarification_id: 0,
    head_message_id: 10,
    created_at: "2026-09-05T14:02:00Z",
  };

  it("prints the question once, however many attempts it took", async () => {
    routedFetch([card, resumed, reexplained]);
    strict(<Ask threadId="7" />);

    await screen.findByText(/Reines RAG/);
    expect(screen.getAllByText(question).length).toBe(1);
    expect(screen.getAllByRole("article").length).toBe(1);
    // Turns count questions, not rows: three rows, one question, Turn 1.
    expect(screen.getByText("Turn 1")).toBeTruthy();
    expect(screen.queryByText("Turn 2")).toBeNull();
  });

  it("keeps every attempt on the page, each saying what it is", async () => {
    routedFetch([card, resumed, reexplained]);
    strict(<Ask threadId="7" />);

    // Nothing is dropped: the card, the answer and the same answer for the
    // other audience are all there, under the one question.
    await screen.findByText(/Reines RAG/);
    expect(screen.getByText(/Der Unterschied sitzt im Indexpfad/)).toBeTruthy();
    expect(screen.getByText("Clarification")).toBeTruthy();
    expect(screen.getByText("Answer · Analyst")).toBeTruthy();
    expect(screen.getByText("Re-explained · Developer")).toBeTruthy();
  });

  it("gives a turn answered on the first try no stage labels at all", async () => {
    routedFetch([storedTurn]);
    strict(<Ask threadId="7" />);

    await screen.findByText(/Through a grant/);
    expect(screen.getAllByRole("article").length).toBe(1);
    expect(screen.queryByText(/^Answer · /)).toBeNull();
  });

  it("re-explains into the turn the question was asked in", async () => {
    const mock = queuedPostFetch(
      [
        [
          ev("thread", { thread_id: "7", message_id: 21 }),
          ev("token", { text: "An answer for the BA." }),
          ev("done", { message_id: 21 }),
        ],
      ],
      [storedTurn],
    );
    strict(<Ask threadId="7" />);
    await screen.findByText(/Through a grant/);

    const user = userEvent.setup();
    await user.click(
      screen.getByRole("button", { name: "Explain as Analyst" }),
    );
    await screen.findByText(/An answer for the BA/);

    // Same question, so still one article and the question printed once.
    expect(screen.getAllByRole("article").length).toBe(1);
    expect(screen.getAllByText(storedTurn.question).length).toBe(1);
    expect(
      mock.mock.calls.some((c) => String(c[0]) === "/api/messages/9/reexplain"),
    ).toBe(true);
  });
});

describe("Ask, turns written before the head link existed", () => {
  afterEach(() => vi.restoreAllMocks());
  const strict = (ui: React.ReactNode) => render(<StrictMode>{ui}</StrictMode>);

  // A resume is linked to its card only when an answer lands, so a resume
  // that failed before the column existed left nothing behind and no backfill
  // can reach it. It keeps the old walk: an open card is still its retry, and
  // a button beside the error would be a second way to spend the resume.
  it("still leaves a legacy failed resume to its card", async () => {
    const card = {
      id: 10,
      ordinal: 0,
      audience: "ba",
      language: "en",
      question: "How is sign-in done?",
      answer: "",
      error: "",
      citations: [],
      clarification: {
        id: 100,
        candidates: [
          {
            idx: 0,
            title: "Through the login service",
            summary: "A service.",
            repo: "peeq",
            branch: "master",
          },
          {
            idx: 1,
            title: "Through the legacy adapter",
            summary: "An adapter.",
            repo: "peeq",
            branch: "master",
          },
        ],
      },
      from_candidate_idx: -1,
      from_clarification_id: 0,
      created_at: "2026-08-17T10:00:00Z",
    };
    // No head_message_id at all: the row predates the column.
    const legacyFailedResume = {
      id: 11,
      ordinal: 1,
      audience: "ba",
      language: "en",
      question: "How is sign-in done?",
      answer: "",
      error: "The turn failed.",
      citations: [],
      clarification: null,
      from_candidate_idx: -1,
      from_clarification_id: 0,
      created_at: "2026-08-17T10:01:00Z",
    };
    routedFetch([card, legacyFailedResume]);
    strict(<Ask threadId="7" />);

    await waitFor(() =>
      expect(screen.getByRole("alert").textContent).toContain(
        "The turn failed.",
      ),
    );
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("calls a re-explain back to the first audience a re-explain", async () => {
    // Developer answer, explained for the Analyst, explained back for the
    // Developer. The third block lands on the audience the turn started with
    // and is still a re-explain of the first answer.
    const rows = [
      {
        id: 9,
        ordinal: 0,
        audience: "dev",
        language: "en",
        question: "How does an Apple TV get at the file?",
        answer: "Through a grant.",
        error: "",
        citations: [],
        clarification: null,
        from_candidate_idx: -1,
        from_clarification_id: 0,
        created_at: "2026-08-17T10:00:00Z",
      },
      {
        id: 10,
        ordinal: 1,
        audience: "ba",
        language: "en",
        question: "How does an Apple TV get at the file?",
        answer: "In domain terms.",
        error: "",
        citations: [],
        clarification: null,
        from_candidate_idx: -1,
        from_clarification_id: 0,
        head_message_id: 9,
        created_at: "2026-08-17T10:01:00Z",
      },
      {
        id: 11,
        ordinal: 2,
        audience: "dev",
        language: "en",
        question: "How does an Apple TV get at the file?",
        answer: "And in types again.",
        error: "",
        citations: [],
        clarification: null,
        from_candidate_idx: -1,
        from_clarification_id: 0,
        head_message_id: 9,
        created_at: "2026-08-17T10:02:00Z",
      },
    ];
    routedFetch(rows);
    strict(<Ask threadId="7" />);

    await screen.findByText(/And in types again/);
    expect(screen.getAllByRole("article").length).toBe(1);
    expect(screen.getByText("Answer · Developer")).toBeTruthy();
    expect(screen.getAllByText("Re-explained · Developer").length).toBe(1);
    expect(screen.getByText("Re-explained · Analyst")).toBeTruthy();
  });
});

describe("the composer's own box", () => {
  const strict = (ui: React.ReactNode) => render(<StrictMode>{ui}</StrictMode>);

  // The regressions this keeps out: a width of the form's own put the
  // composer on another axis than the thread's text; and mx-auto without
  // w-full shrink-wraps the box to the width of its controls.
  it("spans the scroller and centres its box on the thread's axis", () => {
    const { container } = strict(<Ask />);

    const form = container.querySelector("form");
    expect(form?.className).toContain("w-full");
    expect(form?.className).not.toContain("max-w-");
    const box = screen.getByLabelText("Question").parentElement;
    expect(box?.className).toContain("mx-auto");
    expect(box?.className).toContain("w-full");
    expect(box?.className).toContain("max-w-[674px]");
  });

  // The regression this keeps out: Ask stays mounted under `hidden` while
  // another page is on screen, so the grow-with-the-question effect ran with
  // no layout box, measured zero and wrote it back. The composer stayed a
  // sliver of padding — placeholder cut through the middle, its own scrollbar
  // showing as a grey pill — until a keystroke re-ran the effect.
  it("keeps its height when it is measured with no layout box", async () => {
    const user = userEvent.setup();
    strict(<Ask />);

    const box = screen.getByLabelText("Question") as HTMLTextAreaElement;
    // jsdom lays nothing out, so scrollHeight is 0 — the hidden composer.
    expect(box.scrollHeight).toBe(0);
    expect(box.style.height).not.toBe("0px");

    // Given a box again, it goes back to following the question.
    Object.defineProperty(box, "scrollHeight", {
      configurable: true,
      value: 60,
    });
    await user.type(box, "How?");
    expect(box.style.height).toBe("60px");

    // And never past the few lines it is allowed to grow to.
    Object.defineProperty(box, "scrollHeight", {
      configurable: true,
      value: 900,
    });
    await user.type(box, "!");
    expect(box.style.height).toBe("200px");
  });

  // The new question carries no footer: it is the one place no answer has been
  // given yet, so there is nothing to caveat and no build to name. Under a
  // thread the line stays, where an answer is on screen to be doubted.
  it("says nothing under the composer on the new question", () => {
    strict(<Ask version="0.0.77" />);

    expect(screen.queryByText(/Rongo can make mistakes/)).toBeNull();
    expect(screen.queryByText(/You're talking to/)).toBeNull();
  });

  it("says which build answered, under a thread's composer", async () => {
    routedFetch([storedTurn]);
    strict(<Ask threadId="7" version="0.0.77" />);
    await screen.findByText(/Through a grant/);

    expect(
      screen.getByText(
        /Rongo can make mistakes\. Please double-check responses\. You're talking to Rongo v0\.0\.77\./,
      ),
    ).toBeTruthy();
  });

  // An unstamped binary, and the session App fabricates when /api/me cannot be
  // reached: the caveat still stands, the version does not.
  it.each(["", "dev"])("drops the version sentence for %o", async (version) => {
    routedFetch([storedTurn]);
    strict(<Ask threadId="7" version={version} />);
    await screen.findByText(/Through a grant/);

    expect(
      screen.getByText(
        "Rongo can make mistakes. Please double-check responses.",
      ),
    ).toBeTruthy();
    expect(screen.queryByText(/You're talking to/)).toBeNull();
  });

  // Role and language sit on one row and have to read as one control drawn
  // twice: the same pill box, the same type, the same touch-screen size.
  it("draws the language pill as the role toggle's twin", () => {
    const { container } = strict(<Ask />);

    const role = container.querySelector("fieldset");
    const language = screen.getByRole("combobox", { name: "Answer language" });
    const select = language.querySelector("span");
    for (const cls of [
      "rounded-full",
      "border",
      "border-border",
      "bg-bg",
      "p-0.5",
    ]) {
      expect(role?.className).toContain(cls);
      expect(language?.className).toContain(cls);
    }
    // No fixed height on the pill: both are sized by the text inside them, so
    // they agree at every breakpoint and on a touch screen.
    expect(language?.className).not.toContain("h-9");
    expect(language?.className).not.toContain("h-8");
    for (const cls of ["py-1", "font-medium", "pointer-coarse:text-base"]) {
      expect(role?.querySelector("button")?.className).toContain(cls);
      expect(select?.className).toContain(cls);
    }
    expect(role?.querySelector("button")?.className).toContain("text-xs");
    expect(language?.className).toContain("text-xs");
  });
});

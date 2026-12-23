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
// An Analyst's sources are shut, and `ask` asks as an Analyst — that is the
// default the composer opens with. jsdom has no layout, so there is no margin
// and the sources open as the list under the answer; the margin has its own
// tests in SourceNotes.test.tsx.
const sourcesButton = { name: /\d sources?\b/ };
async function openSources(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole("button", sourcesButton));
  return screen.getByRole("list", { name: "Sources" });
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

  it("says what each role's answer reads like, in the answer language", async () => {
    render(<Ask />);
    const user = userEvent.setup();
    const analyst = screen.getByRole("button", { name: "Analyst" });
    const developer = screen.getByRole("button", { name: "Developer" });
    expect(analyst.getAttribute("aria-pressed")).toBe("true");
    expect(analyst.textContent).toContain("in the words of the business");
    expect(developer.querySelector("code")?.textContent).toBe(
      "DunningScheduler.run()",
    );

    await user.click(developer);
    expect(developer.getAttribute("aria-pressed")).toBe("true");
    expect(analyst.getAttribute("aria-pressed")).toBe("false");

    await pickLanguage(user, "de");
    expect(screen.getByText("Für wen ist die Antwort?")).toBeTruthy();
    // The names stay: a running thread's composer calls them the same.
    expect(screen.getByRole("button", { name: "Developer" })).toBeTruthy();
  });

  it("says what it knows and leads to the projects", async () => {
    const open = vi.fn();
    const { rerender } = render(
      <Ask
        index={{ projects: ["billing", "ledger", "shop"], when: "3 min ago" }}
        onOpenProjects={open}
      />,
    );
    await userEvent.click(
      screen.getByRole("button", {
        name: "Rongo knows billing, ledger and shop. Last checked 3 min ago.",
      }),
    );
    expect(open).toHaveBeenCalledTimes(1);

    rerender(
      <Ask index={{ projects: ["a", "b", "c", "d", "e", "f"], when: "now" }} />,
    );
    expect(screen.getByText(/knows a, b, c and 3 more\./)).toBeTruthy();
    rerender(<Ask index={{ projects: ["a"], when: "now" }} />);
    expect(screen.getByText(/knows a\./)).toBeTruthy();
    rerender(<Ask index={{ projects: [], when: "never" }} />);
    expect(screen.queryByText(/Rongo knows/)).toBeNull();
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

    const chip = await screen.findByRole("button", sourcesButton);
    expect(chip.textContent).toBe("1 source in peeq");
    const row = within(await openSources(user)).getByRole("button");
    expect(row.title).toBe(
      "backend/internal/playbackgrant/store.go (release-2024.3)",
    );
    expect(row.textContent).toContain("store.go");
    expect(row.textContent).toContain("peeq, lines 3–40");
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
    await screen.findByRole("button", sourcesButton);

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

describe("Ask, the sources of an answer", () => {
  // One citation is all any of these need: what is under test is whether the
  // list is on screen, never what it holds.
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

  const pane = () => screen.queryByRole("list", { name: "Sources" });
  const chip = () => screen.queryByRole("button", sourcesButton);

  it("stay shut on an Analyst answer, and the row says how many there are", async () => {
    streamFrames(answered());
    await ask("How?");
    await screen.findByRole("button", sourcesButton);

    // The Analyst was given an explanation with no paths in it on purpose;
    // the file list is not what that reader came for.
    expect(pane()).toBeNull();
    expect(chip()!.textContent).toContain("1");
    expect(chip()!.getAttribute("aria-expanded")).toBe("false");
  });

  it("stay shut on a Developer answer without a margin, whose markers lead to them", async () => {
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

    await screen.findByRole("button", sourcesButton);
    expect(pane()).toBeNull();
    expect(document.querySelector('[data-marker="1"] button')).toBeTruthy();
  });

  it("open under their own answer, each on its own", async () => {
    streamFrames(answered());
    const user = await ask("How?");
    await screen.findByRole("button", sourcesButton);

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

    const chips = await screen.findAllByRole("button", sourcesButton);
    expect(chips).toHaveLength(2);

    await user.click(chips[0]);
    expect(pane()!.textContent).toContain("a.go");
    expect(pane()!.textContent).not.toContain("b.go");
    expect(chips[0].getAttribute("aria-expanded")).toBe("true");
    expect(chips[1].getAttribute("aria-expanded")).toBe("false");

    // The other answer's do not take its place.
    await user.click(chips[1]);
    expect(screen.getAllByRole("list", { name: "Sources" })).toHaveLength(2);

    // The same button again shuts its own.
    await user.click(chips[0]);
    expect(pane()!.textContent).toContain("b.go");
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

  it("restores an old turn including its sources from the record", async () => {
    routedFetch([storedTurn]);
    strict(<Ask threadId="7" />);

    expect(await screen.findByText(/Through a grant/)).toBeTruthy();
    expect(
      screen.getByText(/How does an Apple TV get at the file/),
    ).toBeTruthy();
    const list = await openSources(userEvent.setup());
    expect(list.textContent).toContain("store.go");
    // A turn written before timelines were stored has none, and draws none:
    // an empty frame under an old answer would be a claim about a turn nobody
    // watched.
    expect(screen.queryByRole("status")).toBeNull();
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
    expect(trace.textContent).toContain("Answered for a Developer in 3 s");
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

    fireEvent.click(
      await screen.findByRole("button", { name: "Copy as Markdown" }),
    );
    await screen.findByRole("button", { name: "Copied" });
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

  // A thread that is not yours or is gone comes back 200 with an empty list
  // (the App test covers that one). An address of the right shape that names
  // no thread at all: the SPA handler cannot answer that one — no session, no database, and a 404 there would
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
  function slowThreadFetch(messages: unknown, frames: string[] = []) {
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    const encoder = new TextEncoder();
    const mock = vi.fn(async (url: string) => {
      if (String(url).startsWith("/api/threads/")) {
        await gate;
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
    // Not answered: a person is being waited on.
    expect(screen.getByRole("status").textContent).toContain(
      "Waiting for a choice",
    );
    expect(screen.getByRole("status").textContent).not.toContain("Answered");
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

  it("brings a stored card back open and ochre, over a turn that only searched", async () => {
    // The record must not contradict itself: a question still open, under a
    // line claiming it was answered.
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

    const heading = await screen.findByText("Which one do you mean?");
    expect(heading.closest(".border-ochre")).toBeTruthy();
    expect(screen.getByLabelText("Question").getAttribute("placeholder")).toBe(
      "Or ask it more precisely…",
    );
    expect(screen.getByText("Searched for an Analyst in 2 s")).toBeTruthy();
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
});

/**
 * A stream the test drives frame by frame: each read waits until the test
 * pushes the next one. The reader who scrolls away mid-answer only exists in
 * the gap between two frames, and a fake that hands over every frame at once
 * has no such gap.
 */
function pushableStream() {
  const encoder = new TextEncoder();
  const queue: string[] = [];
  let wake: (() => void) | null = null;
  let ended = false;
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => {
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

async function askInto(container: HTMLElement) {
  const user = userEvent.setup();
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
    // On the unasked question the form is in flow: with the roles under it, it
    // can be taller than a phone. Nothing passes under it, so no strip either.
    expect(form.className).not.toContain("sticky");
    expect(container.querySelector(".bg-gradient-to-t")).toBeNull();
    pushableStream();
    await askInto(container);
    expect(form.className).toContain("sticky");
    expect(form.className).toContain("bottom-0");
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

  // By its address or on a reload the thread is there on the first render, and
  // the effects of that render run before the load has announced itself.
  it("opens a thread at its top when the page starts on it", async () => {
    let arrive = () => {};
    const gate = new Promise<void>((r) => (arrive = r));
    routedFetch([storedTurn]);
    const answer = globalThis.fetch;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (...args: Parameters<typeof fetch>) => {
        await gate;
        return answer(...args);
      }),
    );
    const { container } = render(<Ask threadId="7" onThread={() => {}} />);
    // Never the welcome, not even for a frame.
    expect(screen.queryByText("Ask about the code.")).toBeNull();
    const view = scroller(container);
    view.scrollTop = 700;

    await act(async () => arrive());
    await screen.findByText(/Through a grant/);
    await waitFor(() => expect(view.scrollTop).not.toBe(700));
    expect(view.scrollTop).toBe(0);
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
  // the done event.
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
  });

  // The record also holds a turn another window is still being answered in.
  it("does not call a stored turn answered while it has no answer", async () => {
    routedFetch([{ ...storedTurn, answer: "", citations: [] }]);
    render(<Ask threadId="7" />);
    await screen.findByRole("article");
    expect(screen.queryByText(/^Answered for/)).toBeNull();
  });

  it("is one line on a phone until the reader writes, then offers the role", async () => {
    routedFetch([storedTurn]);
    render(<Ask threadId="7" />);
    await screen.findByText(/Through a grant/);
    const user = userEvent.setup();
    const role = () => screen.getByRole("group", { name: "Role" });
    const box = screen.getByLabelText("Question");
    expect(role().className).toContain("max-sm:hidden");

    await user.click(box);
    expect(role().className).not.toContain("max-sm:hidden");
    // Picking a role must not cost the question its focus: that would fold
    // the row away under the finger.
    await user.click(screen.getByRole("button", { name: "Developer" }));
    expect(document.activeElement).toBe(box);

    // Nor may the keyboard lose the row on its way there.
    await user.tab();
    expect(role().contains(document.activeElement)).toBe(true);
    expect(role().className).not.toContain("max-sm:hidden");
    await act(async () => (document.activeElement as HTMLElement).blur());
    expect(role().className).toContain("max-sm:hidden");

    await user.type(box, "And then?");
    fireEvent.blur(box);
    expect(role().className).not.toContain("max-sm:hidden");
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
    expect(screen.getByRole("article", { name: "Turn 1" })).toBeTruthy();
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

describe("the composer's own box", () => {
  const strict = (ui: React.ReactNode) => render(<StrictMode>{ui}</StrictMode>);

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

  it("says which build answered, under a thread's composer", async () => {
    routedFetch([storedTurn]);
    strict(<Ask threadId="7" version="0.0.77" />);
    await screen.findByText(/Through a grant/);

    expect(screen.getByText(/Rongo can make mistakes\./).title).toBe(
      "Rongo v0.0.77",
    );
  });

  // An unstamped binary, and the session App fabricates when /api/me cannot be
  // reached: the caveat still stands, the version does not.
  it.each(["", "dev"])("names no version for %o", async (version) => {
    routedFetch([storedTurn]);
    strict(<Ask threadId="7" version={version} />);
    await screen.findByText(/Through a grant/);

    expect(
      screen.getByText(
        "Rongo can make mistakes. Check the sources before you rely on an answer.",
      ).title,
    ).toBe("");
  });
});

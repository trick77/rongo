import { StrictMode } from "react";
import { ev } from "./__tests__/helpers";
import { describe, it, expect, vi, afterEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import Ask from "./Ask";
import Trace from "./Trace";
import { storedTurn } from "./turns";

/**
 * A standing instruction given in chat: rongo never keeps it on its own. The
 * stream offers it, the turn draws an ochre card, Remember turns the card into
 * the chip, No drops it — and on a turn that was only the instruction asks
 * the words again as a question.
 */

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

/** One SSE body, the way the stream reads it. */
function sse(frames: string[]) {
  const encoder = new TextEncoder();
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
}

const offered = [
  ev("thread", { thread_id: "1", title: "x", message_id: 5 }),
  ev("status", { step: "understanding" }),
  ev("status", { step: "proposing" }),
  ev("memory_proposal", {
    text: "Never draw flowchart diagrams.",
    replaced: ["Always draw one."],
    alone: true,
  }),
  ev("token", {
    text: 'Soll ich mir "Never draw flowchart diagrams" merken? Entscheide auf der Karte unten.',
  }),
  ev("citations", []),
  ev("done", { message_id: 5, sourceless: true }),
];

/** A fetch that streams the offer for the first ask, then the answer of the
 * second, and answers the card's requests as the server would. */
function server(card: (method: string) => unknown) {
  const asked: Record<string, unknown>[] = [];
  const mock = vi.fn(async (url: string, init?: RequestInit) => {
    const u = String(url);
    if (u.startsWith("/api/threads/"))
      return { ok: true, status: 200, json: async () => [] };
    if (u === "/api/messages/5/memory") return card(init?.method ?? "GET");
    asked.push(JSON.parse(String(init?.body ?? "{}")));
    if (asked.length === 1) return sse(offered);
    return sse([
      ev("thread", { thread_id: "1", title: "x", message_id: 6 }),
      ev("token", { text: "Grossmeister, so geht das [1]." }),
      ev("citations", []),
      ev("done", { message_id: 6 }),
    ]);
  });
  vi.stubGlobal("fetch", mock);
  return { mock, asked };
}

async function askRule() {
  const user = userEvent.setup();
  render(
    <StrictMode>
      <Ask />
    </StrictMode>,
  );
  await user.type(
    screen.getByLabelText("Question"),
    "Zeig mir nie wieder Flowcharts.",
  );
  await user.click(screen.getByRole("button", { name: "Ask" }));
  return user;
}

describe("memory in the thread", () => {
  it("offers the rule on an ochre card and keeps nothing on its own", async () => {
    server(() => ({ ok: true, status: 204 }));
    await askRule();

    const remember = await screen.findByRole("button", { name: "Remember" });
    expect(screen.getByText("Remember this rule?")).toBeTruthy();
    expect(screen.getByText(/replaces "Always draw one\."/)).toBeTruthy();
    expect(remember.closest(".border-ochre")).toBeTruthy();
    expect(screen.queryByText("Remembered")).toBeNull();
    // The step is on the timeline by its label.
    expect(
      screen.getByText("Offering to remember the instruction"),
    ).toBeTruthy();
  });

  it("Remember keeps the rule and the chip with its undo takes the card's place", async () => {
    const { mock } = server((method) => ({
      ok: method === "POST",
      status: 200,
      json: async () => ({
        id: 7,
        text: "Never draw flowchart diagrams.",
        replaced: ["Always draw one."],
      }),
    }));
    const user = await askRule();

    await user.click(await screen.findByRole("button", { name: "Remember" }));

    expect(await screen.findByText("Remembered")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Undo" })).toBeTruthy();
    expect(screen.queryByText("Remember this rule?")).toBeNull();
    expect(mock).toHaveBeenCalledWith("/api/messages/5/memory", {
      method: "POST",
    });
  });

  it("a full memory says so on the card, which stays", async () => {
    server(() => ({
      ok: false,
      status: 409,
      text: async () =>
        JSON.stringify({ error: "Das Memory ist voll: 40 Anweisungen." }),
    }));
    const user = await askRule();

    await user.click(await screen.findByRole("button", { name: "Remember" }));

    expect((await screen.findByRole("alert")).textContent).toContain(
      "Das Memory ist voll",
    );
    expect(screen.getByRole("button", { name: "Remember" })).toBeTruthy();
  });

  it("No on a turn that was only the instruction asks it as a question", async () => {
    const { mock, asked } = server(() => ({ ok: true, status: 204 }));
    const user = await askRule();

    await user.click(await screen.findByRole("button", { name: "No" }));

    expect(await screen.findByText(/Grossmeister/)).toBeTruthy();
    expect(mock).toHaveBeenCalledWith("/api/messages/5/memory", {
      method: "DELETE",
    });
    expect(asked[1]).toMatchObject({
      question: "Zeig mir nie wieder Flowcharts.",
      head_message_id: 5,
      no_memory: true,
    });
    expect(screen.queryByText("Remember this rule?")).toBeNull();
    // The answer is the turn's answer, not a re-explain of the card.
    expect(screen.getByText(/^Answer ·/)).toBeTruthy();
    expect(screen.getByText("Instruction")).toBeTruthy();
    expect(screen.queryByText(/Re-explained/)).toBeNull();
  });

  it("decides once: clicks while the card is being decided do nothing", async () => {
    let release = () => {};
    const held = new Promise<void>((r) => (release = r));
    const { mock, asked } = server(async () => {
      await held;
      return { ok: true, status: 204 };
    });
    await askRule();

    const no = await screen.findByRole("button", { name: "No" });
    fireEvent.click(no);
    fireEvent.click(no);
    fireEvent.click(screen.getByRole("button", { name: "Remember" }));
    release();

    expect(await screen.findByText(/Grossmeister/)).toBeTruthy();
    expect(asked).toHaveLength(2);
    const card = mock.mock.calls.filter(
      ([url]) => String(url) === "/api/messages/5/memory",
    );
    expect(card).toHaveLength(1);
  });

  it("a decision that lands while the next question streams stays decided", async () => {
    let releaseCard = () => {};
    const cardHeld = new Promise<void>((r) => (releaseCard = r));
    let releaseStream = () => {};
    const streamHeld = new Promise<void>((r) => (releaseStream = r));
    let asks = 0;
    const encoder = new TextEncoder();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        const u = String(url);
        if (u.startsWith("/api/threads/"))
          return { ok: true, status: 200, json: async () => [] };
        if (u === "/api/messages/5/memory") {
          await cardHeld;
          return {
            ok: true,
            status: 200,
            json: async () => ({
              id: 7,
              text: "Never draw flowchart diagrams.",
            }),
          };
        }
        asks++;
        if (asks === 1) return sse(offered);
        const frames = [
          ev("thread", { thread_id: "1", title: "x", message_id: 6 }),
          ev("token", { text: "Weiter." }),
          ev("citations", []),
          ev("done", { message_id: 6 }),
        ];
        return {
          ok: true,
          status: 200,
          body: {
            getReader() {
              let i = 0;
              return {
                async read() {
                  if (i === 2) await streamHeld;
                  if (i >= frames.length)
                    return { done: true, value: undefined };
                  return { done: false, value: encoder.encode(frames[i++]) };
                },
              };
            },
          },
        };
      }),
    );
    const user = await askRule();

    fireEvent.click(await screen.findByRole("button", { name: "Remember" }));
    await user.type(screen.getByLabelText("Question"), "Und weiter?");
    await user.click(screen.getByRole("button", { name: "Ask" }));
    await screen.findByText(/Weiter/);
    releaseCard();
    await screen.findByText("Remembered");
    releaseStream();

    await screen.findByRole("button", { name: "Copy as Markdown" });
    await waitFor(() => expect(asks).toBe(2));
    expect(screen.getByText("Remembered")).toBeTruthy();
    expect(screen.queryByText("Remember this rule?")).toBeNull();
  });

  it("a stored turn brings its open card back on a reload", () => {
    const t = storedTurn({
      id: 5,
      ordinal: 0,
      audience: "ba",
      question: "Von jetzt an, sprich mich mit Grossmeister Jan an",
      answer: "Soll ich mir das merken?",
      error: "",
      citations: [],
      clarification: null,
      from_candidate_idx: -1,
      from_clarification_id: 0,
      memory_proposal: {
        text: "Address the reader as Grossmeister Jan.",
        alone: true,
      },
      instruction: true,
      sourceless: true,
    });
    expect(t.proposal).toEqual({
      text: "Address the reader as Grossmeister Jan.",
      scope: "",
      replaced: [],
      removed: [],
      alone: true,
      scopeDropped: "",
    });
    expect(t.instruction).toBe(true);
  });
});

describe("Trace, the remembering step", () => {
  const t0 = 1_000_000;

  it("says what was kept, what it replaced and what was forgotten", () => {
    const { container } = render(
      <StrictMode>
        <Trace
          steps={[
            {
              step: "remembering",
              at: t0,
              detail: {
                memory: "Never draw flowchart diagrams.",
                scope: "shop",
                replaced: ["Always draw one."],
                removed: ["Keep it short."],
              },
            },
          ]}
          state="done"
          startedAt={t0}
          endedAt={t0 + 100}
        />
      </StrictMode>,
    );
    const text = container.querySelector(".trace-detail")?.textContent ?? "";
    expect(text).toContain("Kept");
    expect(text).toContain("Never draw flowchart diagrams.");
    expect(text).toContain("for shop");
    expect(text).toContain("replaces");
    expect(text).toContain("forgot");
  });

  it("says what was offered, never that it was kept", () => {
    const { container } = render(
      <StrictMode>
        <Trace
          steps={[
            {
              step: "proposing",
              at: t0,
              detail: {
                memory: "Never draw flowchart diagrams.",
                scope: "shop",
                replaced: ["Always draw one."],
                removed: ["Keep it short."],
              },
            },
          ]}
          state="done"
          startedAt={t0}
          endedAt={t0 + 100}
        />
      </StrictMode>,
    );
    const text = container.querySelector(".trace-detail")?.textContent ?? "";
    expect(text).toContain("Offered");
    expect(text).toContain("for shop");
    expect(text).toContain("would replace");
    expect(text).toContain("would forget");
    expect(text).not.toContain("Kept");
  });
});

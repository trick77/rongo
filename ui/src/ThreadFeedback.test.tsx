import { describe, it, expect, vi, afterEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import ThreadFeedback from "./ThreadFeedback";
import { freshTurn, type Turn } from "./turns";

/**
 * The reader's verdict on a thread, among the buttons under the newest
 * answer: one per thread. A thumbs down asks in a row of its own what the
 * answer should have done instead, and is stored only once that is sent.
 */

function answered(id: number, headId: number | null = null): Turn {
  return {
    ...freshTurn("How?", "ba", "en", headId),
    text: "Like so.",
    done: true,
    messageId: id,
    recorded: true,
  };
}

type Call = { url: string; method: string; body?: unknown };

function server(stored: unknown) {
  const calls: Call[] = [];
  const mock = vi.fn(async (url: string, opts?: RequestInit) => {
    const method = opts?.method ?? "GET";
    const body = opts?.body ? JSON.parse(String(opts.body)) : undefined;
    calls.push({ url, method, body });
    if (method === "PUT") {
      const b = body as { verdict: number; expected: string };
      return {
        ok: true,
        status: 200,
        json: async () => ({
          verdict: b.verdict,
          expected: b.expected,
          upToMessageId: 2,
        }),
      };
    }
    if (method === "DELETE")
      return { ok: true, status: 204, json: async () => null };
    return { ok: true, status: 200, json: async () => stored };
  });
  vi.stubGlobal("fetch", mock);
  return calls;
}

function row(turns: Turn[], threadId = "t1") {
  return (
    <div className="flex flex-wrap">
      <ThreadFeedback threadId={threadId} turns={turns} />
    </div>
  );
}

const question = "What should the answer have done instead?";
const box = () => screen.getByLabelText(question) as HTMLTextAreaElement;
const send = () => screen.getByRole("button", { name: "Send feedback" });
const pressed = (name: string) =>
  screen.getByRole("button", { name }).getAttribute("aria-pressed");
const label = () =>
  screen.getByRole("button", { name: "Helpful" }).parentElement
    ?.firstElementChild?.textContent;

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("ThreadFeedback", () => {
  it("stores a thumbs up and clears it on a second click", async () => {
    const calls = server(null);
    const user = userEvent.setup();
    render(row([answered(2)]));

    const up = await screen.findByRole("button", { name: "Helpful" });
    await user.click(up);
    await waitFor(() => expect(up.getAttribute("aria-pressed")).toBe("true"));
    expect(calls).toContainEqual({
      url: "/api/threads/t1/feedback",
      method: "PUT",
      body: { verdict: 1, expected: "" },
    });

    await user.click(up);
    await waitFor(() => expect(up.getAttribute("aria-pressed")).toBe("false"));
    expect(calls.some((c) => c.method === "DELETE")).toBe(true);
  });

  it("opens the form on a thumbs down and sends nothing until it is sent", async () => {
    const calls = server(null);
    const user = userEvent.setup();
    render(row([answered(2)]));
    await waitFor(() => expect(calls).toHaveLength(1));

    await user.click(screen.getByRole("button", { name: "Not helpful" }));

    const text = await screen.findByLabelText(question);
    expect(document.activeElement).toBe(text);
    expect(screen.getByText("Required for negative feedback")).toBeTruthy();
    expect(text.getAttribute("placeholder")).toBe(
      "Describe the answer you expected…",
    );
    expect(text.getAttribute("maxlength")).toBe("2000");
    expect(text.className).toContain("pointer-coarse:text-base");
    expect(calls.map((c) => c.method)).toEqual(["GET"]);
    expect(pressed("Not helpful")).toBe("false");
    expect(label()).toBe("Helpful?");
  });

  it("keeps Send disabled for empty and whitespace-only text", async () => {
    server(null);
    const user = userEvent.setup();
    render(row([answered(2)]));
    await user.click(
      await screen.findByRole("button", { name: "Not helpful" }),
    );

    expect(send()).toHaveProperty("disabled", true);
    await user.type(box(), "   ");
    expect(send()).toHaveProperty("disabled", true);
    await user.type(box(), "x");
    expect(send()).toHaveProperty("disabled", false);
  });

  it("sends the trimmed text with a thumbs down, by button and by Ctrl+Enter", async () => {
    const calls = server(null);
    const user = userEvent.setup();
    render(row([answered(2)]));
    const down = await screen.findByRole("button", { name: "Not helpful" });

    await user.click(down);
    await user.type(box(), "  Name the file.  ");
    await user.click(send());
    await waitFor(() =>
      expect(calls.at(-1)).toEqual({
        url: "/api/threads/t1/feedback",
        method: "PUT",
        body: { verdict: -1, expected: "Name the file." },
      }),
    );
    expect(screen.queryByLabelText(question)).toBeNull();

    await user.click(screen.getByRole("button", { name: "Edit" }));
    await user.clear(box());
    await user.type(box(), " Show the code. {Control>}{Enter}{/Control}");
    await waitFor(() =>
      expect(calls.at(-1)?.body).toEqual({
        verdict: -1,
        expected: "Show the code.",
      }),
    );
    expect(screen.queryByLabelText(question)).toBeNull();
  });

  it("closes on Cancel and on Escape, sends nothing and leaves a thumbs up shown", async () => {
    const calls = server({ verdict: 1, expected: "", upToMessageId: 2 });
    const user = userEvent.setup();
    render(row([answered(2)]));
    await waitFor(() => expect(pressed("Helpful")).toBe("true"));
    const down = screen.getByRole("button", { name: "Not helpful" });

    await user.click(down);
    await user.type(box(), "Something");
    expect(pressed("Helpful")).toBe("true");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByLabelText(question)).toBeNull();

    await user.click(down);
    expect(box().value).toBe("");
    await user.keyboard("{Escape}");
    expect(screen.queryByLabelText(question)).toBeNull();

    await user.click(down);
    await user.click(down);
    expect(screen.queryByLabelText(question)).toBeNull();

    expect(calls.map((c) => c.method)).toEqual(["GET"]);
    expect(pressed("Helpful")).toBe("true");
    expect(label()).toBe("Helpful");
  });

  it("reads Not helpful with the reason once sent; Edit reopens it, Cancel keeps it", async () => {
    const calls = server(null);
    const user = userEvent.setup();
    render(row([answered(2)]));
    await user.click(
      await screen.findByRole("button", { name: "Not helpful" }),
    );
    await user.type(box(), "Name the file.");
    await user.click(send());

    expect(await screen.findByText("Your reason: Name the file.")).toBeTruthy();
    expect(label()).toBe("Not helpful");
    expect(pressed("Not helpful")).toBe("true");

    await user.click(screen.getByRole("button", { name: "Edit" }));
    expect(box().value).toBe("Name the file.");
    expect(document.activeElement).toBe(box());
    expect(box().selectionStart).toBe("Name the file.".length);
    await user.type(box(), " More.");
    await user.click(screen.getByRole("button", { name: "Cancel" }));

    expect(screen.getByText("Your reason: Name the file.")).toBeTruthy();
    expect(pressed("Not helpful")).toBe("true");
    expect(calls.filter((c) => c.method === "PUT")).toHaveLength(1);
  });

  it("reads back a stored thumbs down with its reason and names the first turn it does not cover", async () => {
    server({ verdict: -1, expected: "Name the file.", upToMessageId: 2 });
    render(row([answered(1), answered(2), answered(3)]));

    expect(await screen.findByText("rated before turn 3")).toBeTruthy();
    expect(pressed("Not helpful")).toBe("true");
    const line = screen.getByText("Your reason: Name the file.");
    expect(line.getAttribute("title")).toBe("Name the file.");
    expect(label()).toBe("Not helpful");
  });

  it("shows no reason line for a stored thumbs down without text", async () => {
    server({ verdict: -1, expected: "", upToMessageId: 2 });
    render(row([answered(2)]));

    await waitFor(() => expect(pressed("Not helpful")).toBe("true"));
    expect(screen.queryByText(/Your reason/)).toBeNull();
    expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
  });

  it("stores a thumbs up over a thumbs down with no text and drops the reason line", async () => {
    const calls = server({
      verdict: -1,
      expected: "Name the file.",
      upToMessageId: 2,
    });
    const user = userEvent.setup();
    render(row([answered(2)]));
    await screen.findByText("Your reason: Name the file.");

    await user.click(screen.getByRole("button", { name: "Helpful" }));

    expect(screen.queryByText(/Your reason/)).toBeNull();
    await waitFor(() =>
      expect(calls.at(-1)?.body).toEqual({ verdict: 1, expected: "" }),
    );
    expect(pressed("Helpful")).toBe("true");
  });

  it("clears a stored thumbs down on a click", async () => {
    const calls = server({
      verdict: -1,
      expected: "Name the file.",
      upToMessageId: 2,
    });
    const user = userEvent.setup();
    render(row([answered(2)]));
    await screen.findByText("Your reason: Name the file.");

    await user.click(screen.getByRole("button", { name: "Not helpful" }));

    expect(pressed("Not helpful")).toBe("false");
    expect(screen.queryByText(/Your reason/)).toBeNull();
    expect(screen.queryByLabelText(question)).toBeNull();
    await waitFor(() => expect(calls.at(-1)?.method).toBe("DELETE"));
  });

  it("counts a turn as covered when the verdict came after its answer, whatever was re-explained since", async () => {
    // Q1 (1), Q2 (2), then Q1 re-explained (3), then rated: the newest answer
    // is the re-explain, and Q2 was on screen when the reader judged.
    server({ verdict: 1, expected: "", upToMessageId: 3 });
    render(row([answered(1), answered(2), answered(3, 1)]));

    await waitFor(() => expect(pressed("Helpful")).toBe("true"));
    expect(screen.queryByText(/rated before/)).toBeNull();
  });

  it("closes the form once a newer answer is on screen", async () => {
    server(null);
    const user = userEvent.setup();
    const first = [answered(2)];
    const { rerender } = render(row(first));
    await user.click(
      await screen.findByRole("button", { name: "Not helpful" }),
    );
    expect(await screen.findByLabelText(question)).toBeTruthy();

    rerender(row([...first, answered(4)]));

    expect(screen.queryByLabelText(question)).toBeNull();
  });

  it("reopens the form with the text when the server refuses it, and a later send works", async () => {
    let refuse = true;
    const writes: unknown[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, opts?: RequestInit) => {
        const method = opts?.method ?? "GET";
        if (method === "GET")
          return { ok: true, status: 200, json: async () => null };
        const body = JSON.parse(String(opts?.body));
        writes.push(body);
        if (refuse) return { ok: false, status: 500, json: async () => null };
        return {
          ok: true,
          status: 200,
          json: async () => ({ ...body, upToMessageId: 2 }),
        };
      }),
    );
    const user = userEvent.setup();
    render(row([answered(2)]));
    await user.click(
      await screen.findByRole("button", { name: "Not helpful" }),
    );
    await user.type(box(), "Name the file.");
    await user.click(send());

    expect((await screen.findByRole("alert")).textContent).toBe(
      "Could not save your feedback. Try again.",
    );
    expect(box().value).toBe("Name the file.");
    await waitFor(() => expect(pressed("Not helpful")).toBe("false"));

    refuse = false;
    await user.click(send());

    expect(await screen.findByText("Your reason: Name the file.")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(writes).toHaveLength(2);
  });

  it("opens nothing for a refused thumbs down when a newer click was saved after it", async () => {
    const pending: ((ok: boolean) => void)[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, opts?: RequestInit) => {
        const method = opts?.method ?? "GET";
        if (method === "GET")
          return { ok: true, status: 200, json: async () => null };
        const body = JSON.parse(String(opts?.body));
        const ok = await new Promise<boolean>((r) => pending.push(r));
        return {
          ok,
          status: ok ? 200 : 500,
          json: async () => ({ ...body, upToMessageId: 2 }),
        };
      }),
    );
    const user = userEvent.setup();
    render(row([answered(2)]));
    await user.click(
      await screen.findByRole("button", { name: "Not helpful" }),
    );
    await user.type(box(), "Name the file.");
    await user.click(send());
    await waitFor(() => expect(pending).toHaveLength(1));
    await user.click(screen.getByRole("button", { name: "Helpful" }));

    pending[0](false);
    await waitFor(() => expect(pending).toHaveLength(2));
    pending[1](true);

    await waitFor(() => expect(pressed("Helpful")).toBe("true"));
    expect(screen.queryByLabelText(question)).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("never opens the form for a thumbs down whose save returns after the next answer", async () => {
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    let gets = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, opts?: RequestInit) => {
        if (opts?.method === "PUT") {
          await gate;
          return { ok: false, status: 500, json: async () => null };
        }
        gets++;
        return { ok: true, status: 200, json: async () => null };
      }),
    );
    const user = userEvent.setup();
    const first = [answered(2)];
    const { rerender } = render(row(first));
    await user.click(
      await screen.findByRole("button", { name: "Not helpful" }),
    );
    await user.type(box(), "Name the file.");
    await user.click(send());

    rerender(row([...first, answered(4)]));
    release();
    // The reload GET is what only the processed refusal produces.
    await waitFor(() => expect(gets).toBe(2));
    await waitFor(() => expect(pressed("Not helpful")).toBe("false"));

    expect(screen.queryByLabelText(question)).toBeNull();
  });

  it("keeps what the reader is typing when a save they reopened fails", async () => {
    let fail!: () => void;
    const gate = new Promise<void>((r) => (fail = r));
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, opts?: RequestInit) => {
        if (opts?.method === "PUT") {
          await gate;
          return { ok: false, status: 500, json: async () => null };
        }
        return { ok: true, status: 200, json: async () => null };
      }),
    );
    const user = userEvent.setup();
    render(row([answered(2)]));
    await user.click(
      await screen.findByRole("button", { name: "Not helpful" }),
    );
    await user.type(box(), "Name the file.");
    await user.click(send());
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.type(box(), " And the line.");

    fail();

    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(box().value).toBe("Name the file. And the line.");
  });

  it("does not move focus when a failed save reopens the form", async () => {
    let fail!: () => void;
    const gate = new Promise<void>((r) => (fail = r));
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, opts?: RequestInit) => {
        if (opts?.method === "PUT") {
          await gate;
          return { ok: false, status: 500, json: async () => null };
        }
        return { ok: true, status: 200, json: async () => null };
      }),
    );
    const user = userEvent.setup();
    render(
      <>
        {row([answered(2)])}
        <input aria-label="Elsewhere" />
      </>,
    );
    await user.click(
      await screen.findByRole("button", { name: "Not helpful" }),
    );
    await user.type(box(), "Name the file.");
    await user.click(send());
    const elsewhere = screen.getByLabelText("Elsewhere");
    await user.click(elsewhere);

    fail();

    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(box().value).toBe("Name the file.");
    expect(document.activeElement).toBe(elsewhere);
  });

  it("lets a newer click win over the read-back of a refused write", async () => {
    // Server holds a thumbs down; the thumbs up is refused, and while the
    // read-back is out the reader clears it again.
    let held = true;
    let answer!: () => void;
    const late = new Promise<void>((r) => (answer = r));
    let gets = 0;
    const stored = { verdict: -1, expected: "old", upToMessageId: 2 };
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, opts?: RequestInit) => {
        const method = opts?.method ?? "GET";
        if (method === "PUT")
          return { ok: false, status: 500, json: async () => null };
        if (method === "DELETE") {
          held = false;
          return { ok: true, status: 204, json: async () => null };
        }
        gets++;
        if (gets > 1) await late;
        return { ok: true, status: 200, json: async () => stored };
      }),
    );
    const user = userEvent.setup();
    render(row([answered(2)]));
    await screen.findByText("Your reason: old");
    const up = screen.getByRole("button", { name: "Helpful" });

    await user.click(up);
    await waitFor(() => expect(gets).toBe(2));
    await user.click(up);
    answer();

    await waitFor(() => expect(held).toBe(false));
    await waitFor(() => expect(label()).toBe("Helpful?"));
    expect(screen.queryByText(/Your reason/)).toBeNull();
  });

  it("shows the sent state when a refused thumbs down was stored after all", async () => {
    // The server stored it; only the reply was lost on the way back.
    let committed = false;
    let gets = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, opts?: RequestInit) => {
        const method = opts?.method ?? "GET";
        if (method === "PUT") {
          committed = true;
          return { ok: false, status: 502, json: async () => null };
        }
        gets++;
        return {
          ok: true,
          status: 200,
          json: async () =>
            committed
              ? { verdict: -1, expected: "Name the file.", upToMessageId: 2 }
              : null,
        };
      }),
    );
    const user = userEvent.setup();
    render(row([answered(2)]));
    await user.click(
      await screen.findByRole("button", { name: "Not helpful" }),
    );
    await user.type(box(), "Name the file.");
    await user.click(send());

    await waitFor(() => expect(gets).toBe(2));
    expect(await screen.findByText("Your reason: Name the file.")).toBeTruthy();
    expect(pressed("Not helpful")).toBe("true");
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByLabelText(question)).toBeNull();
  });

  it("treats a refused thumbs down as failed when its read-back fails too", async () => {
    let gets = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, opts?: RequestInit) => {
        const method = opts?.method ?? "GET";
        if (method === "PUT")
          return { ok: false, status: 500, json: async () => null };
        gets++;
        if (gets > 1) return { ok: false, status: 503, json: async () => null };
        return { ok: true, status: 200, json: async () => null };
      }),
    );
    const user = userEvent.setup();
    render(row([answered(2)]));
    await user.click(
      await screen.findByRole("button", { name: "Not helpful" }),
    );
    await user.type(box(), "Name the file.");
    await user.click(send());

    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(box().value).toBe("Name the file.");
    expect(gets).toBe(2);
  });

  it("keeps the form open on Escape while an input method composes", async () => {
    server(null);
    const user = userEvent.setup();
    render(row([answered(2)]));
    await user.click(
      await screen.findByRole("button", { name: "Not helpful" }),
    );
    await user.type(box(), "Name");

    fireEvent.keyDown(box(), { key: "Escape", isComposing: true });

    expect(box().value).toBe("Name");
  });

  it("shows every click at once and saves the reader's last choice, one write at a time", async () => {
    // A slow server: clicks made while a save is out must neither be lost nor
    // race it. They show at once; the write after it carries the last one.
    const releases: (() => void)[] = [];
    const writes: unknown[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, opts?: RequestInit) => {
        const method = opts?.method ?? "GET";
        if (method === "GET")
          return { ok: true, status: 200, json: async () => null };
        const body = opts?.body ? JSON.parse(String(opts.body)) : null;
        writes.push(method === "DELETE" ? "DELETE" : body);
        await new Promise<void>((r) => releases.push(r));
        return {
          ok: true,
          status: 200,
          json: async () => ({ ...body, upToMessageId: 2 }),
        };
      }),
    );
    const user = userEvent.setup();
    render(row([answered(2)]));
    const up = await screen.findByRole("button", { name: "Helpful" });
    const down = screen.getByRole("button", { name: "Not helpful" });

    await user.click(up);
    await user.click(down);
    await user.type(box(), "Name the file.");
    await user.click(send());
    await user.click(down);
    await user.click(up);

    // On screen at once, though only the first write has gone out.
    expect(up.getAttribute("aria-pressed")).toBe("true");
    expect(writes).toEqual([{ verdict: 1, expected: "" }]);

    releases[0]();
    await waitFor(() => expect(writes).toHaveLength(2));
    releases[1]();

    expect(writes[1]).toEqual({ verdict: 1, expected: "" });
    await waitFor(() => expect(up.getAttribute("aria-pressed")).toBe("true"));
  });

  it("reads Helpful? before the thumbs, Helpful once thumbed up", async () => {
    server(null);
    const user = userEvent.setup();
    render(row([answered(2)]));
    await screen.findByRole("button", { name: "Helpful" });

    expect(label()).toBe("Helpful?");
    await user.click(screen.getByRole("button", { name: "Helpful" }));
    expect(label()).toBe("Helpful");
    await user.click(screen.getByRole("button", { name: "Helpful" }));
    expect(label()).toBe("Helpful?");
    expect(screen.queryByText("Thanks")).toBeNull();
  });

  it("reads the stored verdict back when the server refuses a write", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, opts?: RequestInit) => {
        if ((opts?.method ?? "GET") === "GET")
          return { ok: true, status: 200, json: async () => null };
        return { ok: false, status: 500, json: async () => null };
      }),
    );
    const user = userEvent.setup();
    render(row([answered(2)]));
    const up = await screen.findByRole("button", { name: "Helpful" });

    await user.click(up);

    await waitFor(() => expect(up.getAttribute("aria-pressed")).toBe("false"));
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("keeps a click made before the stored verdict arrived", async () => {
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, opts?: RequestInit) => {
        if ((opts?.method ?? "GET") === "GET") {
          await gate;
          return { ok: true, status: 200, json: async () => null };
        }
        return {
          ok: true,
          status: 200,
          json: async () => ({ verdict: 1, expected: "", upToMessageId: 2 }),
        };
      }),
    );
    const user = userEvent.setup();
    render(row([answered(2)]));

    const up = screen.getByRole("button", { name: "Helpful" });
    await user.click(up);
    await waitFor(() => expect(up.getAttribute("aria-pressed")).toBe("true"));
    release();
    await new Promise((r) => setTimeout(r, 0));

    expect(up.getAttribute("aria-pressed")).toBe("true");
  });

  it("treats a reply that is not a verdict as none", async () => {
    server([]);
    render(row([answered(2)]));
    expect(await screen.findByText("Helpful?")).toBeTruthy();
  });
});

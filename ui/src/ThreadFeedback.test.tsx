import { describe, it, expect, vi, afterEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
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

  it("reads back a stored thumbs down with its reason and names the first turn it does not cover", async () => {
    server({ verdict: -1, expected: "Name the file.", upToMessageId: 2 });
    render(row([answered(1), answered(2), answered(3)]));

    expect(await screen.findByText("rated before turn 3")).toBeTruthy();
    expect(pressed("Not helpful")).toBe("true");
    const line = screen.getByText("Your reason: Name the file.");
    expect(line.getAttribute("title")).toBe("Name the file.");
    expect(label()).toBe("Not helpful");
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
});

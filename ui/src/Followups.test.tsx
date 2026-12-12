import { StrictMode } from "react";
import { ask, ev, pickLanguage } from "./__tests__/helpers";
import { describe, it, expect, vi, afterEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import Ask from "./Ask";

// The language list is a listbox, not a native select: the pill opens it and
// the row is clicked, as the reader does it.
/**
 * A finished answer offers what to ask next. The pills belong to the answer
 * they were written from: only the newest one shows them, a click asks the
 * question in that turn's own role and language, and the answer it came from
 * is left exactly as it was.
 */

/** Streams a fresh set of frames per call, so a second turn gets its own. */
function streamPerCall(frameSets: string[][]) {
  const encoder = new TextEncoder();
  let call = 0;
  const mock = vi.fn(async (url: string, _opts?: RequestInit) => {
    if (String(url).startsWith("/api/threads/")) {
      return { ok: true, status: 200, json: async () => [] };
    }
    const frames = frameSets[Math.min(call++, frameSets.length - 1)];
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

const answered = (followups: string[], text = "Through a grant.") => [
  ev("thread", { thread_id: "1", title: "x", message_id: 5 }),
  ev("token", { text }),
  ev("citations", []),
  ev("followups", followups),
  ev("done", { message_id: 5 }),
];

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

describe("follow-up suggestions", () => {
  it("offers what to ask next once the answer is finished", async () => {
    streamPerCall([
      answered(["What happens on a re-index?", "Where is the SHA recorded?"]),
    ]);

    await ask("How are citations stored?");

    const nav = await screen.findByRole("navigation", {
      name: "Follow-up questions",
    });
    expect(nav.textContent).toContain("What happens on a re-index?");
    expect(
      screen.getByRole("button", { name: "Where is the SHA recorded?" }),
    ).toBeTruthy();
  });

  it("asks a suggested question in the answering turn's role and language", async () => {
    // The pill was written for a Developer, in German. Answering it as an
    // Analyst in English would be a different product from the one the
    // reader clicked in, so the turn's own settings win over the composer's
    // current ones.
    const mock = streamPerCall([
      answered(["Was passiert beim Neuindexieren?"]),
      answered([]),
    ]);
    const user = userEvent.setup();
    render(
      <StrictMode>
        <Ask />
      </StrictMode>,
    );
    await user.click(screen.getByRole("button", { name: "Developer" }));
    await pickLanguage(user, "de");
    await user.type(
      screen.getByLabelText("Question"),
      "Wie werden Zitate gespeichert?",
    );
    await user.click(screen.getByRole("button", { name: "Ask" }));
    await screen.findByRole("navigation", { name: "Follow-up questions" });

    // The reader moves the composer back before clicking the pill. The role
    // still moves; the language does not, because the thread is pinned to the
    // one its first question was asked in — and the control that offered it is
    // gone from the composer once there is nothing left to offer.
    await user.click(screen.getByRole("button", { name: "Analyst" }));
    expect(screen.queryByLabelText("Answer language")).toBeNull();
    await user.click(
      screen.getByRole("button", { name: "Was passiert beim Neuindexieren?" }),
    );

    await waitFor(() =>
      expect(mock.mock.calls.filter((c) => c[0] === "/api/ask").length).toBe(2),
    );
    const second = JSON.parse(
      String(mock.mock.calls.filter((c) => c[0] === "/api/ask")[1][1]?.body),
    );
    expect(second.question).toBe("Was passiert beim Neuindexieren?");
    expect(second.audience).toBe("dev");
    expect(second.language).toBe("de");
    expect(second.thread_id).toBe("1");
  });

  it("moves the pills to the newest answer instead of stacking them up", async () => {
    streamPerCall([
      answered(["What happens on a re-index?"]),
      answered(["Where is the SHA recorded?"], "It is rebuilt."),
    ]);

    const user = await ask("How are citations stored?");
    await screen.findByRole("navigation", { name: "Follow-up questions" });
    await user.click(
      screen.getByRole("button", { name: "What happens on a re-index?" }),
    );

    expect(
      await screen.findByRole("button", { name: "Where is the SHA recorded?" }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "What happens on a re-index?" }),
    ).toBeNull();
    expect(
      screen.getAllByRole("navigation", { name: "Follow-up questions" }).length,
    ).toBe(1);
  });
});

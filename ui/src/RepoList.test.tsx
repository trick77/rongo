import { describe, it, expect, vi, afterEach } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

// The diagram renderer measures text, which jsdom cannot; see diagram.test.tsx.
vi.mock("mermaid", () => ({
  default: {
    initialize: vi.fn(),
    parse: async () => undefined,
    render: async (id: string) => ({
      svg: `<svg id="${id}"><g class="drawn"></g></svg>`,
    }),
  },
}));

import RepoList, {
  byProject,
  historyLine,
  unconnected,
  wiringSpec,
} from "./RepoList";

/** Every test drives the component through fetch. Nothing here reaches a network. */
function respondWith(status: number, body: unknown) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => ({
      ok: status >= 200 && status < 300,
      status,
      json: async () => body,
      text: async () =>
        typeof body === "string" ? body : JSON.stringify(body),
    })),
  );
}

const peeq = {
  name: "peeq",
  branch: "master",
  last_sha: "611255ac0ffee11",
  last_run_at: "2026-08-17T09:30:00Z",
  last_indexed_at: "2026-08-15T06:00:00Z",
  files: 412,
  chunks: 3120,
  modules: 34,
  enabled: true,
  snapshot: false,
  last_error: "",
  project: "peeq",
  part: "",
  description: "",
  uses: [] as string[],
};

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("historyLine", () => {
  it("says what the commit lane holds, and that a snapshot has none", () => {
    expect(
      historyLine({
        ...peeq,
        commits: 483,
        newest_commit_at: "2026-09-17T10:00:00Z",
      }),
    ).toMatch(/^483 commits recorded, newest /);
    expect(
      historyLine({
        ...peeq,
        commits: 1,
        newest_commit_at: "2026-09-17T10:00:00Z",
      }),
    ).toMatch(/^1 commit recorded/);
    expect(historyLine(peeq)).toBe("No commits recorded yet.");
    expect(historyLine({ ...peeq, snapshot: true, commits: 1 })).toBe(
      "No history: a snapshot has no commits.",
    );
  });
});

describe("RepoList", () => {
  it("shows the counts and a shortened HEAD SHA", async () => {
    respondWith(200, [peeq]);

    render(<RepoList />);

    // Named twice on purpose: once as the project heading, once as the
    // repository row. A project of one is still a project.
    await screen.findByRole("heading", { name: "peeq" });
    const table = within(screen.getByRole("table"));
    expect(table.getByText("412 files")).toBeTruthy();
    // The full SHA is unreadable and the short form is what a person compares
    // against the forge.
    expect(table.getByText(/^indexed /).title).toMatch(/ at 611255a\. /);
    // A healthy repository wears no badge and raises no notice.
    expect(screen.queryByRole("region")).toBeNull();
  });

  it("shows a vanished branch as a loud error", async () => {
    // A silent stop leaves the index frozen at months-old code while the page
    // looks healthy — the one failure this page exists to make visible.
    respondWith(200, [
      peeq,
      {
        ...peeq,
        name: "shop-backend",
        project: "shop",
        branch: "release-2024.3",
        last_error: "branch release-2024.3 is gone upstream",
      },
    ]);

    render(<RepoList />);

    const row = await screen.findByRole("row", { name: /shop-backend/ });
    expect(row.getAttribute("data-state")).toBe("error");
    const notice = screen.getByRole("region", {
      name: "shop-backend could not be updated",
    });
    expect(notice.textContent).toContain(
      "branch release-2024.3 is gone upstream",
    );
    expect(notice.textContent).toMatch(/Answers use the state from /);
    // Above every project, not in alphabetical order among them.
    expect(
      notice.compareDocumentPosition(
        screen.getByRole("heading", { name: "peeq" }),
      ) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    // A reader who may not re-index is not offered it.
    expect(within(notice).queryByRole("button")).toBeNull();
  });

  it("lets an administrator retry the failing repository alone", async () => {
    respondWith(200, [
      { ...peeq, last_indexed_at: null, last_error: "authentication failed" },
    ]);
    render(<RepoList admin />);

    const notice = await screen.findByRole("region");
    expect(notice.textContent).toContain("no index yet");
    await userEvent.click(
      within(notice).getByRole("button", { name: "Try again" }),
    );

    expect(
      within(screen.getByRole("dialog")).getByRole("heading").textContent,
    ).toBe("Re-index peeq");
  });

  it("hides a disabled repository and accounts for it in one line", async () => {
    // It used to take a row of its own carrying a "Disabled" chip. A parked
    // repository now leaves the page entirely — it is not polled, not
    // retrieved and not offered on a card, so a row for it was a product the
    // page listed and nothing else would ever mention again.
    respondWith(200, [
      peeq,
      { ...peeq, name: "legacy-crm", project: "legacy-crm", enabled: false },
    ]);

    render(<RepoList />);

    await screen.findByRole("heading", { name: "peeq" });
    expect(screen.queryByRole("row", { name: /legacy-crm/ })).toBeNull();
    expect(
      screen.getByText(/1 repository is disabled and not shown/),
    ).toBeTruthy();
  });

  it("tells 'nothing indexed yet' apart from an error", async () => {
    respondWith(200, []);

    render(<RepoList />);

    await screen.findByText(/No repositories/);
  });

  it("says so when the status cannot be fetched", async () => {
    // Not an empty table: "nothing is configured" and "the server cannot tell
    // you" must never look the same.
    respondWith(503, "repository status unavailable");

    render(<RepoList />);

    await waitFor(() => {
      expect(screen.getByRole("alert").textContent).toMatch(
        /cannot be fetched/i,
      );
    });
    expect(screen.queryByText(/No repositories/)).toBeNull();
  });
});

/** shop is one product in four repositories: a storefront UI calling one of two
 * backends, and a queue consumer nothing in the project reaches. */
const shop = [
  {
    ...peeq,
    name: "shop-ui",
    project: "shop",
    part: "ui",
    description: "Storefront, React.",
    uses: ["shop-backend"],
  },
  {
    ...peeq,
    name: "shop-backend",
    project: "shop",
    part: "backend",
    description: "Checkout.",
  },
  {
    ...peeq,
    name: "shop-admin-backend",
    project: "shop",
    part: "backend",
    description: "Admin API.",
  },
  {
    ...peeq,
    name: "shop-events",
    project: "shop",
    part: "consumer",
    description: "Kafka consumer.",
  },
];

describe("project grouping", () => {
  it("groups by project whatever order the rows arrive in", () => {
    const got = byProject([
      shop[3],
      { ...peeq, name: "legacy-crm", project: "legacy-crm" },
      shop[0],
    ]);

    expect(got.map((p) => p.name)).toEqual(["legacy-crm", "shop"]);
    expect(got[1].repos.map((r) => r.name)).toEqual(["shop-events", "shop-ui"]);
  });
});

describe("wiringSpec", () => {
  it("draws the declared edges, entry points as pills", () => {
    const spec = wiringSpec({ name: "shop", repos: shop })!;

    expect(spec.edges).toEqual([{ from: "shop-ui", to: "shop-backend" }]);
    // Nothing uses shop-ui, so it is where the picture starts.
    expect(spec.nodes.find((n) => n.id === "shop-ui")!.kind).toBe("start");
    expect(spec.nodes.find((n) => n.id === "shop-backend")!.kind).toBe("step");
    // Only what an edge touches. A member nothing connects to would be a box
    // floating beside the graph and named in the line beneath it — the same
    // fact twice, once as a picture that says nothing.
    expect(spec.nodes.map((n) => n.id).sort()).toEqual([
      "shop-backend",
      "shop-ui",
    ]);
  });

  it("names the members no declared edge reaches", () => {
    // The disambiguating half: two repositories say "backend", and this is what
    // keeps an answer about the storefront away from the admin API.
    expect(
      unconnected({ name: "shop", repos: shop }).map((r) => r.name),
    ).toEqual(["shop-admin-backend", "shop-events"]);
  });
});

describe("the Projects page", () => {
  it("draws one table per project, with the wiring folded above it", async () => {
    respondWith(200, shop);

    render(<RepoList />);

    await screen.findByRole("heading", { name: "shop" });
    expect(screen.queryByText(/No declared connection/)).toBeNull();
    const toggle = screen.getByRole("button", { name: "How they connect" });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    await userEvent.click(toggle);
    await screen.findByRole("img", { name: /project wiring/i });
    expect(screen.getByText(/No declared connection/)).toBeTruthy();
    // One table, four rows: the project is one panel, not four.
    expect(screen.getAllByRole("table")).toHaveLength(1);
  });

  it("marks a snapshot beside its index time, and never names its made-up branch", async () => {
    // A snapshot's commit never moves on its own, so a correct one-off index
    // looks exactly like a poller that stopped. The word is the difference;
    // the made-up ref "snapshot" is not a branch anyone chose.
    respondWith(200, [
      {
        ...peeq,
        name: "acme-core",
        project: "acme",
        snapshot: true,
        branch: "snapshot",
      },
    ]);

    render(<RepoList />);

    const row = (await screen.findByText("acme-core")).closest("tr")!;
    expect(within(row).getByText("Snapshot")).toBeTruthy();
    expect(within(row).getByText(/^indexed /)).toBeTruthy();
    expect(within(row).getByRole("rowheader").title).not.toContain("branch");
  });
});

describe("re-index", () => {
  it("offers nothing to a reader who is not an administrator", async () => {
    respondWith(200, [peeq]);
    render(<RepoList />);
    await screen.findAllByText("peeq");
    expect(screen.queryByRole("button", { name: /re-index/i })).toBeNull();
  });

  it("re-indexes every member of a project from its header", async () => {
    const calls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        calls.push(`${init?.method ?? "GET"} ${url}`);
        if (init?.method === "POST")
          return { ok: true, status: 202, json: async () => ({ queued: 1 }) };
        return {
          ok: true,
          status: 200,
          json: async () => [
            { ...peeq, name: "shop-api", project: "shop" },
            { ...peeq, name: "shop-ui", project: "shop" },
          ],
        };
      }),
    );
    render(<RepoList admin />);

    await userEvent.click(
      await screen.findByRole("button", { name: "Re-index shop" }),
    );
    const dialog = screen.getByRole("dialog");
    expect(
      within(dialog).getByText(/2 repositories \(shop-api, shop-ui\)/),
    ).toBeTruthy();
    await userEvent.click(
      within(dialog).getByRole("button", { name: "Re-index 2 repositories" }),
    );

    await waitFor(() =>
      expect(calls).toContain("POST /api/repos/shop-ui/reindex"),
    );
    expect(calls).toContain("POST /api/repos/shop-api/reindex");
  });

  it("asks first, says what it costs, then posts the one repository and reloads", async () => {
    const calls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        calls.push(`${init?.method ?? "GET"} ${url}`);
        if (init?.method === "POST")
          return { ok: true, status: 202, json: async () => ({ queued: 1 }) };
        const queued = calls.filter((c) => c.startsWith("POST")).length > 0;
        return {
          ok: true,
          status: 200,
          json: async () => [{ ...peeq, reindex_queued: queued }],
        };
      }),
    );
    render(<RepoList admin />);

    await userEvent.click(
      await screen.findByRole("button", { name: "Re-index peeq" }),
    );
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByText(/embedded again/)).toBeTruthy();
    expect(calls.some((c) => c.startsWith("POST"))).toBe(false);

    await userEvent.click(
      within(dialog).getByRole("button", { name: "Re-index" }),
    );

    await waitFor(() =>
      expect(calls).toContain("POST /api/repos/peeq/reindex"),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    // Reloaded from the record: the row says the request is queued and the
    // header button rests until it is served.
    expect(await screen.findByText("Re-index queued")).toBeTruthy();
    expect(
      (
        screen.getByRole("button", {
          name: "Re-index peeq",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true);
  });

  it("warns louder about the cost of re-indexing everything and posts the corpus request", async () => {
    const calls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        calls.push(`${init?.method ?? "GET"} ${url}`);
        if (init?.method === "POST")
          return { ok: true, status: 202, json: async () => ({ queued: 2 }) };
        return {
          ok: true,
          status: 200,
          json: async () => [peeq, { ...peeq, name: "loom", project: "loom" }],
        };
      }),
    );
    render(<RepoList admin />);

    await userEvent.click(
      await screen.findByRole("button", { name: "Re-index all" }),
    );
    const dialog = screen.getByRole("dialog");
    expect(
      within(dialog).getByText(
        /incurs embedding costs across the whole corpus/,
      ),
    ).toBeTruthy();
    await userEvent.click(
      within(dialog).getByRole("button", { name: "Re-index all 2" }),
    );

    await waitFor(() => expect(calls).toContain("POST /api/repos/reindex"));
  });

  it("keeps the dialog open and says so when the server refuses", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, init?: RequestInit) => {
        if (init?.method === "POST")
          return { ok: false, status: 403, json: async () => null };
        return { ok: true, status: 200, json: async () => [peeq] };
      }),
    );
    render(<RepoList admin />);
    await userEvent.click(
      await screen.findByRole("button", { name: "Re-index peeq" }),
    );
    await userEvent.click(
      within(screen.getByRole("dialog")).getByRole("button", {
        name: "Re-index",
      }),
    );

    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.getByRole("dialog")).toBeTruthy();
  });
});

import { describe, it, expect, vi, afterEach } from "vitest";
import { render, screen } from "@testing-library/react";
import RepoList, { parkedSummary, type Repo } from "./RepoList";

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

const base: Repo = {
  name: "shop-ui",
  branch: "main",
  last_sha: "611255ac0ffee11",
  last_run_at: "2026-08-17T09:30:00Z",
  last_indexed_at: "2026-08-17T09:30:00Z",
  files: 100,
  chunks: 500,
  modules: 4,
  enabled: true,
  snapshot: false,
  last_error: "",
  project: "shop",
  part: "ui",
  description: "",
  uses: [],
};

const repo = (over: Partial<Repo>): Repo => ({ ...base, ...over });

/** The whole sentence, as a reader sees it. */
const line = (repos: Repo[]) => {
  const p = parkedSummary(repos);
  return p && `${p.count} ${p.note}`;
};

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("parkedSummary", () => {
  it("says nothing at all when nothing is parked", () => {
    // The ordinary case, and the one that has to stay completely quiet: null,
    // not an empty string, so the component draws no paragraph.
    expect(
      parkedSummary([repo({}), repo({ name: "shop-backend" })]),
    ).toBeNull();
  });

  it("counts several across several projects", () => {
    expect(
      line([
        repo({}),
        repo({ name: "shop-events", enabled: false }),
        repo({ name: "crm-api", project: "crm", enabled: false }),
        repo({ name: "crm-jobs", project: "crm" }),
        repo({ name: "crm-ui", project: "crm", enabled: false }),
      ]),
    ).toBe(
      "3 repositories in 2 projects are disabled and not shown. They keep their index and are not polled.",
    );
  });

  it("says so when the one project it names went entirely", () => {
    // A wholly parked project loses its panel AND its name, so nothing else on
    // the page would hint the product exists.
    expect(
      line([
        repo({}),
        repo({ name: "crm-api", project: "crm", enabled: false }),
        repo({ name: "crm-ui", project: "crm", enabled: false }),
      ]),
    ).toBe(
      "2 repositories in 1 project are disabled and not shown, the project entirely. They keep their index and are not polled.",
    );
  });
});

describe("RepoList with parked repositories", () => {
  it("draws neither the row nor the panel of a parked repository", async () => {
    respondWith(200, [
      repo({}),
      repo({ name: "crm-api", project: "crm", enabled: false }),
      repo({ name: "crm-ui", project: "crm", enabled: false }),
    ]);

    render(<RepoList />);

    await screen.findByRole("heading", { name: "shop" });
    expect(screen.queryByRole("heading", { name: "crm" })).toBeNull();
    expect(screen.queryByText("crm-api")).toBeNull();
    expect(screen.queryByText("crm-ui")).toBeNull();
  });

  it("says all of it is switched off rather than showing six zeros", async () => {
    // "Nothing is configured" and "all of it is parked" are different facts
    // with different fixes.
    respondWith(200, [
      repo({ enabled: false }),
      repo({ name: "shop-backend", enabled: false }),
    ]);

    render(<RepoList />);

    expect(
      await screen.findByText(
        /2 repositories in 1 project are disabled and not shown/,
      ),
    ).toBeTruthy();
    expect(screen.queryByRole("table")).toBeNull();
  });
});

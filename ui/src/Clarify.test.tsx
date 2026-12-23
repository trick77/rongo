import { strict } from "./__tests__/helpers";
import { describe, it, expect, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import Clarify from "./Clarify";

// Every test mounts under StrictMode, the way the real app renders it.
const candidates = [
  {
    idx: 0,
    title: "Through the login service",
    summary: "Sign-in runs through the central login service.",
    repo: "peeq",
    branch: "master",
  },
  {
    idx: 1,
    title: "Through the legacy adapter",
    summary: "The old adapter signs users in straight against LDAP.",
    repo: "peeq-legacy",
    branch: "release-2024.3",
  },
];

describe("Clarify", () => {
  it("names every candidate with its repo and one line", () => {
    strict(<Clarify candidates={candidates} onChoose={() => {}} />);

    expect(screen.getByText("Through the login service")).toBeTruthy();
    expect(screen.getByText("peeq").title).toBe("branch master");
    expect(screen.getByText(/central login service/)).toBeTruthy();

    expect(screen.getByText("Through the legacy adapter")).toBeTruthy();
    expect(screen.getByText("peeq-legacy").title).toBe("branch release-2024.3");
    expect(screen.getByText(/against LDAP/)).toBeTruthy();
  });

  it("counts a project's repositories and never repeats its name", () => {
    strict(
      <Clarify
        candidates={[
          {
            idx: 0,
            title: "Billing",
            summary: "Invoices.",
            repo: "billing",
            branch: "main",
            members: ["billing-core", "billing-ui"],
          },
          {
            idx: 1,
            title: "Ledger",
            summary: "Bookings.",
            repo: "ledger",
            branch: "main",
          },
        ]}
        onChoose={() => {}}
      />,
    );

    expect(screen.getByText("2 repositories").title).toBe(
      "billing-core, billing-ui",
    );
    expect(screen.queryByText("ledger")).toBeNull();
  });

  // The title is domain wording: without the project's name two rows of two
  // repositories say nothing that tells them apart, before the choice or after.
  it("names the project of several repositories, on the chosen row too", async () => {
    const two = [
      {
        idx: 0,
        title: "Checkout",
        summary: "Orders.",
        repo: "shop",
        branch: "main",
        members: ["shop-backend", "shop-ui"],
      },
      {
        idx: 1,
        title: "Payout approval",
        summary: "Claims.",
        repo: "claims",
        branch: "main",
        members: ["claims-service", "commons"],
      },
    ];
    const { rerender } = render(
      <Clarify candidates={two} onChoose={() => {}} />,
    );
    expect(screen.getByText("shop")).toBeTruthy();
    expect(screen.getByText("claims")).toBeTruthy();

    rerender(<Clarify candidates={two} chosenIdx={0} onChoose={() => {}} />);
    await userEvent.click(screen.getByText("Chosen: Checkout"));
    const row = screen.getByText("Chosen").closest("button");
    expect(row?.textContent).toContain("shop");
    expect(row?.textContent).toContain("2 repositories");
  });

  it("does not fold while the choice is open", () => {
    strict(<Clarify candidates={candidates} onChoose={() => {}} />);

    expect(screen.getAllByRole("button")).toHaveLength(candidates.length);
  });

  it("reports the candidate index back on a choice", async () => {
    const onChoose = vi.fn();
    const user = userEvent.setup();
    strict(<Clarify candidates={candidates} onChoose={onChoose} />);

    await user.click(screen.getByText("Through the legacy adapter"));

    expect(onChoose).toHaveBeenCalledWith(1);
  });

  it("collapses the card to one line after the choice and stays in the thread", () => {
    // The decision belongs in the record: sometimes you only notice from the
    // answer that you picked the wrong mechanism, which is why the card
    // stays — just collapsed.
    strict(
      <Clarify candidates={candidates} chosenIdx={0} onChoose={() => {}} />,
    );

    expect(screen.getByText(/Chosen: Through the login service/)).toBeTruthy();
    expect(screen.queryByText(/central login service/)).toBeNull();
    expect(screen.queryByText("Through the legacy adapter")).toBeNull();
  });

  it("locks every candidate once the card is answered", async () => {
    // One card, one answer. The reopened card is a record of what was
    // decided, not a second chance to decide it.
    const onChoose = vi.fn();
    const user = userEvent.setup();
    strict(
      <Clarify candidates={candidates} chosenIdx={0} onChoose={onChoose} />,
    );

    await user.click(screen.getByRole("button", { name: /Chosen/ }));
    await user.click(screen.getByText("Through the legacy adapter"));
    await user.click(screen.getByText("Through the login service"));

    expect(onChoose).not.toHaveBeenCalled();
    for (const title of [
      "Through the login service",
      "Through the legacy adapter",
    ]) {
      expect(
        screen.getByText(title).closest("button")?.hasAttribute("disabled"),
      ).toBe(true);
    }
  });

  // A repository card's last entry stands for every repository at once, so it
  // carries no repo and no branch. Printing the pair anyway leaves a bare "·"
  // where an identifier should be, which reads as a missing value.
  const repoCandidates = [
    {
      idx: 0,
      title: "Token cost per turn",
      summary: "Prices a turn.",
      repo: "peeq",
      branch: "master",
    },
    {
      idx: 1,
      title: "Per-request cost",
      summary: "Costs one request.",
      repo: "loom",
      branch: "master",
    },
    {
      idx: 2,
      title: "All repositories",
      summary: "Answer across every indexed repository.",
      repo: "",
      branch: "",
    },
  ];

  it("offers the all-repositories entry without a repo line", async () => {
    const onChoose = vi.fn();
    const user = userEvent.setup();
    strict(<Clarify candidates={repoCandidates} onChoose={onChoose} />);

    const entry = screen.getByText("All repositories").closest("button");
    expect(entry?.textContent).not.toContain("peeq");
    expect(entry?.textContent).not.toContain("master");
    const named =
      screen.getByText("Token cost per turn").closest("button")?.textContent ??
      "";
    expect(named).toContain("peeq");

    await user.click(screen.getByText("All repositories"));
    expect(onChoose).toHaveBeenCalledWith(2);
  });
});
